//go:build unix

package gc

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

func gcOpenOrCreateRegular(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return f, nil
}

func gcFlockNonBlock(f *os.File) (bool, error) {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

func gcFlockBlocking(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

func gcFlockUnlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func gcProbeFileLockHeld(path string) bool {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return true
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// OwnerPIDAlive reports whether pid (> 0) currently exists in the process table.
func OwnerPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// IsOwnedByCurrentUID reports whether info belongs to the caller's effective UID.
// Fails closed (false) if info is nil or lacks Unix stat metadata.
func IsOwnedByCurrentUID(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return false
	}
	return int(st.Uid) == os.Geteuid()
}

func gcChtimesAdoptedRoot(r *os.Root, _ string, markerLstat os.FileInfo, ts time.Time) error {
	mf, err := r.OpenFile(DirMarkerFile, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer mf.Close()
	mInfo, err := mf.Stat()
	if err != nil || !mInfo.Mode().IsRegular() || !os.SameFile(markerLstat, mInfo) {
		return fmt.Errorf("%s changed or is not a regular file", DirMarkerFile)
	}
	if err := gcFutimesFile(mf, ts); err != nil {
		return err
	}
	df, err := r.Open(".")
	if err != nil {
		return err
	}
	defer df.Close()
	dInfo, err := df.Stat()
	if err != nil || !dInfo.IsDir() {
		return fmt.Errorf("adopted directory changed")
	}
	return gcFutimesFile(df, ts)
}

func gcFutimesFile(f *os.File, ts time.Time) error {
	tv := syscall.NsecToTimeval(ts.UnixNano())
	return syscall.Futimes(int(f.Fd()), []syscall.Timeval{tv, tv})
}
