//go:build unix

package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func writeFlockedVerifyLock(t *testing.T, path string, pid int, sha string) *os.File {
	t.Helper()
	raw, err := json.Marshal(verifyLockDoc{
		PID:        pid,
		TreeSHA256: sha,
		StartedAt:  time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("marshal verify lock: %v", err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write verify lock: %v", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open verify lock for flock: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		t.Fatalf("flock verify lock: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	})
	return f
}

func runReadVerifyLockNoHang(t *testing.T, dirRoot *os.Root) (verifyLockDoc, bool) {
	t.Helper()
	type res struct {
		doc verifyLockDoc
		ok  bool
	}
	ch := make(chan res, 1)
	go func() {
		doc, ok := readVerifyLockDocFromRoot(dirRoot)
		ch <- res{doc: doc, ok: ok}
	}()
	select {
	case r := <-ch:
		return r.doc, r.ok
	case <-time.After(2 * time.Second):
		t.Fatal("readVerifyLockDocFromRoot hung on non-regular verify.lock")
		return verifyLockDoc{}, false
	}
}

func assertFIFOOpenNoHang(t *testing.T, dirRoot *os.Root) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		f, openErr := dirRoot.OpenFile(verifyLockFileName, verifyLockOpenFlags, 0)
		if openErr != nil {
			done <- nil
			return
		}
		defer f.Close()
		fi, statErr := f.Stat()
		if statErr == nil && fi.Mode().IsRegular() {
			done <- os.ErrInvalid
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FIFO opened as regular file: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dirRoot.OpenFile(FIFO, verifyLockOpenFlags, 0) hung")
	}
}

func assertReadVerifyLockRefused(t *testing.T, dir string) {
	t.Helper()
	dirRoot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer dirRoot.Close()
	if _, ok := runReadVerifyLockNoHang(t, dirRoot); ok {
		t.Fatal("readVerifyLockDocFromRoot returned true, want false")
	}
}

func TestReadVerifyLockDocFromRootRefusesFIFOAndNonRegular(t *testing.T) {
	t.Parallel()
	if verifyLockOpenFlags&syscall.O_NOFOLLOW == 0 || verifyLockOpenFlags&syscall.O_NONBLOCK == 0 {
		t.Fatalf("verifyLockOpenFlags = %#x, want O_NOFOLLOW|O_NONBLOCK set", verifyLockOpenFlags)
	}
	if verifyLockRelPath != ".agents/scratch/verify.lock" {
		t.Fatalf("verifyLockRelPath = %q, want .agents/scratch/verify.lock", verifyLockRelPath)
	}
	t.Run("valid_flocked_regular_file_passes", testVerifyLockValidRegular)
	t.Run("fifo_refused_without_hanging", testVerifyLockFIFORefused)
	t.Run("intra_root_symlink_refused", testVerifyLockIntraRootSymlinkRefused)
	t.Run("escaping_symlink_refused", testVerifyLockEscapingSymlinkRefused)
	t.Run("directory_refused", testVerifyLockDirRefused)
}

func testVerifyLockValidRegular(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFlockedVerifyLock(t, filepath.Join(dir, verifyLockFileName), os.Getpid(), "abc123")
	dirRoot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer dirRoot.Close()
	doc, ok := runReadVerifyLockNoHang(t, dirRoot)
	if !ok || doc.PID != os.Getpid() || doc.TreeSHA256 != "abc123" {
		t.Fatalf("readVerifyLockDocFromRoot = (%+v, %v), want pid=%d sha=abc123 ok=true", doc, ok, os.Getpid())
	}
}

func testVerifyLockFIFORefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, verifyLockFileName), 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	dirRoot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer dirRoot.Close()
	if _, ok := runReadVerifyLockNoHang(t, dirRoot); ok {
		t.Fatal("readVerifyLockDocFromRoot(FIFO) = true, want false")
	}
	assertFIFOOpenNoHang(t, dirRoot)
}

func testVerifyLockIntraRootSymlinkRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFlockedVerifyLock(t, filepath.Join(dir, "real-verify.lock"), os.Getpid(), "abc123")
	if err := os.Symlink("real-verify.lock", filepath.Join(dir, verifyLockFileName)); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	assertReadVerifyLockRefused(t, dir)
}

func testVerifyLockEscapingSymlinkRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.lock")
	writeFlockedVerifyLock(t, outside, os.Getpid(), "abc123")
	if err := os.Symlink(outside, filepath.Join(dir, verifyLockFileName)); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	assertReadVerifyLockRefused(t, dir)
}

func testVerifyLockDirRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, verifyLockFileName), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	assertReadVerifyLockRefused(t, dir)
}
