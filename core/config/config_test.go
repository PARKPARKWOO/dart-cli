package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadRoundtrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	c := &Config{
		DefaultProfile: "legal",
		Profiles: map[string]Profile{
			"legal": {Name: "legal", SecretStore: "keychain"},
		},
	}
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v", fi.Mode().Perm())
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Profiles["legal"].Name != "legal" {
		t.Fatalf("%+v", got)
	}
}

func TestLoadRejectsEmbeddedSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"default_profile":"x","profiles":{"x":{"name":"x","client_secret":"oops"}}}`), 0o600)
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "client_secret") {
		t.Fatalf("must reject secrets in config, got %v", err)
	}

	p2 := filepath.Join(t.TempDir(), "config2.json")
	os.WriteFile(p2, []byte(`{"default_profile":"x","profiles":{"x":{"name":"x","crtfc_key":"oops"}}}`), 0o600)
	_, err = Load(p2)
	if err == nil || !strings.Contains(err.Error(), "crtfc_key") {
		t.Fatalf("must reject crtfc_key in config, got %v", err)
	}
}

func TestResolveEnvOverride(t *testing.T) {
	c := &Config{DefaultProfile: "a", Profiles: map[string]Profile{
		"a": {Name: "a"}, "b": {Name: "b"},
	}}
	t.Setenv("OPENDART_PROFILE", "b")
	got, err := c.Resolve("")
	if err != nil || got.Name != "b" {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestResolveEnvBeatsExplicitName(t *testing.T) {
	c := &Config{DefaultProfile: "a", Profiles: map[string]Profile{
		"a": {Name: "a"}, "b": {Name: "b"},
	}}
	t.Setenv("OPENDART_PROFILE", "b")
	got, err := c.Resolve("a") // 명시 이름보다 env가 우선
	if err != nil || got.Name != "b" {
		t.Fatalf("got %+v err %v", got, err)
	}
}
