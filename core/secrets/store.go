// Package secrets is the ONLY place credentials live at rest.
// Config files never contain secrets (enforced by core/config).
package secrets

import (
	"errors"
	"fmt"
	"os"
)

var ErrNotFound = errors.New("secret not found")

type Store interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

type Options struct {
	Dir        string // plain/encfile 저장 디렉토리
	Passphrase string // encfile 전용 (env OPENDART_SECRETS_PASSPHRASE에서 옴)
	AllowPlain bool   // plain은 명시적 opt-in
}

func Open(kind string, o Options) (Store, error) {
	switch kind {
	case "keychain", "":
		return keychainStore{}, nil
	case "encfile":
		if o.Passphrase == "" {
			return nil, errors.New("encfile store requires OPENDART_SECRETS_PASSPHRASE")
		}
		return newEncFile(o.Dir, o.Passphrase)
	case "plain":
		if !o.AllowPlain {
			return nil, errors.New("plain store is insecure; pass --insecure-store to accept plaintext-at-rest")
		}
		return newPlain(o.Dir), nil
	default:
		return nil, fmt.Errorf("unknown secret store %q", kind)
	}
}

// writeFileAtomic writes via temp-file-then-rename so a crash never
// leaves a torn secret file, and re-enforces 0600 on every write.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
