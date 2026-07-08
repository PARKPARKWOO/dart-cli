package filing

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

func TestFilingListPassthrough(t *testing.T) {
	t.Cleanup(registry.Reset)
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Write([]byte(`{"status":"000","message":"정상","page_no":1,"total_count":2,"list":[{"rcept_no":"1"},{"rcept_no":"2"}]}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("filing.list")
	out, err := op.Invoke(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380", "bgnDe": "20260101", "endDe": "20260630"})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["total_count"] != float64(2) {
		t.Fatalf("out %+v", out)
	}
	for _, want := range []string{"corp_code=00126380", "bgn_de=20260101", "end_de=20260630", "page_count=100"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
}
