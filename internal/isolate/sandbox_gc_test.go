package isolate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/isolate/worker"
)

func TestSandboxGCMarker(t *testing.T) {
	t.Parallel()

	t.Run("stamps worker sandbox dir without stamping parent stamp dir", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		stampDir := filepath.Join(SandboxRoot(home, "/tmp/demo-repo"), "2026-12-25-170000")
		workerDir := filepath.Join(stampDir, "worker-1")
		before := time.Now().UTC().Truncate(time.Second)

		box := newWorkerBox(worker.BoxConfig{Dir: workerDir})
		if !box.Make() {
			t.Fatalf("Make() = false (reasons=%v), want true", box.Reasons())
		}
		after := time.Now().UTC().Add(time.Second)

		info, err := os.Lstat(gc.DirMarkerPath(workerDir))
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 {
			t.Fatalf("marker Lstat = (%v, %v), want regular 0600 file", info, err)
		}
		m, err := gc.ReadDirMarker(workerDir)
		if err != nil {
			t.Fatalf("ReadDirMarker(%s): %v", workerDir, err)
		}
		if m.Version != gc.MarkerVersion || m.Mode != gc.ModeDir ||
			m.Producer != "sandbox" || m.TTL != gc.TTLWorkerSandbox || m.OwnerPID != os.Getpid() {
			t.Fatalf("unexpected marker: %+v (want pid=%d)", m, os.Getpid())
		}
		ts, err := time.Parse(time.RFC3339, m.CreatedAt)
		if err != nil || ts.Before(before) || ts.After(after) {
			t.Fatalf("CreatedAt = %q (%v), want within [%v, %v]", m.CreatedAt, err, before, after)
		}
		if _, err := os.Lstat(gc.DirMarkerPath(stampDir)); !os.IsNotExist(err) {
			t.Fatalf("parent stamp dir should not have marker, got err=%v", err)
		}
	})

	t.Run("does not stamp marker when Make fails on existing dir", func(t *testing.T) {
		t.Parallel()
		existing := filepath.Join(t.TempDir(), "already-there")
		if err := os.MkdirAll(existing, 0o700); err != nil {
			t.Fatal(err)
		}

		box := newWorkerBox(worker.BoxConfig{Dir: existing})
		if box.Make() {
			t.Fatal("Make() on existing dir = true, want false")
		}
		if _, err := os.Lstat(gc.DirMarkerPath(existing)); !os.IsNotExist(err) {
			t.Fatalf("failed Make() created marker: err=%v", err)
		}
	})
}
