package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	maxIntentTouchedFiles        = 64
	maxIntentUntrackedFileBytes  = 32 << 10
	maxIntentUntrackedTotalBytes = maxGateJudgeDiffBytes
)

type intentDirtyEntry struct{ xy, path, origPath, digest string }

type intentDirtySnapshot struct {
	head, branch, gitIndexSHA, treeSHA string
	entries                            []intentDirtyEntry
	untrackedPaths, excludedTracked    []string
	touchedFiles                       []trail.IntentTouchedFile
	hasTracked, touchedTruncated       bool
}

func intentSnapshotDirtyTree(ctx context.Context, top string) (intentDirtySnapshot, error) {
	head, err := gitLine(ctx, top, "--no-optional-locks", "rev-parse", "--verify", "HEAD")
	if err != nil {
		return intentDirtySnapshot{}, refusef("resolve HEAD: %v", err)
	}
	branch, _ := gitLine(ctx, top, "--no-optional-locks", "symbolic-ref", "--short", "-q", "HEAD")
	gitDir, err := gitLine(ctx, top, "--no-optional-locks", "rev-parse", "--path-format=absolute", "--absolute-git-dir")
	if err != nil {
		return intentDirtySnapshot{}, refusef("resolve git-dir: %v", err)
	}
	statusOut, err := gitBytes(ctx, top, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return intentDirtySnapshot{}, err
	}
	gitIdxSHA, err := intentGitIndexSHA256(gitDir)
	if err != nil {
		return intentDirtySnapshot{}, err
	}
	entries, excludedTracked, err := intentParsePorcelainZ(ctx, top, statusOut)
	if err != nil {
		return intentDirtySnapshot{}, err
	}
	snap := intentDirtySnapshot{head: head, branch: branch, gitIndexSHA: gitIdxSHA, excludedTracked: excludedTracked}
	return snap, intentHashDirtyEntries(top, entries, &snap)
}

