package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func key() (string, error) { return "testkey-0123456789-0123456789-0123456789", nil }

func TestGetAttachesKeyAndDecodes(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.URL.Query().Get("crtfc_key")
		w.Write([]byte(`{"status":"000","message":"정상","corp_name":"쿠팡"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, key)
	out := map[string]any{}
	if err := c.Get(context.Background(), "/company.json", url.Values{"corp_code": {"00123456"}}, &out); err != nil {
		t.Fatal(err)
	}
	if gotKey == "" || out["corp_name"] != "쿠팡" {
		t.Fatalf("key=%q out=%v", gotKey, out)
	}
}

func TestStatus013IsErrNoData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"013","message":"조회된 데이타가 없습니다."}`))
	}))
	defer srv.Close()
	c := New(srv.URL, key)
	err := c.Get(context.Background(), "/list.json", nil, &map[string]any{})
	if !errors.Is(err, ErrNoData) {
		t.Fatalf("want ErrNoData, got %v", err)
	}
}

func TestStatus020IsQuotaAnd010IsKeyError(t *testing.T) {
	for _, tc := range []struct {
		status string
		check  func(error) bool
	}{
		{"020", IsQuota},
		{"010", IsKeyError},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(`{"status":"` + tc.status + `","message":"x"}`))
		}))
		c := New(srv.URL, key)
		err := c.Get(context.Background(), "/x", nil, &map[string]any{})
		if err == nil || !tc.check(err) {
			t.Fatalf("status %s: classification failed: %v", tc.status, err)
		}
		srv.Close()
	}
}

func TestErrorNeverContainsKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte(`boom ` + r.URL.RawQuery)) // 악의: 키 에코
	}))
	defer srv.Close()
	c := New(srv.URL, key)
	err := c.Get(context.Background(), "/x", nil, &map[string]any{})
	if err == nil || strings.Contains(err.Error(), "testkey-0123456789") {
		t.Fatalf("key leaked or no error: %v", err)
	}
}

func TestGetRawReturnsBinary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write([]byte("PK\x03\x04zipdata"))
	}))
	defer srv.Close()
	c := New(srv.URL, key)
	b, err := c.GetRaw(context.Background(), "/corpCode.xml", nil)
	if err != nil || !strings.HasPrefix(string(b), "PK") {
		t.Fatalf("b=%q err=%v", b, err)
	}
}

func TestGetRawDetectsJSONErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"020","message":"쿼터"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, key)
	_, err := c.GetRaw(context.Background(), "/corpCode.xml", nil)
	if err == nil || !IsQuota(err) {
		t.Fatalf("want quota error, got %v", err)
	}
}
