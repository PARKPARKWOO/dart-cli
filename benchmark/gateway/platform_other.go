//go:build !linux

package gateway

import (
	"errors"
	"net"
	"os"
)

type expectedExecutable struct{}

func (*expectedExecutable) Close() {}

type backendAssets struct{}

func validateBackendAssets(Config) (*backendAssets, error) {
	return nil, errors.New("benchmark gateway requires Linux")
}

func (*backendAssets) Revalidate() error { return errors.New("benchmark gateway requires Linux") }
func (*backendAssets) Close()            {}

func loadExpectedExecutable(string, string, int) (*expectedExecutable, error) {
	return nil, errors.New("benchmark gateway requires Linux")
}

func authenticatePeer(net.Conn, *expectedExecutable, int, int) error {
	return errors.New("benchmark gateway requires Linux")
}

func listenFrontendSocket(string, int) (net.Listener, os.FileInfo, error) {
	return nil, nil, errors.New("benchmark gateway requires Linux")
}

func dropGatewayPrivileges(int, int) error {
	return errors.New("benchmark gateway requires Linux")
}
