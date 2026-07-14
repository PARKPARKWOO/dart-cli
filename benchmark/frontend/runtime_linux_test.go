//go:build linux

package frontend

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
	"golang.org/x/sys/unix"
)

const (
	frontendTestAgentUID     = 65532
	frontendTestAgentGID     = 65532
	frontendTestDedicatedGID = 65531
)

func TestFrontendBootstrapHelper(t *testing.T) {
	if os.Getenv("OPENDART_TEST_FRONTEND_BOOTSTRAP") != "1" {
		return
	}
	client, ops, err := openRuntimeAt(os.Getenv("OPENDART_TEST_FRONTEND_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if len(ops) != 1 || ops[0] != "corp.find" {
		t.Fatalf("allowed ops=%v", ops)
	}
	assertDroppedFrontendCredentials(t)
	forceNewThreadsAndVerifyNNP(t)
	result, err := client.Invoke(context.Background(), "corp.find", map[string]any{"query": "test"})
	if err != nil {
		t.Fatal(err)
	}
	object, ok := result.(map[string]any)
	if !ok || object["retained"] != true {
		t.Fatalf("result=%#v", result)
	}
}

func TestFrontendNNPExecHelper(t *testing.T) {
	if os.Getenv("OPENDART_TEST_FRONTEND_NNP_WRAPPER") != "1" {
		return
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	env := append([]string(nil), os.Environ()...)
	env = append(env, "OPENDART_TEST_FRONTEND_NNP_WRAPPER=0", "OPENDART_TEST_FRONTEND_BOOTSTRAP=1")
	if err := syscall.Exec(os.Getenv("OPENDART_TEST_FRONTEND_OFFICIAL"), []string{
		os.Getenv("OPENDART_TEST_FRONTEND_OFFICIAL"), "-test.run=^TestFrontendBootstrapHelper$", "-test.v=false",
	}, env); err != nil {
		t.Fatal(err)
	}
}

func TestFrontendSecureLaunchHelper(t *testing.T) {
	if os.Getenv("OPENDART_TEST_FRONTEND_LAUNCHER") != "1" {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for capability := 0; capability < 64; capability++ {
		err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(capability), 0, 0, 0)
		if err != nil && !errors.Is(err, unix.EINVAL) {
			t.Fatal(err)
		}
	}
	if err := syscall.Setgroups([]int{}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setresgid(frontendTestAgentGID, frontendTestAgentGID, frontendTestAgentGID); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setresuid(frontendTestAgentUID, frontendTestAgentUID, frontendTestAgentUID); err != nil {
		t.Fatal(err)
	}
	official := os.Getenv("OPENDART_TEST_FRONTEND_OFFICIAL")
	env := append([]string(nil), os.Environ()...)
	env = append(env, "OPENDART_TEST_FRONTEND_LAUNCHER=0", "OPENDART_TEST_FRONTEND_BOOTSTRAP=1")
	if err := syscall.Exec(official, []string{official, "-test.run=^TestFrontendBootstrapHelper$", "-test.v=false"}, env); err != nil {
		t.Fatal(err)
	}
}

func TestRawSocketConnectHelper(t *testing.T) {
	if os.Getenv("OPENDART_TEST_RAW_SOCKET") != "1" {
		return
	}
	conn, err := net.DialTimeout("unix", os.Getenv("OPENDART_TEST_FRONTEND_SOCKET"), 250*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatal("raw agent connected without the dedicated effective gid")
	}
}

func TestSetgidBootstrapRetainsOnlyCloexecConnectionAndDropsGID(t *testing.T) {
	requireFrontendRoot(t)
	fixture := newFrontendFixture(t)
	defer fixture.Close()

	peerCred := make(chan *unix.Ucred, 1)
	serverErr := make(chan error, 1)
	go serveFrontendTestConnection(fixture.listener, peerCred, serverErr)

	cmd := fixture.secureCommand()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("setgid frontend failed: %v\n%s", err, output)
	}
	cred := <-peerCred
	if cred.Uid != frontendTestAgentUID || cred.Gid != frontendTestDedicatedGID {
		t.Fatalf("connect credentials uid=%d gid=%d", cred.Uid, cred.Gid)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
}

func TestPreexistingNNPSuppressesSetgidAndFrontendFailsClosed(t *testing.T) {
	requireFrontendRoot(t)
	fixture := newFrontendFixture(t)
	defer fixture.Close()
	rawWrapper := filepath.Join(fixture.root, "nnp-wrapper")
	body, err := os.ReadFile(fixture.official)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawWrapper, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(rawWrapper, 0, 0); err != nil {
		t.Fatal(err)
	}
	cmd := fixture.command(rawWrapper, "TestFrontendNNPExecHelper")
	cmd.Env = append(cmd.Env,
		"OPENDART_TEST_FRONTEND_NNP_WRAPPER=1",
		"OPENDART_TEST_FRONTEND_OFFICIAL="+fixture.official,
	)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("frontend unexpectedly accepted NNP-suppressed setgid\n%s", output)
	}
	_ = fixture.listener.(*net.UnixListener).SetDeadline(time.Now().Add(150 * time.Millisecond))
	if conn, err := fixture.listener.Accept(); err == nil {
		_ = conn.Close()
		t.Fatal("NNP-suppressed frontend reached gateway")
	}
}

func TestRawAgentCannotTraverseOrConnectGatewaySocket(t *testing.T) {
	requireFrontendRoot(t)
	fixture := newFrontendFixture(t)
	defer fixture.Close()
	body, err := os.ReadFile(fixture.official)
	if err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(fixture.root, "raw-agent")
	if err := os.WriteFile(raw, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(raw, 0, 0); err != nil {
		t.Fatal(err)
	}
	cmd := fixture.command(raw, "TestRawSocketConnectHelper")
	cmd.Env = append(cmd.Env,
		"OPENDART_TEST_RAW_SOCKET=1",
		"OPENDART_TEST_FRONTEND_SOCKET="+fixture.listener.Addr().String(),
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("raw socket denial helper failed: %v\n%s", err, output)
	}
}

type frontendFixture struct {
	root       string
	official   string
	launcher   string
	configPath string
	listener   net.Listener
}

func newFrontendFixture(t *testing.T) *frontendFixture {
	t.Helper()
	root, err := os.MkdirTemp("/run", "opendart-frontend-test-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	socketDir := filepath.Join(root, "gateway")
	if err := os.Mkdir(socketDir, 0o710); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(socketDir, 0, frontendTestDedicatedGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketDir, 0o710); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(socketDir, "frontend.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(socketPath, 0, frontendTestDedicatedGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketPath, 0o660); err != nil {
		t.Fatal(err)
	}

	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	official := filepath.Join(root, "official-frontend")
	if err := os.WriteFile(official, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(official, 0, frontendTestDedicatedGID); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(official, os.ModeSetgid|0o755); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "frontend-launcher")
	if err := os.WriteFile(launcher, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(launcher, 0, 0); err != nil {
		t.Fatal(err)
	}

	configPath := filepath.Join(root, "frontend.json")
	config := runtimeConfig{
		SocketPath: socketPath, AllowedOps: []string{"corp.find"},
		AgentUID: frontendTestAgentUID, AgentGID: frontendTestAgentGID, DedicatedGID: frontendTestDedicatedGID,
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, raw, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(configPath, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(configPath, 0o444); err != nil {
		t.Fatal(err)
	}
	return &frontendFixture{root: root, official: official, launcher: launcher, configPath: configPath, listener: listener}
}

func (f *frontendFixture) command(executable, testName string) *exec.Cmd {
	cmd := exec.Command(executable, "-test.run=^"+testName+"$", "-test.v=false")
	cmd.Env = append(os.Environ(), "OPENDART_TEST_FRONTEND_CONFIG="+f.configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{
		Uid: frontendTestAgentUID, Gid: frontendTestAgentGID, Groups: []uint32{},
	}}
	return cmd
}

func (f *frontendFixture) secureCommand() *exec.Cmd {
	cmd := exec.Command(f.launcher, "-test.run=^TestFrontendSecureLaunchHelper$", "-test.v=false")
	cmd.Env = append(os.Environ(),
		"OPENDART_TEST_FRONTEND_LAUNCHER=1",
		"OPENDART_TEST_FRONTEND_OFFICIAL="+f.official,
		"OPENDART_TEST_FRONTEND_CONFIG="+f.configPath,
	)
	return cmd
}

func (f *frontendFixture) Close() {
	_ = f.listener.Close()
	_ = os.RemoveAll(f.root)
}

func serveFrontendTestConnection(listener net.Listener, peerCred chan<- *unix.Ucred, result chan<- error) {
	conn, err := listener.Accept()
	if err != nil {
		result <- err
		return
	}
	defer conn.Close()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		result <- fmt.Errorf("not a Unix connection")
		return
	}
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		result <- err
		return
	}
	var cred *unix.Ucred
	var controlErr error
	if err := rawConn.Control(func(fd uintptr) {
		cred, controlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || controlErr != nil {
		result <- fmt.Errorf("peer credentials unavailable")
		return
	}
	peerCred <- cred
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		result <- err
		return
	}
	var request protocol.FrontendRequest
	if err := json.Unmarshal(line, &request); err != nil {
		result <- err
		return
	}
	response, _ := json.Marshal(protocol.Response{ID: request.ID, OK: true, Result: json.RawMessage(`{"retained":true}`)})
	response = append(response, '\n')
	_, err = conn.Write(response)
	result <- err
}

func assertDroppedFrontendCredentials(t *testing.T) {
	t.Helper()
	if os.Getuid() != frontendTestAgentUID || os.Geteuid() != frontendTestAgentUID {
		t.Fatalf("uid=%d euid=%d", os.Getuid(), os.Geteuid())
	}
	real, effective, saved := unix.Getresgid()
	if real != frontendTestAgentGID || effective != frontendTestAgentGID || saved != frontendTestAgentGID {
		t.Fatalf("resgid=(%d,%d,%d)", real, effective, saved)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		if group == frontendTestDedicatedGID {
			t.Fatalf("dedicated gid remained supplementary: %v", groups)
		}
	}
	if err := verifyHardening(); err != nil {
		t.Fatal(err)
	}
}

func forceNewThreadsAndVerifyNNP(t *testing.T) {
	t.Helper()
	const count = 8
	ready := make(chan struct{}, count)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready <- struct{}{}
			<-release
		}()
	}
	for i := 0; i < count; i++ {
		<-ready
	}
	entries, err := os.ReadDir("/proc/self/task")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join("/proc/self/task", entry.Name(), "status"))
		if err != nil {
			t.Fatal(err)
		}
		values := parseThreadStatus(string(raw))
		wantUID, wantGID := fmt.Sprint(frontendTestAgentUID), fmt.Sprint(frontendTestAgentGID)
		if len(values["Uid"]) != 4 || len(values["Gid"]) != 4 || len(values["Groups"]) != 0 || len(values["NoNewPrivs"]) != 1 || values["NoNewPrivs"][0] != "1" {
			t.Fatalf("thread %s identity/hardening fields=%v", entry.Name(), values)
		}
		for _, value := range values["Uid"] {
			if value != wantUID {
				t.Fatalf("thread %s uid=%v", entry.Name(), values["Uid"])
			}
		}
		for _, value := range values["Gid"] {
			if value != wantGID {
				t.Fatalf("thread %s gid=%v", entry.Name(), values["Gid"])
			}
		}
		for _, name := range []string{"CapInh", "CapPrm", "CapEff", "CapAmb"} {
			if len(values[name]) != 1 || values[name][0] != "0000000000000000" {
				t.Fatalf("thread %s %s=%v", entry.Name(), name, values[name])
			}
		}
		if len(values["CapBnd"]) != 1 || values["CapBnd"][0] != "0000000000000000" {
			t.Fatalf("thread %s CapBnd=%v", entry.Name(), values["CapBnd"])
		}
	}
	close(release)
	wg.Wait()
}

func requireFrontendRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("root/setgid integration test")
	}
}
