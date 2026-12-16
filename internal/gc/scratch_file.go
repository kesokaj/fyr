package gc

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

// MarkFilePreserveKeep records or updates target in .agents/scratch/.gc-manifest.json
// under .gc-manifest.lock, atomically preserving an existing Keep=true pin.
func MarkFilePreserveKeep(repoRoot, target string, entry ManifestEntry) error {
	return gcMarkFile(repoRoot, target, entry, true)
}

func gcMarkFile(repoRoot, target string, entry ManifestEntry, preserveKeep bool) error {
	rel, err := gcScratchKey(repoRoot, target)
	if err != nil {
		return err
	}
	if IsProtectedScratchBase(path.Base(rel)) {
		return fmt.Errorf("refusing protected scratch file %q", rel)
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := entry.validate(); err != nil {
		return err
	}
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return err
	}
	if err := gcEnsureScratchSubdir(repoRoot, ""); err != nil {
		return err
	}
	if err := gcCheckScratchTargetRegular(repoRoot, rel); err != nil {
		return err
	}
	return gcWithManifestLock(repoRoot, func() error {
		m, found, err := ReadManifest(repoRoot)
		if err != nil {
			return err
		}
		if !found {
			m = Manifest{Version: ManifestVersion, Entries: map[string]ManifestEntry{}}
		}
		if preserveKeep && m.Entries[rel].Keep {
			entry.Keep = true
		}
		m.Entries[rel] = entry
		return gcWriteJSONAtomic(ManifestPath(repoRoot), m, gcManifestLimit)
	})
}

// VerifyScratchFileTarget verifies rawPath resolves without symlinks to a regular,
// non-protected file strictly inside dir's checkout .agents/scratch/ directory,
// optionally refusing .fyr-keep / manifest-pinned targets.
func VerifyScratchFileTarget(dir, rawPath string, refusePinned bool) (top string, segs []string, target string, err error) {
	_, top, err = trail.Roots(dir)
	if err != nil {
		return "", nil, "", errors.New("must be inside a git checkout's .agents/scratch/")
	}
	if err = trail.CheckScratchNoSymlinks(top); err != nil {
		return "", nil, "", err
	}
	segs, err = gcScratchFileSegs(top, rawPath)
	if err != nil {
		return "", nil, "", err
	}
	target, err = gcVerifyScratchFileSegs(top, rawPath, segs, refusePinned)
	if err != nil {
		return "", nil, "", err
	}
	return top, segs, target, nil
}

func gcScratchFileSegs(top, rawPath string) ([]string, error) {
	if strings.TrimSpace(rawPath) == "" {
		return nil, errors.New("path is empty")
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return nil, err
	}
	absPath = filepath.Clean(absPath)
	roots := []string{filepath.Clean(top)}
	if canon, cerr := filepath.EvalSymlinks(top); cerr == nil && filepath.Clean(canon) != roots[0] {
		roots = append(roots, filepath.Clean(canon))
	}
	for _, r := range roots {
		rel, rerr := filepath.Rel(filepath.Join(r, ".agents", "scratch"), absPath)
		if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		if segs := strings.Split(filepath.ToSlash(rel), "/"); len(segs) > 0 && !slices.Contains(segs, "") && !slices.Contains(segs, ".") && !slices.Contains(segs, "..") {
			return segs, nil
		}
	}
	return nil, errors.New("path is outside .agents/scratch/")
}

func gcVerifyScratchFileSegs(top, rawPath string, segs []string, refusePinned bool) (string, error) {
	cur := filepath.Join(top, ".agents", "scratch")
	for _, seg := range segs[:len(segs)-1] {
		if IsProtectedScratchBase(seg) {
			return "", fmt.Errorf("protected path component %q", seg)
		}
		cur = filepath.Join(cur, seg)
		if fi, err := os.Lstat(cur); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "", fmt.Errorf("invalid or symlink directory %s", seg)
		}
	}
	leaf := segs[len(segs)-1]
	if IsProtectedScratchBase(leaf) {
		return "", fmt.Errorf("protected scratch file %q", leaf)
	}
	target := filepath.Join(cur, leaf)
	fi, err := os.Lstat(target)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", errors.New("target must be a regular non-symlink file")
	}
	if rawFi, rerr := os.Lstat(rawPath); rerr != nil || rawFi.Mode()&os.ModeSymlink != 0 || !os.SameFile(fi, rawFi) {
		return "", errors.New("path traverses a symlink or does not match scratch target")
	}
	if refusePinned && IsPinned(target) {
		return "", errors.New("target is pinned")
	}
	return target, nil
}
