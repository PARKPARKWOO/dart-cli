//go:build linux

package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"debug/elf"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

type expectedExecutable struct {
	file   *os.File
	dev    uint64
	ino    uint64
	gid    uint32
	size   int64
	digest [sha256.Size]byte
}

func (e *expectedExecutable) Close() {
	if e != nil && e.file != nil {
		_ = e.file.Close()
	}
}

type backendAssets struct {
	capability *os.File
	capDev     uint64
	capIno     uint64
	capUID     uint32
	capGID     uint32
	capSize    int64
	capDigest  [sha256.Size]byte
}

func validateBackendAssets(cfg Config) (*backendAssets, error) {
	if err := validateRootMountParent(filepath.Dir(cfg.BackendSocket)); err != nil {
		return nil, err
	}
	if filepath.Dir(cfg.BackendCapabilityFile) != filepath.Dir(cfg.BackendSocket) {
		if err := validateRootMountParent(filepath.Dir(cfg.BackendCapabilityFile)); err != nil {
			return nil, err
		}
	}
	if err := validateBackendAsset(cfg.BackendSocket, unix.S_IFSOCK, cfg.BackendUID, cfg.BackendGID, cfg.BackendSocketDev, cfg.BackendSocketIno); err != nil {
		return nil, err
	}
	if err := validateBackendAsset(cfg.BackendCapabilityFile, unix.S_IFREG, cfg.BackendUID, cfg.BackendGID, cfg.BackendCapabilityDev, cfg.BackendCapabilityIno); err != nil {
		return nil, err
	}
	fd, err := unix.Open(cfg.BackendCapabilityFile, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("invalid backend capability")
	}
	file := os.NewFile(uintptr(fd), "pinned-backend-capability")
	if file == nil {
		_ = unix.Close(fd)
		return nil, errors.New("invalid backend capability")
	}
	var capStat unix.Stat_t
	if err := unix.Fstat(fd, &capStat); err != nil || capStat.Size < 0 {
		_ = file.Close()
		return nil, errors.New("invalid backend capability")
	}
	digest, err := hashOpenFile(file, capStat.Size)
	if err != nil {
		_ = file.Close()
		return nil, errors.New("invalid backend capability")
	}
	assets := &backendAssets{
		capability: file, capDev: cfg.BackendCapabilityDev, capIno: cfg.BackendCapabilityIno,
		capUID: uint32(cfg.BackendUID), capGID: uint32(cfg.BackendGID), capSize: capStat.Size, capDigest: digest,
	}
	if err := assets.Revalidate(); err != nil {
		assets.Close()
		return nil, err
	}
	return assets, nil
}

func (a *backendAssets) Close() {
	if a != nil && a.capability != nil {
		_ = a.capability.Close()
	}
}

func (a *backendAssets) Revalidate() error {
	if a == nil || a.capability == nil {
		return errors.New("invalid backend assets")
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(a.capability.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != a.capUID || st.Gid != a.capGID || st.Mode&0o777 != 0o600 || uint64(st.Dev) != a.capDev || st.Ino != a.capIno || st.Size != a.capSize {
		return errors.New("backend capability changed")
	}
	digest, err := hashOpenFile(a.capability, a.capSize)
	if err != nil || subtle.ConstantTimeCompare(digest[:], a.capDigest[:]) != 1 {
		return errors.New("backend capability changed")
	}
	return nil
}

func validateRootMountParent(path string) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("invalid backend mount directory")
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Gid != 0 || st.Mode&0o777 != 0o700 {
		return errors.New("invalid backend mount directory")
	}
	return nil
}

func validateBackendAsset(path string, kind uint32, uid, gid int, dev, ino uint64) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path || dev == 0 || ino == 0 {
		return errors.New("invalid backend asset")
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&unix.S_IFMT != kind || st.Uid != uint32(uid) || st.Gid != uint32(gid) || st.Mode&0o777 != 0o600 || uint64(st.Dev) != dev || st.Ino != ino {
		return errors.New("invalid backend asset")
	}
	return nil
}

func loadExpectedExecutable(path, digestHex string, dedicatedGID int) (*expectedExecutable, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path || dedicatedGID <= 0 || uint64(dedicatedGID) > uint64(^uint32(0)) || len(digestHex) != sha256.Size*2 || digestHex != strings.ToLower(digestHex) {
		return nil, errors.New("invalid executable identity")
	}
	want, err := hex.DecodeString(digestHex)
	if err != nil {
		return nil, errors.New("invalid executable identity")
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("invalid executable identity")
	}
	file := os.NewFile(uintptr(fd), "frontend-executable")
	if file == nil {
		_ = unix.Close(fd)
		return nil, errors.New("invalid executable identity")
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = file.Close()
		}
	}()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || !secureExecutableStat(&st, uint32(dedicatedGID)) || hasFileCapabilities(fd) || !isStaticELF(file) {
		return nil, errors.New("invalid executable identity")
	}
	digest, err := hashOpenFile(file, st.Size)
	if err != nil || subtle.ConstantTimeCompare(digest[:], want) != 1 {
		return nil, errors.New("invalid executable identity")
	}
	closeOnError = false
	return &expectedExecutable{file: file, dev: uint64(st.Dev), ino: st.Ino, gid: uint32(dedicatedGID), size: st.Size, digest: digest}, nil
}

