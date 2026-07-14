// Package gateway implements the root-owned privilege boundary between agent
// frontends and the capability-authenticated host fixture broker.
package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/broker"
	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
	"github.com/PARKPARKWOO/dart-cli/core/redact"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

const (
	requestLimit     = int64(1 << 20)
	responseLimit    = int64(32 << 20)
	protocolOverhead = int64(8 << 10)
	requestTimeout   = 30 * time.Second
	frontendIdle     = 15 * time.Minute
)

type Config struct {
	BackendSocket         string
	BackendCapabilityFile string
	BackendUID            int
	BackendGID            int
	BackendSocketDev      uint64
	BackendSocketIno      uint64
	BackendCapabilityDev  uint64
	BackendCapabilityIno  uint64
	FrontendSocket        string
	AllowedOps            []string
	FrontendExecutable    string
	FrontendSHA256        string
	FrontendUID           int
	FrontendGID           int
	GatewayUID            int
	GatewayGID            int
}

type Server struct {
	cfg      Config
	backend  registry.Invoker
	closer   io.Closer
	assets   assetValidator
	surface  policy.Surface
	expected *expectedExecutable

	mu       sync.Mutex
	listener net.Listener
	conns    map[net.Conn]struct{}
	wg       sync.WaitGroup
	stopping atomic.Bool
}

type assetValidator interface{ Revalidate() error }

func New(cfg Config) (*Server, error) {
	if cfg.BackendUID < 0 || cfg.BackendGID < 0 || cfg.FrontendUID <= 0 || cfg.FrontendGID <= 0 || cfg.GatewayUID <= 0 || cfg.GatewayGID <= 0 || uint64(cfg.BackendUID) > uint64(^uint32(0)) || uint64(cfg.BackendGID) > uint64(^uint32(0)) || uint64(cfg.FrontendUID) > uint64(^uint32(0)) || uint64(cfg.FrontendGID) > uint64(^uint32(0)) || uint64(cfg.GatewayUID) > uint64(^uint32(0)) || uint64(cfg.GatewayGID) > uint64(^uint32(0)) {
		return nil, errors.New("invalid configured identity")
	}
	if cfg.GatewayUID == cfg.FrontendUID || cfg.GatewayGID == cfg.FrontendGID {
		return nil, errors.New("gateway identity must be isolated")
	}
	if cfg.BackendSocket == "" || !filepath.IsAbs(cfg.BackendSocket) || cfg.BackendSocketDev == 0 || cfg.BackendSocketIno == 0 || cfg.BackendCapabilityDev == 0 || cfg.BackendCapabilityIno == 0 {
		return nil, errors.New("invalid backend socket")
	}
	assets, err := validateBackendAssets(cfg)
	if err != nil {
		return nil, errors.New("invalid backend assets")
	}
	surface, err := policy.Validate(cfg.AllowedOps)
	if err != nil {
		assets.Close()
		return nil, err
	}
	backend, err := broker.NewPinnedClient(broker.ClientConfig{
		SocketPath: cfg.BackendSocket, CapabilityFile: cfg.BackendCapabilityFile,
		Timeout: requestTimeout, RequestLimit: requestLimit, ResponseLimit: responseLimit,
		VerifyPeer: true, PeerUID: cfg.BackendUID, PeerGID: cfg.BackendGID,
		SocketDev: cfg.BackendSocketDev, SocketIno: cfg.BackendSocketIno,
	})
	if err != nil {
		assets.Close()
		return nil, errors.New("invalid backend capability")
	}
	if err := assets.Revalidate(); err != nil {
		backend.Close()
		assets.Close()
		return nil, errors.New("backend assets changed during startup")
	}
	expected, err := loadExpectedExecutable(cfg.FrontendExecutable, cfg.FrontendSHA256, cfg.FrontendGID)
	if err != nil {
		backend.Close()
		assets.Close()
		return nil, errors.New("invalid frontend executable")
	}
	return &Server{
		cfg: cfg, backend: backend, closer: backend, assets: assets, surface: surface, expected: expected,
		conns: make(map[net.Conn]struct{}),
	}, nil
}

