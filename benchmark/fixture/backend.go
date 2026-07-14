// Package fixture provides the deterministic, network-free DART transport
// used only by benchmark binaries. Production dependency assembly never
// imports this package and cannot enable it through configuration or env vars.
package fixture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

const (
	manifestName       = "routes.json"
	corpCacheName      = "corpcode.json"
	maxManifestBytes   = 4 << 20
	maxResponseBytes   = 64 << 20
	maxTotalFixtureLen = 256 << 20
)

var (
	ErrRouteNotFound = errors.New("fixture route not found")
	ErrWrongBodyType = errors.New("fixture response type mismatch")
)

type manifest struct {
	SchemaVersion int     `json:"schema_version"`
	Routes        []route `json:"routes"`
}

type route struct {
	Path        string              `json:"path"`
	Query       map[string][]string `json:"query"`
	ContentType string              `json:"content_type"`
	BodyFile    string              `json:"body_file"`
	SHA256      string              `json:"sha256"`
}

type response struct {
	contentType string
	body        []byte
}

// Backend implements transport.Backend using a fully validated in-memory
// snapshot. Once loaded, fixture files are never read again and no network
// fallback exists.
type Backend struct {
	routes map[string]response
}

var _ transport.Backend = (*Backend)(nil)

// LoadEnv loads the exact endpoint fixtures and the immutable corp cache
// snapshot in dir. The on-disk contract is:
//
//	routes.json   strict route manifest (schema_version 1)
//	corpcode.json production corp-cache snapshot used by corp.find
//	<body_file>   exact upstream bytes referenced by routes.json
//
// Every response body is SHA-256 checked before the broker starts.
func LoadEnv(dir string) (registry.Env, error) {
	root, err := secureRoot(dir)
	if err != nil {
		return registry.Env{}, err
	}
	b, err := loadBackend(root)
	if err != nil {
		return registry.Env{}, err
	}
	if _, err := secureFixtureFile(root, corpCacheName, maxResponseBytes); err != nil {
		return registry.Env{}, fmt.Errorf("invalid corp cache fixture: %w", err)
	}
	cache := corpcache.Open(root)
	if err := cache.Load(); err != nil {
		return registry.Env{}, errors.New("invalid corp cache fixture")
	}
	n, fetchedAt, _ := cache.Status()
	if n == 0 || fetchedAt.IsZero() {
		return registry.Env{}, errors.New("invalid corp cache fixture")
	}
	return registry.Env{Client: b, Cache: cache}, nil
}

func loadBackend(root string) (*Backend, error) {
	raw, err := secureFixtureFile(root, manifestName, maxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid route manifest: %w", err)
	}
	var m manifest
	if err := decodeStrict(raw, &m); err != nil {
		return nil, errors.New("invalid route manifest")
	}
	if m.SchemaVersion != 1 || len(m.Routes) == 0 {
		return nil, errors.New("unsupported or empty route manifest")
	}

	routes := make(map[string]response, len(m.Routes))
	total := 0
	for i, entry := range m.Routes {
		if err := validateRoute(entry); err != nil {
			return nil, fmt.Errorf("invalid route %d: %w", i, err)
		}
		body, err := secureFixtureFile(root, entry.BodyFile, maxResponseBytes)
		if err != nil {
			return nil, fmt.Errorf("invalid route %d body", i)
		}
		total += len(body)
		if total > maxTotalFixtureLen {
			return nil, errors.New("fixture bundle too large")
		}
		want, err := hex.DecodeString(entry.SHA256)
		if err != nil || len(want) != sha256.Size {
			return nil, fmt.Errorf("invalid route %d checksum", i)
		}
		got := sha256.Sum256(body)
		if !bytes.Equal(got[:], want) {
			return nil, fmt.Errorf("route %d checksum mismatch", i)
		}
		mediaType, _, err := mime.ParseMediaType(entry.ContentType)
		if err != nil {
			return nil, fmt.Errorf("invalid route %d content type", i)
		}
		if strings.Contains(mediaType, "json") {
			if !json.Valid(body) || !hasDARTStatus(body) {
				return nil, fmt.Errorf("invalid route %d JSON envelope", i)
			}
		}
		key := routeKey(entry.Path, url.Values(entry.Query))
		if _, exists := routes[key]; exists {
			return nil, fmt.Errorf("duplicate route %d", i)
		}
		routes[key] = response{contentType: mediaType, body: append([]byte(nil), body...)}
	}
	return &Backend{routes: routes}, nil
}

