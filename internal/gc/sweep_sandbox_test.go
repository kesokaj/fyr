package gc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestGCSweepSandboxAndLegacyDevEval(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-10 * 24 * time.Hour)
	freshTS := now.Add(-2 * time.Hour)

	t.Run("sweeps expired labeled sandbox dirs and keeps fresh, live-PID, pinned, and unlabeled dirs", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sbRoot := filepath.Join(home, harness.StateDir, "sandbox")

		// Expired labeled worker whose ancestors become empty and should be pruned up to <sandbox>.
		expWorker := filepath.Join(sbRoot, "proj-clean", "2026-12-01-100000", "w1")
		gcTestWriteFile(t, filepath.Join(expWorker, "app", "out.log"), strings.Repeat("x", 40), oldTS)
		gcMust(t, os.Chtimes(filepath.Join(expWorker, "app"), oldTS, oldTS))
		gcTestWriteDirMarker(t, expWorker, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "168h",
		}, oldTS)

		// Expired labeled dir directly under <sandbox>.
		directExp := filepath.Join(sbRoot, "direct-expired")
		gcTestWriteFile(t, filepath.Join(directExp, "tmp.txt"), strings.Repeat("d", 12), oldTS)
		gcTestWriteDirMarker(t, directExp, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "168h",
		}, oldTS)

		// Mixed stamp dir: fresh, live-PID, pinned, and unlabeled siblings.
		mixedStamp := filepath.Join(sbRoot, "proj-mixed", "2026-12-20-100000")
		freshWorker := filepath.Join(mixedStamp, "w-fresh")
		gcTestWriteFile(t, filepath.Join(freshWorker, "log.txt"), "fresh", freshTS)
		gcTestWriteDirMarker(t, freshWorker, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: freshTS.Format(time.RFC3339), TTL: "168h",
		}, freshTS)

		liveWorker := filepath.Join(mixedStamp, "w-live")
		gcTestWriteFile(t, filepath.Join(liveWorker, "log.txt"), "alive", oldTS)
		gcTestWriteDirMarker(t, liveWorker, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "168h", OwnerPID: os.Getpid(),
		}, oldTS)

		pinnedWorker := filepath.Join(mixedStamp, "w-pinned")
		gcTestWriteFile(t, filepath.Join(pinnedWorker, "log.txt"), "pinned", oldTS)
		gcTestWriteDirMarker(t, pinnedWorker, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "168h",
		}, oldTS)
		gcMust(t, PinPath(pinnedWorker))

		unlabeledWorker := filepath.Join(mixedStamp, "w-unlabeled")
		gcTestWriteFile(t, filepath.Join(unlabeledWorker, "notes.txt"), strings.Repeat("u", 23), oldTS)

		// Completely unlabeled legacy project dir under <sandbox>.
		legacyProj := filepath.Join(sbRoot, "proj-legacy")
		gcTestWriteFile(t, filepath.Join(legacyProj, "2026-11-01-000000", "w0", "data.bin"), strings.Repeat("z", 31), oldTS)

		// Symlinked dir inside <sandbox> must NEVER be followed.
		outside := t.TempDir()
		gcTestWriteFile(t, filepath.Join(outside, "keep.txt"), "outside", oldTS)
		gcTestWriteDirMarker(t, outside, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0",
		}, oldTS)
		if err := os.Symlink(outside, filepath.Join(sbRoot, "sym-box")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		// DryRun reports deletions without removing anything.
		dryRep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, DryRun: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if dryRep.DeletedDirs != 2 || dryRep.UnlabeledBytes != 54 {
			t.Fatalf("dry-run Report = %+v, want DeletedDirs=2 UnlabeledBytes=54", dryRep)
		}
		if _, err := os.Lstat(expWorker); err != nil {
			t.Fatalf("dry-run deleted expWorker: %v", err)
		}

		// Real run deletes expired labeled sandboxes and prunes empty ancestors up to <sandbox>.
		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 2 || rep.UnlabeledBytes != 54 || len(rep.Unlabeled) != 2 {
			t.Fatalf("real Report = %+v, want DeletedDirs=2 UnlabeledBytes=54 len(Unlabeled)=2", rep)
		}
		for _, gone := range []string{expWorker, filepath.Dir(expWorker), filepath.Join(sbRoot, "proj-clean"), directExp} {
			if _, err := os.Lstat(gone); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be removed, err=%v", gone, err)
			}
		}
		for _, kept := range []string{sbRoot, freshWorker, liveWorker, pinnedWorker, unlabeledWorker, legacyProj, filepath.Join(outside, "keep.txt")} {
			if _, err := os.Lstat(kept); err != nil {
				t.Fatalf("expected %s to remain, err=%v", kept, err)
			}
		}
	})

	t.Run("records unlabeled legacy dev/fyr-eval* dirs without deleting them", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		devDir := filepath.Join(home, harness.StateDir, "dev")

		// Legacy dev/fyr-eval-old with NO .config/fyr/eval root.
		legacyEval := filepath.Join(devDir, "fyr-eval-old")
		gcTestWriteFile(t, filepath.Join(legacyEval, "trial-1", "out.log"), strings.Repeat("a", 45), oldTS)

		// Modern dev/fyr-eval with .config/fyr/eval plus an unlabeled direct subdir.
		modernEval := filepath.Join(devDir, "fyr-eval")
		modernRun := filepath.Join(modernEval, harness.StateDir, "eval", "fyr", "2026-12-20-100000")
		gcTestWriteFile(t, filepath.Join(modernRun, "r1", "1", "log.txt"), "ok", freshTS)
		gcTestWriteDirMarker(t, modernRun, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "eval-run", CreatedAt: freshTS.Format(time.RFC3339), TTL: TTLEval,
		}, freshTS)
		unlabeledSub := filepath.Join(modernEval, "legacy-trials")
		gcTestWriteFile(t, filepath.Join(unlabeledSub, "blob.txt"), strings.Repeat("b", 19), oldTS)

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 0 || rep.UnlabeledBytes != 64 || len(rep.Unlabeled) != 2 {
			t.Fatalf("Report = %+v, want DeletedDirs=0 UnlabeledBytes=64 len(Unlabeled)=2", rep)
		}
		seen := map[string]int64{}
		for _, u := range rep.Unlabeled {
			seen[u.Path] = u.Bytes
		}
		if seen[legacyEval] != 45 || seen[unlabeledSub] != 19 {
			t.Fatalf("unexpected Unlabeled entries: %+v", rep.Unlabeled)
		}
		if _, err := os.Lstat(filepath.Join(legacyEval, "trial-1", "out.log")); err != nil {
			t.Fatalf("legacy dev/fyr-eval-old was deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(unlabeledSub, "blob.txt")); err != nil {
			t.Fatalf("unlabeled direct subdir under dev/fyr-eval was deleted: %v", err)
		}
	})

	t.Run("ignores healthy .gemini .local .cache dirs in modern dev/fyr-eval and adopts legacy sandbox/dev-eval", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		devDir := filepath.Join(home, harness.StateDir, "dev")

		// Healthy modern dev/fyr-eval home containing .config/fyr/eval, .gemini, .local, .cache.
		modernEval := filepath.Join(devDir, "fyr-eval")
		modernRun := filepath.Join(modernEval, harness.StateDir, "eval", "fyr", "2026-12-20-100000")
		gcTestWriteFile(t, filepath.Join(modernRun, "log.txt"), "ok", freshTS)
		gcTestWriteDirMarker(t, modernRun, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "eval-run", CreatedAt: freshTS.Format(time.RFC3339), TTL: TTLEval,
		}, freshTS)
		gcTestWriteFile(t, filepath.Join(modernEval, ".gemini", "config", "rules", "AGENTS.md"), "rules", oldTS)
		gcTestWriteFile(t, filepath.Join(modernEval, ".local", "bin", "fyr"), "bin", oldTS)
		gcTestWriteFile(t, filepath.Join(modernEval, ".cache", "go-build", "x"), "cache", oldTS)

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, DryRun: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.UnlabeledBytes != 0 || len(rep.Unlabeled) != 0 {
			t.Fatalf("healthy modern dev/fyr-eval reported unlabeled = (%d, %+v), want 0", rep.UnlabeledBytes, rep.Unlabeled)
		}

		// Legacy sandbox stamp run and legacy dev/fyr-eval-legacy (no .config/fyr/eval) are adoptable by gcAdoptEval.
		legacySB := filepath.Join(home, harness.StateDir, "sandbox", "old-proj", "2026-11-01-000000")
		gcTestWriteFile(t, filepath.Join(legacySB, "w1", "out.log"), strings.Repeat("s", 40), oldTS)
		gcTestMkDirAge(t, filepath.Join(legacySB, "w1"), oldTS)
		gcTestMkDirAge(t, legacySB, oldTS)
		nonStampSB := filepath.Join(home, harness.StateDir, "sandbox", "old-proj", "custom-keep")
		gcTestWriteFile(t, filepath.Join(nonStampSB, "note.txt"), "keep", oldTS)
		legacyDev := filepath.Join(devDir, "fyr-eval-legacy")
		gcTestWriteFile(t, filepath.Join(legacyDev, "trial.log"), strings.Repeat("e", 30), oldTS)
		gcTestMkDirAge(t, legacyDev, oldTS)

		adoptRep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if adoptRep.AdoptedDirs != 2 {
			t.Fatalf("Adopt = %+v, want AdoptedDirs=2 (legacy sandbox stamp + legacy dev/fyr-eval)", adoptRep)
		}
		if _, err := ReadDirMarker(legacySB); err != nil {
			t.Fatalf("legacy sandbox run not adopted: %v", err)
		}
		if _, err := ReadDirMarker(legacyDev); err != nil {
			t.Fatalf("legacy dev/fyr-eval not adopted: %v", err)
		}
		if _, err := os.Lstat(DirMarkerPath(nonStampSB)); !os.IsNotExist(err) {
			t.Fatalf("non-stamp sandbox dir was wrongly adopted: err=%v", err)
		}
		if _, err := os.Lstat(DirMarkerPath(modernEval)); !os.IsNotExist(err) {
			t.Fatalf("modern dev/fyr-eval home was wrongly adopted: err=%v", err)
		}

		// Symlinked .config inside a legacy dev/fyr-eval* home must fail closed (not adopted, error recorded).
		symDev := filepath.Join(devDir, "fyr-eval-symcfg")
		if err := os.MkdirAll(symDev, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(symDev, ".config")); err != nil {
			t.Fatal(err)
		}
		symAdopt, err := Adopt(context.Background(), AdoptOptions{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(symAdopt.Errors) == 0 {
			t.Fatalf("expected error on symlinked .config inside %s, got %+v", symDev, symAdopt)
		}
		if _, err := os.Lstat(DirMarkerPath(symDev)); !os.IsNotExist(err) {
			t.Fatalf("symlinked .config legacy dev dir was wrongly adopted: err=%v", err)
		}

		// End-to-end Adopt -> Run must sweep both adopted legacy sandbox run and adopted legacy dev/fyr-eval dir.
		sweepRep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if sweepRep.DeletedDirs != 2 {
			t.Fatalf("post-adopt Run = %+v, want DeletedDirs=2", sweepRep)
		}
		for _, gone := range []string{legacySB, legacyDev} {
			if _, err := os.Lstat(gone); !os.IsNotExist(err) {
				t.Fatalf("adopted dir %s was not swept by Run: err=%v", gone, err)
			}
		}
		for _, kept := range []string{nonStampSB, modernEval, symDev} {
			if _, err := os.Lstat(kept); err != nil {
				t.Fatalf("non-adopted dir %s was unexpectedly removed: %v", kept, err)
			}
		}
	})

	t.Run("skips modern sandbox stamp dirs with labeled descendants during adopt and preserves fresh workers", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sbRoot := filepath.Join(home, harness.StateDir, "sandbox")

		// Modern stamp dir with fresh labeled leaf worker (TTLWorkerSandbox, dead/zero PID, past 15m grace) and unlabeled sibling.
		modernStamp := filepath.Join(sbRoot, "proj-modern", "2026-12-25-100000")
		freshWorker := filepath.Join(modernStamp, "w-fresh")
		gcTestWriteFile(t, filepath.Join(freshWorker, "out.log"), strings.Repeat("f", 24), freshTS)
		gcTestWriteDirMarker(t, freshWorker, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: freshTS.Format(time.RFC3339), TTL: TTLWorkerSandbox,
		}, freshTS)
		unlabeledSib := filepath.Join(modernStamp, "w-sibling")
		gcTestWriteFile(t, filepath.Join(unlabeledSib, "notes.txt"), strings.Repeat("u", 16), oldTS)

		// Modern stamp dir with expired labeled leaf worker must stay unmarked at stamp level so Run sweeps the leaf normally.
		expiredStamp := filepath.Join(sbRoot, "proj-expired", "2026-12-01-100000")
		expiredWorker := filepath.Join(expiredStamp, "w-expired")
		gcTestWriteFile(t, filepath.Join(expiredWorker, "out.log"), strings.Repeat("e", 20), oldTS)
		gcTestWriteDirMarker(t, expiredWorker, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLWorkerSandbox,
		}, oldTS)

		// Genuine legacy unlabeled stamp dir must still be adopted and swept.
		legacyStamp := filepath.Join(sbRoot, "proj-legacy", "2026-11-01-000000")
		gcTestWriteFile(t, filepath.Join(legacyStamp, "w0", "data.bin"), strings.Repeat("l", 32), oldTS)
		gcTestMkDirAge(t, filepath.Join(legacyStamp, "w0"), oldTS)
		gcTestMkDirAge(t, legacyStamp, oldTS)

		adoptRep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if adoptRep.AdoptedDirs != 1 || adoptRep.Skipped != 0 {
			t.Fatalf("Adopt = %+v, want AdoptedDirs=1 Skipped=0", adoptRep)
		}
		for _, unmarked := range []string{modernStamp, expiredStamp} {
			if _, err := os.Lstat(DirMarkerPath(unmarked)); !os.IsNotExist(err) {
				t.Fatalf("modern stamp dir %s was wrongly marked by Adopt: err=%v", unmarked, err)
			}
		}
		if _, err := ReadDirMarker(legacyStamp); err != nil {
			t.Fatalf("legacy stamp dir %s was not adopted: %v", legacyStamp, err)
		}

		sweepRep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if sweepRep.DeletedDirs != 2 {
			t.Fatalf("post-adopt Run = %+v, want DeletedDirs=2", sweepRep)
		}
		for _, kept := range []string{modernStamp, freshWorker, unlabeledSib} {
			if _, err := os.Lstat(kept); err != nil {
				t.Fatalf("expected modern sandbox path %s to survive Adopt+Run, err=%v", kept, err)
			}
		}
		for _, gone := range []string{legacyStamp, expiredWorker, expiredStamp} {
			if _, err := os.Lstat(gone); !os.IsNotExist(err) {
				t.Fatalf("expected %s to be removed by Run, err=%v", gone, err)
			}
		}
	})
}