func secureExecutableStat(st *unix.Stat_t, dedicatedGID uint32) bool {
	if st == nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != 0 || st.Gid != dedicatedGID || st.Nlink != 1 {
		return false
	}
	return st.Mode&0o7777 == unix.S_ISGID|0o755
}

func hasFileCapabilities(fd int) bool {
	_, err := unix.Fgetxattr(fd, "security.capability", nil)
	return err == nil || (!errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.EOPNOTSUPP))
}

func isStaticELF(file *os.File) bool {
	image, err := elf.NewFile(file)
	if err != nil {
		return false
	}
	defer image.Close()
	for _, program := range image.Progs {
		if program.Type == elf.PT_INTERP || program.Type == elf.PT_DYNAMIC {
			return false
		}
	}
	return true
}

func hashOpenFile(file *os.File, size int64) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	if file == nil || size < 0 {
		return zero, errors.New("invalid pinned file")
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(file, 0, size)); err != nil {
		return zero, err
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

func (e *expectedExecutable) Revalidate() error {
	if e == nil || e.file == nil {
		return errors.New("frontend executable changed")
	}
	var pinned unix.Stat_t
	if err := unix.Fstat(int(e.file.Fd()), &pinned); err != nil || uint64(pinned.Dev) != e.dev || pinned.Ino != e.ino || pinned.Size != e.size || !secureExecutableStat(&pinned, e.gid) || hasFileCapabilities(int(e.file.Fd())) || !isStaticELF(e.file) {
		return errors.New("frontend executable changed")
	}
	digest, err := hashOpenFile(e.file, e.size)
	if err != nil || subtle.ConstantTimeCompare(digest[:], e.digest[:]) != 1 {
		return errors.New("frontend executable changed")
	}
	return nil
}

func authenticatePeer(conn net.Conn, expected *expectedExecutable, wantUID, dedicatedGID int) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok || expected == nil || wantUID <= 0 || dedicatedGID <= 0 {
		return errors.New("peer rejected")
	}
	if err := expected.Revalidate(); err != nil {
		return errors.New("peer rejected")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return errors.New("peer rejected")
	}
	var cred *unix.Ucred
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		cred, controlErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || controlErr != nil || cred == nil || cred.Pid <= 0 || cred.Uid != uint32(wantUID) || cred.Gid != uint32(dedicatedGID) {
		return errors.New("peer rejected")
	}
	return nil
}

func dropGatewayPrivileges(uid, gid int) error {
	if os.Geteuid() != 0 || uid <= 0 || gid <= 0 {
		return errors.New("invalid gateway privilege transition")
	}
	if err := allThreadsPrctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil {
		return errors.New("unable to clear ambient capabilities")
	}
	// The kernel rejects capability numbers above cap_last_cap with EINVAL.
	// Drop every supported bit while CAP_SETPCAP is still effective.
	for capability := 0; capability < 64; capability++ {
		err := allThreadsPrctl(unix.PR_CAPBSET_DROP, uintptr(capability), 0, 0, 0)
		if err != nil && !errors.Is(err, unix.EINVAL) {
			return errors.New("unable to clear capability bounding set")
		}
	}
	if err := syscall.Setgroups([]int{}); err != nil {
		return errors.New("unable to clear supplementary groups")
	}
	if err := syscall.Setresgid(gid, gid, gid); err != nil {
		return errors.New("unable to drop gateway gid")
	}
	if err := syscall.Setresuid(uid, uid, uid); err != nil {
		return errors.New("unable to drop gateway uid")
	}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	data := [2]unix.CapUserData{}
	_, _, errno := syscall.AllThreadsSyscall6(
		syscall.SYS_CAPSET,
		uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&data[0])), 0, 0, 0, 0,
	)
	runtime.KeepAlive(header)
	runtime.KeepAlive(data)
	if errno != 0 {
		return errors.New("unable to clear gateway capability sets")
	}
	if err := allThreadsPrctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return errors.New("unable to disable gateway dumpability")
	}
	if err := allThreadsPrctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return errors.New("unable to set gateway no_new_privs")
	}
	if err := verifyGatewayPrivileges(uid, gid); err != nil {
		return err
	}
	return nil
}

