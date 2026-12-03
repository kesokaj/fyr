package dream

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	todoSyncCommitSubject    = "chore(fyr): sync TODO and LOG"
	todoSyncMaxSnapshotBytes = 16 << 20
)

// TodoLogSyncResult reports the outcome of syncing TODO.md and LOG.md on a
// clean main checkout.
type TodoLogSyncResult struct {
	Root        string
	TodoChanged bool
	LogChanged  bool
	Committed   bool
	Skipped     string
}

// SyncCleanMainTodoAndLog updates TODO.md and optional LOG.md entry in root
// only when root is a clean git checkout on refs/heads/main, committing only
// the changed files without pushing.
func SyncCleanMainTodoAndLog(home, root string, now time.Time, logEntry *trail.LogEntry) (TodoLogSyncResult, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if strings.TrimSpace(root) == "" || root == search.GlobalWorkspace {
		return TodoLogSyncResult{Root: root, Skipped: "no checkout"}, nil
	}
	_, top, err := trail.Roots(root)
	if err != nil {
		if errors.Is(err, trail.ErrNotCheckout) {
			return TodoLogSyncResult{Root: root, Skipped: "not a git checkout"}, nil
		}
		return TodoLogSyncResult{Root: root, Skipped: "invalid checkout"}, nil
	}
	if skip, err := preflightLockStatus(top, now); err != nil {
		return TodoLogSyncResult{Root: top}, err
	} else if skip != "" {
		return TodoLogSyncResult{Root: top, Skipped: skip}, nil
	}
	hasTodo, err := todoSyncCheckTargetFiles(top)
	if err != nil {
		return TodoLogSyncResult{Root: top}, err
	}
	if !hasTodo {
		return TodoLogSyncResult{Root: top, Skipped: "no TODO.md"}, nil
	}
	headBefore, skip := todoSyncCheckCleanMain(top)
	if skip != "" {
		return TodoLogSyncResult{Root: top, Skipped: skip}, nil
	}
	if why := activityWithin(home, home, search.Project{Root: top}, now, activeSyncWindow); why != "" {
		return TodoLogSyncResult{Root: top, Skipped: "active session (" + why + ")"}, nil
	}
	return todoSyncWriteAndCommit(home, top, headBefore, now, logEntry)
}

type todoSyncSnapshot struct {
	existed bool
	perm    os.FileMode
	data    []byte
}

func todoSyncWriteAndCommit(home, top, headBefore string, now time.Time, logEntry *trail.LogEntry) (TodoLogSyncResult, error) {
	snaps := todoSyncCaptureSnapshots(top, []string{"TODO.md", "LOG.md"})
	syncRes, err := brain.SyncRepoTodoAndLog(brain.Options{
		Home: home,
		Dir:  top,
		Now:  func() time.Time { return now },
	}, logEntry)
	if err != nil {
		todoSyncRestoreSnapshots(top, headBefore, snaps, []string{"TODO.md", "LOG.md"})
		return TodoLogSyncResult{Root: top}, err
	}
	paths := todoSyncChangedPaths(syncRes)
	if syncRes.Skipped != "" || len(paths) == 0 {
		return TodoLogSyncResult{Root: top, Skipped: syncRes.Skipped}, nil
	}
	if skip, err := preflightLockStatus(top, now); err != nil {
		todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
		return TodoLogSyncResult{Root: top}, err
	} else if skip != "" {
		todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
		return TodoLogSyncResult{Root: top, Skipped: skip}, nil
	}
	if skip := todoSyncVerifyBeforeCommit(top, headBefore, paths); skip != "" {
		todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
		return TodoLogSyncResult{Root: top, Skipped: skip}, nil
	}
	if err := todoSyncCommitPaths(top, headBefore, paths); err != nil {
		todoSyncRollbackIndexAndFiles(top, headBefore, snaps, paths)
		return TodoLogSyncResult{Root: top}, err
	}
	return TodoLogSyncResult{Root: top, TodoChanged: syncRes.TodoChanged, LogChanged: syncRes.LogChanged, Committed: true}, nil
}

func todoSyncOpenRegular(fsRoot *os.Root, top, name string) (*os.File, os.FileInfo, error) {
	fi, err := fsRoot.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%w: %s is a symlink", trail.ErrStampSymlink, name)
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, name)
	}
	f, err := trail.OpenRegular(filepath.Join(top, name))
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(fi, finfo) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: %s changed during open", trail.ErrStampNotRegular, name)
	}
	return f, fi, nil
}

