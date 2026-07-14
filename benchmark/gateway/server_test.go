package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

type fakeInvoker func(context.Context, string, map[string]any) (any, error)

type validAssets struct{}

func (validAssets) Revalidate() error { return nil }

func (f fakeInvoker) Invoke(ctx context.Context, op string, args map[string]any) (any, error) {
	return f(ctx, op, args)
}

func TestGatewayEnforcesPolicyBeforeBackend(t *testing.T) {
	domains.RegisterAll()
	surface, err := policy.Validate([]string{"corp.profile"})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := &Server{surface: surface, assets: validAssets{}, backend: fakeInvoker(func(_ context.Context, op string, args map[string]any) (any, error) {
		calls++
		return map[string]any{"op": op, "args": args}, nil
	})}
	resp := server.execute(context.Background(), protocol.FrontendRequest{ID: "1", Op: "corp.profile", Args: map[string]any{"corpCode": "00126380"}})
	if !resp.OK || calls != 1 {
		t.Fatalf("response=%+v calls=%d", resp, calls)
	}
	resp = server.execute(context.Background(), protocol.FrontendRequest{ID: "2", Op: "fs.full"})
	if resp.OK || resp.Error != "operation not allowed" || calls != 1 {
		t.Fatalf("response=%+v calls=%d", resp, calls)
	}
	resp = server.execute(context.Background(), protocol.FrontendRequest{ID: "3", Op: policy.DeniedOperation})
	if resp.OK || !strings.Contains(resp.Error, "policy") || calls != 1 {
		t.Fatalf("response=%+v calls=%d", resp, calls)
	}
}

func TestGatewayProtocolRejectsMalformedAndOversizedRecords(t *testing.T) {
	for _, raw := range []string{
		`{"id":"1","op":"corp.find","args":{},"unknown":true}`,
		`{"id":"1","op":"corp.find","args":{}} {}`,
		`[]`,
	} {
		var req protocol.FrontendRequest
		if err := decodeStrict([]byte(raw), &req); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	reader := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 2048)+"\n"), 128)
	if _, err := readLine(reader, 1024); !errors.Is(err, errLineTooLarge) {
		t.Fatalf("oversize error=%v", err)
	}
}

func TestGatewayResponseJSONContract(t *testing.T) {
	resp := protocol.Response{ID: "pair-1", OK: true, Result: json.RawMessage(`{"count":1}`)}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var decoded protocol.Response
	if err := decodeStrict(raw, &decoded); err != nil || decoded.ID != resp.ID || string(decoded.Result) != string(resp.Result) {
		t.Fatalf("decoded=%+v err=%v", decoded, err)
	}
}

var _ registry.Invoker = fakeInvoker(nil)

func TestGatewayRejectsConnectionAcceptedAcrossShutdownBoundary(t *testing.T) {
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
