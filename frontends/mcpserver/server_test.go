package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

func leakyKey() (string, error) { return "sk-leaky-0123456789", nil }

func TestRunOpErrorNeverLeaksKey(t *testing.T) {
	t.Cleanup(registry.Reset)
	domains.RegisterAll()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte("boom " + r.URL.RawQuery)) // 키 에코
	}))
	defer srv.Close()
	env := registry.Env{Client: transport.New(srv.URL, leakyKey)}
	_, err := RunOp(context.Background(), env, "corp.profile", map[string]any{"corpCode": "00000000"})
	if err == nil || strings.Contains(err.Error(), "sk-leaky-0123456789") {
		t.Fatalf("KEY LEAKED or no error: %v", err)
	}
}

func TestRunOpValidatesParams(t *testing.T) {
	t.Cleanup(registry.Reset)
	domains.RegisterAll()
	_, err := RunOp(context.Background(), registry.Env{}, "fs.full", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "corpCode") {
		t.Fatalf("want param error, got %v", err)
	}
}

func TestToolCatalog(t *testing.T) {
	names := toolNames()
	want := []string{"resolve_corp", "get_company", "get_financials", "list_filings", "get_ownership", "opendart_ops", "opendart_call"}
	got := map[string]bool{}
	for _, n := range names {
		got[n] = true
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing tool %s", w)
		}
	}
	if len(names) != 7 {
		t.Fatalf("want exactly 7 tools, got %d", len(names))
	}
}

func TestOwnershipInvalidKindErrors(t *testing.T) {
	t.Cleanup(registry.Reset)
	domains.RegisterAll()
	var spec toolSpec
	for _, s := range specs {
		if s.name == "get_ownership" {
			spec = s
			break
		}
	}
	if spec.name != "get_ownership" {
		t.Fatalf("get_ownership spec not found")
	}
	in := map[string]any{"corpCode": "00126380", "kind": "banana"}
	spec.transform(in)
	opName, _ := in["__op"].(string)
	if opName == "" || opName == "holder.major" {
		t.Fatalf("invalid kind must not fall back to holder.major: %q", opName)
	}
	if _, err := RunOp(context.Background(), registry.Env{}, opName, in); err == nil {
		t.Fatal("want unknown-operation error")
	}
}
