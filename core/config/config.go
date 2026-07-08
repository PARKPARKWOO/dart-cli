// Package config stores profiles WITHOUT secrets. Secrets live in
// core/secrets stores; config only references which store to use.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type Profile struct {
	Name        string `json:"name"`
	SecretStore string `json:"secret_store,omitempty"` // keychain|encfile|plain
}

type Config struct {
	DefaultProfile string             `json:"default_profile"`
	Profiles       map[string]Profile `json:"profiles"`
}

// forbiddenKeys: config 파일에 절대 있으면 안 되는 키 (시크릿 격리 하드 보장)
var forbiddenKeys = []string{"client_secret", "refresh_token", "access_token", "private_key", "crtfc_key", "api_key"}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var probe map[string]any
	if err := json.Unmarshal(b, &probe); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if k := findForbidden(probe); k != "" {
		return nil, fmt.Errorf("config %s contains secret key %q — secrets must live in the secret store (opendart auth set-key), never in config", path, k)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func findForbidden(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for k, vv := range t {
			for _, f := range forbiddenKeys {
				if k == f {
					return k
				}
			}
			if got := findForbidden(vv); got != "" {
				return got
			}
		}
	case []any:
		for _, vv := range t {
			if got := findForbidden(vv); got != "" {
				return got
			}
		}
	}
	return ""
}

func (c *Config) Save(path string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func Dir() string {
	if d := os.Getenv("OPENDART_CONFIG_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".config", "opendart")
}

func Path() string { return filepath.Join(Dir(), "config.json") }

func (c *Config) Resolve(name string) (Profile, error) {
	if env := os.Getenv("OPENDART_PROFILE"); env != "" {
		name = env
	}
	if name == "" {
		name = c.DefaultProfile
	}
	p, ok := c.Profiles[name]
	if !ok {
		return Profile{}, fmt.Errorf("profile %q not found (have: %d profiles)", name, len(c.Profiles))
	}
	return p, nil
}
