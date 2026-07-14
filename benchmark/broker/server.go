package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
	"github.com/PARKPARKWOO/dart-cli/core/redact"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

const (
	defaultRequestLimit  = int64(1 << 20)
	defaultResponseLimit = int64(32 << 20)
	defaultTimeout       = 30 * time.Second
	defaultIdleTimeout   = 15 * time.Minute
)

type ServerConfig struct {
	Env            registry.Env
	SocketPath     string
	CapabilityFile string
	AllowedOps     []string
	RequestLimit   int64
	ResponseLimit  int64
	RequestTimeout time.Duration
	IdleTimeout    time.Duration
}

type Server struct {
	cfg        ServerConfig
	capability [sha256.Size]byte
	allowed    map[string]struct{}

	mu       sync.Mutex
	listener net.Listener
	conns    map[net.Conn]struct{}
	wg       sync.WaitGroup
	stopping atomic.Bool
}

func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.RequestLimit == 0 {
		cfg.RequestLimit = defaultRequestLimit
	}
	if cfg.ResponseLimit == 0 {
		cfg.ResponseLimit = defaultResponseLimit
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = defaultTimeout
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = defaultIdleTimeout
	}
	if cfg.RequestLimit < 1024 || cfg.RequestLimit > 8<<20 || cfg.ResponseLimit < 1024 || cfg.ResponseLimit > 64<<20 {
		return nil, errors.New("invalid broker size limit")
	}
	if cfg.RequestTimeout < time.Millisecond || cfg.RequestTimeout > 5*time.Minute || cfg.IdleTimeout < time.Second || cfg.IdleTimeout > 24*time.Hour {
		return nil, errors.New("invalid broker request timeout")
	}
	capability, err := readCapability(cfg.CapabilityFile)
	if err != nil {
		return nil, err
	}
	surface, err := policy.Validate(cfg.AllowedOps)
	if err != nil {
		return nil, errors.New("invalid allowed operation surface")
	}
	return &Server{
		cfg: cfg, capability: capability, allowed: surface.Allowed, conns: make(map[net.Conn]struct{}),
	}, nil
}

// Serve blocks until ctx is cancelled or the listener fails. Cancellation
// closes active clients, waits for handlers, and removes only this process's
// socket.
func (s *Server) Serve(ctx context.Context) error {
	listener, err := listenPrivateUnix(s.cfg.SocketPath)
	if err != nil {
		return err
	}
	ownedSocket, err := os.Lstat(s.cfg.SocketPath)
	if err != nil {
		listener.Close()
		return errors.New("broker socket unavailable after creation")
	}
	s.mu.Lock()
	s.listener = listener
	s.mu.Unlock()
	defer func() {
		listener.Close()
		removeOwnedSocket(s.cfg.SocketPath, ownedSocket)
	}()

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			s.stopping.Store(true)
			s.closeAll()
		case <-stop:
		}
	}()
	defer close(stop)

	for {
		conn, err := listener.Accept()
		if err != nil {
			if s.stopping.Load() || ctx.Err() != nil {
				s.wg.Wait()
				return nil
			}
			s.closeAll()
			s.wg.Wait()
			return errors.New("broker accept failed")
		}
		if !s.admitConnection(ctx, conn) {
			continue
		}
		go func() {
			defer s.wg.Done()
			defer s.track(conn, false)
			defer conn.Close()
			s.handleConnection(ctx, conn)
		}()
	}
}

func (s *Server) admitConnection(ctx context.Context, conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping.Load() || ctx.Err() != nil {
		_ = conn.Close()
		return false
	}
	s.conns[conn] = struct{}{}
	s.wg.Add(1)
	return true
}

func removeOwnedSocket(path string, owned os.FileInfo) {
	current, err := os.Lstat(path)
	if err == nil && os.SameFile(owned, current) {
		_ = os.Remove(path)
	}
}

func (s *Server) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		s.listener.Close()
	}
	for conn := range s.conns {
		conn.Close()
	}
}

func (s *Server) track(conn net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[conn] = struct{}{}
	} else {
		delete(s.conns, conn)
	}
}

func (s *Server) handleConnection(parent context.Context, conn net.Conn) {
	reader := bufio.NewReaderSize(conn, 64<<10)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout))
		line, err := readLine(reader, s.cfg.RequestLimit)
		if err != nil {
			if errors.Is(err, io.EOF) && len(line) == 0 {
				return
			}
			if errors.Is(err, errLineTooLarge) {
				s.writeResponse(conn, protocol.Response{OK: false, Error: "request too large"})
			}
			return
		}
		if len(line) == 0 || int64(len(line)) > s.cfg.RequestLimit {
			s.writeResponse(conn, protocol.Response{OK: false, Error: "invalid request"})
			continue
		}
		var req protocol.Request
		if err := decodeStrict(line, &req); err != nil {
			s.writeResponse(conn, protocol.Response{OK: false, Error: "invalid request"})
			continue
		}
		resp := s.execute(parent, req)
		if !s.writeResponse(conn, resp) {
			return
		}
	}
}

func (s *Server) execute(parent context.Context, req protocol.Request) protocol.Response {
	resp := protocol.Response{ID: req.ID}
	if req.ID == "" || len(req.ID) > 128 {
		resp.Error = "invalid request"
		return resp
	}
	got := sha256.Sum256([]byte(req.Capability))
	if subtle.ConstantTimeCompare(got[:], s.capability[:]) != 1 {
		resp.Error = "unauthorized"
		return resp
	}
	if _, ok := s.allowed[req.Op]; !ok {
		resp.Error = "operation not allowed"
		return resp
	}
	if req.Args == nil {
		req.Args = map[string]any{}
	}

	ctx, cancel := context.WithTimeout(parent, s.cfg.RequestTimeout)
	defer cancel()
	type outcome struct {
		value any
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		var out outcome
		defer func() {
			if recover() != nil {
				out = outcome{err: errors.New("operation failed")}
			}
			done <- out
		}()
		out.value, out.err = (registry.EnvInvoker{Env: s.cfg.Env}).Invoke(ctx, req.Op, req.Args)
	}()

	var out outcome
	select {
	case out = <-done:
	case <-ctx.Done():
		resp.Error = "operation deadline exceeded"
		return resp
	}
	if out.err != nil {
		resp.Error = safeError(out.err)
		return resp
	}
	raw, err := json.Marshal(out.value)
	if err != nil {
		resp.Error = "result serialization failed"
		return resp
	}
	if int64(len(raw)) > s.cfg.ResponseLimit {
		resp.Error = "result too large"
		return resp
	}
	resp.OK = true
	resp.Result = raw
	return resp
}

func (s *Server) writeResponse(conn net.Conn, resp protocol.Response) bool {
	raw, err := json.Marshal(resp)
	if err != nil || int64(len(raw)) > s.cfg.ResponseLimit+protocolOverheadLimit {
		return false
	}
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))
	return writeAll(conn, raw) == nil
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	msg := redact.Apply(err.Error())
	if len(msg) > 4096 {
		return "operation failed"
	}
	return msg
}

func decodeStrict(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON")
	}
	return nil
}
