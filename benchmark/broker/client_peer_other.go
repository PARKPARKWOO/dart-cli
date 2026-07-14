//go:build !linux

package broker

import (
	"errors"
	"net"
)

func verifyBackendPeer(_ net.Conn, _ string, expected peerExpectation) error {
	if expected.verify {
		return errors.New("verified backend peer requires Linux")
	}
	return nil
}
