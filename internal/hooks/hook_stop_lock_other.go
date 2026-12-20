//go:build !unix

package hooks

import "os"

// verifyLockOpenFlags falls back to plain O_RDONLY where O_NOFOLLOW and
// O_NONBLOCK do not exist; release targets are unix.
const verifyLockOpenFlags = os.O_RDONLY

func verifyLockFlockHeld(*os.File) bool   { return true }
func verifyLockSignalOwnedAlive(int) bool { return false }