func todoSyncCaptureSnapshots(top string, names []string) map[string]todoSyncSnapshot {
	out := make(map[string]todoSyncSnapshot, len(names))
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return out
	}
	defer fsRoot.Close()
	for _, name := range names {
		f, fi, err := todoSyncOpenRegular(fsRoot, top, name)
		if errors.Is(err, os.ErrNotExist) {
			out[name] = todoSyncSnapshot{existed: false}
			continue
		}
		if err != nil {
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(f, todoSyncMaxSnapshotBytes+1))
		_ = f.Close()
		if rerr == nil && len(data) <= todoSyncMaxSnapshotBytes {
			out[name] = todoSyncSnapshot{existed: true, perm: fi.Mode().Perm(), data: data}
		}
	}
	return out
}

func todoSyncSameCleanHead(top, headBefore string) bool {
	if headBefore == "" || todoSyncInProgressOp(top) != "" {
		return false
	}
	ref, err := todoSyncGitLine(top, "symbolic-ref", "-q", "HEAD")
	if err != nil || ref != "refs/heads/main" {
		return false
	}
	headNow, err := todoSyncGitLine(top, "rev-parse", "--verify", "HEAD")
	return err == nil && headNow == headBefore
}

func todoSyncRestoreSnapshots(top, headBefore string, snaps map[string]todoSyncSnapshot, paths []string) {
	if len(snaps) == 0 || !todoSyncSameCleanHead(top, headBefore) {
		return
	}
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return
	}
	defer fsRoot.Close()
	for _, p := range paths {
		snap, ok := snaps[p]
		if !ok {
			continue
		}
		todoSyncRestoreOne(fsRoot, top, snap, p)
	}
}

func todoSyncCanReplaceRegular(fsRoot *os.Root, p string) bool {
	fi, err := fsRoot.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.Mode().IsRegular()
}

func todoSyncWriteTemp(tmp *os.File, data []byte, perm os.FileMode) error {
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	return tmp.Close()
}

func todoSyncRestoreOne(fsRoot *os.Root, top string, snap todoSyncSnapshot, p string) {
	if !snap.existed {
		if fi, err := fsRoot.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.Mode().IsRegular() {
			_ = fsRoot.Remove(p)
		}
		return
	}
	if !todoSyncCanReplaceRegular(fsRoot, p) {
		return
	}
	perm := snap.perm
	if perm == 0 {
		perm = 0o644
	}
	tmp, err := os.CreateTemp(top, "."+p+".*.tmp")
	if err != nil {
		return
	}
	tmpName, renamed := tmp.Name(), false
	defer func() {
		if !renamed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := todoSyncWriteTemp(tmp, snap.data, perm); err != nil {
		return
	}
	if !todoSyncCanReplaceRegular(fsRoot, p) {
		return
	}
	if os.Rename(tmpName, filepath.Join(top, p)) == nil {
		renamed = true
	}
}

func todoSyncRollbackIndexAndFiles(top, headBefore string, snaps map[string]todoSyncSnapshot, paths []string) {
	if !todoSyncSameCleanHead(top, headBefore) {
		return
	}
	for _, p := range paths {
		if _, err := todoSyncGitBytes(top, nil, "cat-file", "-e", "HEAD:"+p); err == nil {
			_, _ = todoSyncGitBytes(top, nil, "reset", "-q", "HEAD", "--", p)
		} else {
			_, _ = todoSyncGitBytes(top, nil, "update-index", "--force-remove", "--", p)
		}
	}
	todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
}

func todoSyncChangedPaths(res brain.TodoSyncResult) []string {
	var paths []string
	if res.TodoChanged {
		paths = append(paths, "TODO.md")
	}
	if res.LogChanged {
		paths = append(paths, "LOG.md")
	}
	return paths
}

func todoSyncCheckTargetFiles(top string) (bool, error) {
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return false, err
	}
	defer fsRoot.Close()
	todoOK, err := todoSyncCheckRegular(fsRoot, "TODO.md")
	if err != nil || !todoOK {
		return todoOK, err
	}
	if _, err := todoSyncCheckRegular(fsRoot, "LOG.md"); err != nil {
		return false, err
	}
	return true, nil
}

func todoSyncCheckRegular(fsRoot *os.Root, name string) (bool, error) {
	fi, err := fsRoot.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: %s is a symlink", trail.ErrStampSymlink, name)
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%w: %s is not a regular file", trail.ErrStampNotRegular, name)
	}
	return true, nil
}

func todoSyncCheckCleanMain(top string) (headBefore, skip string) {
	if op := todoSyncInProgressOp(top); op != "" {
		return "", op
	}
	ref, err := todoSyncGitLine(top, "symbolic-ref", "-q", "HEAD")
	if err != nil || ref != "refs/heads/main" {
		return "", "non-main branch"
	}
	head, err := todoSyncGitLine(top, "rev-parse", "--verify", "HEAD")
	if err != nil || head == "" {
		return "", "no commits on main"
	}
	dirty, err := trail.Dirty(top)
	if err != nil {
		return "", "dirty check failed"
	}
	if dirty {
		return "", "dirty tree"
	}
	return head, ""
}

