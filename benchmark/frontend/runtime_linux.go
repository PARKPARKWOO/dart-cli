//go:build linux

package frontend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const runtimeConfigLimit = 64 << 10

func openRuntimeAt(configPath string) (*Client, []string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// These are deliberately the first syscalls. Configuration and arguments
	// are not consumed until same-uid inspection and future privilege gain are
	// disabled on the startup thread.
	if err := HardenProcess(); err != nil {
		return nil, nil, err
	}
	cfg, err := loadRootRuntimeConfig(configPath)
	if err != nil || !validRuntimeConfig(cfg) {
		return nil, nil, errors.New("invalid runtime configuration")
	}
	if err := verifyInitialCredentials(cfg); err != nil {
		return nil, nil, err
	}
	conn, err := dialCloexec(cfg.SocketPath)
	if err != nil {
		return nil, nil, errors.New("gateway unavailable")
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = conn.Close()
		}
	}()
	if err := dropDedicatedGID(cfg); err != nil {
		return nil, nil, err
	}
	client, err := newClient(conn, Config{})
	if err != nil {
		return nil, nil, err
	}
	closeOnError = false
	return client, append([]string(nil), cfg.AllowedOps...), nil
}

func loadRootRuntimeConfig(path string) (runtimeConfig, error) {
	var cfg runtimeConfig
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return cfg, errors.New("invalid config path")
	}
	parentFD, err := openRootDirectoryChain(filepath.Dir(path))
	if err != nil {
		return cfg, err
	}
	defer unix.Close(parentFD)
	var parent unix.Stat_t
	if err := unix.Fstat(parentFD, &parent); err != nil || parent.Mode&unix.S_IFMT != unix.S_IFDIR || parent.Uid != 0 || parent.Gid != 0 || parent.Mode&0o022 != 0 {
		return cfg, errors.New("insecure config directory")
	}
	fd, err := unix.Openat(parentFD, filepath.Base(path), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return cfg, err
	}
	file := os.NewFile(uintptr(fd), "frontend-runtime-config")
	if file == nil {
		_ = unix.Close(fd)
		return cfg, errors.New("invalid config file")
	}
	defer file.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Gid != 0 || st.Mode&0o7777 != 0o444 || st.Nlink != 1 {
		return cfg, errors.New("insecure config file")
	}
	raw, err := io.ReadAll(io.LimitReader(file, runtimeConfigLimit+1))
	if err != nil || len(raw) == 0 || len(raw) > runtimeConfigLimit {
		return cfg, errors.New("invalid config file")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, errors.New("invalid config file")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return cfg, errors.New("invalid config file")
	}
	return cfg, nil
}

func openRootDirectoryChain(path string) (int, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return -1, errors.New("invalid directory chain")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, err
	}
	verify := func(candidate int) error {
		var st unix.Stat_t
		if err := unix.Fstat(candidate, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Gid != 0 || st.Mode&0o022 != 0 {
			return errors.New("insecure config directory chain")
		}
		return nil
	}
	if err := verify(fd); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	for _, component := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if component == "" {
			continue
		}
		next, err := unix.Openat(fd, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
		if err := verify(fd); err != nil {
			_ = unix.Close(fd)
			return -1, err
		}
	}
	return fd, nil
}

func validRuntimeConfig(cfg runtimeConfig) bool {
	if cfg.AgentUID <= 0 || cfg.AgentGID <= 0 || cfg.DedicatedGID <= 0 || cfg.AgentGID == cfg.DedicatedGID || cfg.SocketPath == "" || !filepath.IsAbs(cfg.SocketPath) || filepath.Clean(cfg.SocketPath) != cfg.SocketPath || len(cfg.AllowedOps) == 0 || len(cfg.AllowedOps) > 256 {
		return false
	}
	seen := make(map[string]struct{}, len(cfg.AllowedOps))
	for _, op := range cfg.AllowedOps {
		if op == "" || len(op) > 256 {
			return false
		}
		if _, duplicate := seen[op]; duplicate {
			return false
		}
		seen[op] = struct{}{}
	}
	return true
}

