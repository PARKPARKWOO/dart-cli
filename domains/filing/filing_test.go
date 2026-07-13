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
		map[string]any{
			"corpCode": "00126380", "bgnDe": "20260101", "endDe": "20260630",
			"pblntfTy": "D", "pblntfDetailTy": "D001",
		})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["total_count"] != float64(2) {
		t.Fatalf("out %+v", out)
	}
	for _, want := range []string{
		"corp_code=00126380", "bgn_de=20260101", "end_de=20260630",
		"pblntf_ty=D", "pblntf_detail_ty=D001", "page_no=1", "page_count=100",
	} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
}

func TestFilingListRawUsesSharedPaginationQuery(t *testing.T) {
	t.Cleanup(registry.Reset)
	const body = `{"status":"000","message":"정상","page_no":3,"total_page":3,"total_count":1,"list":[{"rcept_no":"1"}]}`
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Write([]byte(body))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("filing.list")
	if op.InvokeRaw == nil {
		t.Fatal("filing.list missing InvokeRaw")
	}
	got, err := op.InvokeRaw(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"bgnDe": "20260709", "endDe": "20260709", "pblntfTy": "D", "pageNo": 3})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "000" || string(got.Raw) != body {
		t.Fatalf("raw result=%+v", got)
	}
	for _, want := range []string{"bgn_de=20260709", "end_de=20260709", "pblntf_ty=D", "page_no=3", "page_count=100"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
}

func TestFilingListRaw013(t *testing.T) {
	t.Cleanup(registry.Reset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"status":"013","message":"없음"}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("filing.list")
	got, err := op.InvokeRaw(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)}, nil)
	if err != nil || got.Status != "013" {
		t.Fatalf("raw result=%+v err=%v", got, err)
	}
}