func validateRoute(r route) error {
	if r.Path == "" || !strings.HasPrefix(r.Path, "/") || path.Clean(r.Path) != r.Path || strings.ContainsAny(r.Path, "?#") {
		return errors.New("invalid endpoint path")
	}
	if r.ContentType == "" || r.BodyFile == "" || r.SHA256 == "" {
		return errors.New("missing response metadata")
	}
	if r.Query == nil {
		r.Query = map[string][]string{}
	}
	for name, values := range r.Query {
		if name == "" || strings.EqualFold(name, "crtfc_key") || len(values) == 0 {
			return errors.New("invalid query fixture")
		}
	}
	return nil
}

func routeKey(endpoint string, query url.Values) string {
	return endpoint + "\x00" + query.Encode()
}

func (b *Backend) lookup(ctx context.Context, endpoint string, query url.Values) (response, error) {
	if err := ctx.Err(); err != nil {
		return response{}, err
	}
	if b == nil {
		return response{}, ErrRouteNotFound
	}
	r, ok := b.routes[routeKey(endpoint, query)]
	if !ok {
		return response{}, ErrRouteNotFound
	}
	return r, nil
}

func (b *Backend) GetJSON(ctx context.Context, endpoint string, query url.Values) (transport.JSONResult, error) {
	r, err := b.lookup(ctx, endpoint, query)
	if err != nil {
		return transport.JSONResult{}, err
	}
	if !strings.Contains(r.contentType, "json") {
		return transport.JSONResult{}, ErrWrongBodyType
	}
	return transport.DecodeJSONResponse(r.body)
}

func (b *Backend) Get(ctx context.Context, endpoint string, query url.Values, out any) error {
	result, err := b.GetJSON(ctx, endpoint, query)
	if err != nil {
		return err
	}
	if result.Status == "013" {
		return transport.ErrNoData
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(result.Raw, out)
}

func (b *Backend) GetRaw(ctx context.Context, endpoint string, query url.Values) ([]byte, error) {
	r, err := b.lookup(ctx, endpoint, query)
	if err != nil {
		return nil, err
	}
	if strings.Contains(r.contentType, "json") {
		result, err := transport.DecodeJSONResponse(r.body)
		if err != nil {
			return nil, err
		}
		if result.Status == "013" {
			return nil, transport.ErrNoData
		}
	}
	return append([]byte(nil), r.body...), nil
}

func hasDARTStatus(body []byte) bool {
	var header struct {
		Status *string `json:"status"`
	}
	return json.Unmarshal(body, &header) == nil && header.Status != nil && *header.Status != ""
}

func decodeStrict(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON")
	}
	return nil
}

func secureRoot(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("fixture directory is required")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("invalid fixture directory")
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errors.New("invalid fixture directory")
	}
	return filepath.Abs(root)
}

func secureFixtureFile(root, name string, max int64) ([]byte, error) {
	if name == "" || filepath.IsAbs(name) || strings.Contains(name, "\\") {
		return nil, errors.New("invalid fixture file")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, errors.New("invalid fixture file")
	}
	candidate := filepath.Join(root, clean)
	real, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return nil, errors.New("fixture file unavailable")
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("fixture file escaped root")
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("invalid fixture file")
	}
	f, err := os.Open(real)
	if err != nil {
		return nil, errors.New("fixture file unavailable")
	}
	defer f.Close()
	limited := io.LimitReader(f, max+1)
	b, err := io.ReadAll(limited)
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("fixture file too large or unreadable")
	}
	return b, nil
}