func verifyInitialCredentials(cfg runtimeConfig) error {
	uidReal, uidEffective, uidSaved := unix.Getresuid()
	if uidReal != cfg.AgentUID || uidEffective != cfg.AgentUID || uidSaved != cfg.AgentUID {
		return errors.New("unexpected frontend user credentials")
	}
	real, effective, saved := unix.Getresgid()
	if real != cfg.AgentGID || effective != cfg.DedicatedGID || saved != cfg.DedicatedGID {
		return fmt.Errorf("unexpected frontend group credentials: (%d,%d,%d)", real, effective, saved)
	}
	groups, err := os.Getgroups()
	if err != nil || len(groups) != 0 {
		return errors.New("unable to inspect supplementary groups")
	}
	if err := verifyHardening(); err != nil {
		return err
	}
	return verifyFrontendThreads(cfg, true)
}

func dialCloexec(socketPath string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: DefaultTimeout}
	conn, err := dialer.DialContext(context.Background(), "unix", socketPath)
	if err != nil {
		return nil, err
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("not a Unix connection")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	cloexec := false
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
		controlErr = err
		cloexec = flags&unix.FD_CLOEXEC != 0
	}); err != nil || controlErr != nil || !cloexec {
		_ = conn.Close()
		return nil, errors.New("gateway descriptor is not close-on-exec")
	}
	return conn, nil
}

func dropDedicatedGID(cfg runtimeConfig) error {
	if err := syscall.Setresgid(cfg.AgentGID, cfg.AgentGID, cfg.AgentGID); err != nil {
		return errors.New("unable to discard dedicated gid")
	}
	real, effective, saved := unix.Getresgid()
	if real != cfg.AgentGID || effective != cfg.AgentGID || saved != cfg.AgentGID {
		return errors.New("dedicated gid was not discarded")
	}
	groups, err := os.Getgroups()
	if err != nil || len(groups) != 0 {
		return errors.New("unable to inspect supplementary groups")
	}
	// Linux can reset dumpability on a credential transition. Reassert both
	// hardening invariants after the irreversible all-thread gid drop.
	if err := HardenProcess(); err != nil {
		return errors.New("unable to reassert frontend hardening")
	}
	if err := verifyHardening(); err != nil {
		return err
	}
	return verifyFrontendThreads(cfg, false)
}

func verifyHardening() error {
	dumpable, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil || dumpable != 0 {
		return errors.New("frontend remains dumpable")
	}
	nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || nnp != 1 {
		return errors.New("no_new_privs was not set")
	}
	return nil
}

func verifyFrontendThreads(cfg runtimeConfig, initial bool) error {
	entries, err := os.ReadDir("/proc/self/task")
	if err != nil || len(entries) == 0 {
		return errors.New("unable to inspect frontend threads")
	}
	wantUID := strconv.Itoa(cfg.AgentUID)
	wantAgentGID := strconv.Itoa(cfg.AgentGID)
	wantDedicatedGID := strconv.Itoa(cfg.DedicatedGID)
	checked := 0
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join("/proc/self/task", entry.Name(), "status"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return errors.New("unable to inspect frontend thread")
		}
		checked++
		values := parseThreadStatus(string(raw))
		if len(values["Uid"]) != 4 || len(values["Gid"]) != 4 || len(values["Groups"]) != 0 || len(values["NoNewPrivs"]) != 1 || values["NoNewPrivs"][0] != "1" {
			return errors.New("frontend thread retained identity privilege")
		}
		for _, value := range values["Uid"] {
			if value != wantUID {
				return errors.New("frontend thread retained user privilege")
			}
		}
		wantGID := []string{wantAgentGID, wantAgentGID, wantAgentGID, wantAgentGID}
		if initial {
			wantGID = []string{wantAgentGID, wantDedicatedGID, wantDedicatedGID, wantDedicatedGID}
		}
		for i, value := range values["Gid"] {
			if value != wantGID[i] {
				return errors.New("frontend thread retained group privilege")
			}
		}
		for _, name := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
			if len(values[name]) != 1 || values[name][0] != "0000000000000000" {
				return errors.New("frontend thread retained capability")
			}
		}
	}
	if checked == 0 {
		return errors.New("unable to inspect frontend threads")
	}
	return nil
}

func parseThreadStatus(status string) map[string][]string {
	values := make(map[string][]string)
	for _, line := range strings.Split(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			values[strings.TrimSuffix(fields[0], ":")] = fields[1:]
		}
	}
	return values
}
