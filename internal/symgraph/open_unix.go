//go:build unix

package symgraph

import "syscall"

// symOpenNonBlock avoids blocking on a FIFO swapped in after Lstat, and
// symOpenNoFollow closes the intra-root symlink TOCTOU window before f.Stat.
const (
	symOpenNonBlock = syscall.O_NONBLOCK
	symOpenNoFollow = syscall.O_NOFOLLOW
)
