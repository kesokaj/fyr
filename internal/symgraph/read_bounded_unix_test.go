//go:build unix

package symgraph

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReadBoundedOpenFileRejectsPipeAndOversize(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	// Non-regular open descriptor (pipe) must fail f.Stat() immediately without reading.
	done := make(chan bool, 1)
	go func() {
		_, ok := readBoundedOpenFile(r)
		done <- ok
	}()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("readBoundedOpenFile accepted a pipe descriptor")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readBoundedOpenFile blocked on a pipe descriptor")
	}

	// Open regular file > MaxFileBytes (simulating post-Lstat growth) must be rejected.
	overPath := filepath.Join(t.TempDir(), "grew.txt")
	if err := os.WriteFile(overPath, []byte(strings.Repeat("x", MaxFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(overPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, ok := readBoundedOpenFile(f); ok || got != nil {
		t.Fatalf("readBoundedOpenFile(oversize) = (len=%d, %v), want nil/false", len(got), ok)
	}
}

func TestReadBoundedRefusesFIFOWithoutBlocking(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	fsRoot, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer fsRoot.Close()

	done := make(chan string, 3)
	go func() {
		if _, ok := ReadIndexable(fsRoot, "pipe"); ok {
			done <- "ReadIndexable accepted FIFO"
			return
		}
		done <- ""
	}()
	go func() {
		if _, ok := readBoundedRootFile(dir, "pipe"); ok {
			done <- "readBoundedRootFile accepted FIFO"
			return
		}
		done <- ""
	}()
	// Direct post-Lstat TOCTOU simulation: open FIFO non-blocking and check f.Stat().
	go func() {
		f, err := fsRoot.OpenFile("pipe", os.O_RDONLY|symOpenNonBlock|symOpenNoFollow, 0)
		if err != nil {
			done <- ""
			return
		}
		defer f.Close()
		if _, ok := readBoundedOpenFile(f); ok {
			done <- "readBoundedOpenFile accepted opened FIFO"
			return
		}
		done <- ""
	}()
	for range 3 {
		select {
		case msg := <-done:
			if msg != "" {
				t.Error(msg)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("bounded file read blocked on a FIFO")
		}
	}
}

func TestReadGoModAtRefusesFIFOAndSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "go.mod")
	if err := os.WriteFile(outside, []byte("module example.com/escape\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "fifo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo", "go.mod"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "link"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link", "go.mod")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/real\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out := map[string]string{}
	done := make(chan struct{}, 1)
	go func() {
		ReadGoModAt(dir, "fifo/go.mod", out)
		ReadGoModAt(dir, "link/go.mod", out)
		ReadGoModAt(dir, "go.mod", out)
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ReadGoModAt blocked on a FIFO")
	}
	if len(out) != 1 || out["example.com/real"] != "." {
		t.Fatalf("ReadGoModAt modules = %v, want only example.com/real -> .", out)
	}
}
