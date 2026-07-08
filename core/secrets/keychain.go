package secrets

import (
	"errors"

	"github.com/zalando/go-keyring"
)

const service = "opendart"

type keychainStore struct{}

func (keychainStore) Get(key string) (string, error) {
	v, err := keyring.Get(service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return v, err
}

func (keychainStore) Set(key, value string) error { return keyring.Set(service, key, value) }

func (keychainStore) Delete(key string) error {
	err := keyring.Delete(service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
