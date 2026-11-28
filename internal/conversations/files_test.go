package conversations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStateAndAttemptFiles(t *testing.T) {
	t.Parallel()

	t.Run("missing state returns not found", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		st, found, err := LoadState(home)
		if err != nil || found || !st.LastAttempt.IsZero() {
			t.Fatalf("LoadState(missing) = (%+v, %v, %v)", st, found, err)
		}
	})

	t.Run("save load and stamp attempt", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		t1 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
		st := State{
			LastPrune:   t1,
			LastSummary: PruneSummary{Scanned: 5, Archived: 2},
		}
		if err := SaveState(home, st); err != nil {
			t.Fatalf("SaveState: %v", err)
		}
		t2 := t1.Add(30 * time.Minute)
		if err := StampAttempt(home, t2); err != nil {
			t.Fatalf("StampAttempt: %v", err)
		}
		got, found, err := LoadState(home)
		if err != nil || !found {
			t.Fatalf("LoadState = (%+v, %v, %v)", got, found, err)
		}
		if !got.LastAttempt.Equal(t2) || !got.LastPrune.Equal(t1) || got.LastSummary.Archived != 2 {
			t.Fatalf("unexpected state: %+v", got)
		}
	})

	t.Run("refuses symlinked retention dir", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		target := filepath.Join(home, "elsewhere")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		d := Dir(home)
		if err := os.MkdirAll(filepath.Dir(d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, d); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadState(home); err == nil {
			t.Error("LoadState(symlink dir) succeeded, want error")
		}
		if err := SaveState(home, State{}); err == nil {
			t.Error("SaveState(symlink dir) succeeded, want error")
		}
		if _, _, err := AcquireLock(home); err == nil {
			t.Error("AcquireLock(symlink dir) succeeded, want error")
		}
	})

	t.Run("refuses symlinked parent state dir", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		target := filepath.Join(home, "elsewhere")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		parent := filepath.Dir(Dir(home))
		if err := os.MkdirAll(filepath.Dir(parent), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, parent); err != nil {
			t.Fatal(err)
		}
		if err := SaveState(home, State{}); err == nil {
			t.Error("SaveState(symlink parent dir) succeeded, want error")
		}
		if _, _, err := AcquireLock(home); err == nil {
			t.Error("AcquireLock(symlink parent dir) succeeded, want error")
		}
	})
}

func TestAcquireLockNonBlocking(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	unlock, held, err := AcquireLock(home)
	if err != nil || held || unlock == nil {
		t.Fatalf("first AcquireLock = (%v, %v, %v)", unlock != nil, held, err)
	}
	defer unlock()

	unlock2, held2, err2 := AcquireLock(home)
	if err2 != nil || !held2 || unlock2 != nil {
		t.Fatalf("second AcquireLock = (%v, %v, %v), want (nil, true, nil)", unlock2 != nil, held2, err2)
	}

	unlock()
	unlock3, held3, err3 := AcquireLock(home)
	if err3 != nil || held3 || unlock3 == nil {
		t.Fatalf("third AcquireLock after release = (%v, %v, %v)", unlock3 != nil, held3, err3)
	}
	unlock3()
}

func TestLogAppendPruneRead(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	if lines, found, err := ReadLogLines(home, 50, false); err != nil || found || len(lines) != 0 {
		t.Fatalf("ReadLogLines(absent) = (%v, %v, %v)", lines, found, err)
	}

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	old := now.Add(-31 * 24 * time.Hour)
	if err := AppendLog(home, old, "stale line"); err != nil {
		t.Fatalf("AppendLog(old): %v", err)
	}
	if err := AppendLog(home, now.Add(-time.Hour), "line with\nnewline\tand\x00ctrl"); err != nil {
		t.Fatalf("AppendLog(1): %v", err)
	}
	if err := AppendLog(home, now, "latest line"); err != nil {
		t.Fatalf("AppendLog(2): %v", err)
	}

	if err := PruneLog(home, now); err != nil {
		t.Fatalf("PruneLog: %v", err)
	}
	allLines, found, err := ReadLogLines(home, 0, true)
	if err != nil || !found || len(allLines) != 2 {
		t.Fatalf("ReadLogLines(all) = (%v, %v, %v), want 2 lines", allLines, found, err)
	}
	if strings.Contains(allLines[0], "\n") || strings.Contains(allLines[0], "\x00") {
		t.Errorf("control chars not sanitized: %q", allLines[0])
	}

	tailLines, found, err := ReadLogLines(home, 1, false)
	if err != nil || !found || len(tailLines) != 1 || !strings.Contains(tailLines[0], "latest line") {
		t.Fatalf("ReadLogLines(1) = (%v, %v, %v)", tailLines, found, err)
	}
}
