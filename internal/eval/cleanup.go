package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
)

// CleanupOutcome summarizes the result of post-ingest trial sandbox cleanup.
type CleanupOutcome struct {
	Action         string
	ReclaimedBytes int64
	DeletedCount   int
}

var evalTrialStripPaths = []string{
	"home/.cache",
	"home/.local/bin/fyr",
	"app/.git",
	"tmp",
}

const evalMaxChmodDepth = 64

func evalStartRunMarker(ctx context.Context, o Options, stamp string, hasSpecs bool) func() {
	if ctx.Err() != nil || !hasSpecs {
		return func() {}
	}
	runDir := filepath.Join(ProjectSandboxRoot(o.Home, o.Root), stamp)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return func() {}
	}
	createdAt := time.Now().UTC().Format(time.RFC3339)
	if !evalClaimRunMarker(runDir, createdAt, os.Getpid()) {
		return func() {}
	}
	return func() {
		evalStampDirMarker(runDir, "eval-run", createdAt, 0, nil)
	}
}

func evalClaimRunMarker(runDir, createdAt string, pid int) bool {
	r, _, err := evalOpenVerifiedRootInfo(runDir)
	if err != nil {
		return false
	}
	defer r.Close()
	if _, err := r.Lstat(gc.DirMarkerFile); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	payload, err := json.MarshalIndent(gc.DirMarker{
		Version:   gc.MarkerVersion,
		Mode:      gc.ModeDir,
		Producer:  "eval-run",
		CreatedAt: createdAt,
		TTL:       gc.TTLEval,
		OwnerPID:  pid,
	}, "", "  ")
	if err != nil {
		return false
	}
	f, err := r.OpenFile(gc.DirMarkerFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	_, werr := f.Write(append(payload, '\n'))
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = r.Remove(gc.DirMarkerFile)
		return false
	}
	return true
}

func evalStampDirMarker(dir, producer, createdAt string, pid int, stripPaths []string) {
	_ = gc.WriteDirMarker(dir, gc.DirMarker{
		Version:    gc.MarkerVersion,
		Mode:       gc.ModeDir,
		Producer:   producer,
		CreatedAt:  createdAt,
		TTL:        gc.TTLEval,
		OwnerPID:   pid,
		StripPaths: slices.Clone(stripPaths),
	})
}

// CleanupTrialSandbox deletes PASS trial sandboxes or strips heavy subtrees
// (home/.cache, home/.local/bin/fyr, app/.git, tmp) from FAIL/ERROR sandboxes
// while preserving logs, home/.gemini/, and .fyr-keep pins, and refusing symlinks.
func CleanupTrialSandbox(trialDir, status string, keepSandboxes bool) (CleanupOutcome, error) {
	if strings.TrimSpace(trialDir) == "" {
		return CleanupOutcome{}, errors.New("trial dir required")
	}
	if keepSandboxes {
		return CleanupOutcome{Action: "kept"}, nil
	}
	if status != StatusPass && status != StatusFail && status != StatusError {
		return CleanupOutcome{}, fmt.Errorf("unknown trial status %q", status)
	}
	cleanDir, err := evalValidateTrialDir(trialDir)
	if err != nil {
		return CleanupOutcome{}, err
	}
	if status == StatusPass {
		if pinned, perr := gc.HasDescendantKeepPin(cleanDir); perr != nil || pinned {
			return CleanupOutcome{}, fmt.Errorf("refusing pinned descendant inside trial sandbox %s", cleanDir)
		}
		evalMakeTrialTreeWritable(cleanDir)
		n, cnt, err := gc.RemoveTreeSafe(filepath.Dir(cleanDir), filepath.Base(cleanDir))
		if err != nil {
			return CleanupOutcome{}, err
		}
		return CleanupOutcome{Action: "deleted", ReclaimedBytes: n, DeletedCount: cnt}, nil
	}
	return evalStripTrialSandbox(cleanDir)
}

