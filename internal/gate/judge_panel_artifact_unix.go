//go:build unix

package gate

import (
	"os"
	"syscall"
)

func panelOpenArtifactFile(dir *os.Root, name string) (*os.File, error) {
	return dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0o600)
}
