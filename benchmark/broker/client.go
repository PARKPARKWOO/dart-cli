package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

type ClientConfig struct {
	SocketPath     string
	CapabilityFile string
	Timeout        time.Duration
	RequestLimit   int64
	ResponseLimit  int64
	VerifyPeer     bool
	PeerUID        int
	PeerGID        int
	SocketDev      uint64
	SocketIno      uint64
}

type Client struct {
	socket        string
	capability    string
	timeout       time.Duration
	requestLimit  int64
	responseLimit int64
	sequence      atomic.Uint64
	peer          peerExpectation
	mu            sync.Mutex
	conn          net.Conn
	reader        *bufio.Reader
	closed        bool
}

var _ registry.Invoker = (*Client)(nil)

func NewClient(cfg ClientConfig) (*Client, error) {
	return newClient(cfg, false)
}

// NewPinnedClient establishes and authenticates one broker connection before
// returning. A privilege-dropping gateway uses this constructor so no broker
// path or capability file must be reopened after startup.
func NewPinnedClient(cfg ClientConfig) (*Client, error) {
	return newClient(cfg, true)
}

func newClient(cfg ClientConfig, pinConnection bool) (*Client, error) {
	if cfg.SocketPath == "" {
		return nil, errors.New("broker socket is required")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.RequestLimit == 0 {
		cfg.RequestLimit = defaultRequestLimit
	}
	if cfg.ResponseLimit == 0 {
		cfg.ResponseLimit = defaultResponseLimit
	}
	if cfg.Timeout < time.Millisecond || cfg.Timeout > 5*time.Minute || cfg.RequestLimit < 1024 || cfg.RequestLimit > 8<<20 || cfg.ResponseLimit < 1024 || cfg.ResponseLimit > 64<<20 {
		return nil, errors.New("invalid broker client configuration")
	}
	if cfg.VerifyPeer && (cfg.PeerUID < 0 || cfg.PeerGID < 0 || uint64(cfg.PeerUID) > uint64(^uint32(0)) || uint64(cfg.PeerGID) > uint64(^uint32(0)) || cfg.SocketDev == 0 || cfg.SocketIno == 0) {
		return nil, errors.New("invalid broker peer identity")
	}
	// loadCapability validates permissions/symlinks and never renders the token.
	raw, err := loadCapability(cfg.CapabilityFile)
	if err != nil {
		return nil, err
	}
	client := &Client{
		socket: cfg.SocketPath, capability: string(raw),
		timeout: cfg.Timeout, requestLimit: cfg.RequestLimit, responseLimit: cfg.ResponseLimit,
		peer: peerExpectation{verify: cfg.VerifyPeer, uid: cfg.PeerUID, gid: cfg.PeerGID, dev: cfg.SocketDev, ino: cfg.SocketIno},
	}
	if pinConnection {
		conn, err := client.dialAndVerify(context.Background())
		if err != nil {
			return nil, err
		}
		client.conn = conn
		client.reader = bufio.NewReaderSize(conn, 64<<10)
	}
	return client, nil
}

func (c *Client) Invoke(ctx context.Context, op string, args map[string]any) (any, error) {
	if c == nil || op == "" || len(op) > 256 {
		return nil, errors.New("invalid broker request")
	}
	if args == nil {
		args = map[string]any{}
	}
	id := strconv.FormatUint(c.sequence.Add(1), 10)
	req := protocol.Request{ID: id, Capability: c.capability, Op: op, Args: args}
	raw, err := json.Marshal(req)
	if err != nil || int64(len(raw)) > c.requestLimit {
		return nil, errors.New("invalid broker request")
	}
	raw = append(raw, '\n')
	if c.conn != nil {
		return c.invokePinned(ctx, id, raw)
	}

	conn, err := c.dialAndVerify(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stopCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopCancel()
	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	if err := writeAll(conn, raw); err != nil {
		return nil, errors.New("broker unavailable")
	}

	reader := bufio.NewReaderSize(conn, 64<<10)
	line, err := readLine(reader, c.responseLimit+protocolOverheadLimit)
	if err != nil || int64(len(line)) > c.responseLimit+protocolOverheadLimit {
		return nil, errors.New("invalid broker response")
	}
	return c.decodeResponse(id, line)
}

func (c *Client) dialAndVerify(ctx context.Context) (net.Conn, error) {
	dialer := net.Dialer{Timeout: c.timeout}
	conn, err := dialer.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, errors.New("broker unavailable")
	}
	if err := verifyBackendPeer(conn, c.socket, c.peer); err != nil {
		_ = conn.Close()
		return nil, errors.New("broker peer rejected")
	}
	return conn, nil
}

func (c *Client) invokePinned(ctx context.Context, id string, raw []byte) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.conn == nil || c.reader == nil {
		return nil, errors.New("broker unavailable")
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = c.conn.Close() })
	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = c.conn.SetDeadline(deadline)
	if err := writeAll(c.conn, raw); err != nil {
		_ = stopCancel()
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("broker unavailable")
	}
	line, err := readLine(c.reader, c.responseLimit+protocolOverheadLimit)
	if err != nil || int64(len(line)) > c.responseLimit+protocolOverheadLimit {
		_ = stopCancel()
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("invalid broker response")
	}
	if !stopCancel() {
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("broker unavailable")
	}
	if err := c.conn.SetDeadline(time.Time{}); err != nil {
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("broker unavailable")
	}
	result, err := c.decodeResponse(id, line)
	if err != nil {
		c.closed = true
		_ = c.conn.Close()
		return nil, err
	}
	return result, nil
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) decodeResponse(id string, line []byte) (any, error) {
	var resp protocol.Response
	if err := decodeStrict(line, &resp); err != nil || resp.ID != id || resp.OK == (resp.Error != "") {
		return nil, errors.New("invalid broker response")
	}
	if !resp.OK {
		return nil, errors.New(resp.Error)
	}
	if len(resp.Result) == 0 || int64(len(resp.Result)) > c.responseLimit {
		return nil, errors.New("invalid broker response")
	}
	dec := json.NewDecoder(bytes.NewReader(resp.Result))
	dec.UseNumber()
	var result any
	if err := dec.Decode(&result); err != nil {
		return nil, errors.New("invalid broker response")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid broker response")
	}
	return result, nil
}