func gcTestLockDir(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	gcMust(t, os.Chmod(dir, mode))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

func TestGCSweepSandboxErrorPropagation(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("chmod permission tests require non-root euid")
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-10 * 24 * time.Hour)

	t.Run("gcSweepSandboxDir fails closed on descendant marker and ReadDir errors even with labeled sibling", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sbRoot := filepath.Join(home, harness.StateDir, "sandbox")

		// Case 1: marker Lstat error on z-locked sibling alongside expired a-labeled worker.
		stamp1 := filepath.Join(sbRoot, "proj-marker", "2026-12-01-100000")
		labeled1 := filepath.Join(stamp1, "a-labeled")
		gcTestWriteFile(t, filepath.Join(labeled1, "out.log"), "expired", oldTS)
		gcTestWriteDirMarker(t, labeled1, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "168h",
		}, oldTS)
		locked1 := filepath.Join(stamp1, "z-locked")
		gcTestWriteFile(t, filepath.Join(locked1, "secret.log"), "locked", oldTS)
		gcTestLockDir(t, locked1, 0o000)

		// Case 2: os.ReadDir error on execute-only (0100) stamp dir alongside expired labeled stamp sibling.
		proj2 := filepath.Join(sbRoot, "proj-readdir")
		labeled2 := filepath.Join(proj2, "2026-12-01-100000", "a-labeled")
		gcTestWriteFile(t, filepath.Join(labeled2, "out.log"), "expired", oldTS)
		gcTestWriteDirMarker(t, labeled2, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: "168h",
		}, oldTS)
		noReadStamp := filepath.Join(proj2, "2026-12-02-100000")
		gcTestWriteFile(t, filepath.Join(noReadStamp, "w", "out.log"), "opaque", oldTS)
		gcTestLockDir(t, noReadStamp, 0o100)

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(rep.Errors) < 2 {
			t.Fatalf("expected >= 2 errors from locked sandbox descendants, got %+v", rep.Errors)
		}
		if rep.DeletedDirs != 0 || len(rep.Unlabeled) != 0 {
			t.Fatalf("expected fail-closed (DeletedDirs=0 Unlabeled=0), got DeletedDirs=%d Unlabeled=%+v", rep.DeletedDirs, rep.Unlabeled)
		}
		for _, kept := range []string{labeled1, labeled2} {
			if _, err := os.Lstat(kept); err != nil {
				t.Fatalf("labeled sibling %s was deleted despite locked sibling error: %v", kept, err)
			}
		}
	})

	t.Run("gcAdoptSandboxProject fails closed on ReadDir, Lstat(child), and marker Lstat errors at remainingDepth==1", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sbRoot := filepath.Join(home, harness.StateDir, "sandbox")

		// Case 1: sibling a-labeled + z-locked (0000 -> marker Lstat EACCES).
		run1 := filepath.Join(sbRoot, "proj-adopt", "2026-11-01-100000")
		labeled1 := filepath.Join(run1, "a-labeled")
		gcTestWriteFile(t, filepath.Join(labeled1, "out.log"), "data", oldTS)
		gcTestWriteDirMarker(t, labeled1, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLWorkerSandbox,
		}, oldTS)
		locked1 := filepath.Join(run1, "z-locked")
		gcTestWriteFile(t, filepath.Join(locked1, "out.log"), "locked", oldTS)
		gcTestLockDir(t, locked1, 0o000)

		// Case 2: runDir itself is 0000 (os.ReadDir EACCES).
		run2 := filepath.Join(sbRoot, "proj-adopt", "2026-11-02-100000")
		gcTestWriteFile(t, filepath.Join(run2, "w1", "out.log"), "locked", oldTS)
		gcTestMkDirAge(t, run2, oldTS)
		gcTestLockDir(t, run2, 0o000)

		// Case 3: runDir itself is 0400 (os.ReadDir succeeds, os.Lstat(child) returns EACCES).
		run3 := filepath.Join(sbRoot, "proj-adopt", "2026-11-03-100000")
		gcTestWriteFile(t, filepath.Join(run3, "w1", "out.log"), "noexec", oldTS)
		gcTestMkDirAge(t, run3, oldTS)
		gcTestLockDir(t, run3, 0o400)

		adoptRep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if adoptRep.AdoptedDirs != 0 {
			t.Fatalf("Adopt wrongly adopted locked sandbox dirs: %+v", adoptRep)
		}
		if len(adoptRep.Errors) < 3 {
			t.Fatalf("expected >= 3 adopt errors (one per locked stamp dir), got %+v", adoptRep.Errors)
		}
		for _, wantPath := range []string{run1, run2, run3} {
			matched := false
			for _, msg := range adoptRep.Errors {
				if strings.Contains(msg, wantPath) {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("expected adopt error mentioning %s, got %+v", wantPath, adoptRep.Errors)
			}
		}
		if _, err := os.Lstat(DirMarkerPath(run1)); !os.IsNotExist(err) {
			t.Fatalf("run1 was unexpectedly marked: err=%v", err)
		}
	})

	t.Run("gcRecordUnlabeledDevEvalSubdir records non-ErrNotExist marker Lstat errors", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		modernEval := filepath.Join(home, harness.StateDir, "dev", "fyr-eval")
		modernRun := filepath.Join(modernEval, harness.StateDir, "eval", "fyr", "2026-12-20-100000")
		gcTestWriteFile(t, filepath.Join(modernRun, "log.txt"), "ok", now)
		gcTestWriteDirMarker(t, modernRun, DirMarker{
			Version: MarkerVersion, Mode: ModeDir, Producer: "eval-run", CreatedAt: now.Format(time.RFC3339), TTL: TTLEval,
		}, now)
		lockedSub := filepath.Join(modernEval, "locked-sub")
		gcTestWriteFile(t, filepath.Join(lockedSub, "blob.txt"), "locked", oldTS)
		gcTestLockDir(t, lockedSub, 0o000)

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(rep.Errors) == 0 || !strings.Contains(strings.Join(rep.Errors, "\n"), lockedSub) {
			t.Fatalf("expected error mentioning %s, got %+v", lockedSub, rep.Errors)
		}
		if len(rep.Unlabeled) != 0 || rep.DeletedDirs != 0 {
			t.Fatalf("expected fail-closed (Unlabeled=0 DeletedDirs=0), got %+v", rep)
		}
	})

	t.Run("gcAdoptLegacyDevEvalChild records non-ErrNotExist evalRoot Lstat errors", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		devDir := filepath.Join(home, harness.StateDir, "dev")

		// Locked stateDir makes os.Lstat(evalRoot) fail with EACCES (non-ErrNotExist) after gcCheckStateDirsIfExist succeeds.
		lockedChild := filepath.Join(devDir, "fyr-eval-locked")
		stateDir := filepath.Join(lockedChild, harness.StateDir)
		evalRoot := filepath.Join(stateDir, "eval")
		gcTestWriteFile(t, filepath.Join(evalRoot, "log.txt"), "locked", oldTS)
		gcTestLockDir(t, stateDir, 0o000)

		st := &gcAdoptState{opts: AdoptOptions{Home: home}, cfg: DefaultConfig(), now: now}
		gcAdoptLegacyDevEvalChild(st, lockedChild)
		if st.rep.AdoptedDirs != 0 {
			t.Fatalf("gcAdoptLegacyDevEvalChild wrongly adopted locked child: %+v", st.rep)
		}
		if len(st.rep.Errors) == 0 || !strings.Contains(strings.Join(st.rep.Errors, "\n"), evalRoot) {
			t.Fatalf("expected s.addErr mentioning %s, got %+v", evalRoot, st.rep.Errors)
		}
		if _, err := os.Lstat(DirMarkerPath(lockedChild)); !os.IsNotExist(err) {
			t.Fatalf("locked dev/fyr-eval child was unexpectedly marked: err=%v", err)
		}

		// Existing evalRoot (modern home) must return silently without error or adoption.
		modernChild := filepath.Join(devDir, "fyr-eval-modern")
		gcTestWriteFile(t, filepath.Join(modernChild, harness.StateDir, "eval", "log.txt"), "ok", oldTS)
		modernSt := &gcAdoptState{opts: AdoptOptions{Home: home}, cfg: DefaultConfig(), now: now}
		gcAdoptLegacyDevEvalChild(modernSt, modernChild)
		if modernSt.rep.AdoptedDirs != 0 || len(modernSt.rep.Errors) != 0 {
			t.Fatalf("modern dev/fyr-eval child = %+v, want AdoptedDirs=0 Errors=0", modernSt.rep)
		}
	})
}

