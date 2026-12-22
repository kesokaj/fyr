package dream

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

var todoSyncTargetFiles = []string{"DREAM.md", "TODO.md"}

func todoSyncResolveCheckout(root string) (top, skip string) {
	if strings.TrimSpace(root) == "" || root == search.GlobalWorkspace {
		return "", "no checkout"
	}
	_, top, err := trail.Roots(root)
	if err != nil {
		if errors.Is(err, trail.ErrNotCheckout) {
			return "", "not a git checkout"
		}
		return "", "invalid checkout"
	}
	return top, ""
}

func todoSyncChangedPaths(res brain.TodoSyncResult) []string {
	var paths []string
	if res.DreamChanged {
		paths = append(paths, "DREAM.md")
	}
	if res.TodoChanged {
		paths = append(paths, "TODO.md")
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
	if err != nil {
		return false, err
	}
	dreamOK, err := todoSyncCheckRegular(fsRoot, "DREAM.md")
	if err != nil {
		return false, err
	}
	return todoOK || dreamOK, nil
}

func todoSyncAppendActivityLog(home, top string, now time.Time, logEntry *trail.LogEntry) (bool, error) {
	if logEntry == nil {
		return false, nil
	}
	return brain.AppendActivityLog(brain.Options{
		Home: home,
		Dir:  top,
		Now:  func() time.Time { return now },
	}, *logEntry)
}

func todoSyncCommitIfChanged(top, headBefore string, now time.Time, snaps map[string]todoSyncSnapshot, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	if skip, err := preflightLockStatus(top, now); err != nil {
		todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
		return "", err
	} else if skip != "" {
		todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
		return skip, nil
	}
	if skip := todoSyncVerifyBeforeCommit(top, headBefore, paths); skip != "" {
		todoSyncRestoreSnapshots(top, headBefore, snaps, paths)
		return skip, nil
	}
	if err := todoSyncCommitPaths(top, headBefore, paths); err != nil {
		todoSyncRollbackIndexAndFiles(top, headBefore, snaps, paths)
		return "", err
	}
	return "", nil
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
