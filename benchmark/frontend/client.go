// Package frontend contains the credential-free agent-side gateway client.
// Authentication is performed from Unix peer identity by the root gateway.
package frontend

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

const (
	DefaultRequestLimit  = int64(1 << 20)
	DefaultResponseLimit = int64(32 << 20)
	DefaultTimeout       = 30 * time.Second
	protocolOverhead     = int64(8 << 10)
)

type Config struct {
	SocketPath    string
	Timeout       time.Duration
	RequestLimit  int64
	ResponseLimit int64
}

type Client struct {
	conn          net.Conn
	timeout       time.Duration
	requestLimit  int64
	responseLimit int64
	sequence      atomic.Uint64
	mu            sync.Mutex
	closed        bool
}

var _ registry.Invoker = (*Client)(nil)

func newClient(conn net.Conn, cfg Config) (*Client, error) {
	if conn == nil {
		return nil, errors.New("frontend gateway connection is required")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.RequestLimit == 0 {
		cfg.RequestLimit = DefaultRequestLimit
	}
	if cfg.ResponseLimit == 0 {
		cfg.ResponseLimit = DefaultResponseLimit
	}
	if cfg.Timeout < time.Millisecond || cfg.Timeout > 5*time.Minute || cfg.RequestLimit < 1024 || cfg.RequestLimit > 8<<20 || cfg.ResponseLimit < 1024 || cfg.ResponseLimit > 64<<20 {
		return nil, errors.New("invalid frontend gateway configuration")
	}
	return &Client{conn: conn, timeout: cfg.Timeout, requestLimit: cfg.RequestLimit, responseLimit: cfg.ResponseLimit}, nil
}

func (c *Client) Invoke(ctx context.Context, op string, args map[string]any) (any, error) {
	if c == nil || c.conn == nil || op == "" || len(op) > 256 {
		return nil, errors.New("invalid gateway request")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("benchmark gateway unavailable")
	}
	if args == nil {
		args = map[string]any{}
	}
	id := strconv.FormatUint(c.sequence.Add(1), 10)
	raw, err := json.Marshal(protocol.FrontendRequest{ID: id, Op: op, Args: args})
	if err != nil || int64(len(raw)) > c.requestLimit {
		return nil, errors.New("invalid gateway request")
	}
	raw = append(raw, '\n')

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
		return nil, errors.New("benchmark gateway unavailable")
	}

	line, err := readLine(bufio.NewReaderSize(c.conn, 64<<10), c.responseLimit+protocolOverhead)
	if err != nil {
		_ = stopCancel()
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("invalid gateway response")
	}
	if !stopCancel() {
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("benchmark gateway unavailable")
	}
	if err := c.conn.SetDeadline(time.Time{}); err != nil {
		c.closed = true
		_ = c.conn.Close()
		return nil, errors.New("benchmark gateway unavailable")
	}
	result, err := c.decodeResponse(id, line)
	if err != nil {
		c.closed = true
		_ = c.conn.Close()
		return nil, err
	}
	return result, nil
}

// Close closes the sole gateway connection retained after the setgid frontend
// irreversibly discarded its dedicated group capability.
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
		return nil, errors.New("invalid gateway response")
	}
	if !resp.OK {
		return nil, errors.New(resp.Error)
	}
	if len(resp.Result) == 0 || int64(len(resp.Result)) > c.responseLimit {
		return nil, errors.New("invalid gateway response")
	}
	dec := json.NewDecoder(bytes.NewReader(resp.Result))
	dec.UseNumber()
	var result any
	if err := dec.Decode(&result); err != nil {
		return nil, errors.New("invalid gateway response")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid gateway response")
	}
	return result, nil
}

func readLine(reader *bufio.Reader, limit int64) ([]byte, error) {
	var out []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if int64(len(out))+int64(len(fragment)) > limit+1 {
			return nil, errors.New("record too large")
		}
		out = append(out, fragment...)
		if err == nil {
			out = bytes.TrimSuffix(out, []byte("\n"))
			out = bytes.TrimSuffix(out, []byte("\r"))
			return out, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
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
