//go:build !unix

package models

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/kesokaj/fyr/internal/trail"
)

func policyOpenRegularInRoot(root *os.Root, name, fullPath string) (*os.File, error) {
	st, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", trail.ErrStampSymlink, fullPath)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, fullPath)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, fullPath)
	}
	return f, nil
}

func policyAcquireLock(_ *os.Root) (func(), error) {
	return func() {}, nil
}
