//go:build !windows

package broker

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

func listenPrivateUnix(socketPath string) (net.Listener, error) {
	if socketPath == "" {
		return nil, errors.New("socket path is required")
	}
	abs, err := filepath.Abs(socketPath)
	if err != nil || abs != socketPath {
		return nil, errors.New("socket path must be absolute")
	}
	parent := filepath.Dir(abs)
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("invalid socket directory")
	}
	if _, err := os.Lstat(abs); !os.IsNotExist(err) {
		return nil, errors.New("socket path already exists")
	}

	oldMask := syscall.Umask(0o077)
	listener, err := net.Listen("unix", abs)
	syscall.Umask(oldMask)
	if err != nil {
		return nil, errors.New("unable to listen on broker socket")
	}
	if err := os.Chmod(abs, 0o600); err != nil {
		listener.Close()
		os.Remove(abs)
		return nil, errors.New("unable to secure broker socket")
	}
	return listener, nil
}
