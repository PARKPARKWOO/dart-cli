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
		if _, ok := registry.Get(name); !ok {
			t.Errorf("missing op %s", name)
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
