package gc

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const gcTmpBinPrefix = "fyr-isolate-bin-"

func gcResolveTmpDir(explicit string) (string, error) {
	if tmpDir := strings.TrimSpace(explicit); tmpDir != "" {
		return filepath.Clean(tmpDir), nil
	}
	raw := strings.TrimSpace(os.TempDir())
	if raw == "" {
		return "", errors.New("empty temp dir")
	}
	if _, err := os.Lstat(raw); errors.Is(err, fs.ErrNotExist) {
		return filepath.Clean(raw), nil
	} else if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func gcSweepTmp(ctx context.Context, s *gcRunState) {
	tmpDir, err := gcResolveTmpDir(s.opts.TmpDir)
	if err != nil {
		s.addError("tmp dir: " + err.Error())
		return
	}
	fi, err := os.Lstat(tmpDir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		s.addError("tmp dir: invalid or symlink")
		return
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		s.addError(tmpDir + ": " + err.Error())
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		gcSweepTmpEntry(ctx, s, tmpDir, entry.Name())
	}
}

func gcSweepTmpEntry(ctx context.Context, s *gcRunState, tmpDir, name string) {
	if !strings.HasPrefix(name, gcTmpBinPrefix) {
		return
	}
	full := filepath.Join(tmpDir, name)
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.addError(full + ": " + err.Error())
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return
	}
	if !IsOwnedByCurrentUID(fi) {
		return
	}
	_, merr := os.Lstat(DirMarkerPath(full))
	if errors.Is(merr, fs.ErrNotExist) {
		if b, files, serr := gcDirTreeStats(full); serr == nil {
			s.addUnlabeled(ScopeTmp, full, true, b, files)
		} else {
			s.addError(full + ": " + serr.Error())
		}
		return
	}
	if merr != nil {
		s.addError(full + ": " + merr.Error())
		return
	}
	gcHandleDirMarker(ctx, s, ScopeTmp, tmpDir, name, full, "", Manifest{}, nil)
}
