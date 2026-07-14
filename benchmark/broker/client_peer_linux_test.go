//go:build linux

package broker

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBackendPeerMismatchRejectsBeforeCapabilityWrite(t *testing.T) {
	dir, err := os.MkdirTemp("", "odb-peer-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "broker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var st unix.Stat_t
	if err := unix.Lstat(socket, &st); err != nil {
		t.Fatal(err)
	}
	capability := filepath.Join(dir, "capability")
	if err := os.WriteFile(capability, []byte("0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	received := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			received <- []byte("accept-error")
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		raw, err := io.ReadAll(conn)
		if err != nil {
			received <- []byte("read-error")
			return
		}
		received <- raw
	}()
	client, err := NewClient(ClientConfig{
		SocketPath: socket, CapabilityFile: capability, VerifyPeer: true,
		PeerUID: os.Getuid() + 1, PeerGID: os.Getgid(), SocketDev: uint64(st.Dev), SocketIno: st.Ino,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Invoke(context.Background(), "corp.find", map[string]any{"query": "x"}); err == nil {
		t.Fatal("unexpected backend owner accepted")
	}
	if raw := <-received; len(raw) != 0 {
		t.Fatalf("capability/request leaked before peer validation: %q", raw)
	}
}
