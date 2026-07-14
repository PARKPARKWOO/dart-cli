//go:build windows

package broker

import (
	"errors"
	"net"
)

func listenPrivateUnix(string) (net.Listener, error) {
	return nil, errors.New("benchmark broker requires Unix-domain sockets")
}