func TestGCSandboxHasLabeledDescendant(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("chmod permission tests require non-root euid")
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	root := t.TempDir()
	unlabeled := filepath.Join(root, "plain")
	gcTestMkDirAge(t, filepath.Join(unlabeled, "w1"), now)
	if has, err := gcSandboxHasLabeledDescendant(unlabeled, 1); err != nil || has {
		t.Fatalf("plain dir = (%v, %v), want (false, nil)", has, err)
	}

	labeled := filepath.Join(root, "labeled")
	gcTestMkDirAge(t, filepath.Join(labeled, "w1"), now)
	gcTestWriteDirMarker(t, filepath.Join(labeled, "w1"), DirMarker{
		Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: now.Format(time.RFC3339), TTL: "168h",
	}, now)
	if has, err := gcSandboxHasLabeledDescendant(labeled, 1); err != nil || !has {
		t.Fatalf("labeled dir = (%v, %v), want (true, nil)", has, err)
	}
	if has, err := gcSandboxHasLabeledDescendant(labeled, 0); err != nil || has {
		t.Fatalf("remainingDepth=0 = (%v, %v), want (false, nil)", has, err)
	}

	noRead := filepath.Join(root, "no-read")
	gcTestMkDirAge(t, filepath.Join(noRead, "w1"), now)
	gcTestLockDir(t, noRead, 0o000)
	if has, err := gcSandboxHasLabeledDescendant(noRead, 1); err == nil || has {
		t.Fatalf("ReadDir EACCES = (%v, %v), want (false, non-nil)", has, err)
	}

	noExec := filepath.Join(root, "no-exec")
	gcTestMkDirAge(t, filepath.Join(noExec, "w1"), now)
	gcTestLockDir(t, noExec, 0o400)
	if has, err := gcSandboxHasLabeledDescendant(noExec, 1); err == nil || has {
		t.Fatalf("Lstat(child) EACCES = (%v, %v), want (false, non-nil)", has, err)
	}

	mixed := filepath.Join(root, "mixed")
	gcTestMkDirAge(t, filepath.Join(mixed, "a-labeled"), now)
	gcTestWriteDirMarker(t, filepath.Join(mixed, "a-labeled"), DirMarker{
		Version: MarkerVersion, Mode: ModeDir, Producer: "sandbox", CreatedAt: now.Format(time.RFC3339), TTL: "168h",
	}, now)
	zLocked := filepath.Join(mixed, "z-locked")
	gcTestMkDirAge(t, zLocked, now)
	gcTestLockDir(t, zLocked, 0o000)
	if has, err := gcSandboxHasLabeledDescendant(mixed, 1); err == nil || has {
		t.Fatalf("marker Lstat EACCES with labeled sibling = (%v, %v), want (false, non-nil)", has, err)
	}
}
