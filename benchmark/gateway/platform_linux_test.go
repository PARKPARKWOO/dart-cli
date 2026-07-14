//go:build linux

package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	testAgentUID     = 65532
	testAgentGID     = 65532
	testDedicatedGID = 65531
	testGatewayUID   = 65530
	testGatewayGID   = 65530
)

func TestGatewayPeerHelper(t *testing.T) {
	if os.Getenv("OPENDART_TEST_GATEWAY_PEER") != "1" {
		return
	}
	conn, err := net.DialTimeout("unix", os.Getenv("OPENDART_TEST_GATEWAY_SOCKET"), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
}

func TestOfficialSetgidFrontendPeerAcceptedAndRawCopyRejected(t *testing.T) {
	requireRoot(t)
	dir, err := os.MkdirTemp("", "opendart-gateway-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	official, body := installTestExecutable(t, dir, "official", testDedicatedGID, os.ModeSetgid|0o755)
	sum := sha256.Sum256(body)
	expected, err := loadExpectedExecutable(official, hex.EncodeToString(sum[:]), testDedicatedGID)
	if err != nil {
		var st unix.Stat_t
		_ = unix.Lstat(official, &st)
		fd, _ := unix.Open(official, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		static, caps := false, true
		if fd >= 0 {
			file := os.NewFile(uintptr(fd), "diagnostic-frontend")
			if file != nil {
				static, caps = isStaticELF(file), hasFileCapabilities(fd)
				_ = file.Close()
			}
		}
		t.Fatalf("official static setgid frontend rejected: %v mode=%#o uid=%d gid=%d nlink=%d static=%v caps=%v", err, st.Mode, st.Uid, st.Gid, st.Nlink, static, caps)
	}
	defer expected.Close()

	rawCopy := filepath.Join(dir, "raw-copy")
	if err := os.WriteFile(rawCopy, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(rawCopy, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := loadExpectedExecutable(rawCopy, hex.EncodeToString(sum[:]), testDedicatedGID); err == nil {
		t.Fatal("non-setgid copy accepted as official frontend")
	}

	socket := filepath.Join(dir, "peer.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0o777); err != nil {
		t.Fatal(err)
	}

	if err := runPeerAndAuthenticate(listener, official, expected, true); err != nil {
		t.Fatalf("official frontend was not accepted: %v", err)
	}
	if err := runPeerAndAuthenticate(listener, rawCopy, expected, false); err != nil {
		t.Fatalf("raw frontend rejection failed: %v", err)
	}
}

func runPeerAndAuthenticate(listener net.Listener, executable string, expected *expectedExecutable, wantAccepted bool) error {
	cmd := exec.Command(executable, "-test.run=^TestGatewayPeerHelper$", "-test.v=false")
	cmd.Env = append(os.Environ(), "OPENDART_TEST_GATEWAY_PEER=1", "OPENDART_TEST_GATEWAY_SOCKET="+listener.Addr().String())
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
		Uid: testAgentUID, Gid: testAgentGID, Groups: []uint32{},
	}}
	if err := cmd.Start(); err != nil {
		return err
	}
	conn, err := listener.Accept()
	if err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	authErr := authenticatePeer(conn, expected, testAgentUID, testDedicatedGID)
	_, _ = conn.Write([]byte{1})
	_ = conn.Close()
	waitErr := cmd.Wait()
	if waitErr != nil {
		return fmt.Errorf("peer helper: %w", waitErr)
	}
	if wantAccepted && authErr != nil {
		return authErr
	}
	if !wantAccepted && authErr == nil {
		return fmt.Errorf("unprivileged copy was accepted")
	}
	return nil
}

func TestFrontendExecutableRejectsWrongModeDigestAndDynamicELF(t *testing.T) {
	requireRoot(t)
	dir := t.TempDir()
	file, body := installTestExecutable(t, dir, "frontend", testDedicatedGID, 0o755)
	sum := sha256.Sum256(body)
	if _, err := loadExpectedExecutable(file, hex.EncodeToString(sum[:]), testDedicatedGID); err == nil {
		t.Fatal("frontend without exact 02755 mode accepted")
	}
	if err := os.Chmod(file, os.ModeSetgid|0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := loadExpectedExecutable(file, strings.Repeat("0", sha256.Size*2), testDedicatedGID); err == nil {
		t.Fatal("wrong frontend digest accepted")
	}
	if raw, err := os.ReadFile("/bin/true"); err == nil {
		dynamic := filepath.Join(dir, "dynamic")
		if err := os.WriteFile(dynamic, raw, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(dynamic, 0, testDedicatedGID); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dynamic, os.ModeSetgid|0o755); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		if _, err := loadExpectedExecutable(dynamic, hex.EncodeToString(digest[:]), testDedicatedGID); err == nil {
			t.Fatal("dynamic ELF accepted as static frontend")
		}
	}
}

func TestPinnedFrontendAndCapabilityRevalidationIsConcurrentOffsetIndependent(t *testing.T) {
	requireRoot(t)
	dir := t.TempDir()
	official, body := installTestExecutable(t, dir, "official", testDedicatedGID, os.ModeSetgid|0o755)
	sum := sha256.Sum256(body)
	expected, err := loadExpectedExecutable(official, hex.EncodeToString(sum[:]), testDedicatedGID)
	if err != nil {
		var st unix.Stat_t
		_ = unix.Lstat(official, &st)
		t.Fatalf("load expected: %v mode=%#o uid=%d gid=%d nlink=%d", err, st.Mode, st.Uid, st.Gid, st.Nlink)
	}
	defer expected.Close()
	capPath := filepath.Join(dir, "capability")
	capBody := []byte("0123456789abcdef0123456789abcdef\n")
	if err := os.WriteFile(capPath, capBody, 0o600); err != nil {
		t.Fatal(err)
	}
	capFile, err := os.Open(capPath)
	if err != nil {
		t.Fatal(err)
	}
	defer capFile.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(capFile.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	capDigest := sha256.Sum256(capBody)
	assets := &backendAssets{
		capability: capFile, capDev: uint64(st.Dev), capIno: st.Ino, capUID: st.Uid, capGID: st.Gid,
		capSize: st.Size, capDigest: capDigest,
	}
	const goroutines, iterations = 16, 25
	errCh := make(chan error, goroutines*2)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if err := expected.Revalidate(); err != nil {
					errCh <- err
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if err := assets.Revalidate(); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent pinned revalidation failed: %v", err)
	}
}

func installTestExecutable(t *testing.T, dir, name string, gid int, mode os.FileMode) (string, []byte) {
	t.Helper()
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, 0, gid); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path, body
}

func TestBackendAssetOwnerModeAndIdentityAreExact(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "capability")
	if err := os.WriteFile(file, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(file, &st); err != nil {
		t.Fatal(err)
	}
	if err := validateBackendAsset(file, unix.S_IFREG, os.Getuid(), os.Getgid(), uint64(st.Dev), st.Ino); err != nil {
		t.Fatalf("valid identity rejected: %v", err)
	}
	if err := validateBackendAsset(file, unix.S_IFREG, os.Getuid()+1, os.Getgid(), uint64(st.Dev), st.Ino); err == nil {
		t.Fatal("unexpected owner accepted")
	}
	if err := validateBackendAsset(file, unix.S_IFREG, os.Getuid(), os.Getgid(), uint64(st.Dev), st.Ino+1); err == nil {
		t.Fatal("unexpected inode accepted")
	}
	if err := os.Chmod(file, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := validateBackendAsset(file, unix.S_IFREG, os.Getuid(), os.Getgid(), uint64(st.Dev), st.Ino); err == nil {
		t.Fatal("unexpected mode accepted")
	}
}

func TestBackendMountParentMustBeRoot0700(t *testing.T) {
	requireRoot(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := validateRootMountParent(dir); err != nil {
		t.Fatalf("root:root:0700 directory rejected: %v", err)
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := validateRootMountParent(dir); err == nil {
		t.Fatal("overbroad backend parent mode accepted")
	}
}

func TestGatewayPrivilegeDropHelper(t *testing.T) {
	if os.Getenv("OPENDART_TEST_GATEWAY_DROP") != "1" {
		return
	}
	if err := dropGatewayPrivileges(testGatewayUID, testGatewayGID); err != nil {
		t.Fatal(err)
	}
	const threads = 8
	ready := make(chan struct{}, threads)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready <- struct{}{}
			<-release
		}()
	}
	for i := 0; i < threads; i++ {
		<-ready
	}
	if err := verifyGatewayPrivileges(testGatewayUID, testGatewayGID); err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
}

func TestGatewayDropsEveryThreadPrivilegeAndNewThreadsInherit(t *testing.T) {
	requireRoot(t)
	if !currentEffectiveCapability(unix.CAP_SETPCAP) {
		t.Skip("CAP_SETPCAP is required to exercise bounding-set drop")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestGatewayPrivilegeDropHelper$", "-test.v=false")
	cmd.Env = append(os.Environ(), "OPENDART_TEST_GATEWAY_DROP=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gateway privilege helper failed: %v\n%s", err, output)
	}
}

func currentEffectiveCapability(capability int) bool {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "CapEff:") {
			continue
		}
		var mask uint64
		if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "CapEff:")), "%x", &mask); err != nil {
			return false
		}
		return mask&(uint64(1)<<capability) != 0
	}
	return false
}

func requireRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("root ownership/setgid assertion requires root test runner")
	}
}