func todoSyncInProgressOp(top string) string {
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		gp, err := todoSyncGitLine(top, "rev-parse", "--path-format=absolute", "--git-path", name)
		if err != nil {
			return "git check failed"
		}
		if _, err := os.Lstat(gp); err == nil {
			return "operation in progress (" + name + ")"
		}
	}
	return ""
}

func todoSyncVerifyBeforeCommit(top, headBefore string, paths []string) string {
	if op := todoSyncInProgressOp(top); op != "" {
		return "checkout moved"
	}
	ref, err := todoSyncGitLine(top, "symbolic-ref", "-q", "HEAD")
	if err != nil || ref != "refs/heads/main" {
		return "checkout moved"
	}
	headNow, err := todoSyncGitLine(top, "rev-parse", "--verify", "HEAD")
	if err != nil || headNow != headBefore {
		return "checkout moved"
	}
	if !todoSyncIndexEmpty(top) || !todoSyncUntrackedAllowed(top, paths) || !todoSyncOtherTrackedClean(top, paths) {
		return "checkout moved"
	}
	return todoSyncVerifyRegularPaths(top, paths)
}

func todoSyncOtherTrackedClean(top string, skipPaths []string) bool {
	tree, err := todoSyncGitBytes(top, nil, "ls-tree", "-r", "-z", "--full-tree", "HEAD")
	if err != nil {
		return false
	}
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return false
	}
	defer fsRoot.Close()
	checkPaths, wantBlobs, ok := todoSyncCollectTracked(fsRoot, tree, skipPaths)
	if !ok {
		return false
	}
	return todoSyncCheckHashesNoFilter(top, checkPaths, wantBlobs)
}

func todoSyncCollectTracked(fsRoot *os.Root, tree []byte, skipPaths []string) (paths, blobs []string, ok bool) {
	for _, rec := range strings.Split(string(tree), "\x00") {
		meta, p, cut := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !cut || len(f) != 3 || slices.Contains(skipPaths, p) || f[0] == "160000" {
			continue
		}
		info, err := fsRoot.Lstat(filepath.FromSlash(p))
		if err != nil {
			return nil, nil, false
		}
		if f[0] == "120000" {
			if info.Mode()&os.ModeSymlink == 0 {
				return nil, nil, false
			}
			continue
		}
		if !info.Mode().IsRegular() || strings.ContainsAny(p, "\n\r") || strings.HasPrefix(p, `"`) {
			return nil, nil, false
		}
		paths, blobs = append(paths, p), append(blobs, f[2])
	}
	return paths, blobs, true
}

func todoSyncCheckHashesNoFilter(top string, paths, wantBlobs []string) bool {
	if len(paths) == 0 {
		return true
	}
	out, err := todoSyncGitStdin(top, strings.NewReader(strings.Join(paths, "\n")+"\n"), "hash-object", "--no-filters", "--stdin-paths")
	if err != nil {
		return false
	}
	got := strings.Fields(string(bytes.TrimSpace(out)))
	if len(got) != len(paths) {
		return false
	}
	for i := range paths {
		if got[i] != wantBlobs[i] {
			return false
		}
	}
	return true
}

func todoSyncVerifyRegularPaths(top string, paths []string) string {
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return "checkout moved"
	}
	defer fsRoot.Close()
	for _, p := range paths {
		if ok, err := todoSyncCheckRegular(fsRoot, p); err != nil || !ok {
			return "checkout moved"
		}
	}
	return ""
}

func todoSyncIndexEmpty(top string) bool {
	out, err := todoSyncGitBytes(top, nil, "diff-index", "--cached", "--name-only", "-z", "HEAD")
	return err == nil && len(out) == 0
}

func todoSyncUntrackedAllowed(top string, allowed []string) bool {
	out, err := todoSyncGitBytes(top, nil, "ls-files", "-z", "-o", "--exclude-standard")
	if err != nil {
		return false
	}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" && !slices.Contains(allowed, p) {
			return false
		}
	}
	return true
}

