package transport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"
)

// opendart.fss.or.kr negotiates only TLS 1.2 with static-RSA key
// exchange (no ECDHE, no TLS 1.3). Go ≥1.22 dropped RSA key exchange
// from client defaults, so a default transport gets
// "remote error: tls: handshake failure". The client must ship a
// cipher-suite list that still completes this handshake.
func TestHandshakeWithStaticRSAOnlyServer(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"000","message":"정상"}`))
	}))
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		MaxVersion:   tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_GCM_SHA256},
	}
	srv.StartTLS()
	defer srv.Close()

	c := New(srv.URL, key)
	trustServerCert(t, c, srv)
	if err := c.Get(context.Background(), "/company.json", nil, nil); err != nil {
		t.Fatalf("handshake with static-RSA-only server failed: %v", err)
	}
}

// trustServerCert adds the httptest certificate to the client's trust
// pool without touching its cipher configuration.
func trustServerCert(t *testing.T, c *Client, srv *httptest.Server) {
	t.Helper()
	tr, _ := c.hc.Transport.(*http.Transport)
	if tr == nil {
		tr = http.DefaultTransport.(*http.Transport).Clone()
		c.hc.Transport = tr
	}
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr.TLSClientConfig.RootCAs = pool
}
