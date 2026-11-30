package dream

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const todoSyncCommitSubject = "chore(fyr): sync TODO and LOG"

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
	return todoSyncWriteAndCommit(home, top, headBefore, now, logEntry)
}

func todoSyncWriteAndCommit(home, top, headBefore string, now time.Time, logEntry *trail.LogEntry) (TodoLogSyncResult, error) {
	syncRes, err := brain.SyncRepoTodoAndLog(brain.Options{
		Home: home,
		Dir:  top,
		Now:  func() time.Time { return now },
	}, logEntry)
	if err != nil {
		return TodoLogSyncResult{Root: top}, err
	}
	if syncRes.Skipped != "" {
		return TodoLogSyncResult{Root: top, Skipped: syncRes.Skipped}, nil
	}
	paths := todoSyncChangedPaths(syncRes)
	if len(paths) == 0 {
		return TodoLogSyncResult{Root: top}, nil
	}
	if skip := todoSyncVerifyBeforeCommit(top, headBefore, paths); skip != "" {
		return TodoLogSyncResult{
			Root: top, TodoChanged: syncRes.TodoChanged, LogChanged: syncRes.LogChanged, Skipped: skip,
		}, nil
	}
	if err := todoSyncCommitPaths(top, paths); err != nil {
		return TodoLogSyncResult{Root: top, TodoChanged: syncRes.TodoChanged, LogChanged: syncRes.LogChanged}, err
	}
	return TodoLogSyncResult{Root: top, TodoChanged: syncRes.TodoChanged, LogChanged: syncRes.LogChanged, Committed: true}, nil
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
	if !todoSyncIndexEmpty(top) || !todoSyncUntrackedAllowed(top, paths) {
		return "checkout moved"
	}
	return todoSyncVerifyRegularPaths(top, paths)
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

func todoSyncCommitPaths(top string, paths []string) error {
	addArgs := append([]string{"add", "--"}, paths...)
	if _, err := todoSyncGitBytes(top, nil, addArgs...); err != nil {
		return err
	}
	stagedOut, err := todoSyncGitBytes(top, nil, "diff-index", "--cached", "--name-only", "-z", "HEAD")
	if err != nil {
		return err
	}
	if !todoSyncStagedOnly(stagedOut, paths) {
		return errors.New("unexpected paths staged for TODO/LOG sync")
	}
	userName := cmp.Or(todoSyncGitConfig(top, "user.name"), "fyr")
	userEmail := cmp.Or(todoSyncGitConfig(top, "user.email"), "fyr@localhost")
	env := []string{
		"GIT_AUTHOR_NAME=" + userName,
		"GIT_AUTHOR_EMAIL=" + userEmail,
		"GIT_COMMITTER_NAME=" + userName,
		"GIT_COMMITTER_EMAIL=" + userEmail,
	}
	commitArgs := append([]string{"commit", "--no-verify", "-m", todoSyncCommitSubject, "--"}, paths...)
	_, err = todoSyncGitBytes(top, env, commitArgs...)
	return err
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
	base := []string{
		"--no-replace-objects",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.commitGraph=false",
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgSign=false",
	}
	cmd := trail.Command(top, append(base, args...)...)
	cmd.Env = append(append(cmd.Env, "GIT_GRAFT_FILE="+os.DevNull, "GIT_TERMINAL_PROMPT=0"), extraEnv...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		stderr := ""
		if errors.As(err, &ee) {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return out, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, stderr)
	}
	return out, nil
}
