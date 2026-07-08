package opendart

import (
	"errors"
	"fmt"
	"os"

	"github.com/PARKPARKWOO/dart-cli/core/config"
	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/secrets"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

// BuildEnv assembles the runtime Env. Zero-config path: if no config
// file exists, OPENDART_API_KEY alone is enough (DART is one key).
// The key func is lazy — KeyRequired=false ops never trigger lookup.
func BuildEnv(profileName string) (registry.Env, error) {
	keyFn := func() (string, error) {
		if k := os.Getenv("OPENDART_API_KEY"); k != "" {
			return k, nil
		}
		cfg, err := config.Load(config.Path())
		if err != nil {
			return "", fmt.Errorf("no OPENDART_API_KEY and no config (%s) — `opendart auth set-key` or set env", config.Path())
		}
		p, err := cfg.Resolve(profileName)
		if err != nil {
			return "", err
		}
		store, err := openStore(p)
		if err != nil {
			return "", err
		}
		k, err := store.Get("profile/" + p.Name + "/api_key")
		if errors.Is(err, secrets.ErrNotFound) {
			return "", fmt.Errorf("api key not in secret store — run: opendart auth set-key --profile %s", p.Name)
		}
		return k, err
	}
	base := os.Getenv("OPENDART_API_BASE")
	return registry.Env{
		Client: transport.New(base, keyFn),
		Cache:  corpcache.Open(""),
	}, nil
}

func openStore(p config.Profile) (secrets.Store, error) {
	return secrets.Open(p.SecretStore, secrets.Options{
		Dir:        config.Dir(),
		Passphrase: os.Getenv("OPENDART_SECRETS_PASSPHRASE"),
		AllowPlain: os.Getenv("OPENDART_INSECURE_STORE") == "1",
	})
}
