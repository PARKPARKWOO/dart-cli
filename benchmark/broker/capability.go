package broker

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
)

const maxCapabilityBytes = 1024

func readCapability(file string) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	raw, err := loadCapability(file)
	if err != nil {
		return zero, err
	}
	return sha256.Sum256(raw), nil
}

func loadCapability(file string) ([]byte, error) {
	if file == "" {
		return nil, errors.New("capability file is required")
	}
	before, err := os.Lstat(file)
	if err != nil || !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 || before.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("invalid capability file")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, errors.New("invalid capability file")
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, errors.New("invalid capability file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxCapabilityBytes+2))
	if err != nil || len(raw) > maxCapabilityBytes+1 {
		return nil, errors.New("invalid capability file")
	}
	raw = bytes.TrimSuffix(raw, []byte("\n"))
	raw = bytes.TrimSuffix(raw, []byte("\r"))
	if len(raw) < 32 || len(raw) > maxCapabilityBytes || bytes.ContainsAny(raw, "\r\n\x00") {
		return nil, errors.New("invalid capability file")
	}
	return raw, nil
}
