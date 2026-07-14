//go:build linux

package broker

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

func verifyBackendPeer(conn net.Conn, socketPath string, expected peerExpectation) error {
	if !expected.verify {
		return nil
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("backend peer rejected")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return errors.New("backend peer rejected")
	}
	var cred *unix.Ucred
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		cred, controlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || controlErr != nil || cred == nil || cred.Uid != uint32(expected.uid) || cred.Gid != uint32(expected.gid) {
		return errors.New("backend peer rejected")
	}
	var st unix.Stat_t
	if err := unix.Lstat(socketPath, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || uint64(st.Dev) != expected.dev || st.Ino != expected.ino {
		return errors.New("backend peer rejected")
	}
	return nil
}
