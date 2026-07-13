package holder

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

func TestHolderOpsRegistered(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	for _, name := range []string{"holder.major", "holder.majorChg", "holder.exec", "holder.mass"} {
		op, ok := registry.Get(name)
		if !ok {
			t.Errorf("missing %s", name)
		} else if op.InvokeRaw == nil {
			t.Errorf("%s missing InvokeRaw", name)
		}
	}
}

func TestHolderExecOmitsYearParams(t *testing.T) {
	t.Cleanup(registry.Reset)
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(`{"status":"000","message":"정상","list":[]}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("holder.exec")
	if _, err := op.Invoke(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380"}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/elestock.json" {
		t.Fatalf("path %s", gotPath)
	}
	if q := gotQuery; strings.Contains(q, "bsns_year") || strings.Contains(q, "reprt_code") {
		t.Fatalf("year params must be absent: %s", q)
	}
}

func TestHolderExecRawOmitsYearParamsAndPreservesBody(t *testing.T) {
	t.Cleanup(registry.Reset)
	const body = `{"status":"000","message":"정상","list":[]}`
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(body))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("holder.exec")
	got, err := op.InvokeRaw(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "000" || string(got.Raw) != body {
		t.Fatalf("raw result=%+v", got)
	}
	if gotPath != "/elestock.json" || !strings.Contains(gotQuery, "corp_code=00126380") {
		t.Fatalf("path=%s query=%s", gotPath, gotQuery)
	}
	if strings.Contains(gotQuery, "bsns_year") || strings.Contains(gotQuery, "reprt_code") {
		t.Fatalf("year params must be absent: %s", gotQuery)
	}
}
