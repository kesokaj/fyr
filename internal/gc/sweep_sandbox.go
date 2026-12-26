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
	gcSandboxMaxDepth = 3
	gcDevEvalPrefix   = "fyr-eval"
)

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
	if depth < gcSandboxMaxDepth {
		hasLabeled, herr := gcSandboxHasLabeledDescendant(dir, gcSandboxMaxDepth-depth)
		if herr != nil {
			s.addError(dir + ": " + herr.Error())
			return
		}
		if hasLabeled {
			gcSweepSandboxChildren(ctx, s, sandboxRoot, dir, relDir, depth)
			return
		}
	}
	b, files, err := gcDirTreeStats(dir)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return
	}
	s.addUnlabeled(ScopeEval, dir, true, b, files)
}

func gcSandboxHasLabeledDescendant(dir string, remainingDepth int) (bool, error) {
	if remainingDepth <= 0 {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	found := false
	for _, entry := range entries {
		has, cerr := gcSandboxChildHasLabeledDescendant(filepath.Join(dir, entry.Name()), remainingDepth-1)
		if cerr != nil {
			return false, cerr
		}
		if has {
			found = true
		}
	}
	return found, nil
}

func gcSandboxChildHasLabeledDescendant(child string, remainingDepth int) (bool, error) {
	fi, err := os.Lstat(child)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return false, nil
	}
	_, merr := os.Lstat(DirMarkerPath(child))
	if merr == nil {
		return true, nil
	}
	if !errors.Is(merr, fs.ErrNotExist) {
		return false, merr
	}
	return gcSandboxHasLabeledDescendant(child, remainingDepth)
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

func gcOpenDevDir(home string, addErr func(string)) (string, []os.DirEntry, bool) {
	if strings.TrimSpace(home) == "" {
		return "", nil, false
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		addErr(err.Error())
		return "", nil, false
	}
	devDir := filepath.Join(home, harness.StateDir, "dev")
	fi, err := os.Lstat(devDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, false
	}
	if err != nil {
		addErr(devDir + ": " + err.Error())
		return "", nil, false
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		addErr(devDir + ": symlink or non-directory dev dir")
		return "", nil, false
	}
	entries, err := os.ReadDir(devDir)
	if err != nil {
		addErr(devDir + ": " + err.Error())
		return "", nil, false
	}
	return devDir, entries, true
}

func gcRecordUnlabeledDevEvalHomes(ctx context.Context, s *gcRunState) {
	devDir, entries, ok := gcOpenDevDir(s.opts.Home, s.addError)
	if !ok {
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		if !strings.HasPrefix(entry.Name(), gcDevEvalPrefix) {
			continue
		}
		gcMaybeInspectDevEvalChild(ctx, s, devDir, entry.Name())
	}
}

func gcMaybeInspectDevEvalChild(ctx context.Context, s *gcRunState, devDir, name string) {
	child := filepath.Join(devDir, name)
	cfi, cerr := os.Lstat(child)
	if errors.Is(cerr, fs.ErrNotExist) {
		return
	}
	if cerr != nil {
		s.addError(child + ": " + cerr.Error())
		return
	}
	if cfi.Mode()&os.ModeSymlink != 0 || !cfi.IsDir() {
		return
	}
	gcInspectDevEvalHome(ctx, s, devDir, child, name)
}

func gcInspectDevEvalHome(ctx context.Context, s *gcRunState, devDir, child, name string) {
	if ctx.Err() != nil {
		s.addError(ctx.Err().Error())
		return
	}
	if err := gcCheckStateDirsIfExist(child); err != nil {
		s.addError(err.Error())
		return
	}
	if _, merr := os.Lstat(DirMarkerPath(child)); merr == nil {
		gcHandleDirMarker(ctx, s, ScopeEval, devDir, child, name, Manifest{}, nil)
		return
	} else if !errors.Is(merr, fs.ErrNotExist) {
		s.addError(child + ": " + merr.Error())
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
	if eerr != nil {
		s.addError(evalRoot + ": " + eerr.Error())
		return
	}
	if efi.Mode()&os.ModeSymlink != 0 || !efi.IsDir() {
		return
	}
	gcRecordUnlabeledDevEvalSubdirs(ctx, s, child)
}

func gcIsStandardEvalHomeSubdir(name, stateTop string) bool {
	return name == stateTop || name == ".gemini" || name == ".local" || name == ".cache"
}

func gcRecordUnlabeledDevEvalSubdirs(ctx context.Context, s *gcRunState, child string) {
	stateTop := strings.Split(filepath.ToSlash(harness.StateDir), "/")[0]
	entries, err := os.ReadDir(child)
	if err != nil {
		s.addError(child + ": " + err.Error())
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		if gcIsStandardEvalHomeSubdir(entry.Name(), stateTop) {
			continue
		}
		gcRecordUnlabeledDevEvalSubdir(s, filepath.Join(child, entry.Name()))
	}
}

func gcRecordUnlabeledDevEvalSubdir(s *gcRunState, sub string) {
	fi, lerr := os.Lstat(sub)
	if errors.Is(lerr, fs.ErrNotExist) {
		return
	}
	if lerr != nil {
		s.addError(sub + ": " + lerr.Error())
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return
	}
	if _, merr := os.Lstat(DirMarkerPath(sub)); merr == nil {
		return
	} else if !errors.Is(merr, fs.ErrNotExist) {
		s.addError(sub + ": " + merr.Error())
		return
	}
	b, files, serr := gcDirTreeStats(sub)
	if serr != nil {
		s.addError(sub + ": " + serr.Error())
		return
	}
	s.addUnlabeled(ScopeEval, sub, true, b, files)
}

func gcAdoptSandboxRuns(ctx context.Context, s *gcAdoptState) {
	if strings.TrimSpace(s.opts.Home) == "" {
		return
	}
	if err := gcCheckStateDirsIfExist(s.opts.Home); err != nil {
		s.addErr(err.Error())
		return
	}
	sbRoot := filepath.Join(s.opts.Home, harness.StateDir, "sandbox")
	fi := s.gcLstatNonSymlinkEntry(sbRoot)
	if fi == nil || !fi.IsDir() {
		return
	}
	entries, err := os.ReadDir(sbRoot)
	if err != nil {
		s.addErr(sbRoot + ": " + err.Error())
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		projDir := filepath.Join(sbRoot, e.Name())
		if pfi := s.gcLstatNonSymlinkEntry(projDir); pfi != nil && pfi.IsDir() {
			gcAdoptSandboxProject(s, projDir)
		}
	}
}

func gcAdoptSandboxProject(s *gcAdoptState, projDir string) {
	entries, err := os.ReadDir(projDir)
	if err != nil {
		s.addErr(projDir + ": " + err.Error())
		return
	}
	for _, e := range entries {
		if !gcIsEvalStampDirName(e.Name()) {
			continue
		}
		runDir := filepath.Join(projDir, e.Name())
		if fi := s.gcLstatNonSymlinkEntry(runDir); fi == nil || !fi.IsDir() {
			continue
		}
		hasLabeled, herr := gcSandboxHasLabeledDescendant(runDir, gcSandboxMaxDepth-2)
		if herr != nil {
			s.addErr(runDir + ": " + herr.Error())
			continue
		}
		if hasLabeled {
			continue
		}
		if s.gcAdoptDirBlocked(runDir, true) {
			continue
		}
		gcAdoptDirWithMarker(s, ScopeEval, runDir, ModeDir, "adopt-sandbox", "0", false)
	}
}

func gcAdoptLegacyDevEvalHomes(ctx context.Context, s *gcAdoptState) {
	devDir, entries, ok := gcOpenDevDir(s.opts.Home, s.addErr)
	if !ok {
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if !strings.HasPrefix(e.Name(), gcDevEvalPrefix) {
			continue
		}
		gcAdoptLegacyDevEvalChild(s, filepath.Join(devDir, e.Name()))
	}
}

func gcAdoptLegacyDevEvalChild(s *gcAdoptState, child string) {
	cfi := s.gcLstatNonSymlinkEntry(child)
	if cfi == nil || !cfi.IsDir() {
		return
	}
	if err := gcCheckStateDirsIfExist(child); err != nil {
		s.addErr(err.Error())
		return
	}
	evalRoot := filepath.Join(child, harness.StateDir, "eval")
	if _, eerr := os.Lstat(evalRoot); eerr != nil {
		if !errors.Is(eerr, fs.ErrNotExist) {
			s.addErr(eerr.Error())
			return
		}
	} else {
		return
	}
	if s.gcAdoptDirBlocked(child, true) {
		return
	}
	gcAdoptDirWithMarker(s, ScopeEval, child, ModeDir, "adopt-eval", "0", false)
}
