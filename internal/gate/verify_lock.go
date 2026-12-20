package gate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// verifyLockRelPath is the workspace-relative path of the in-flight verify lock
// written while `fyr verify` runs so the Stop hook allows turn termination.
const verifyLockRelPath = ".agents/scratch/verify.lock"

const verifyLockFileName = "verify.lock"

// verifyLock records an active `fyr verify` run bound to the current PID and
// source tree digest.
type verifyLock struct {
	PID        int    `json:"pid"`
	TreeSHA256 string `json:"treeSha256"`
	StartedAt  string `json:"startedAt"`
}

func ensureVerifyLockNotSymlink(root string) error {
	p := filepath.Join(root, filepath.FromSlash(verifyLockRelPath))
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

func verifyLockTempName() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("verify.lock.%d.%s", os.Getpid(), hex.EncodeToString(b[:])), nil
}

func openScratchRoot(root string) (*os.Root, error) {
	curRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, refusef("open verify lock scratch dir: %v", err)
	}
	for _, seg := range []string{".agents", "scratch"} {
		next, err := panelStepNoSymlinkDir(curRoot, seg)
		_ = curRoot.Close()
		if err != nil {
			return nil, refusef("open verify lock scratch dir: %v", err)
		}
		curRoot = next
	}
	return curRoot, nil
}

func acquireVerifyLock(root, treeSHA string, nowFn func() time.Time) (func(), error) {
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, err
	}
	dirRoot, err := openScratchRoot(root)
	if err != nil {
		return nil, err
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	f, ownedInfo, err := createAndPlaceVerifyLock(root, scratchDir, dirRoot, treeSHA, nowFn)
	if err != nil {
		_ = dirRoot.Close()
		return nil, err
	}
	return func() { releaseOwnedVerifyLock(dirRoot, f, ownedInfo) }, nil
}

func createAndPlaceVerifyLock(root, scratchDir string, dirRoot *os.Root, treeSHA string, nowFn func() time.Time) (*os.File, os.FileInfo, error) {
	if info, err := dirRoot.Lstat(verifyLockFileName); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, nil, refusef("verify lock path %s is not a regular file", verifyLockRelPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	tmpName, err := verifyLockTempName()
	if err != nil {
		return nil, nil, err
	}
	f, err := dirRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, refusef("create verify lock temp: %v", err)
	}
	fail := func(err error) (*os.File, os.FileInfo, error) {
		unlockVerifyFile(f)
		_ = f.Close()
		_ = dirRoot.Remove(tmpName)
		return nil, nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if held, err := lockVerifyFile(f); err != nil || !held {
		return fail(refusef("lock verify temp file: %v", err))
	}
	if err := writeVerifyLockPayload(f, treeSHA, nowFn); err != nil {
		return fail(err)
	}
	ownedInfo, err := f.Stat()
	if err != nil || !ownedInfo.Mode().IsRegular() {
		return fail(refusef("stat verify lock temp: %v", err))
	}
	if err := checkScratchNoSymlinks(root); err != nil {
		return fail(err)
	}
	if err := os.Rename(filepath.Join(scratchDir, tmpName), filepath.Join(scratchDir, verifyLockFileName)); err != nil {
		return fail(err)
	}
	return f, ownedInfo, nil
}

func writeVerifyLockPayload(f *os.File, treeSHA string, nowFn func() time.Time) error {
	if nowFn == nil {
		nowFn = time.Now
	}
	data, err := json.Marshal(verifyLock{
		PID:        os.Getpid(),
		TreeSHA256: treeSHA,
		StartedAt:  nowFn().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func releaseOwnedVerifyLock(dirRoot *os.Root, f *os.File, ownedInfo os.FileInfo) {
	defer func() {
		unlockVerifyFile(f)
		if f != nil {
			_ = f.Close()
		}
		if dirRoot != nil {
			_ = dirRoot.Close()
		}
	}()
	if dirRoot == nil || ownedInfo == nil {
		return
	}
	curInfo, err := dirRoot.Lstat(verifyLockFileName)
	if err != nil || curInfo.Mode()&os.ModeSymlink != 0 || !curInfo.Mode().IsRegular() {
		return
	}
	if !os.SameFile(ownedInfo, curInfo) {
		return
	}
	_ = dirRoot.Remove(verifyLockFileName)
}
