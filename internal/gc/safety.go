package gc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// Safety bounds and lock TTLs.
const (
	gcMaxRemoveDepth = 64
	MaxMtimeDepth    = gcMaxRemoveDepth
	ReleaseLockTTL   = 2 * time.Hour
)

var gcReleaseLockNames = [2]string{"release.lock", "preflight.lock"}

// RemoveTreeSafe removes rel under root without following symlinks along any ancestor
// or on the target itself. Harmless child symlinks inside a verified target directory
// are unlinked without following or recursing into their targets.
func RemoveTreeSafe(root, rel string) (int64, int, error) {
	segs, err := gcSplitLocalRel(rel)
	if err != nil {
		return 0, 0, err
	}
	parent, err := gcOpenAncestorRoot(root, segs[:len(segs)-1])
	if err != nil {
		return 0, 0, err
	}
	defer parent.Close()

	target := segs[len(segs)-1]
	fi, err := parent.Lstat(target)
	if err != nil {
		return 0, 0, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return 0, 0, fmt.Errorf("refusing symlink target %q", rel)
	}
	if fi.Mode().IsRegular() {
		if err := parent.Remove(target); err != nil {
			return 0, 0, err
		}
		return fi.Size(), 1, nil
	}
	if !fi.IsDir() {
		return 0, 0, fmt.Errorf("refusing non-regular non-directory target %q", rel)
	}
	return gcRemoveVerifiedDir(parent, target, fi)
}

func gcRemoveVerifiedDir(parent *os.Root, target string, fi os.FileInfo) (int64, int, error) {
	dRoot, err := gcStepRootVerified(parent, target, fi)
	if err != nil {
		return 0, 0, err
	}
	totalBytes, totalCount, walkErr := gcRemoveRootContents(dRoot, 0)
	_ = dRoot.Close()
	if walkErr != nil {
		return totalBytes, totalCount, walkErr
	}
	if err := parent.Remove(target); err != nil {
		return totalBytes, totalCount, err
	}
	return totalBytes, totalCount + 1, nil
}

func gcRemoveRootContents(dRoot *os.Root, depth int) (int64, int, error) {
	if depth > gcMaxRemoveDepth {
		return 0, 0, fmt.Errorf("directory depth exceeded %d", gcMaxRemoveDepth)
	}
	f, err := dRoot.Open(".")
	if err != nil {
		return 0, 0, err
	}
	entries, readErr := f.ReadDir(-1)
	_ = f.Close()
	if readErr != nil {
		return 0, 0, readErr
	}
	var totalBytes int64
	var totalCount int
	for _, entry := range entries {
		b, c, err := gcRemoveRootEntry(dRoot, entry.Name(), depth)
		totalBytes += b
		totalCount += c
		if err != nil {
			return totalBytes, totalCount, err
		}
	}
	return totalBytes, totalCount, nil
}

func gcRemoveRootEntry(dRoot *os.Root, name string, depth int) (int64, int, error) {
	info, err := dRoot.Lstat(name)
	if err != nil {
		return 0, 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if err := dRoot.Remove(name); err != nil {
			return 0, 0, err
		}
		return 0, 1, nil
	}
	if info.IsDir() {
		subRoot, err := gcStepRootVerified(dRoot, name, info)
		if err != nil {
			return 0, 0, err
		}
		b, c, walkErr := gcRemoveRootContents(subRoot, depth+1)
		_ = subRoot.Close()
		if walkErr != nil {
			return b, c, walkErr
		}
		if err := dRoot.Remove(name); err != nil {
			return b, c, err
		}
		return b, c + 1, nil
	}
	var sz int64
	if info.Mode().IsRegular() {
		sz = info.Size()
	}
	if err := dRoot.Remove(name); err != nil {
		return 0, 0, err
	}
	return sz, 1, nil
}