func evalValidateTrialDir(trialDir string) (string, error) {
	cleanDir := filepath.Clean(trialDir)
	base := filepath.Base(cleanDir)
	parent := filepath.Dir(cleanDir)
	if cleanDir == "." || cleanDir == ".." || base == "." || base == ".." || parent == cleanDir {
		return "", fmt.Errorf("refusing invalid trial dir %q", trialDir)
	}
	fi, err := os.Lstat(cleanDir)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", fmt.Errorf("refusing symlink or non-directory %s", cleanDir)
	}
	pfi, err := os.Lstat(parent)
	if err != nil {
		return "", err
	}
	if pfi.Mode()&os.ModeSymlink != 0 || !pfi.IsDir() {
		return "", fmt.Errorf("refusing symlink or non-directory parent %s", parent)
	}
	if gc.IsPinned(cleanDir) {
		return "", fmt.Errorf("refusing pinned trial sandbox %s", cleanDir)
	}
	return cleanDir, nil
}

func evalStripTrialSandbox(cleanDir string) (CleanupOutcome, error) {
	marker, hasMarker, err := evalReadTrialMarkerStrict(cleanDir)
	if err != nil {
		return CleanupOutcome{}, err
	}
	if err := evalCheckStripTargets(cleanDir); err != nil {
		return CleanupOutcome{}, err
	}
	evalMakeStripTargetsWritable(cleanDir)
	var totalBytes int64
	var totalCount int
	for _, rel := range evalTrialStripPaths {
		n, cnt, err := gc.RemoveTreeSafe(cleanDir, rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return CleanupOutcome{}, err
		}
		totalBytes += n
		totalCount += cnt
	}
	if !hasMarker {
		marker = gc.DirMarker{
			Version:    gc.MarkerVersion,
			Mode:       gc.ModeDir,
			Producer:   "eval-trial",
			CreatedAt:  time.Now().UTC().Format(time.RFC3339),
			TTL:        gc.TTLEval,
			StripPaths: slices.Clone(evalTrialStripPaths),
		}
	}
	marker.OwnerPID = 0
	if err := gc.WriteDirMarker(cleanDir, marker); err != nil {
		return CleanupOutcome{}, err
	}
	return CleanupOutcome{Action: "stripped", ReclaimedBytes: totalBytes, DeletedCount: totalCount}, nil
}

func evalReadTrialMarkerStrict(cleanDir string) (gc.DirMarker, bool, error) {
	m, err := gc.ReadDirMarker(cleanDir)
	if err == nil {
		return m, true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return gc.DirMarker{}, false, nil
	}
	return gc.DirMarker{}, false, err
}

func evalCheckStripTargets(cleanDir string) error {
	for _, rel := range evalTrialStripPaths {
		if err := evalCheckNoSymlinkChain(cleanDir, rel); err != nil {
			return err
		}
		target := filepath.Join(cleanDir, filepath.FromSlash(rel))
		if gc.IsPinned(target) {
			return fmt.Errorf("refusing pinned strip path %q", rel)
		}
		if fi, err := os.Lstat(target); err == nil && fi.IsDir() {
			if pinned, perr := gc.HasDescendantKeepPin(target); perr != nil || pinned {
				return fmt.Errorf("refusing pinned descendant inside strip path %q", rel)
			}
		}
	}
	return nil
}

func evalCheckNoSymlinkChain(root, rel string) error {
	cur := root
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink along strip path %q", rel)
		}
	}
	return nil
}

func evalMakeTrialTreeWritable(cleanDir string) {
	r, fi, err := evalOpenVerifiedRootInfo(cleanDir)
	if err != nil {
		return
	}
	defer r.Close()
	evalChmodVerifiedRootTree(r, fi, 0)
}

func evalMakeStripTargetsWritable(cleanDir string) {
	root, fi, err := evalOpenVerifiedRootInfo(cleanDir)
	if err != nil {
		return
	}
	defer root.Close()
	evalChmodRootSelf(root, fi)
	for _, rel := range evalTrialStripPaths {
		evalMakeRelStripWritable(root, rel)
	}
}

func evalMakeRelStripWritable(root *os.Root, rel string) {
	segs := strings.Split(rel, "/")
	cur := root
	var opened []*os.Root
	defer func() {
		for i := len(opened) - 1; i >= 0; i-- {
			_ = opened[i].Close()
		}
	}()
	for i, seg := range segs {
		fi, err := cur.Lstat(seg)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return
		}
		sub, err := evalStepVerifiedRoot(cur, seg, fi)
		if err != nil {
			return
		}
		opened = append(opened, sub)
		if i == len(segs)-1 {
			evalChmodVerifiedRootTree(sub, fi, 0)
			return
		}
		evalChmodRootSelf(sub, fi)
		cur = sub
	}
}

