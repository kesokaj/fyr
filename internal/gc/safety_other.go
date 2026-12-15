//go:build !unix

package gc

import (
	"fmt"
	"os"
)

func gcOpenOrCreateRegular(path string, flags int) (*os.File, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", path)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(path, flags|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return f, nil
}

func gcFlockNonBlock(_ *os.File) (bool, error) { return false, nil }
func gcFlockBlocking(_ *os.File) error         { return nil }
func gcFlockUnlock(_ *os.File) error           { return nil }

func gcProbeFileLockHeld(path string) bool {
	info, err := os.Lstat(path)
	return err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()
}

// OwnerPIDAlive falls back to self-PID equality on non-Unix platforms.
func OwnerPIDAlive(pid int) bool {
	return pid > 0 && pid == os.Getpid()
}

// IsOwnedByCurrentUID reports whether info is non-nil on non-Unix platforms without UIDs.
func IsOwnedByCurrentUID(info os.FileInfo) bool {
	return info != nil
}
