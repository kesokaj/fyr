package ingest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSweepCopies(t *testing.T) {
	t.Parallel()

	prefixes := []string{
		"metrics-agy-",
		"metrics-ret-",
		"ret-rows-",
		"ret-wsmap-",
		"ret-orphans-",
		"dream-agy-",
		"dream-agy-ws-",
	}

	dir := t.TempDir()
	now := time.Date(2026, 12, 25, 17, 0, 0, 0, time.UTC)
	staleTime := now.Add(-2 * time.Hour)
	exactHour := now.Add(-time.Hour)
	freshTime := now.Add(-30 * time.Minute)

	mkDirWithTime := func(name string, mt time.Time) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "copy.db"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		return p
	}

	var mustRemove, mustKeep []string
	for _, pfx := range prefixes {
		mustRemove = append(mustRemove, mkDirWithTime(pfx+"stale", staleTime))
		mustKeep = append(mustKeep, mkDirWithTime(pfx+"fresh", freshTime))
		mustKeep = append(mustKeep, mkDirWithTime(pfx+"exact1h", exactHour))
	}

	// Unrelated stale directory must be preserved.
	mustKeep = append(mustKeep, mkDirWithTime("unrelated-stale", staleTime))

	// Stale regular file matching a copy prefix must be preserved (non-dir).
	nonDir := filepath.Join(dir, "ret-rows-file")
	if err := os.WriteFile(nonDir, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(nonDir, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}
	mustKeep = append(mustKeep, nonDir)

	// Symlink matching a copy prefix pointing to a stale target directory:
	// both the symlink and its target must be preserved.
	symTarget := filepath.Join(t.TempDir(), "real-target")
	if err := os.MkdirAll(symTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(symTarget, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ret-rows-sym", "metrics-agy-sym"} {
		link := filepath.Join(dir, name)
		if err := os.Symlink(symTarget, link); err != nil {
			t.Fatal(err)
		}
		mustKeep = append(mustKeep, link)
	}
	mustKeep = append(mustKeep, symTarget)

	SweepCopies(dir, now)

	for _, p := range mustRemove {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("stale copy dir %s was not removed (err=%v)", filepath.Base(p), err)
		}
	}
	for _, p := range mustKeep {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("preserved entry %s was removed: %v", p, err)
		}
	}
}