func (s *Server) Serve(ctx context.Context) error {
	defer s.expected.Close()
	if closer, ok := s.assets.(interface{ Close() }); ok {
		defer closer.Close()
	}
	if s.closer != nil {
		defer s.closer.Close()
	}
	listener, _, err := listenFrontendSocket(s.cfg.FrontendSocket, s.cfg.FrontendGID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = listener
	s.mu.Unlock()
	// The root supervisor removes this root-owned socket after process exit.
	defer listener.Close()
	if err := dropGatewayPrivileges(s.cfg.GatewayUID, s.cfg.GatewayGID); err != nil {
		return errors.New("gateway privilege drop failed")
	}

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
			return errors.New("gateway accept failed")
		}
		if !s.admitConnection(ctx, conn) {
			continue
		}
		go func(conn net.Conn) {
			defer s.wg.Done()
			defer s.track(conn, false)
			defer conn.Close()
			if err := authenticatePeer(conn, s.expected, s.cfg.FrontendUID, s.cfg.FrontendGID); err != nil {
				return
			}
			s.handleConnection(ctx, conn)
		}(conn)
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
		_ = conn.SetReadDeadline(time.Now().Add(frontendIdle))
		line, err := readLine(reader, requestLimit)
		if err != nil {
			if errors.Is(err, io.EOF) && len(line) == 0 {
				return
			}
			if errors.Is(err, errLineTooLarge) {
				writeResponse(conn, protocol.Response{OK: false, Error: "request too large"})
			}
			return
		}
		var req protocol.FrontendRequest
		if len(line) == 0 || decodeStrict(line, &req) != nil {
			if !writeResponse(conn, protocol.Response{OK: false, Error: "invalid request"}) {
				return
			}
			continue
		}
		resp := s.execute(parent, req)
		if !writeResponse(conn, resp) {
			return
		}
	}
}

func (s *Server) execute(parent context.Context, req protocol.FrontendRequest) protocol.Response {
	resp := protocol.Response{ID: req.ID}
	if req.ID == "" || len(req.ID) > 128 || req.Op == "" || len(req.Op) > 256 {
		resp.Error = "invalid request"
		return resp
	}
	if req.Op == policy.DeniedOperation {
		resp.Error = "operation denied by benchmark policy"
		return resp
	}
	if !s.surface.Allows(req.Op) {
		resp.Error = "operation not allowed"
		return resp
	}
	if req.Args == nil {
		req.Args = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(parent, requestTimeout)
	defer cancel()
	if s.assets == nil || s.assets.Revalidate() != nil {
		resp.Error = "backend identity changed"
		return resp
	}
	out, err := s.backend.Invoke(ctx, req.Op, req.Args)
	if err != nil {
		resp.Error = safeError(err)
		return resp
	}
	raw, err := json.Marshal(out)
	if err != nil {
		resp.Error = "result serialization failed"
		return resp
	}
	if int64(len(raw)) > responseLimit {
		resp.Error = "result too large"
		return resp
	}
	resp.OK = true
	resp.Result = raw
	return resp
}

func writeResponse(conn net.Conn, resp protocol.Response) bool {
	raw, err := json.Marshal(resp)
	if err != nil || int64(len(raw)) > responseLimit+protocolOverhead {
		return false
	}
	raw = append(raw, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	return writeAll(conn, raw) == nil
}

func safeError(err error) string {
	msg := redact.Apply(err.Error())
	if len(msg) == 0 || len(msg) > 4096 {
		return "operation failed"
	}
	return msg
}

var errLineTooLarge = errors.New("JSONL record too large")

func readLine(reader *bufio.Reader, limit int64) ([]byte, error) {
	var out []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if int64(len(out))+int64(len(fragment)) > limit+1 {
			return nil, errLineTooLarge
		}
		out = append(out, fragment...)
		if err == nil {
			out = bytes.TrimSuffix(out, []byte("\n"))
			out = bytes.TrimSuffix(out, []byte("\r"))
			return out, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return out, err
		}
	}
}

func writeAll(w io.Writer, raw []byte) error {
	n, err := io.Copy(w, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if n != int64(len(raw)) {
		return io.ErrShortWrite
	}
	return nil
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
