//go:build unix

package models

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"github.com/kesokaj/fyr/internal/trail"
)

func policyOpenRegularInRoot(root *os.Root, name, fullPath string) (*os.File, error) {
	if st, err := root.Lstat(name); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s", trail.ErrStampSymlink, fullPath)
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, fullPath)
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	} else {
		return nil, err
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: %s", trail.ErrStampSymlink, fullPath)
		}
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, fullPath)
	}
	return f, nil
}

func policyAcquireLock(root *os.Root) (func(), error) {
	f, err := root.OpenFile(".models-policy.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("policy lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("policy flock: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
