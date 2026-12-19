package gate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// VerifyLockRelPath is the workspace-relative path of the in-flight verify lock
// written while `fyr verify` runs so the Stop hook allows turn termination.
const VerifyLockRelPath = ".agents/scratch/verify.lock"

// VerifyLock records an active `fyr verify` run bound to the current PID and
// source tree digest.
type VerifyLock struct {
	PID        int    `json:"pid"`
	TreeSHA256 string `json:"treeSha256"`
	StartedAt  string `json:"startedAt"`
}

func ensureVerifyLockNotSymlink(root string) error {
	p := filepath.Join(root, filepath.FromSlash(VerifyLockRelPath))
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return refusef("verify lock path %s is not a regular file", p)
	}
	return nil
}

func acquireVerifyLock(root, treeSHA string, nowFn func() time.Time) (func(), error) {
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, err
	}
	if err := ensureVerifyLockNotSymlink(root); err != nil {
		return nil, err
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return nil, err
	}
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, err
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	data, err := json.Marshal(VerifyLock{
		PID:        os.Getpid(),
		TreeSHA256: treeSHA,
		StartedAt:  nowFn().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(root, filepath.FromSlash(VerifyLockRelPath))
	ownedInfo, err := writeVerifyLockTemp(root, scratchDir, lockPath, append(data, '\n'))
	if err != nil {
		return nil, err
	}
	return func() { releaseOwnedVerifyLock(root, lockPath, ownedInfo) }, nil
}

func writeVerifyLockTemp(root, scratchDir, lockPath string, data []byte) (os.FileInfo, error) {
	tmp, err := os.CreateTemp(scratchDir, "verify.lock.*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return nil, err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	ownedInfo, err := os.Lstat(tmpName)
	if err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := ensureVerifyLockNotSymlink(root); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	if err := os.Rename(tmpName, lockPath); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	return ownedInfo, nil
}

func releaseOwnedVerifyLock(root, lockPath string, ownedInfo os.FileInfo) {
	if checkScratchNoSymlinks(root) != nil {
		return
	}
	curInfo, err := os.Lstat(lockPath)
	if err != nil || curInfo.Mode()&os.ModeSymlink != 0 || !curInfo.Mode().IsRegular() {
		return
	}
	if !os.SameFile(ownedInfo, curInfo) {
		return
	}
	_ = os.Remove(lockPath)
}