func todoSyncCommitPaths(top, headBefore string, paths []string) error {
	for _, p := range paths {
		if err := todoSyncStagePathNoFilter(top, p); err != nil {
			return err
		}
	}
	stagedOut, err := todoSyncGitBytes(top, nil, "diff-index", "--cached", "--name-only", "-z", "HEAD")
	if err != nil {
		return err
	}
	if !todoSyncStagedOnly(stagedOut, paths) {
		return errors.New("unexpected paths staged for TODO/LOG sync")
	}
	treeOut, err := todoSyncGitBytes(top, nil, "write-tree")
	if err != nil {
		return err
	}
	userName := cmp.Or(todoSyncGitConfig(top, "user.name"), "fyr")
	userEmail := cmp.Or(todoSyncGitConfig(top, "user.email"), "fyr@localhost")
	env := []string{
		"GIT_AUTHOR_NAME=" + userName,
		"GIT_AUTHOR_EMAIL=" + userEmail,
		"GIT_COMMITTER_NAME=" + userName,
		"GIT_COMMITTER_EMAIL=" + userEmail,
	}
	commitOut, err := todoSyncGitBytes(top, env, "commit-tree", strings.TrimSpace(string(treeOut)), "-p", headBefore, "-m", todoSyncCommitSubject)
	if err != nil {
		return err
	}
	commitOID := strings.TrimSpace(string(commitOut))
	_, err = todoSyncGitBytes(top, env, "update-ref", "-m", "commit: "+todoSyncCommitSubject, "refs/heads/main", commitOID, headBefore)
	return err
}

func todoSyncStagePathNoFilter(top, p string) error {
	if _, err := todoSyncGitBytes(top, nil, "ls-files", "--error-unmatch", "--", p); err != nil {
		if ignored, ierr := todoSyncPathIgnored(top, p); ierr != nil {
			return ierr
		} else if ignored {
			return fmt.Errorf("git stage %s: path is ignored", p)
		}
	}
	fsRoot, err := os.OpenRoot(top)
	if err != nil {
		return err
	}
	defer fsRoot.Close()
	f, fi, err := todoSyncOpenRegular(fsRoot, top, p)
	if err != nil {
		return err
	}
	defer f.Close()
	mode := "100644"
	if fi.Mode()&0o111 != 0 {
		mode = "100755"
	}
	oidOut, err := todoSyncGitStdin(top, f, "hash-object", "--no-filters", "-w", "--stdin")
	if err != nil {
		return err
	}
	oid := strings.TrimSpace(string(oidOut))
	_, err = todoSyncGitBytes(top, nil, "update-index", "--add", "--cacheinfo", mode+","+oid+","+p)
	return err
}

func todoSyncPathIgnored(top, p string) (bool, error) {
	_, err := todoSyncGitBytes(top, nil, "check-ignore", "-q", "--", p)
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func todoSyncStagedOnly(stagedOut []byte, allowed []string) bool {
	count := 0
	for _, p := range strings.Split(string(stagedOut), "\x00") {
		if p == "" {
			continue
		}
		if !slices.Contains(allowed, p) {
			return false
		}
		count++
	}
	return count > 0
}

func todoSyncGitConfig(top, key string) string {
	v, _ := todoSyncGitLine(top, "config", "--get", "--", key)
	return v
}

func todoSyncGitLine(top string, args ...string) (string, error) {
	out, err := todoSyncGitBytes(top, nil, args...)
	return strings.TrimSpace(string(out)), err
}

func todoSyncGitBytes(top string, extraEnv []string, args ...string) ([]byte, error) {
	return todoSyncGitRun(top, nil, extraEnv, args...)
}

func todoSyncGitStdin(top string, stdin io.Reader, args ...string) ([]byte, error) {
	return todoSyncGitRun(top, stdin, nil, args...)
}

func todoSyncGitRun(top string, stdin io.Reader, extraEnv []string, args ...string) ([]byte, error) {
	base := []string{
		"--no-replace-objects",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.attributesFile=",
		"-c", "core.commitGraph=false",
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgSign=false",
	}
	base = append(base, todoSyncFilterOverrideArgs(top)...)
	cmd := trail.Command(top, append(base, args...)...)
	cmd.Stdin = stdin
	cmd.Env = append(append(cmd.Env, "GIT_GRAFT_FILE="+os.DevNull, "GIT_TERMINAL_PROMPT=0"), extraEnv...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		stderr := ""
		if errors.As(err, &ee) {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return out, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, stderr)
	}
	return out, nil
}

func todoSyncFilterOverrideArgs(top string) []string {
	out, err := trail.Command(top, "--no-replace-objects", "config", "--name-only", "--get-regexp", `^filter\..*\.(clean|process|smudge|required)$`).Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	var args []string
	for _, raw := range strings.Split(string(out), "\n") {
		k := strings.TrimSpace(raw)
		if k == "" {
			continue
		}
		if strings.HasSuffix(strings.ToLower(k), ".required") {
			args = append(args, "-c", k+"=false")
		} else {
			args = append(args, "-c", k+"=")
		}
	}
	return args
}