func evalChmodVerifiedRootTree(r *os.Root, fi os.FileInfo, depth int) {
	if depth > evalMaxChmodDepth {
		return
	}
	evalChmodRootSelf(r, fi)
	entries, err := evalReadDirEntries(r)
	if err != nil {
		return
	}
	for _, e := range entries {
		efi, err := r.Lstat(e.Name())
		if err != nil || efi.Mode()&os.ModeSymlink != 0 || !efi.IsDir() {
			continue
		}
		sub, err := evalStepVerifiedRoot(r, e.Name(), efi)
		if err != nil {
			continue
		}
		evalChmodVerifiedRootTree(sub, efi, depth+1)
		_ = sub.Close()
	}
}

func evalChmodRootSelf(r *os.Root, fi os.FileInfo) {
	if fi.Mode().Perm()&0o700 == 0o700 {
		return
	}
	f, err := r.Open(".")
	if err != nil {
		return
	}
	_ = f.Chmod(fi.Mode().Perm() | 0o700)
	_ = f.Close()
}

// PruneEmptyRunDirs safely removes empty or marker-only row subdirectories and
// runDir itself without following symlinks or deleting pinned directories.
func PruneEmptyRunDirs(runDir string) {
	if strings.TrimSpace(runDir) == "" {
		return
	}
	cleanRun := filepath.Clean(runDir)
	base := filepath.Base(cleanRun)
	parent := filepath.Dir(cleanRun)
	if cleanRun == "." || cleanRun == ".." || base == "." || base == ".." || parent == cleanRun {
		return
	}
	if gc.IsPinned(cleanRun) {
		return
	}
	pfi, err := os.Lstat(parent)
	if err != nil || pfi.Mode()&os.ModeSymlink != 0 || !pfi.IsDir() {
		return
	}
	if !evalCheckAndPruneChildren(cleanRun) || gc.IsPinned(cleanRun) {
		return
	}
	_, _, _ = gc.RemoveTreeSafe(parent, base)
}

func evalCheckAndPruneChildren(cleanRun string) bool {
	runRoot, rfi, err := evalOpenVerifiedRootInfo(cleanRun)
	if err != nil {
		return false
	}
	defer runRoot.Close()
	evalPruneChildRowDirs(cleanRun, runRoot)
	if !evalRootEmptyOrMarker(runRoot) {
		return false
	}
	evalChmodRootSelf(runRoot, rfi)
	return true
}

func evalOpenVerifiedRootInfo(dir string) (*os.Root, os.FileInfo, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a real directory", dir)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	rfi, err := r.Stat(".")
	if err != nil || !rfi.IsDir() || !os.SameFile(fi, rfi) {
		_ = r.Close()
		return nil, nil, fmt.Errorf("%s changed during open", dir)
	}
	return r, fi, nil
}

func evalStepVerifiedRoot(parent *os.Root, name string, fi os.FileInfo) (*os.Root, error) {
	sub, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	sfi, err := sub.Stat(".")
	if err != nil || !sfi.IsDir() || !os.SameFile(fi, sfi) {
		_ = sub.Close()
		return nil, fmt.Errorf("%s changed during open", name)
	}
	return sub, nil
}

func evalPruneChildRowDirs(cleanRun string, runRoot *os.Root) {
	entries, err := evalReadDirEntries(runRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == gc.DirMarkerFile {
			continue
		}
		fi, err := runRoot.Lstat(name)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		rowDir := filepath.Join(cleanRun, name)
		if gc.IsPinned(rowDir) {
			continue
		}
		if evalChildDirEmptyOrMarker(runRoot, name, fi) {
			_, _, _ = gc.RemoveTreeSafe(cleanRun, name)
		}
	}
}

func evalChildDirEmptyOrMarker(parent *os.Root, name string, fi os.FileInfo) bool {
	sub, err := evalStepVerifiedRoot(parent, name, fi)
	if err != nil {
		return false
	}
	defer sub.Close()
	if !evalRootEmptyOrMarker(sub) {
		return false
	}
	evalChmodRootSelf(sub, fi)
	return true
}

func evalRootEmptyOrMarker(r *os.Root) bool {
	entries, err := evalReadDirEntries(r)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != gc.DirMarkerFile {
			return false
		}
		fi, err := r.Lstat(e.Name())
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func evalReadDirEntries(r *os.Root) ([]fs.DirEntry, error) {
	f, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}
