package report

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func testKey() (string, error) { return "k-0123456789", nil }

func TestPeriodicTableRegistersAll(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	for _, name := range []string{"report.dividend", "report.execs", "report.stockTotal", "report.auditOpinion"} {
		op, ok := registry.Get(name)
		if !ok {
			t.Errorf("missing op %s", name)
		} else if op.InvokeRaw == nil {
			t.Errorf("%s missing InvokeRaw", name)
		}
	}
	if len(registry.All()) != 12 {
		t.Fatalf("want exactly 12 report ops, got %d", len(registry.All()))
	}
}

func TestDividendRequestShape(t *testing.T) {
	t.Cleanup(registry.Reset)
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(`{"status":"000","message":"정상","list":[{"se":"주당 현금배당금(원)","thstrm":"361"}]}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("report.dividend")
	out, err := op.Invoke(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380", "year": "2025"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/alotMatter.json" || !strings.Contains(gotQuery, "reprt_code=11011") {
		t.Fatalf("path=%s query=%s", gotPath, gotQuery)
	}
	if out.(map[string]any)["count"] != 1 {
		t.Fatalf("out %+v", out)
	}
}

func TestDividendRawUsesSharedDefaultsAndPreservesBody(t *testing.T) {
	t.Cleanup(registry.Reset)
	const body = `{"status":"000","message":"정상","list":[{"se":"주당 현금배당금(원)","thstrm":"361"}]}`
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(body))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("report.dividend")
	got, err := op.InvokeRaw(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380", "year": "2025"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "000" || string(got.Raw) != body {
		t.Fatalf("raw result=%+v", got)
	}
	if gotPath != "/alotMatter.json" {
		t.Fatalf("path=%s", gotPath)
	}
	for _, want := range []string{"corp_code=00126380", "bsns_year=2025", "reprt_code=11011"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
}

func TestPeriodicRawRejectsBadReprtCode(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	op, _ := registry.Get("report.dividend")
	_, err := op.InvokeRaw(context.Background(), registry.Env{},
		map[string]any{"corpCode": "00126380", "year": "2025", "reprtCode": "99999"})
	if err == nil || !strings.Contains(err.Error(), "reprtCode") {
		t.Fatalf("want reprtCode error, got %v", err)
	}
}
