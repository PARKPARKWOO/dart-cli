//go:build linux

package frontend

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// HardenProcess prevents same-uid ptrace/proc-memory access to the agent-side
// frontend and forbids privilege gain before it opens the gateway connection.
func HardenProcess() error {
	for _, setting := range [][2]uintptr{
		{unix.PR_SET_DUMPABLE, 0},
		{unix.PR_SET_NO_NEW_PRIVS, 1},
	} {
		_, _, errno := syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, setting[0], setting[1], 0, 0, 0, 0)
		if errno != 0 {
			return errno
		}
	}
	return nil
}