// RemoveFileSafe unlinks a verified regular non-symlink file at rel under root.
func RemoveFileSafe(root, rel string) (int64, error) {
	segs, err := gcSplitLocalRel(rel)
	if err != nil {
		return 0, err
	}
	parent, err := gcOpenAncestorRoot(root, segs[:len(segs)-1])
	if err != nil {
		return 0, err
	}
	defer parent.Close()

	target := segs[len(segs)-1]
	fi, err := parent.Lstat(target)
	if err != nil {
		return 0, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return 0, fmt.Errorf("refusing non-regular or symlink file %q", rel)
	}
	if err := parent.Remove(target); err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func gcSplitLocalRel(rel string) ([]string, error) {
	clean, err := gcCleanRelSubpath(rel)
	if err != nil {
		return nil, err
	}
	return strings.Split(clean, "/"), nil
}

func gcCleanRelSubpath(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" || gcHasControlChar(raw) {
		return "", errors.New("empty or invalid relative path")
	}
	slash := filepath.ToSlash(filepath.Clean(raw))
	if slash == "." || slash == ".." || strings.HasPrefix(slash, "/") || strings.HasPrefix(slash, "../") {
		return "", fmt.Errorf("non-local path %q", raw)
	}
	segs := strings.Split(slash, "/")
	if slices.Contains(segs, "") || slices.Contains(segs, ".") || slices.Contains(segs, "..") {
		return "", fmt.Errorf("invalid path segments in %q", raw)
	}
	return slash, nil
}

func gcOpenRootNoSymlink(root string) (*os.Root, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("root path required")
	}
	lstatInfo, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if lstatInfo.Mode()&os.ModeSymlink != 0 || !lstatInfo.IsDir() {
		return nil, fmt.Errorf("%s is not a real directory", root)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	statInfo, err := r.Stat(".")
	if err != nil || !statInfo.IsDir() || !os.SameFile(lstatInfo, statInfo) {
		_ = r.Close()
		return nil, fmt.Errorf("directory %s changed during open", root)
	}
	return r, nil
}

func gcOpenAncestorRoot(root string, ancestors []string) (*os.Root, error) {
	cur, err := gcOpenRootNoSymlink(root)
	if err != nil {
		return nil, err
	}
	for _, seg := range ancestors {
		fi, err := cur.Lstat(seg)
		if err != nil {
			_ = cur.Close()
			return nil, err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			_ = cur.Close()
			return nil, fmt.Errorf("refusing symlink or non-directory ancestor %q", seg)
		}
		next, err := gcStepRootVerified(cur, seg, fi)
		_ = cur.Close()
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

func gcStepRootVerified(parent *os.Root, seg string, fi os.FileInfo) (*os.Root, error) {
	next, err := parent.OpenRoot(seg)
	if err != nil {
		return nil, err
	}
	fi2, err := next.Stat(".")
	if err != nil || !fi2.IsDir() || !os.SameFile(fi, fi2) {
		_ = next.Close()
		return nil, fmt.Errorf("directory %q changed during open", seg)
	}
	return next, nil
}

// MaxMtimeRecursive computes the latest modification time under path using Lstat and
// verified os.Root handles, never following symlinks. Fails closed with an error if
// directory depth exceeds MaxMtimeDepth (64).
func MaxMtimeRecursive(targetPath string) (time.Time, error) {
	if strings.TrimSpace(targetPath) == "" {
		return time.Time{}, errors.New("mtime path required")
	}
	info, err := os.Lstat(targetPath)
	if err != nil {
		return time.Time{}, err
	}
	if !info.IsDir() {
		return info.ModTime(), nil
	}
	root, err := gcOpenRootNoSymlink(targetPath)
	if err != nil {
		return time.Time{}, err
	}
	defer root.Close()
	return gcMaxMtimeAt(root, info.ModTime(), 0)
}

func gcMaxMtimeAt(r *os.Root, best time.Time, depth int) (time.Time, error) {
	if depth > MaxMtimeDepth {
		return time.Time{}, fmt.Errorf("directory depth exceeded %d", MaxMtimeDepth)
	}
	entries, err := fs.ReadDir(r.FS(), ".")
	if err != nil {
		return time.Time{}, err
	}
	for _, entry := range entries {
		sub, err := gcMaxMtimeEntry(r, entry.Name(), depth+1)
		if err != nil {
			return time.Time{}, err
		}
		if sub.After(best) {
			best = sub
		}
	}
	return best, nil
}

func gcMaxMtimeEntry(parent *os.Root, name string, depth int) (time.Time, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return time.Time{}, err
	}
	best := info.ModTime()
	if !info.IsDir() {
		return best, nil
	}
	if depth > MaxMtimeDepth {
		return time.Time{}, fmt.Errorf("directory depth exceeded %d", MaxMtimeDepth)
	}
	subRoot, err := gcStepRootVerified(parent, name, info)
	if err != nil {
		return time.Time{}, err
	}
	sub, err := gcMaxMtimeAt(subRoot, best, depth)
	_ = subRoot.Close()
	return sub, err
}

// ReleaseLockActive checks <repoRoot>/.agents/scratch/release.lock and preflight.lock
// fail-closed: active if mtime is within 2h, or if .agents/.agents/scratch/lock is a
// symlink, non-regular file, or unreadable.
func ReleaseLockActive(repoRoot string, now time.Time) (bool, string) {
	if strings.TrimSpace(repoRoot) == "" {
		return false, ""
	}
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return true, err.Error()
	}
	scratch := filepath.Join(repoRoot, ".agents", "scratch")
	if _, err := os.Lstat(scratch); errors.Is(err, fs.ErrNotExist) {
		return false, ""
	}
	for _, name := range gcReleaseLockNames {
		if active, reason := gcCheckReleaseLockFile(scratch, name, now); active {
			return true, reason
		}
	}
	return false, ""
}

