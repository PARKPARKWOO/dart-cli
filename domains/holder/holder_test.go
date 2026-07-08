package holder

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func testKey() (string, error) { return "k-0123456789", nil }

func TestHolderOpsRegistered(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	for _, name := range []string{"holder.major", "holder.majorChg", "holder.exec", "holder.mass"} {
		if _, ok := registry.Get(name); !ok {
			t.Errorf("missing %s", name)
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
	if q := gotQuery; contains(q, "bsns_year") || contains(q, "reprt_code") {
		t.Fatalf("year params must be absent: %s", q)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}()
}
