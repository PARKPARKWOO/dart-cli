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

func (e *APIError) Error() string {
	return redact.Apply(fmt.Sprintf("dart api error %s: %s", e.Status, e.Message))
}

func IsQuota(err error) bool    { return hasStatus(err, "020") }
func IsKeyError(err error) bool {
	return hasStatus(err, "010") || hasStatus(err, "011") || hasStatus(err, "012") || hasStatus(err, "014")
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

func (c *Client) fetch(ctx context.Context, path string, params url.Values) (*http.Response, error) {
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	k, err := c.key()
	if err != nil {
		return nil, fmt.Errorf("api key: %s", redact.Apply(err.Error()))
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
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http: %s", redact.Apply(err.Error()))
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		resp.Body.Close()
		return nil, &APIError{Status: fmt.Sprintf("http_%d", resp.StatusCode), Message: redact.Apply(string(raw))}
	}
	return resp, nil
}

// Get performs a JSON API call. Status 013 → ErrNoData (caller turns it
// into an empty result). Any non-000 status → *APIError.
func (c *Client) Get(ctx context.Context, path string, params url.Values, out any) error {
	resp, err := c.fetch(ctx, path, params)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("read: %s", redact.Apply(err.Error()))
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode envelope: %s", redact.Apply(err.Error()))
	}
	switch env.Status {
	case "000":
	case "013":
		return ErrNoData
	case "800":
		return &APIError{Status: "800", Message: "DART 시스템 점검 중: " + redact.Apply(env.Message)}
	default:
		return &APIError{Status: env.Status, Message: redact.Apply(env.Message)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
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
		return nil, fmt.Errorf("read: %s", redact.Apply(err.Error()))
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
