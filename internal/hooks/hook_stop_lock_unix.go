//go:build unix

package hooks

import (
	"errors"
	"os"
	"syscall"
)

// verifyLockOpenFlags opens verify.lock read-only without following symlinks
// or blocking on a FIFO swapped in at the path.
const verifyLockOpenFlags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func verifyLockFlockHeld(f *os.File) bool {
	if f == nil {
		return false
	}
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return false
	}
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}

func verifyLockSignalOwnedAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}