func gcCheckReleaseLockFile(scratch, name string, now time.Time) (bool, string) {
	fi, err := os.Lstat(filepath.Join(scratch, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, ""
	}
	if err != nil {
		return true, fmt.Sprintf("%s stat error: %v", name, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return true, name + " is a symlink"
	}
	if !fi.Mode().IsRegular() {
		return true, name + " is not a regular file"
	}
	if now.Sub(fi.ModTime()) < ReleaseLockTTL {
		return true, fmt.Sprintf("%s active (mtime %s)", name, fi.ModTime().UTC().Format(time.RFC3339))
	}
	return false, ""
}

// AutoLockHeld probes <home>/<StateDir>/auto/auto.lock without creating any files.
// Fails closed (true) if the lock is held or any segment is a symlink/non-regular file.
func AutoLockHeld(home string) bool {
	if strings.TrimSpace(home) == "" {
		return false
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		return true
	}
	autoDir := filepath.Join(home, harness.StateDir, "auto")
	if err := gcCheckDirIfExists(autoDir); err != nil {
		return true
	}
	lockPath := filepath.Join(autoDir, "auto.lock")
	if _, err := os.Lstat(lockPath); errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return gcProbeFileLockHeld(lockPath)
}

// ScratchHomeUnderRepo returns the scratch-relative path iff home lies strictly
// inside <repoRoot>/.agents/scratch/ with zero symlinks along the scratch subtree.
func ScratchHomeUnderRepo(home, repoRoot string) (string, bool) {
	if strings.TrimSpace(home) == "" || strings.TrimSpace(repoRoot) == "" {
		return "", false
	}
	rel, ok := gcResolveScratchRel(home, repoRoot)
	if !ok {
		return "", false
	}
	clean, err := gcCleanRelSubpath(rel)
	if err != nil || IsProtectedScratchBase(path.Base(clean)) {
		return "", false
	}
	if !gcScratchDirChainClean(repoRoot, clean) {
		return "", false
	}
	return clean, true
}

func gcResolveScratchRel(home, repoRoot string) (string, bool) {
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", false
	}
	absHome, err := filepath.Abs(home)
	if err != nil {
		return "", false
	}
	for _, base := range gcRepoCandidates(absRepo) {
		scratch := filepath.Join(base, ".agents", "scratch")
		rel, err := filepath.Rel(scratch, absHome)
		if err == nil && rel != "." && rel != "" && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

func gcRepoCandidates(absRepo string) []string {
	out := []string{absRepo}
	if canon, err := filepath.EvalSymlinks(absRepo); err == nil && canon != absRepo {
		out = append(out, canon)
	}
	return out
}

func gcEnsureScratchSubdir(repoRoot, sub string) error {
	if strings.TrimSpace(repoRoot) == "" {
		return errors.New("repo root required")
	}
	segs := []string{".agents", "scratch"}
	if sub != "" {
		segs = append(segs, sub)
	}
	return gcEnsureSubdirsRoot(repoRoot, segs)
}

func gcEnsureSubdirsRoot(root string, segs []string) error {
	cur, err := gcOpenRootNoSymlink(root)
	if err != nil {
		return err
	}
	for _, seg := range segs {
		next, err := gcStepOrMkdirRoot(cur, seg)
		_ = cur.Close()
		if err != nil {
			return err
		}
		cur = next
	}
	return cur.Close()
}

func gcStepOrMkdirRoot(parent *os.Root, seg string) (*os.Root, error) {
	fi, err := parent.Lstat(seg)
	if errors.Is(err, fs.ErrNotExist) {
		if mkErr := parent.Mkdir(seg, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, mkErr
		}
		fi, err = parent.Lstat(seg)
	}
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, fmt.Errorf("refusing non-directory or symlink at %s", seg)
	}
	return gcStepRootVerified(parent, seg, fi)
}

func gcScratchDirChainClean(repoRoot, rel string) bool {
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return false
	}
	cur := filepath.Join(repoRoot, ".agents", "scratch")
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	return true
}

// ValidateStripPath verifies a single relative strip_path against marker rules.
func ValidateStripPath(raw string) error {
	return gcValidateStripPaths(ModeStrip, []string{raw})
}

// CheckMarkDirTarget verifies absPath is a non-symlink directory safe to label
// with .fyr-gc.json, refusing root, home, ~/.config, protected fyr state subtrees,
// repoRoot, .agents, .agents/scratch, non-scratch .agents/* dirs, and symlink ancestors.
func CheckMarkDirTarget(absPath, repoRoot, home string) error {
	clean := filepath.Clean(absPath)
	if err := gcCheckDir(clean); err != nil {
		return err
	}
	canon, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return err
	}
	canon = filepath.Clean(canon)
	for _, pair := range [][3]string{
		{clean, filepath.Clean(repoRoot), filepath.Clean(home)},
		{canon, gcCanonOrClean(repoRoot), gcCanonOrClean(home)},
	} {
		if err := gcCheckProtectedMarkPath(pair[0], pair[1], pair[2]); err != nil {
			return err
		}
	}
	if strings.HasPrefix(clean, filepath.Clean(repoRoot)+string(filepath.Separator)) {
		if err := gcCheckNoSymlinkBetween(filepath.Clean(repoRoot), clean); err != nil {
			return err
		}
	}
	if strings.HasPrefix(clean, filepath.Clean(home)+string(filepath.Separator)) {
		return gcCheckNoSymlinkBetween(filepath.Clean(home), clean)
	}
	return nil
}

