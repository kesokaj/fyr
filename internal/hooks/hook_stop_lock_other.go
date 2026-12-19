//go:build !unix

package hooks

import "os"

func verifyLockFlockHeld(*os.File) bool   { return true }
func verifyLockSignalOwnedAlive(int) bool { return false }
