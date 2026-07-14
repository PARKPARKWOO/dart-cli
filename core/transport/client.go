// Package transport is the single HTTP path to the DART OpenAPI.
// DART returns HTTP 200 with an error envelope: the body `status`
// field is the truth. crtfc_key rides in the URL query — every error
// message must be redacted.
package transport

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/redact"
)

const DefaultBase = "https://opendart.fss.or.kr/api"

var ErrNoData = errors.New("no data (DART status 013)")

type APIError struct {
	Status  string
	Message string
}

// KeyError represents a local key lookup/storage failure before an HTTP
// request is built. It shares exit semantics with DART authentication errors.
type KeyError struct{ Message string }

func (e *KeyError) Error() string { return redact.Apply(e.Message) }

func (e *APIError) Error() string {
	return redact.Apply(fmt.Sprintf("dart api error %s: %s", e.Status, e.Message))
}

// requestError keeps retry classification without retaining a key-bearing
// *url.Error. Its rendered message is safe to pass to CLI/log sinks.
type requestError struct {
	message   string
	retryable bool
}

func (e *requestError) Error() string { return e.message }

func IsQuota(err error) bool       { return hasStatus(err, "020") }
func IsMaintenance(err error) bool { return hasStatus(err, "800") }
func IsKeyError(err error) bool {
	var local *KeyError
	return errors.As(err, &local) || hasStatus(err, "010") || hasStatus(err, "011") || hasStatus(err, "012") || hasStatus(err, "014") || hasStatus(err, "901")
}

// IsRetryable reports transient transport and DART failures. Caller-driven
// context cancellation is deliberately non-retryable; client/network failures,
// HTTP 408/429/5xx and DART 900 may be attempted once more by sync.
func IsRetryable(err error) bool {
	var re *requestError
	if errors.As(err, &re) {
		return re.retryable
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.Status == "900" {
		return true
	}
	var code int
	if _, scanErr := fmt.Sscanf(ae.Status, "http_%d", &code); scanErr != nil {
		return false
	}
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500 && code <= 599
}

func hasStatus(err error, s string) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == s
}

type Client struct {
	base string
	key  func() (string, error)
	hc   *http.Client
	sem  chan struct{}
}

func New(base string, key func() (string, error)) *Client {
	if base == "" {
		base = DefaultBase
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{CipherSuites: cipherSuites()}
	hc := &http.Client{Timeout: 60 * time.Second, Transport: tr}
	return &Client{base: base, key: key, hc: hc, sem: make(chan struct{}, 5)}
}

// cipherSuites is the stdlib secure list plus the static-RSA GCM
// suites: opendart.fss.or.kr speaks only TLS 1.2 with RSA key
// exchange, which Go ≥1.22 excludes from its defaults.
func cipherSuites() []uint16 {
	rsaKex := map[uint16]bool{
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256: true,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384: true,
	}
	var ids []uint16
	for _, s := range tls.CipherSuites() {
		ids = append(ids, s.ID)
		delete(rsaKex, s.ID)
	}
	for id := range rsaKex {
		ids = append(ids, id)
	}
	return ids
}

// envelope is the common DART response header embedded in every JSON body.
type envelope struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// JSONResult preserves the exact JSON bytes received from DART while exposing
// the common envelope fields needed for routing and checkpoint decisions.
type JSONResult struct {
	Raw     json.RawMessage
	Status  string
	Message string
}

// Backend is the narrow DART data-source contract consumed by the operation
// registry. Client is the production HTTPS implementation. Benchmark code can
// provide an in-memory fixture implementation without adding fixture switches
// or environment variables to the production binary.
type Backend interface {
	Get(context.Context, string, url.Values, any) error
	GetJSON(context.Context, string, url.Values) (JSONResult, error)
	GetRaw(context.Context, string, url.Values) ([]byte, error)
}

var _ Backend = (*Client)(nil)

// DecodeJSONResponse applies DART's JSON-envelope semantics to exact response
// bytes. It is shared by the production HTTPS client and deterministic fixture
// backends so an operation sees identical status/error behavior on both paths.
func DecodeJSONResponse(raw []byte) (JSONResult, error) {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return JSONResult{}, fmt.Errorf("decode envelope: %s", redact.Apply(err.Error()))
	}
	result := JSONResult{Raw: json.RawMessage(raw), Status: env.Status, Message: env.Message}
	switch env.Status {
	case "000", "013":
		return result, nil
	case "800":
		return JSONResult{}, &APIError{Status: "800", Message: "DART 시스템 점검 중: " + redact.Apply(env.Message)}
	default:
		return JSONResult{}, &APIError{Status: env.Status, Message: redact.Apply(env.Message)}
	}
}

func (c *Client) fetch(ctx context.Context, path string, params url.Values) (*http.Response, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, &requestError{message: "http: " + redact.Apply(ctx.Err().Error()), retryable: false}
	}
	defer func() { <-c.sem }()

	k, err := c.key()
	if err != nil {
		return nil, &KeyError{Message: "api key: " + redact.Apply(err.Error())}
	}
	redact.Register(k)
	q := url.Values{}
	for name, vs := range params {
		q[name] = vs
	}
	q.Set("crtfc_key", k)

	// 800 (maintenance) is returned immediately — DART maintenance windows outlast any sane in-process retry.
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, &requestError{message: "request: " + redact.Apply(err.Error()), retryable: false}
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, &requestError{
			message:   "http: " + redact.Apply(err.Error()),
			retryable: ctx.Err() == nil,
		}
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		resp.Body.Close()
		return nil, &APIError{Status: fmt.Sprintf("http_%d", resp.StatusCode), Message: redact.Apply(string(raw))}
	}
	return resp, nil
}

// GetJSON performs one JSON API call and preserves the response bytes exactly.
// Status 000 and 013 are successful results; other DART statuses are typed
// errors so callers can apply quota, maintenance, and retry policy.
func (c *Client) GetJSON(ctx context.Context, path string, params url.Values) (JSONResult, error) {
	resp, err := c.fetch(ctx, path, params)
	if err != nil {
		return JSONResult{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return JSONResult{}, &requestError{
			message:   "read: " + redact.Apply(err.Error()),
			retryable: ctx.Err() == nil,
		}
	}
	return DecodeJSONResponse(raw)
}

// Get performs a JSON API call. Status 013 → ErrNoData (caller turns it
// into an empty result). Any non-000 status → *APIError.
func (c *Client) Get(ctx context.Context, path string, params url.Values, out any) error {
	result, err := c.GetJSON(ctx, path, params)
	if err != nil {
		return err
	}
	if result.Status == "013" {
		return ErrNoData
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(result.Raw, out)
}

// GetRaw fetches binary payloads (corpCode.xml ZIP). If DART answers
// with a JSON error envelope instead, it is converted to *APIError.
func (c *Client) GetRaw(ctx context.Context, path string, params url.Values) ([]byte, error) {
	resp, err := c.fetch(ctx, path, params)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, &requestError{
			message:   "read: " + redact.Apply(err.Error()),
			retryable: ctx.Err() == nil,
		}
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "json") {
		var env envelope
		if json.Unmarshal(raw, &env) == nil && env.Status != "" && env.Status != "000" {
			if env.Status == "013" {
				return nil, ErrNoData
			}
			if env.Status == "800" {
				return nil, &APIError{Status: "800", Message: "DART 시스템 점검 중: " + redact.Apply(env.Message)}
			}
			return nil, &APIError{Status: env.Status, Message: redact.Apply(env.Message)}
		}
	}
	return raw, nil
}