func allThreadsPrctl(option int, arg2, arg3, arg4, arg5 uintptr) error {
	_, _, errno := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, uintptr(option), arg2, arg3, arg4, arg5, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func verifyGatewayPrivileges(uid, gid int) error {
	dumpable, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil || dumpable != 0 {
		return errors.New("gateway remains dumpable")
	}
	if real, effective, saved := unix.Getresuid(); real != uid || effective != uid || saved != uid {
		return errors.New("gateway uid was not discarded")
	}
	if real, effective, saved := unix.Getresgid(); real != gid || effective != gid || saved != gid {
		return errors.New("gateway gid was not discarded")
	}
	groups, err := os.Getgroups()
	if err != nil || len(groups) != 0 {
		return errors.New("gateway supplementary groups remain")
	}
	entries, err := os.ReadDir("/proc/self/task")
	if err != nil || len(entries) == 0 {
		return errors.New("unable to inspect gateway threads")
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc/self/task", entry.Name(), "status"))
		if err != nil || !secureGatewayThreadStatus(string(raw), uid, gid) {
			return errors.New("gateway thread retained privilege")
		}
	}
	return nil
}

func secureGatewayThreadStatus(status string, uid, gid int) bool {
	values := make(map[string][]string)
	for _, line := range strings.Split(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			values[strings.TrimSuffix(fields[0], ":")] = fields[1:]
		}
	}
	wantUID, wantGID := strconv.Itoa(uid), strconv.Itoa(gid)
	if len(values["Uid"]) != 4 || len(values["Gid"]) != 4 || len(values["Groups"]) != 0 || len(values["NoNewPrivs"]) != 1 || values["NoNewPrivs"][0] != "1" {
		return false
	}
	for _, value := range values["Uid"] {
		if value != wantUID {
			return false
		}
	}
	for _, value := range values["Gid"] {
		if value != wantGID {
			return false
		}
	}
	for _, name := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
		if len(values[name]) != 1 || values[name][0] != "0000000000000000" {
			return false
		}
	}
	return true
}

func listenFrontendSocket(socketPath string, frontendGID int) (net.Listener, os.FileInfo, error) {
	if os.Geteuid() != 0 || socketPath == "" || !filepath.IsAbs(socketPath) || frontendGID < 0 {
		return nil, nil, errors.New("invalid frontend socket configuration")
	}
	parent := filepath.Dir(socketPath)
	var parentStat unix.Stat_t
	if err := unix.Lstat(parent, &parentStat); err != nil || parentStat.Mode&unix.S_IFMT != unix.S_IFDIR || parentStat.Uid != 0 || parentStat.Gid != uint32(frontendGID) {
		return nil, nil, errors.New("invalid frontend socket directory")
	}
	if parentStat.Mode&0o777 != 0o710 {
		return nil, nil, errors.New("invalid frontend socket directory")
	}
	if _, err := os.Lstat(socketPath); !os.IsNotExist(err) {
		return nil, nil, errors.New("frontend socket already exists")
	}
	oldMask := syscall.Umask(0o077)
	listener, err := net.Listen("unix", socketPath)
	syscall.Umask(oldMask)
	if err != nil {
		return nil, nil, errors.New("unable to listen on frontend socket")
	}
	cleanup := func() {
		listener.Close()
		_ = os.Remove(socketPath)
	}
	if err := os.Chown(socketPath, 0, frontendGID); err != nil {
		cleanup()
		return nil, nil, errors.New("unable to secure frontend socket")
	}
	if err := os.Chmod(socketPath, 0o660); err != nil {
		cleanup()
		return nil, nil, errors.New("unable to secure frontend socket")
	}
	owned, err := os.Lstat(socketPath)
	if err != nil || owned.Mode()&os.ModeSocket == 0 || owned.Mode().Perm() != 0o660 {
		cleanup()
		return nil, nil, errors.New("unable to verify frontend socket")
	}
	return listener, owned, nil
}