func gcCanonOrClean(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(p)
}

func gcCheckProtectedMarkPath(target, repoRoot, home string) error {
	sep := string(filepath.Separator)
	stateDir := filepath.Clean(filepath.Join(home, harness.StateDir))
	agentsDir := filepath.Clean(filepath.Join(repoRoot, ".agents"))
	scratchDir := filepath.Join(agentsDir, "scratch")
	switch {
	case target == "/" || target == home || target == repoRoot || target == filepath.Dir(stateDir) || target == stateDir:
		return errors.New("refusing to mark root, home, or fyr config directory")
	case target == agentsDir || target == scratchDir:
		return errors.New("refusing to mark .agents or .agents/scratch container")
	case strings.HasPrefix(target, agentsDir+sep) && !strings.HasPrefix(target, scratchDir+sep):
		return errors.New("refusing to mark non-scratch .agents directory")
	case IsProtectedScratchBase(filepath.Base(target)):
		return fmt.Errorf("refusing protected name %q", filepath.Base(target))
	}
	if strings.HasPrefix(target, stateDir+sep) {
		first := strings.SplitN(strings.TrimPrefix(target, stateDir+sep), sep, 2)[0]
		if IsProtectedConfigEntry(first) {
			return fmt.Errorf("refusing to mark protected fyr config subtree %q", first)
		}
	}
	return nil
}

func gcCheckNoSymlinkBetween(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return err
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		if fi, lerr := os.Lstat(cur); lerr != nil {
			return lerr
		} else if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink component %s", cur)
		}
	}
	return nil
}
