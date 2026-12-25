package gc

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
)

const (
	gcTmpBinPrefix    = "fyr-isolate-bin-"
	gcSandboxMaxDepth = 3
	gcDevEvalPrefix   = "fyr-eval"
)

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
	gcHandleDirMarker(ctx, s, ScopeTmp, tmpDir, full, name, Manifest{}, nil)
}

func gcSweepSandbox(ctx context.Context, s *gcRunState) {
	if strings.TrimSpace(s.opts.Home) == "" {
		return
	}
	if err := gcCheckStateDirsIfExist(s.opts.Home); err != nil {
		s.addError(err.Error())
		return
	}
	sandboxRoot := filepath.Join(s.opts.Home, harness.StateDir, "sandbox")
	fi, err := os.Lstat(sandboxRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.addError(sandboxRoot + ": " + err.Error())
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		s.addError(sandboxRoot + ": symlink or non-directory sandbox root")
		return
	}
	gcSweepSandboxChildren(ctx, s, sandboxRoot, sandboxRoot, "", 0)
}

func gcSweepSandboxChildren(ctx context.Context, s *gcRunState, sandboxRoot, dir, relDir string, depth int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		full := filepath.Join(dir, entry.Name())
		fi, lerr := os.Lstat(full)
		if errors.Is(lerr, fs.ErrNotExist) {
			continue
		}
		if lerr != nil {
			s.addError(full + ": " + lerr.Error())
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !fi.IsDir() {
			if fi.Mode().IsRegular() {
				s.addUnlabeled(ScopeEval, full, false, fi.Size(), 1)
			}
			continue
		}
		gcSweepSandboxDir(ctx, s, sandboxRoot, full, gcJoinRel(relDir, entry.Name()), depth+1)
	}
}

func gcSweepSandboxDir(ctx context.Context, s *gcRunState, sandboxRoot, dir, relDir string, depth int) {
	_, merr := os.Lstat(DirMarkerPath(dir))
	if merr == nil {
		before := s.rep.DeletedDirs
		gcHandleDirMarker(ctx, s, ScopeEval, sandboxRoot, dir, relDir, Manifest{}, nil)
		if !s.opts.DryRun && s.rep.DeletedDirs > before {
			gcPruneEmptySandboxAncestors(sandboxRoot, relDir)
		}
		return
	}
	if !errors.Is(merr, fs.ErrNotExist) {
		s.addError(dir + ": " + merr.Error())
		return
	}
	if depth < gcSandboxMaxDepth && gcSandboxHasLabeledDescendant(dir, gcSandboxMaxDepth-depth) {
		gcSweepSandboxChildren(ctx, s, sandboxRoot, dir, relDir, depth)
		return
	}
	b, files, err := gcDirTreeStats(dir)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return
	}
	s.addUnlabeled(ScopeEval, dir, true, b, files)
}

func gcSandboxHasLabeledDescendant(dir string, remainingDepth int) bool {
	if remainingDepth <= 0 {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		fi, err := os.Lstat(child)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		if _, merr := os.Lstat(DirMarkerPath(child)); merr == nil {
			return true
		}
		if gcSandboxHasLabeledDescendant(child, remainingDepth-1) {
			return true
		}
	}
	return false
}

func gcPruneEmptySandboxAncestors(sandboxRoot, relDir string) {
	segs, err := gcSplitLocalRel(relDir)
	if err != nil || len(segs) < 2 {
		return
	}
	for i := len(segs) - 1; i >= 1; i-- {
		parent, err := gcOpenAncestorRoot(sandboxRoot, segs[:i-1])
		if err != nil {
			return
		}
		target := segs[i-1]
		fi, lerr := parent.Lstat(target)
		if lerr != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			_ = parent.Close()
			return
		}
		rerr := parent.Remove(target)
		_ = parent.Close()
		if rerr != nil {
			return
		}
	}
}

func gcRecordUnlabeledDevEvalHomes(s *gcRunState) {
	if strings.TrimSpace(s.opts.Home) == "" {
		return
	}
	if err := gcCheckStateDirsIfExist(s.opts.Home); err != nil {
		return
	}
	devDir := filepath.Join(s.opts.Home, harness.StateDir, "dev")
	fi, err := os.Lstat(devDir)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return
	}
	entries, err := os.ReadDir(devDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), gcDevEvalPrefix) {
			continue
		}
		child := filepath.Join(devDir, entry.Name())
		cfi, cerr := os.Lstat(child)
		if cerr != nil || cfi.Mode()&os.ModeSymlink != 0 || !cfi.IsDir() {
			continue
		}
		gcInspectDevEvalHome(s, child)
	}
}

func gcInspectDevEvalHome(s *gcRunState, child string) {
	if err := gcCheckStateDirsIfExist(child); err != nil {
		return
	}
	if _, merr := os.Lstat(DirMarkerPath(child)); merr == nil || !errors.Is(merr, fs.ErrNotExist) {
		return
	}
	evalRoot := filepath.Join(child, harness.StateDir, "eval")
	efi, eerr := os.Lstat(evalRoot)
	if errors.Is(eerr, fs.ErrNotExist) {
		b, files, serr := gcDirTreeStats(child)
		if serr != nil {
			s.addError(child + ": " + serr.Error())
			return
		}
		s.addUnlabeled(ScopeEval, child, true, b, files)
		return
	}
	if eerr != nil || efi.Mode()&os.ModeSymlink != 0 || !efi.IsDir() {
		return
	}
	gcRecordUnlabeledDevEvalSubdirs(s, child)
}

func gcRecordUnlabeledDevEvalSubdirs(s *gcRunState, child string) {
	stateTop := strings.Split(filepath.ToSlash(harness.StateDir), "/")[0]
	entries, err := os.ReadDir(child)
	if err != nil {
		s.addError(child + ": " + err.Error())
		return
	}
	for _, entry := range entries {
		if entry.Name() == stateTop {
			continue
		}
		sub := filepath.Join(child, entry.Name())
		fi, lerr := os.Lstat(sub)
		if lerr != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		if _, merr := os.Lstat(DirMarkerPath(sub)); merr == nil || !errors.Is(merr, fs.ErrNotExist) {
			continue
		}
		b, files, serr := gcDirTreeStats(sub)
		if serr != nil {
			s.addError(sub + ": " + serr.Error())
			continue
		}
		s.addUnlabeled(ScopeEval, sub, true, b, files)
	}
}
