package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func key() (string, error) { return "testkey-0123456789-0123456789-0123456789", nil }

func TestDecodeJSONResponseSharedBackendSemantics(t *testing.T) {
	raw := []byte("{ \"status\" : \"000\", \"message\" : \"정상\" }\n")
	got, err := DecodeJSONResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Raw) != string(raw) || got.Status != "000" {
		t.Fatalf("result=%+v", got)
	}
	if _, err := DecodeJSONResponse([]byte(`{"status":"020","message":"quota"}`)); err == nil || !IsQuota(err) {
		t.Fatalf("quota classification=%v", err)
	}
}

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

func TestGetJSONPreservesRawBody(t *testing.T) {
	body := []byte("{ \"status\" : \"000\", \"message\" : \"정상\", \"corp_name\" : \"쿠팡\" }\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()

	got, err := New(srv.URL, key).GetJSON(context.Background(), "/company.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Raw) != string(body) {
		t.Fatalf("raw body changed:\nwant %q\n got %q", body, got.Raw)
	}
	if got.Status != "000" || got.Message != "정상" {
		t.Fatalf("unexpected envelope: %+v", got)
	}
}

func TestRequestConstructionErrorRedactsKey(t *testing.T) {
	const secret = "request-build-secret"
	c := New("://bad-base", func() (string, error) { return secret, nil })
	_, err := c.GetJSON(context.Background(), "/list.json", nil)
	if err == nil {
		t.Fatal("want malformed base error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("request construction leaked key: %v", err)
	}
	if IsRetryable(err) {
		t.Fatalf("malformed request should not be retryable: %v", err)
	}
}

func TestGetJSONReturns013RawWhileGetKeepsErrNoData(t *testing.T) {
	body := []byte(`{"status":"013","message":"조회된 데이타가 없습니다."}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()
	c := New(srv.URL, key)

	got, err := c.GetJSON(context.Background(), "/list.json", nil)
	if err != nil {
		t.Fatalf("GetJSON 013: %v", err)
	}
	if got.Status != "013" || string(got.Raw) != string(body) {
		t.Fatalf("GetJSON 013 result: %+v", got)
	}

	err = c.Get(context.Background(), "/list.json", nil, &map[string]any{})
	if !errors.Is(err, ErrNoData) {
		t.Fatalf("Get 013: want ErrNoData, got %v", err)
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

func TestLocalKeyLookupFailureIsKeyError(t *testing.T) {
	c := New("http://unused.invalid", func() (string, error) { return "", errors.New("missing local key") })
	_, err := c.GetJSON(context.Background(), "/list.json", nil)
	if err == nil || !IsKeyError(err) {
		t.Fatalf("local lookup error=%v key=%v", err, IsKeyError(err))
	}
}

func TestRetryableClassification(t *testing.T) {
	tests := []struct {
		name       string
		httpCode   int
		dartStatus string
		want       bool
	}{
		{name: "http 408", httpCode: http.StatusRequestTimeout, want: true},
		{name: "http 429", httpCode: http.StatusTooManyRequests, want: true},
		{name: "http 500", httpCode: http.StatusInternalServerError, want: true},
		{name: "http 503", httpCode: http.StatusServiceUnavailable, want: true},
		{name: "http 400", httpCode: http.StatusBadRequest, want: false},
		{name: "dart 900", dartStatus: "900", want: true},
		{name: "dart 901", dartStatus: "901", want: false},
		{name: "dart 020", dartStatus: "020", want: false},
		{name: "dart 800", dartStatus: "800", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.httpCode != 0 {
					w.WriteHeader(tc.httpCode)
					w.Write([]byte("temporary failure"))
					return
				}
				fmt.Fprintf(w, `{"status":%q,"message":"x"}`, tc.dartStatus)
			}))
			defer srv.Close()
			_, err := New(srv.URL, key).GetJSON(context.Background(), "/x.json", nil)
			if err == nil {
				t.Fatal("want error")
			}
			if got := IsRetryable(err); got != tc.want {
				t.Fatalf("IsRetryable(%v)=%v, want %v", err, got, tc.want)
			}
			if tc.dartStatus == "800" && !IsMaintenance(err) {
				t.Fatalf("IsMaintenance(%v)=false", err)
			}
			if tc.dartStatus == "901" && !IsKeyError(err) {
				t.Fatalf("IsKeyError(%v)=false", err)
			}
		})
	}
}

func TestNetworkErrorIsRetryableButCallerCancellationIsNot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	base := srv.URL
	srv.Close()

	_, err := New(base, key).GetJSON(context.Background(), "/x.json", nil)
	if err == nil || !IsRetryable(err) {
		t.Fatalf("connection error should be retryable: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = New("http://127.0.0.1:1", key).GetJSON(ctx, "/x.json", nil)
	if err == nil || IsRetryable(err) {
		t.Fatalf("caller cancellation should not be retryable: %v", err)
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

func TestGetJSONErrorsNeverContainKey(t *testing.T) {
	secret := "testkey-0123456789-0123456789-0123456789"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		message, _ := json.Marshal("failure " + r.URL.RawQuery)
		fmt.Fprintf(w, `{"status":"900","message":%s}`, message)
	}))
	defer srv.Close()
	c := New(srv.URL, func() (string, error) { return secret, nil })

	_, err := c.GetJSON(context.Background(), "/x.json", nil)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("key leaked: %v", err)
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
