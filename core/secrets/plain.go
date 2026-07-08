package secrets

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type plainStore struct{ path string }

func newPlain(dir string) plainStore { return plainStore{filepath.Join(dir, "secrets.json")} }

func (p plainStore) load() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(p.path)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, &m)
}

func (p plainStore) save(m map[string]string) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(p.path, b)
}

func (p plainStore) Get(key string) (string, error) {
	m, err := p.load()
	if err != nil {
		return "", err
	}
	v, ok := m[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (p plainStore) Set(key, value string) error {
	m, err := p.load()
	if err != nil {
		return err
	}
	m[key] = value
	return p.save(m)
}

func (p plainStore) Delete(key string) error {
	m, err := p.load()
	if err != nil {
		return err
	}
	delete(m, key)
	return p.save(m)
}
