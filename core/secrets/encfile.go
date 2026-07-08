package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"
)

// encFile: secrets.enc = salt(16) || nonce(12) || AES-256-GCM(ciphertext of JSON map)
type encFile struct {
	path string
	pass string
}

func newEncFile(dir, pass string) (*encFile, error) {
	e := &encFile{path: filepath.Join(dir, "secrets.enc"), pass: pass}
	// Validate passphrase if file exists
	if _, err := os.Stat(e.path); err == nil {
		// File exists, validate it can be decrypted
		if _, _, err := e.load(); err != nil {
			return nil, err
		}
	}
	return e, nil
}

func (e *encFile) key(salt []byte) []byte {
	return argon2.IDKey([]byte(e.pass), salt, 1, 64*1024, 4, 32)
}

func (e *encFile) load() (map[string]string, []byte, error) {
	m := map[string]string{}
	raw, err := os.ReadFile(e.path)
	if os.IsNotExist(err) {
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return nil, nil, err
		}
		return m, salt, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(raw) < 16+12+16 {
		return nil, nil, errors.New("corrupt secrets.enc")
	}
	salt, nonce, ct := raw[:16], raw[16:28], raw[28:]
	block, err := aes.NewCipher(e.key(salt))
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, nil, errors.New("cannot decrypt secrets.enc (wrong passphrase?)")
	}
	return m, salt, json.Unmarshal(pt, &m)
}

func (e *encFile) save(m map[string]string, salt []byte) error {
	pt, err := json.Marshal(m)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(e.key(salt))
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	ct := gcm.Seal(nil, nonce, pt, nil)
	out := append(append(append([]byte{}, salt...), nonce...), ct...)
	if err := os.MkdirAll(filepath.Dir(e.path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(e.path, out)
}

func (e *encFile) Get(key string) (string, error) {
	m, _, err := e.load()
	if err != nil {
		return "", err
	}
	v, ok := m[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (e *encFile) Set(key, value string) error {
	m, salt, err := e.load()
	if err != nil {
		return err
	}
	m[key] = value
	return e.save(m, salt)
}

func (e *encFile) Delete(key string) error {
	m, salt, err := e.load()
	if err != nil {
		return err
	}
	delete(m, key)
	return e.save(m, salt)
}
