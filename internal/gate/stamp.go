package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// StampRelPath matches trail.VerifyStampRelPath for stop-hook compatibility.
const StampRelPath = trail.VerifyStampRelPath

// Stamp records a passing verification run bound to the repo tree digest.
type Stamp struct {
	TreeSHA256    string `json:"treeSha256"`
	GitTreeSHA256 string `json:"gitTreeSha256,omitempty"`
	UpdatedAt     string `json:"updatedAt"`
	Branch        string `json:"branch,omitempty"`
	Head          string `json:"head,omitempty"`
	OK            bool   `json:"ok"`
}

func ensureStampNotSymlink(root string) error {
	p := filepath.Join(root, filepath.FromSlash(StampRelPath))
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return refusef("stamp path %s is not a regular file", p)
	}
	return nil
}

func removeStaleStamp(root string) error {
	if err := checkScratchNoSymlinks(root); err != nil {
		return err
	}
	if err := ensureStampNotSymlink(root); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(root, filepath.FromSlash(StampRelPath)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ReadStamp reads and validates StampRelPath under root without following symlinks.
func ReadStamp(root string) (Stamp, error) {
	st, err := trail.ReadVerifyStamp(root)
	if err != nil {
		if errors.Is(err, trail.ErrStampSymlink) || errors.Is(err, trail.ErrStampNotRegular) {
			return Stamp{}, refusef("%v", err)
		}
		return Stamp{}, err
	}
	return Stamp{
		TreeSHA256:    st.TreeSHA256,
		GitTreeSHA256: st.GitTreeSHA256,
		UpdatedAt:     st.UpdatedAt,
		Branch:        st.Branch,
		Head:          st.Head,
		OK:            st.OK,
	}, nil
}

// WriteStamp atomically writes StampRelPath under root with 0600 permissions.
func WriteStamp(root string, st Stamp) (string, error) {
	if err := checkScratchNoSymlinks(root); err != nil {
		return "", err
	}
	if err := ensureStampNotSymlink(root); err != nil {
		return "", err
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(scratchDir, "verify.stamp.*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	dst := filepath.Join(root, filepath.FromSlash(StampRelPath))
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return dst, nil
}

func computeGitTreeDigest(ctx context.Context, top string) (string, error) {
	head, err := gitLine(ctx, top, "rev-parse", "--verify", "HEAD")
	if err != nil || head == "" {
		head = "unborn"
	}
	var workDiff []byte
	if head == "unborn" {
		workDiff, err = gitBytes(ctx, top, "diff", "--binary")
	} else {
		workDiff, err = gitBytes(ctx, top, "diff", "--binary", "HEAD")
	}
	if err != nil {
		return "", err
	}
	cachedDiff, err := gitBytes(ctx, top, "diff", "--binary", "--cached")
	if err != nil {
		return "", err
	}
	untracked, err := listNonScratchUntracked(ctx, top)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "head\x00%d\x00%s\x00", len(head), head)
	fmt.Fprintf(h, "work\x00%d\x00", len(workDiff))
	h.Write(workDiff)
	fmt.Fprintf(h, "\x00cached\x00%d\x00", len(cachedDiff))
	h.Write(cachedDiff)
	for _, rel := range untracked {
		if err := hashUntrackedVerifyEntry(h, top, rel); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func listNonScratchUntracked(ctx context.Context, top string) ([]string, error) {
	out, err := gitBytes(ctx, top, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, raw := range strings.Split(string(out), "\x00") {
		if raw == "" {
			continue
		}
		rel := filepath.ToSlash(raw)
		if rel == ".agents/scratch" || strings.HasPrefix(rel, ".agents/scratch/") {
			continue
		}
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	return paths, nil
}

func hashUntrackedVerifyEntry(h io.Writer, top, rel string) error {
	p := filepath.Join(top, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, lerr := os.Readlink(p)
		if lerr != nil {
			return lerr
		}
		fmt.Fprintf(h, "\x00L\x00%s\x00%d\x00%s", rel, len(target), target)
		return nil
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	f, err := trail.OpenRegular(p)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(h, "\x00U\x00%s\x00%d\x00%o\x00", rel, info.Size(), info.Mode().Perm())
	_, err = io.Copy(h, f)
	return err
}

func isStampFresh(ctx context.Context, top string, st Stamp) (bool, error) {
	if !st.OK || st.TreeSHA256 == "" {
		return false, nil
	}
	cur, err := search.ComputeGoTreeState(top)
	if err != nil {
		return false, err
	}
	if isGoWorkspace(top, cur) {
		return st.TreeSHA256 == cur.TreeSHA256, nil
	}
	if st.GitTreeSHA256 == "" {
		return false, nil
	}
	gitCur, err := computeGitTreeDigest(ctx, top)
	if err != nil {
		return false, err
	}
	return st.GitTreeSHA256 == gitCur && st.TreeSHA256 == st.GitTreeSHA256, nil
}
