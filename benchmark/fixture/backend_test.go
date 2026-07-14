package fixture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

type testRoute struct {
	path        string
	query       map[string][]string
	contentType string
	bodyFile    string
	body        []byte
}

func writeFixtureDir(t *testing.T, routes []testRoute) string {
	t.Helper()
	dir := t.TempDir()
	manifestRoutes := make([]map[string]any, 0, len(routes))
	for _, route := range routes {
		file := filepath.Join(dir, filepath.FromSlash(route.bodyFile))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, route.body, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(route.body)
		manifestRoutes = append(manifestRoutes, map[string]any{
			"path": route.path, "query": route.query, "content_type": route.contentType,
			"body_file": route.bodyFile, "sha256": hex.EncodeToString(sum[:]),
		})
	}
	manifest, err := json.Marshal(map[string]any{"schema_version": 1, "routes": manifestRoutes})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifestName), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	cache := []byte(`{"fetched_at":"2026-07-13T00:00:00Z","records":[{"corp_code":"00126380","corp_name":"삼성전자","corp_eng_name":"SAMSUNG ELECTRONICS","stock_code":"005930","modify_date":"20260701"}]}`)
	if err := os.WriteFile(filepath.Join(dir, corpCacheName), cache, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func baseRoutes() []testRoute {
	return []testRoute{
		{
			path: "/company.json", query: map[string][]string{"corp_code": {"00126380"}},
			contentType: "application/json; charset=utf-8", bodyFile: "responses/company.json",
			body: []byte("{ \"status\" : \"000\", \"message\" : \"ok\", \"corp_name\" : \"삼성전자\" }\n"),
		},
		{
			path: "/list.json", query: map[string][]string{"page_count": {"100"}, "page_no": {"1"}},
			contentType: "application/json", bodyFile: "responses/empty.json",
			body: []byte(`{"status":"013","message":"no data"}`),
		},
		{
			path: "/quota.json", query: map[string][]string{}, contentType: "application/json",
			bodyFile: "responses/quota.json", body: []byte(`{"status":"020","message":"quota"}`),
		},
		{
			path: "/corpCode.xml", query: map[string][]string{}, contentType: "application/zip",
			bodyFile: "responses/corpcodes.zip", body: []byte("PK\x03\x04fixture"),
		},
	}
}

func TestLoadEnvUsesExactFixtureTransportAndCorpSnapshot(t *testing.T) {
	registry.Reset()
	t.Cleanup(registry.Reset)
	domains.RegisterAll()
	dir := writeFixtureDir(t, baseRoutes())
	env, err := LoadEnv(dir)
	if err != nil {
		t.Fatal(err)
	}

	find, err := (registry.EnvInvoker{Env: env}).Invoke(context.Background(), "corp.find", map[string]any{"query": "삼성전자"})
	if err != nil {
		t.Fatal(err)
	}
	found := find.(map[string]any)
	if found["count"] != 1 {
		t.Fatalf("corp.find=%+v", find)
	}

	profile, err := (registry.EnvInvoker{Env: env}).Invoke(context.Background(), "corp.profile", map[string]any{"corpCode": "00126380"})
	if err != nil {
		t.Fatal(err)
	}
	got := profile.(map[string]any)
	if got["corp_name"] != "삼성전자" || got["found"] != true {
		t.Fatalf("corp.profile=%+v", profile)
	}

	backend := env.Client.(*Backend)
	raw, err := backend.GetJSON(context.Background(), "/company.json", url.Values{"corp_code": {"00126380"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw.Raw) != string(baseRoutes()[0].body) {
		t.Fatalf("exact body changed: %q", raw.Raw)
	}
	if _, err := backend.GetJSON(context.Background(), "/company.json", url.Values{"corp_code": {"99999999"}}); !errors.Is(err, ErrRouteNotFound) {
		t.Fatalf("exact query mismatch must not fall back: %v", err)
	}
	zip, err := backend.GetRaw(context.Background(), "/corpCode.xml", nil)
	if err != nil || string(zip) != "PK\x03\x04fixture" {
		t.Fatalf("raw=%q err=%v", zip, err)
	}
}

func TestFixtureBackendMatchesProductionEnvelopeSemantics(t *testing.T) {
	env, err := LoadEnv(writeFixtureDir(t, baseRoutes()))
	if err != nil {
		t.Fatal(err)
	}
	b := env.Client.(*Backend)
	var out map[string]any
	if err := b.Get(context.Background(), "/list.json", url.Values{"page_no": {"1"}, "page_count": {"100"}}, &out); !errors.Is(err, transport.ErrNoData) {
		t.Fatalf("013=%v", err)
	}
	if _, err := b.GetJSON(context.Background(), "/quota.json", nil); err == nil || !transport.IsQuota(err) {
		t.Fatalf("020=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.GetJSON(ctx, "/quota.json", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
}

func TestLoadEnvRejectsTamperingAndEscapes(t *testing.T) {
	t.Run("checksum", func(t *testing.T) {
		dir := writeFixtureDir(t, baseRoutes())
		if err := os.WriteFile(filepath.Join(dir, "responses", "company.json"), []byte(`{"status":"000","message":"tampered"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadEnv(dir); err == nil {
			t.Fatal("tampered response accepted")
		}
	})

	t.Run("path traversal", func(t *testing.T) {
		dir := writeFixtureDir(t, baseRoutes())
		raw, err := os.ReadFile(filepath.Join(dir, manifestName))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		routes := m["routes"].([]any)
		routes[0].(map[string]any)["body_file"] = "../outside.json"
		raw, _ = json.Marshal(m)
		if err := os.WriteFile(filepath.Join(dir, manifestName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadEnv(dir); err == nil {
			t.Fatal("path traversal accepted")
		}
	})

	t.Run("unknown manifest field", func(t *testing.T) {
		dir := writeFixtureDir(t, baseRoutes())
		raw, err := os.ReadFile(filepath.Join(dir, manifestName))
		if err != nil {
			t.Fatal(err)
		}
		raw[len(raw)-1] = ','
		raw = append(raw, []byte(`"unexpected":true}`)...)
		if err := os.WriteFile(filepath.Join(dir, manifestName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadEnv(dir); err == nil {
			t.Fatal("unknown field accepted")
		}
	})
}

func TestFixtureLoadIsIndependentOfWallClock(t *testing.T) {
	env, err := LoadEnv(writeFixtureDir(t, baseRoutes()))
	if err != nil {
		t.Fatal(err)
	}
	n, at, _ := env.Cache.Status()
	want := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	if n != 1 || !at.Equal(want) {
		t.Fatalf("records=%d fetchedAt=%s", n, at)
	}
}