func intentGitIndexSHA256(gitDir string) (string, error) {
	f, err := trail.OpenRegular(filepath.Join(gitDir, "index"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", refusef("read git index: %v", err)
	}
	defer f.Close()
	return intentSHA256Reader(f)
}

func intentParsePorcelainZ(ctx context.Context, top string, raw []byte) ([]intentDirtyEntry, []string, error) {
	tokens := bytes.Split(raw, []byte{0})
	var entries []intentDirtyEntry
	var excluded []string
	for i := 0; i < len(tokens); i++ {
		tok := string(tokens[i])
		if len(tok) < 4 || tok[2] != ' ' {
			continue
		}
		xy, rawPath, orig := tok[:2], filepath.ToSlash(tok[3:]), ""
		if strings.ContainsAny(xy, "RC") && i+1 < len(tokens) {
			i++
			orig = filepath.ToSlash(string(tokens[i]))
		}
		sub, ex, err := intentClassifyStatusEntry(ctx, top, xy, rawPath, orig)
		if err != nil {
			return nil, nil, err
		}
		entries, excluded = append(entries, sub...), append(excluded, ex...)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	return entries, excluded, nil
}

func intentClassifyStatusEntry(ctx context.Context, top, xy, rawPath, orig string) ([]intentDirtyEntry, []string, error) {
	if xy == "??" && strings.HasSuffix(rawPath, "/") {
		sub, err := intentExpandUntrackedDir(ctx, top, strings.TrimSuffix(rawPath, "/"))
		return sub, nil, err
	}
	rel := strings.TrimSuffix(rawPath, "/")
	if intentIsExcludedPath(rel) || (orig != "" && intentIsExcludedPath(orig)) {
		if xy == "??" {
			return nil, nil, nil
		}
		if orig != "" {
			return nil, []string{rel, orig}, nil
		}
		return nil, []string{rel}, nil
	}
	return []intentDirtyEntry{{xy: xy, path: rel, origPath: orig}}, nil, nil
}

func intentExpandUntrackedDir(ctx context.Context, top, dirRel string) ([]intentDirtyEntry, error) {
	if intentIsExcludedPath(dirRel) {
		return nil, nil
	}
	out, err := gitBytes(ctx, top, "--no-optional-locks", "ls-files", "-z", "-o", "--exclude-standard", "--", dirRel)
	if err != nil {
		return nil, err
	}
	var entries []intentDirtyEntry
	for _, b := range bytes.Split(out, []byte{0}) {
		if rel := filepath.ToSlash(string(b)); rel != "" && !intentIsExcludedPath(rel) {
			entries = append(entries, intentDirtyEntry{xy: "??", path: rel})
		}
	}
	return entries, nil
}

func intentIsExcludedPath(rel string) bool {
	c := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./"))
	low := strings.ToLower(c)
	return c == "" || c == "." || low == ".agents/scratch" || strings.HasPrefix(low, ".agents/scratch/") || harness.SecretShaped(path.Base(c))
}

func intentHashDirtyEntries(top string, entries []intentDirtyEntry, snap *intentDirtySnapshot) error {
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return err
	}
	defer fsRoot.Close()
	h := sha256.New()
	fmt.Fprintf(h, "head\x00%s\x00index\x00%s\x00", snap.head, snap.gitIndexSHA)
	for i := range entries {
		e := &entries[i]
		e.digest = intentDigestFile(fsRoot, top, e.path)
		fmt.Fprintf(h, "%s\t%s\t%s\t%s\x00", e.xy, e.path, e.origPath, e.digest)
		if e.xy == "??" {
			snap.untrackedPaths = append(snap.untrackedPaths, e.path)
		} else {
			snap.hasTracked = true
		}
		if len(snap.touchedFiles) < maxIntentTouchedFiles {
			snap.touchedFiles = append(snap.touchedFiles, trail.IntentTouchedFile{Path: e.path, SHA256: e.digest})
		} else {
			snap.touchedTruncated = true
		}
	}
	snap.entries, snap.treeSHA = entries, hex.EncodeToString(h.Sum(nil))
	return nil
}

func intentDigestFile(fsRoot *os.Root, top, rel string) string {
	local := filepath.FromSlash(rel)
	fi, err := fsRoot.Lstat(local)
	if errors.Is(err, os.ErrNotExist) {
		return "DELETED"
	}
	if err != nil {
		return "ERR:" + err.Error()
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return intentDigestSymlink(os.Readlink, filepath.Join(top, local))
	}
	if !fi.Mode().IsRegular() {
		return "MODE:" + fi.Mode().Type().String()
	}
	f, err := fsRoot.Open(local)
	if err != nil {
		return "ERR:" + err.Error()
	}
	defer f.Close()
	if sum, err := intentSHA256Reader(f); err == nil {
		return sum
	}
	return "ERR:read"
}

func intentDigestSymlink(readlink func(string) (string, error), path string) string {
	target, err := readlink(path)
	if err != nil {
		return "ERR:" + err.Error()
	}
	return "SYMLINK:" + intentSHA256Hex(target)
}

func intentDirtyDiffArgs(subcmd string, extra, tailArgs []string) []string {
	args := append([]string{"--no-optional-locks", "-c", "core.quotePath=false", subcmd}, extra...)
	return append(append(args, "-M", "--no-color", "--no-ext-diff"), tailArgs...)
}

func intentJoinDirtySections(staged, unstaged []byte) string {
	s, u := string(staged), string(unstaged)
	switch {
	case s != "" && u != "":
		return "=== staged (HEAD..index) ===\n" + s + "\n=== unstaged (index..worktree) ===\n" + u
	case s != "":
		return s
	default:
		return u
	}
}

func intentDirtyDiffAndStat(ctx context.Context, root string, tailArgs []string) (string, string, error) {
	headTail := append([]string{"HEAD"}, tailArgs...)
	staged, err := gitBytes(ctx, root, intentDirtyDiffArgs("diff-index", []string{"--cached", "-p"}, headTail)...)
	if err != nil {
		return "", "", err
	}
	unstaged, err := gitBytes(ctx, root, intentDirtyDiffArgs("diff-files", []string{"-p"}, tailArgs)...)
	if err != nil {
		return "", "", err
	}
	diff := intentJoinDirtySections(staged, unstaged)
	if len(diff) <= maxGateJudgeDiffBytes/4 {
		return diff, "", nil
	}
	var stStat, unStat []byte
	if len(staged) > 0 {
		if stStat, err = gitBytes(ctx, root, intentDirtyDiffArgs("diff-index", []string{"--cached", "--stat"}, headTail)...); err != nil {
			return "", "", err
		}
	}
	if len(unstaged) > 0 {
		if unStat, err = gitBytes(ctx, root, intentDirtyDiffArgs("diff-files", []string{"--stat"}, tailArgs)...); err != nil {
			return "", "", err
		}
	}
	return diff, intentJoinDirtySections(stStat, unStat), nil
}

func intentGitDiffAndStat(ctx context.Context, root string, refArgs, tailArgs []string) (string, string, error) {
	if len(refArgs) == 1 && refArgs[0] == "HEAD" {
		return intentDirtyDiffAndStat(ctx, root, tailArgs)
	}
	base := []string{"--no-optional-locks", "-c", "core.quotePath=false", "diff"}
	tail := append(append([]string{}, refArgs...), tailArgs...)
	out, err := gitBytes(ctx, root, append(append(append([]string{}, base...), "--no-color", "--no-ext-diff"), tail...)...)
	if err != nil || len(out) <= maxGateJudgeDiffBytes/4 {
		return string(out), "", err
	}
	statOut, sErr := gitBytes(ctx, root, append(append(append([]string{}, base...), "--stat", "--no-color", "--no-ext-diff"), tail...)...)
	return string(out), string(statOut), sErr
}

func intentExcludePathspecs(excluded []string) []string {
	specs := []string{"--", ".", ":(exclude).agents/scratch", ":(exclude).agents/scratch/**"}
	seen := make(map[string]bool, len(excluded))
	for _, p := range excluded {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		specs = append(specs, ":(literal,exclude)"+p)
	}
	return specs
}

func intentBranchDiffPathspecs(ctx context.Context, root, mergeBase, head string) ([]string, error) {
	out, err := gitBytes(ctx, root, "--no-optional-locks", "-c", "core.quotePath=false", "diff", "--name-only", "-z", mergeBase+".."+head)
	if err != nil {
		return nil, err
	}
	var excluded []string
	for _, b := range bytes.Split(out, []byte{0}) {
		if p := filepath.ToSlash(string(b)); p != "" && intentIsExcludedPath(p) {
			excluded = append(excluded, p)
		}
	}
	return intentExcludePathspecs(excluded), nil
}

func intentReadDirtyContent(ctx context.Context, top string, snap intentDirtySnapshot) (diff, stat, untracked string, err error) {
	if snap.hasTracked {
		if diff, stat, err = intentGitDiffAndStat(ctx, top, []string{"HEAD"}, intentExcludePathspecs(snap.excludedTracked)); err != nil {
			return "", "", "", err
		}
	}
	if len(snap.untrackedPaths) > 0 {
		untracked, err = intentReadUntrackedPreviews(top, snap.untrackedPaths)
	}
	return diff, stat, untracked, err
}

func intentReadUntrackedPreviews(top string, paths []string) (string, error) {
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return "", err
	}
	defer fsRoot.Close()
	var b strings.Builder
	for _, rel := range paths {
		if b.Len() >= maxIntentUntrackedTotalBytes {
			fmt.Fprintf(&b, "+++ untracked: %s (omitted: preview cap reached)\n", rel)
			continue
		}
		b.WriteString(intentReadOneUntracked(fsRoot, rel))
	}
	return b.String(), nil
}

func intentReadOneUntracked(fsRoot *os.Root, rel string) string {
	fi, err := fsRoot.Lstat(filepath.FromSlash(rel))
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Sprintf("+++ untracked: %s (skipped: non-regular/unreadable)\n", rel)
	}
	f, err := fsRoot.Open(filepath.FromSlash(rel))
	if err != nil {
		return fmt.Sprintf("+++ untracked: %s (open error: %v)\n", rel, err)
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxIntentUntrackedFileBytes+1))
	if err != nil || bytes.IndexByte(buf, 0) >= 0 {
		return fmt.Sprintf("+++ untracked: %s ([binary/unreadable untracked file: %d bytes])\n", rel, fi.Size())
	}
	note := ""
	if len(buf) > maxIntentUntrackedFileBytes {
		buf, note = trail.TruncateUTF8Bytes(buf, maxIntentUntrackedFileBytes), "\n... [file preview truncated]"
	}
	body := strings.TrimRight(strings.ToValidUTF8(string(buf), "\ufffd"), "\n")
	return fmt.Sprintf("+++ untracked: %s (%d bytes)\n%s%s\n", rel, fi.Size(), body, note)
}

func intentSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func intentSHA256Reader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
