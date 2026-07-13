package corp

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func testKey() (string, error) { return "k-0123456789", nil }

func fixtureZip(t *testing.T) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	f, _ := zw.Create("CORPCODE.xml")
	f.Write([]byte(`<result><list><corp_code>01234567</corp_code><corp_name>쿠팡</corp_name><stock_code> </stock_code><modify_date>20260101</modify_date></list></result>`))
	zw.Close()
	return buf.Bytes()
}

func env(t *testing.T, srvURL string) registry.Env {
	t.Helper()
	cache := corpcache.Open(t.TempDir())
	cache.Refresh(context.Background(), func(ctx context.Context) ([]byte, error) { return fixtureZip(t), nil })
	var client *transport.Client
	if srvURL != "" {
		client = transport.New(srvURL, testKey)
	}
	return registry.Env{Client: client, Cache: cache}
}

func TestCorpFindReturnsCandidates(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	op, ok := registry.Get("corp.find")
	if !ok || op.KeyRequired {
		t.Fatalf("op missing or wrongly key-required")
	}
	out, err := op.Invoke(context.Background(), env(t, ""), map[string]any{"query": "쿠팡"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["count"] != 1 {
		t.Fatalf("out %+v", m)
	}
}

func TestCorpProfileNoDataIsFoundFalse(t *testing.T) {
	t.Cleanup(registry.Reset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/company.json" || r.URL.Query().Get("corp_code") != "99999999" {
			t.Errorf("unexpected %s %s", r.URL.Path, r.URL.RawQuery)
		}
		w.Write([]byte(`{"status":"013","message":"조회된 데이타가 없습니다."}`))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("corp.profile")
	out, err := op.Invoke(context.Background(), env(t, srv.URL), map[string]any{"corpCode": "99999999"})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["found"] != false {
		t.Fatalf("out %+v", out)
	}
}

func TestCorpProfileRawPreservesDARTEnvelope(t *testing.T) {
	t.Cleanup(registry.Reset)
	const body = `{"status":"000","message":"정상","corp_code":"00126380","corp_name":"삼성전자"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != profilePath || r.URL.Query().Get("corp_code") != "00126380" {
			t.Errorf("unexpected %s %s", r.URL.Path, r.URL.RawQuery)
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("corp.profile")
	if op.InvokeRaw == nil {
		t.Fatal("corp.profile missing InvokeRaw")
	}
	got, err := op.InvokeRaw(context.Background(), env(t, srv.URL), map[string]any{"corpCode": "00126380"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "000" || string(got.Raw) != body {
		t.Fatalf("raw result=%+v", got)
	}
}

func TestCorpProfileRaw013IsSuccessfulResult(t *testing.T) {
	t.Cleanup(registry.Reset)
	const body = `{"status":"013","message":"조회된 데이타가 없습니다."}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("corp.profile")
	got, err := op.InvokeRaw(context.Background(), env(t, srv.URL), map[string]any{"corpCode": "99999999"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "013" || string(got.Raw) != body {
		t.Fatalf("raw result=%+v", got)
	}
}

func TestCacheRefreshViaClient(t *testing.T) {
	t.Cleanup(registry.Reset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/corpCode.xml" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Write(fixtureZip(t))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("cache.refresh")
	e := registry.Env{Client: transport.New(srv.URL, testKey), Cache: corpcache.Open(t.TempDir())}
	out, err := op.Invoke(context.Background(), e, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["records"] != 1 {
		t.Fatalf("out %+v", out)
	}
}

func TestCacheRefreshValidatorRejectsBeforeCommit(t *testing.T) {
	t.Cleanup(registry.Reset)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(fixtureZip(t))
	}))
	defer srv.Close()
	Register()
	op, _ := registry.Get("cache.refresh")
	cache := corpcache.Open(t.TempDir())
	e := registry.Env{
		Client: transport.New(srv.URL, testKey), Cache: cache,
		CorpCacheRefreshValidator: func(_, _ []corpcache.Record) error {
			return errors.New("suspicious partial snapshot")
		},
	}
	if _, err := op.Invoke(context.Background(), e, map[string]any{}); err == nil || !strings.Contains(err.Error(), "suspicious partial") {
		t.Fatalf("validator error=%v", err)
	}
	if records, _, _ := cache.Status(); records != 0 {
		t.Fatalf("rejected snapshot published %d records", records)
	}
}

func TestCorpFindEmptyCacheReturnsRefreshHint(t *testing.T) {
	t.Cleanup(registry.Reset)
	Register()
	op, _ := registry.Get("corp.find")
	e := registry.Env{Cache: corpcache.Open(t.TempDir())} // 비어있는 캐시 디렉토리
	_, err := op.Invoke(context.Background(), e, map[string]any{"query": "쿠팡"})
	if err == nil || !strings.Contains(err.Error(), "cache.refresh") {
		t.Fatalf("want ErrEmpty with refresh hint, got %v", err)
	}
}
