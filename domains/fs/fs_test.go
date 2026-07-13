package fs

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

func TestFsFullParamsAndList(t *testing.T) {
	t.Cleanup(registry.Reset)
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fnlttSinglAcntAll.json" {
			t.Errorf("path %s", r.URL.Path)
		}
		gotQuery = r.URL.RawQuery
		w.Write([]byte(`{"status":"000","message":"정상","list":[{"account_nm":"매출액","thstrm_amount":"1000"}]}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("fs.full")
	out, err := op.Invoke(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380", "year": "2025"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["count"] != 1 {
		t.Fatalf("out %+v", m)
	}
	for _, want := range []string{"corp_code=00126380", "bsns_year=2025", "reprt_code=11011", "fs_div=CFS"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
}

func TestFsFullNoDataIsEmptyList(t *testing.T) {
	t.Cleanup(registry.Reset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"013","message":"없음"}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("fs.full")
	out, err := op.Invoke(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380", "year": "2010"})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["count"] != 0 {
		t.Fatalf("out %+v", out)
	}
}

func TestFsFullRaw013UsesSharedDefaults(t *testing.T) {
	t.Cleanup(registry.Reset)
	const body = `{"status":"013","message":"없음"}`
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(body))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("fs.full")
	if op.InvokeRaw == nil {
		t.Fatal("fs.full missing InvokeRaw")
	}
	got, err := op.InvokeRaw(context.Background(), registry.Env{Client: transport.New(srv.URL, testKey)},
		map[string]any{"corpCode": "00126380", "year": "2025"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "013" || string(got.Raw) != body {
		t.Fatalf("raw result=%+v", got)
	}
	if gotPath != fullPath {
		t.Fatalf("path %s", gotPath)
	}
	for _, want := range []string{"corp_code=00126380", "bsns_year=2025", "reprt_code=11011", "fs_div=CFS"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
}

func TestFsFullRejectsBadReprtCode(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	op, _ := registry.Get("fs.full")
	_, err := op.Invoke(context.Background(), registry.Env{},
		map[string]any{"corpCode": "x", "year": "2025", "reprtCode": "99999"})
	if err == nil || !strings.Contains(err.Error(), "reprtCode") {
		t.Fatalf("want reprtCode error, got %v", err)
	}
}

func TestFsFullRawRejectsBadReprtCode(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	op, _ := registry.Get("fs.full")
	_, err := op.InvokeRaw(context.Background(), registry.Env{},
		map[string]any{"corpCode": "x", "year": "2025", "reprtCode": "99999"})
	if err == nil || !strings.Contains(err.Error(), "reprtCode") {
		t.Fatalf("want reprtCode error, got %v", err)
	}
}
