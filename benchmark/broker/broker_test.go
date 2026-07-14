package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
)

const (
	echoOp = "benchmark.test.echo"
	slowOp = "benchmark.test.slow"
	bigOp  = "benchmark.test.big"
)

func registerTestOperations() {
	registry.Register(registry.Operation{
		Name: echoOp,
		Invoke: func(_ context.Context, _ registry.Env, in map[string]any) (any, error) {
			return map[string]any{"args": in, "source": "registry"}, nil
		},
	})
	registry.Register(registry.Operation{
		Name: slowOp,
		Invoke: func(ctx context.Context, _ registry.Env, _ map[string]any) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	registry.Register(registry.Operation{
		Name: bigOp,
		Invoke: func(_ context.Context, _ registry.Env, _ map[string]any) (any, error) {
			return strings.Repeat("x", 2048), nil
		},
	})
}

func capabilityFile(t *testing.T, dir, value string, mode os.FileMode) string {
	t.Helper()
	file := filepath.Join(dir, "capability-"+value[:4])
	if err := os.WriteFile(file, []byte(value+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	return file
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "odb-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startServer(t *testing.T, cfg ServerConfig) (context.CancelFunc, <-chan error) {
	t.Helper()
	server, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Lstat(cfg.SocketPath); err == nil {
			break
		}
		select {
		case err := <-done:
			cancel()
			t.Fatalf("server stopped before ready: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("server socket was not created")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cancel, done
}

func TestBrokerRoundTripAuthenticationAllowlistAndShutdown(t *testing.T) {
	registerTestOperations()
	dir := shortTempDir(t)
	const token = "0123456789abcdef0123456789abcdef0123456789abcdef"
	capFile := capabilityFile(t, dir, token, 0o600)
	socket := filepath.Join(dir, "broker.sock")
	cancel, done := startServer(t, ServerConfig{
		SocketPath: socket, CapabilityFile: capFile, AllowedOps: []string{echoOp},
	})

	info, err := os.Lstat(socket)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode=%v", info.Mode())
	}
	client, err := NewClient(ClientConfig{SocketPath: socket, CapabilityFile: capFile})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Invoke(context.Background(), echoOp, map[string]any{"query": "삼성전자", "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	got := result.(map[string]any)
	if got["source"] != "registry" || got["args"].(map[string]any)["query"] != "삼성전자" {
		t.Fatalf("result=%+v", result)
	}
	if _, err := client.Invoke(context.Background(), slowOp, nil); err == nil || err.Error() != "operation not allowed" {
		t.Fatalf("allowlist error=%v", err)
	}

	wrongFile := capabilityFile(t, dir, strings.Repeat("f", 48), 0o600)
	wrong, err := NewClient(ClientConfig{SocketPath: socket, CapabilityFile: wrongFile})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Invoke(context.Background(), echoOp, nil); err == nil || err.Error() != "unauthorized" {
		t.Fatalf("auth error=%v", err)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket not removed: %v", err)
	}
}

func TestBrokerEnforcesDeadlineAndResponseLimit(t *testing.T) {
	registerTestOperations()
	for _, tc := range []struct {
		name          string
		op            string
		timeout       time.Duration
		responseLimit int64
		want          string
	}{
		{name: "deadline", op: slowOp, timeout: 20 * time.Millisecond, responseLimit: 4096, want: "deadline"},
		{name: "response limit", op: bigOp, timeout: time.Second, responseLimit: 1024, want: "result too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := shortTempDir(t)
			capFile := capabilityFile(t, dir, strings.Repeat("a", 48), 0o600)
			socket := filepath.Join(dir, "broker.sock")
			cancel, done := startServer(t, ServerConfig{
				SocketPath: socket, CapabilityFile: capFile, AllowedOps: []string{tc.op},
				RequestTimeout: tc.timeout, ResponseLimit: tc.responseLimit,
			})
			defer func() {
				cancel()
				<-done
			}()
			client, err := NewClient(ClientConfig{
				SocketPath: socket, CapabilityFile: capFile, Timeout: time.Second,
				ResponseLimit: 4096,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Invoke(context.Background(), tc.op, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v want substring %q", err, tc.want)
			}
		})
	}
}

func TestPinnedBrokerConnectionSurvivesRequestTimeoutIdleAndClearsDeadlines(t *testing.T) {
	registerTestOperations()
	dir := shortTempDir(t)
	capFile := capabilityFile(t, dir, strings.Repeat("c", 48), 0o600)
	socket := filepath.Join(dir, "broker.sock")
	cancel, done := startServer(t, ServerConfig{
		SocketPath: socket, CapabilityFile: capFile, AllowedOps: []string{echoOp},
		RequestTimeout: 20 * time.Millisecond, IdleTimeout: time.Second,
	})
	defer func() {
		cancel()
		<-done
	}()
	client, err := NewPinnedClient(ClientConfig{
		SocketPath: socket, CapabilityFile: capFile, Timeout: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for i := 0; i < 2; i++ {
		time.Sleep(60 * time.Millisecond) // exceeds per-request execution timeout
		result, err := client.Invoke(context.Background(), echoOp, map[string]any{"i": i})
		if err != nil {
			t.Fatalf("invoke %d after idle: %v", i, err)
		}
		if result.(map[string]any)["source"] != "registry" {
			t.Fatalf("invoke %d result=%v", i, result)
		}
	}
}

func TestBrokerRejectsInsecureCapabilityAndMutableOperation(t *testing.T) {
	registerTestOperations()
	dir := shortTempDir(t)
	insecure := capabilityFile(t, dir, strings.Repeat("a", 48), 0o644)
	_, err := NewServer(ServerConfig{
		SocketPath: filepath.Join(dir, "broker.sock"), CapabilityFile: insecure, AllowedOps: []string{echoOp},
	})
	if err == nil {
		t.Fatal("insecure capability accepted")
	}
	if strings.Contains(err.Error(), strings.Repeat("a", 48)) {
		t.Fatal("capability leaked in error")
	}

	secure := capabilityFile(t, dir, strings.Repeat("b", 48), 0o600)
	registry.Register(registry.Operation{Name: "cache.refresh", Invoke: func(context.Context, registry.Env, map[string]any) (any, error) {
		return nil, errors.New("must never run")
	}})
	if _, err := NewServer(ServerConfig{
		SocketPath: filepath.Join(dir, "broker-2.sock"), CapabilityFile: secure, AllowedOps: []string{"cache.refresh"},
	}); err == nil {
		t.Fatal("cache.refresh allowlist accepted")
	}
}

func TestBrokerRejectsConnectionAcceptedAcrossShutdownBoundary(t *testing.T) {
	server := &Server{conns: make(map[net.Conn]struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	left, right := net.Pipe()
	defer right.Close()
	if server.admitConnection(ctx, left) {
		t.Fatal("connection admitted after context cancellation")
	}
	if len(server.conns) != 0 {
		t.Fatal("rejected connection was tracked")
	}
	_ = right.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := right.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("rejected connection remained open: %v", err)
	}
}

func TestBackendClientRejectsResultLargerThanConfiguredPayloadLimit(t *testing.T) {
	client := &Client{responseLimit: 1024}
	result, _ := json.Marshal(strings.Repeat("x", 1100))
	line, _ := json.Marshal(protocol.Response{ID: "1", OK: true, Result: result})
	if _, err := client.decodeResponse("1", line); err == nil {
		t.Fatal("oversized backend result hidden inside envelope overhead was accepted")
	}
}
