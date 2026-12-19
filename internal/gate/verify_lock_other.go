//go:build !unix

package gate

import "os"

func lockVerifyFile(*os.File) (bool, error) { return true, nil }
func unlockVerifyFile(*os.File)             {}
