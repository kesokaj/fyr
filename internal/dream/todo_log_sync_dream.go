package dream

import (
	"errors"
	"fmt"
	"os"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/trail"
)

var todoSyncTargetFiles = []string{"DREAM.md", "TODO.md", "LOG.md"}

func todoSyncChangedPaths(res brain.TodoSyncResult) []string {
	var paths []string
	if res.DreamChanged {
		paths = append(paths, "DREAM.md")
	}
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
	if err != nil {
		return false, err
	}
	dreamOK, err := todoSyncCheckRegular(fsRoot, "DREAM.md")
	if err != nil {
		return false, err
	}
	if !todoOK && !dreamOK {
		return false, nil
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
