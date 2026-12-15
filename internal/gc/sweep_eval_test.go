package gc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestGCSweepRunGuardsAndHooks(t *testing.T) {
	t.Setenv(EnvNoAutoGC, "")
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	t.Run("must-fail usage errors: from-hook with force, from-hook with scope tmp, negative max-age, bad keep-eval-runs, unknown scope", func(t *testing.T) {
		home := t.TempDir()
		badCases := []struct {
			name string
			opts Options
		}{
			{"from-hook force", Options{Home: home, FromHook: true, Force: true}},
			{"from-hook tmp", Options{Home: home, FromHook: true, Scopes: []string{ScopeTmp}}},
			{"negative max-age", Options{Home: home, MaxAge: gcTestDurPtr(-time.Second)}},
			{"keep-eval-runs -1", Options{Home: home, KeepEvalRuns: gcTestIntPtr(-1)}},
			{"keep-eval-runs 51", Options{Home: home, KeepEvalRuns: gcTestIntPtr(51)}},
			{"unknown scope", Options{Home: home, Scopes: []string{"bogus"}}},
			{"empty home", Options{Home: ""}},
		}
		for _, tc := range badCases {
			_, err := Run(context.Background(), tc.opts)
			if err == nil {
				t.Errorf("%s: Run succeeded, want error", tc.name)
			}
		}
	})

	t.Run("from-hook skips fail-closed on kill switches, corrupt gc.json, disabled config, and hook throttle", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		oldFile := filepath.Join(repo, ".agents", "scratch", "plan-old.md")
		oldTS := now.Add(-30 * 24 * time.Hour)
		gcTestWriteFile(t, oldFile, "expired", oldTS)
		gcMust(t, MarkFile(repo, "plan-old.md", ManifestEntry{
			Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
		}))
		gcTestWriteFile(t, GlobalKillSwitchPath(home), "1", oldTS)

		rep, err := Run(context.Background(), Options{Home: home, RepoRoot: repo, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("from-hook with global no-gc = (%+v, %v), want Skipped=true, nil", rep, err)
		}
		if _, statErr := os.Lstat(oldFile); statErr != nil {
			t.Fatalf("oldFile deleted despite global kill switch: %v", statErr)
		}

		gcMust(t, os.Remove(GlobalKillSwitchPath(home)))
		gcTestWriteFile(t, ProjectKillSwitchPath(repo), "1", oldTS)
		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("from-hook with project no-gc = (%+v, %v), want Skipped=true, nil", rep, err)
		}
		gcMust(t, os.Remove(ProjectKillSwitchPath(repo)))

		gcTestWriteFile(t, ConfigPath(home), "{corrupt", oldTS)
		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("from-hook with corrupt gc.json = (%+v, %v), want Skipped=true, nil", rep, err)
		}
		if _, err := Run(context.Background(), Options{Home: home, RepoRoot: repo, Now: func() time.Time { return now }}); err == nil {
			t.Fatal("manual Run with corrupt gc.json succeeded, want error")
		}

		disabled := DefaultConfig()
		disabled.Enabled = false
		gcMust(t, SaveConfig(home, disabled))
		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("from-hook with enabled=false = (%+v, %v), want Skipped=true, nil", rep, err)
		}

		gcMust(t, SaveConfig(home, DefaultConfig()))
		t.Setenv(EnvNoAutoGC, "1")
		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("from-hook with FYR_NO_AUTO_GC=1 = (%+v, %v), want Skipped=true, nil", rep, err)
		}

		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now }})
		if err != nil || rep.Skipped || rep.DeletedFiles != 1 {
			t.Fatalf("manual Run under FYR_NO_AUTO_GC=1 = (%+v, %v), want 1 deleted", rep, err)
		}
	})

	t.Run("from-hook excludes tmp by default and respects hook_interval throttle", func(t *testing.T) {
		home := t.TempDir()
		tmpDir := t.TempDir()
		oldTS := now.Add(-2 * time.Hour)
		tmpEntry := filepath.Join(tmpDir, "fyr-isolate-bin-123")
		gcTestWriteFile(t, filepath.Join(tmpEntry, "fyr"), "bin", oldTS)
		gcMust(t, WriteDirMarker(tmpEntry, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLTmp,
		}))
		gcMust(t, os.Chtimes(tmpEntry, oldTS, oldTS))

		rep, err := Run(context.Background(), Options{Home: home, FromHook: true, TmpDir: tmpDir, Now: func() time.Time { return now }})
		if err != nil || rep.Skipped {
			t.Fatalf("first from-hook Run = (%+v, %v)", rep, err)
		}
		if _, err := os.Lstat(tmpEntry); err != nil {
			t.Fatalf("from-hook deleted tmp entry by default: %v", err)
		}

		rep, err = Run(context.Background(), Options{Home: home, FromHook: true, TmpDir: tmpDir, Now: func() time.Time { return now.Add(time.Hour) }})
		if err != nil || !rep.Skipped {
			t.Fatalf("throttled from-hook Run = (%+v, %v), want Skipped=true", rep, err)
		}
	})

	t.Run("auto.lock held skips unless CallerOwnsAutoLock, and gc.lock held skips cleanly", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		oldTS := now.Add(-10 * 24 * time.Hour)
		oldFile := filepath.Join(repo, ".agents", "scratch", "plan-lock.md")
		gcTestWriteFile(t, oldFile, "hello", oldTS)
		gcMust(t, MarkFile(repo, "plan-lock.md", ManifestEntry{
			Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
		}))

		autoDir := filepath.Join(home, harness.StateDir, "auto")
		gcMust(t, os.MkdirAll(autoDir, 0o700))
		af, err := os.OpenFile(filepath.Join(autoDir, "auto.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		gcMust(t, err)
		defer af.Close()
		gcMust(t, syscall.Flock(int(af.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

		rep, err := Run(context.Background(), Options{Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("Run while auto.lock held = (%+v, %v), want Skipped=true", rep, err)
		}
		if _, statErr := os.Lstat(oldFile); statErr != nil {
			t.Fatalf("deleted while auto.lock held: %v", statErr)
		}

		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, CallerOwnsAutoLock: true, Now: func() time.Time { return now }})
		if err != nil || rep.Skipped || rep.DeletedFiles != 1 {
			t.Fatalf("Run with CallerOwnsAutoLock = (%+v, %v), want 1 deleted", rep, err)
		}
		_ = syscall.Flock(int(af.Fd()), syscall.LOCK_UN)

		unlock, held, err := AcquireLock(home)
		gcMust(t, err)
		if held {
			t.Fatal("AcquireLock unexpectedly held")
		}
		defer unlock()
		rep, err = Run(context.Background(), Options{Home: home, RepoRoot: repo, Now: func() time.Time { return now }})
		if err != nil || !rep.Skipped {
			t.Fatalf("Run while gc.lock held = (%+v, %v), want Skipped=true", rep, err)
		}
	})
}

func TestGCSweepEvalTmpAndDB(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second).Add(8 * 24 * time.Hour)

	t.Run("discovers primary, dev/*, and extra eval_homes; retains newest keep_eval_runs and prunes empty labeled dirs", func(t *testing.T) {
		home := t.TempDir()
		extraHome := t.TempDir()
		primaryEval := filepath.Join(home, harness.StateDir, "eval", "fyr")
		devEval := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "eval", "fyr")
		extraEval := filepath.Join(extraHome, harness.StateDir, "eval", "other")

		// Primary eval: 4 non-empty runs + 1 empty labeled dir -> keep newest 3, delete oldest 1 + empty dir.
		stamps := []struct {
			name string
			age  time.Duration
		}{
			{"2026-12-01-100000", 14 * 24 * time.Hour}, // oldest -> delete
			{"2026-12-03-100000", 12 * 24 * time.Hour}, // rank 3 -> keep
			{"2026-12-05-100000", 10 * 24 * time.Hour}, // rank 2 -> keep
			{"2026-12-07-100000", 8 * 24 * time.Hour},  // rank 1 -> keep
		}
		for _, s := range stamps {
			rDir := filepath.Join(primaryEval, s.name)
			ts := now.Add(-s.age)
			gcTestWriteFile(t, filepath.Join(rDir, "row1", "1", "trial.log"), "data", ts)
			gcMust(t, os.Chtimes(filepath.Join(rDir, "row1", "1"), ts, ts))
			gcMust(t, os.Chtimes(filepath.Join(rDir, "row1"), ts, ts))
			gcTestWriteDirMarker(t, rDir, DirMarker{
				Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: ts.Format(time.RFC3339), TTL: TTLEval,
			}, ts)
		}
		emptyRun := filepath.Join(primaryEval, "2026-12-06-100000")
		emptyTS := now.Add(-2 * time.Hour)
		gcTestMkDirAge(t, filepath.Join(emptyRun, "row1"), emptyTS)
		gcTestWriteDirMarker(t, emptyRun, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: emptyTS.Format(time.RFC3339), TTL: TTLEval,
		}, emptyTS)

		// Dev eval home: 1 expired run with keep_eval_runs override = 0 -> deleted when KeepEvalRuns=0, kept under default 3.
		devRun := filepath.Join(devEval, "2026-12-01-090000")
		devTS := now.Add(-10 * 24 * time.Hour)
		gcTestWriteFile(t, filepath.Join(devRun, "row1", "1", "trial.log"), "devdata", devTS)
		gcMust(t, os.Chtimes(filepath.Join(devRun, "row1", "1"), devTS, devTS))
		gcMust(t, os.Chtimes(filepath.Join(devRun, "row1"), devTS, devTS))
		gcTestWriteDirMarker(t, devRun, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: devTS.Format(time.RFC3339), TTL: TTLEval,
		}, devTS)

		// Symlinked dev child must NEVER be followed!
		outsideDev := t.TempDir()
		outsideRun := filepath.Join(outsideDev, harness.StateDir, "eval", "fyr", "2026-12-01-080000")
		gcTestWriteFile(t, filepath.Join(outsideRun, "row1", "1", "trial.log"), "outside", devTS)
		gcMust(t, WriteDirMarker(outsideRun, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: devTS.Format(time.RFC3339), TTL: "0",
		}))
		if err := os.Symlink(outsideDev, filepath.Join(home, harness.StateDir, "dev", "sym-dev")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		// Extra configured eval_home + harmless .agents/skills symlink inside cloned app.
		extraRun := filepath.Join(extraEval, "2026-12-01-070000")
		gcTestWriteFile(t, filepath.Join(extraRun, "r1", "1", "app", "file.go"), "package x", devTS)
		skillsTarget := t.TempDir()
		gcTestWriteFile(t, filepath.Join(skillsTarget, "SKILL.md"), "real-skill", devTS)
		gcMust(t, os.MkdirAll(filepath.Join(extraRun, "r1", "1", "app", ".agents"), 0o700))
		gcMust(t, os.Symlink(skillsTarget, filepath.Join(extraRun, "r1", "1", "app", ".agents", "skills")))
		for _, sub := range []string{"r1/1/app/.agents", "r1/1/app", "r1/1", "r1"} {
			gcMust(t, os.Chtimes(filepath.Join(extraRun, filepath.FromSlash(sub)), devTS, devTS))
		}
		gcTestWriteDirMarker(t, extraRun, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: devTS.Format(time.RFC3339), TTL: TTLEval,
		}, devTS)

		// First run with default KeepEvalRuns (3): primary deletes 1 old + 1 empty; devRun & extraRun kept (rank 1 <= 3).
		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, EvalHomes: []string{extraHome}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 2 {
			t.Fatalf("default KeepEvalRuns Report = %+v, want DeletedDirs=2", rep)
		}
		if _, err := os.Lstat(filepath.Join(primaryEval, "2026-12-01-100000")); !os.IsNotExist(err) {
			t.Fatal("oldest primary run was not deleted")
		}
		if _, err := os.Lstat(emptyRun); !os.IsNotExist(err) {
			t.Fatal("empty labeled dir was not pruned")
		}
		for _, kept := range []string{"2026-12-03-100000", "2026-12-05-100000", "2026-12-07-100000"} {
			if _, err := os.Lstat(filepath.Join(primaryEval, kept)); err != nil {
				t.Fatalf("retained run %s missing: %v", kept, err)
			}
		}

		// Second run with KeepEvalRuns=0 and Config.EvalHomes: deletes remaining 3 primary + devRun + extraRun.
		cfg := DefaultConfig()
		cfg.EvalHomes = []string{extraHome}
		gcMust(t, SaveConfig(home, cfg))
		// 2-level nested dev dir MUST NOT be discovered automatically.
		twoLevel := filepath.Join(home, harness.StateDir, "dev", "nested", "deep", harness.StateDir, "eval", "fyr", "2026-12-01-060000")
		gcTestWriteFile(t, filepath.Join(twoLevel, "r1", "1", "log.txt"), "keep", devTS)
		gcMust(t, os.Chtimes(filepath.Join(twoLevel, "r1", "1"), devTS, devTS))
		gcMust(t, os.Chtimes(filepath.Join(twoLevel, "r1"), devTS, devTS))
		gcTestWriteDirMarker(t, twoLevel, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: devTS.Format(time.RFC3339), TTL: "0",
		}, devTS)

		rep2, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval},
			KeepEvalRuns: gcTestIntPtr(0), Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep2.DeletedDirs != 5 {
			t.Fatalf("KeepEvalRuns=0 Report = %+v, want DeletedDirs=5", rep2)
		}
		if _, err := os.Lstat(filepath.Join(twoLevel, "r1", "1", "log.txt")); err != nil {
			t.Fatalf("2-level nested dev dir was swept unexpectedly: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(skillsTarget, "SKILL.md")); err != nil {
			t.Fatalf("outside symlink target damaged: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(outsideRun, "row1", "1", "trial.log")); err != nil {
			t.Fatalf("symlinked dev eval home was followed/deleted: %v", err)
		}
	})

	t.Run("tmp scope sweeps UID-owned labeled fyr-isolate-bin-* and ignores unlabeled or other names", func(t *testing.T) {
		home := t.TempDir()
		tmpDir := t.TempDir()
		oldTS := now.Add(-2 * time.Hour)

		labeled := filepath.Join(tmpDir, "fyr-isolate-bin-old")
		gcTestWriteFile(t, filepath.Join(labeled, "fyr"), "binary-bytes", oldTS)
		gcTestWriteDirMarker(t, labeled, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "isolate-test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLTmp,
		}, oldTS)

		unlabeled := filepath.Join(tmpDir, "fyr-isolate-bin-unlabeled")
		gcTestWriteFile(t, filepath.Join(unlabeled, "fyr"), "keep", oldTS)

		unrelated := filepath.Join(tmpDir, "user-scratch-dir")
		gcTestWriteFile(t, filepath.Join(unrelated, "a.txt"), "keep", oldTS)

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeTmp}, TmpDir: tmpDir, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 1 || rep.ReclaimedBytes <= 0 || rep.UnlabeledBytes != 4 {
			t.Fatalf("tmp Report = %+v", rep)
		}
		if _, err := os.Lstat(labeled); !os.IsNotExist(err) {
			t.Fatal("labeled expired tmp dir still exists")
		}
		if _, err := os.Lstat(unlabeled); err != nil {
			t.Fatalf("unlabeled tmp dir deleted: %v", err)
		}
		if _, err := os.Lstat(unrelated); err != nil {
			t.Fatalf("unrelated tmp dir deleted: %v", err)
		}
	})

	t.Run("db scope invokes CompactDB for project/global search.db and CheckpointWAL for brain.db/metrics.db", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		projSearch := filepath.Join(repo, ".agents", "scratch", "search.db")
		globSearch := filepath.Join(home, harness.StateDir, "search.db")
		brainDB := filepath.Join(home, harness.StateDir, "brain.db")
		metricsDB := filepath.Join(home, harness.StateDir, "metrics.db")

		for _, p := range []string{projSearch, globSearch, brainDB, metricsDB} {
			gcTestWriteFile(t, p, "sqlite-dummy-bytes", now)
		}

		var compactCalls, walCalls atomic.Int32
		seen := map[string]bool{}
		opts := Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeDB}, Vacuum: true, Now: func() time.Time { return now },
			CompactDB: func(ctx context.Context, path string, fullVacuum bool, ts time.Time) (DBCompactReport, error) {
				compactCalls.Add(1)
				seen["compact:"+path] = fullVacuum
				return DBCompactReport{Path: path, BeforeBytes: 100, AfterBytes: 40, ReclaimedBytes: 60, FullVacuum: fullVacuum}, nil
			},
			CheckpointWAL: func(ctx context.Context, path string) (DBCompactReport, error) {
				walCalls.Add(1)
				seen["wal:"+path] = true
				return DBCompactReport{Path: path, BeforeBytes: 50, AfterBytes: 30, ReclaimedBytes: 20}, nil
			},
		}

		// DryRun MUST NOT invoke DB callbacks.
		dryOpts := opts
		dryOpts.DryRun = true
		dryRep, err := Run(context.Background(), dryOpts)
		gcMust(t, err)
		if compactCalls.Load() != 0 || walCalls.Load() != 0 || len(dryRep.DBReports) != 4 {
			t.Fatalf("dryRun DB calls=(%d,%d) reports=%d", compactCalls.Load(), walCalls.Load(), len(dryRep.DBReports))
		}

		rep, err := Run(context.Background(), opts)
		gcMust(t, err)
		if compactCalls.Load() != 2 || walCalls.Load() != 2 || rep.ReclaimedBytes != 160 {
			t.Fatalf("DB calls=(%d,%d) ReclaimedBytes=%d rep=%+v", compactCalls.Load(), walCalls.Load(), rep.ReclaimedBytes, rep)
		}
		if !seen["compact:"+projSearch] || !seen["compact:"+globSearch] || !seen["wal:"+brainDB] || !seen["wal:"+metricsDB] {
			t.Fatalf("unexpected DB callback targets: %+v", seen)
		}

		// DB callback failure records error and withholds LastRun advancement.
		optsErr := opts
		optsErr.CheckpointWAL = func(ctx context.Context, path string) (DBCompactReport, error) {
			return DBCompactReport{Path: path}, errors.New("db busy")
		}
		home2 := t.TempDir()
		gcTestWriteFile(t, filepath.Join(home2, harness.StateDir, "brain.db"), "x", now)
		optsErr.Home = home2
		repErr, err := Run(context.Background(), optsErr)
		gcMust(t, err)
		if len(repErr.Errors) == 0 {
			t.Fatal("expected DB error in report")
		}
		st, has, err := LoadState(home2)
		gcMust(t, err)
		if has && !st.LastRun.IsZero() {
			t.Fatalf("LastRun advanced on DB error: %v", st.LastRun)
		}
	})
}

func TestGCEvalDeepAndModeSafety(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-14 * 24 * time.Hour)

	t.Run("H3: eval run with files deeper than MaxMtimeDepth is not treated as empty", func(t *testing.T) {
		home := t.TempDir()
		evalProj := filepath.Join(home, harness.StateDir, "eval", "fyr")
		deepRun := filepath.Join(evalProj, "2026-12-10-100000")
		cur := deepRun
		for range 18 {
			cur = filepath.Join(cur, "d")
		}
		gcTestWriteFile(t, filepath.Join(cur, "deep.log"), "important", oldTS)
		gcTestWriteDirMarker(t, deepRun, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLEval,
		}, oldTS)

		empty, err := gcIsEmptyLabeledDir(deepRun)
		gcMust(t, err)
		if empty {
			t.Fatal("gcIsEmptyLabeledDir misclassified depth-18 run as empty")
		}

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 0 {
			t.Fatalf("deep non-empty eval run deleted as empty: %+v", rep)
		}
		if _, statErr := os.Lstat(filepath.Join(cur, "deep.log")); statErr != nil {
			t.Fatalf("deep eval file missing: %v", statErr)
		}
	})

	t.Run("M3: ModeStrip/ModeChildren respected when rank >= keepEvalRuns or empty, and retained pinned run counted", func(t *testing.T) {
		home := t.TempDir()
		evalProj := filepath.Join(home, harness.StateDir, "eval", "fyr")

		// Rank 0 (retained, KeepEvalRuns=1) pinned run must report PinnedCount/PinnedBytes.
		pinnedRun := filepath.Join(evalProj, "2026-12-12-100000")
		gcTestWriteFile(t, filepath.Join(pinnedRun, "trial.log"), "keep-me", now.Add(-time.Hour))
		gcTestWriteDirMarker(t, pinnedRun, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: now.Add(-time.Hour).Format(time.RFC3339), TTL: TTLEval,
		}, now.Add(-time.Hour))
		gcMust(t, PinPath(pinnedRun))

		// Rank 1 (rank >= KeepEvalRuns=1) with ModeStrip: only home/.cache may be stripped, NOT trial.log!
		stripRun := filepath.Join(evalProj, "2026-12-01-100000")
		gcTestWriteFile(t, filepath.Join(stripRun, "trial.log"), "keep-log", oldTS)
		gcTestWriteFile(t, filepath.Join(stripRun, "home", ".cache", "blob.bin"), "cachebytes", oldTS)
		gcTestWriteDirMarker(t, stripRun, DirMarker{
			Version: 1, Mode: ModeStrip, Producer: "eval-fail", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLEval,
			StripPaths: []string{"home/.cache"},
		}, oldTS)
		gcMust(t, os.Chtimes(filepath.Join(stripRun, "home", ".cache"), oldTS, oldTS))
		gcMust(t, os.Chtimes(filepath.Join(stripRun, "home"), oldTS, oldTS))
		gcMust(t, os.Chtimes(stripRun, oldTS, oldTS))

		// Rank 2 with ModeChildren: only old child deleted, container stays!
		childrenRun := filepath.Join(evalProj, "2026-11-30-100000")
		gcTestWriteFile(t, filepath.Join(childrenRun, "old.log"), "bye", oldTS)
		gcTestWriteDirMarker(t, childrenRun, DirMarker{
			Version: 1, Mode: ModeChildren, Producer: "eval-children", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLEval,
		}, oldTS)

		// Empty ModeStrip dir must NOT be deleted whole by gcPruneEmptyEvalRuns.
		emptyStrip := filepath.Join(evalProj, "2026-11-29-100000")
		gcTestMkDirAge(t, emptyStrip, oldTS)
		gcTestWriteDirMarker(t, emptyStrip, DirMarker{
			Version: 1, Mode: ModeStrip, Producer: "eval-fail", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLEval,
			StripPaths: []string{"home/.cache"},
		}, oldTS)

		st := Status(home, "", nil, now)
		if st.Eval.PinnedCount != 1 || st.Eval.PinnedBytes == 0 {
			t.Fatalf("Status Eval pinned = %+v, want PinnedCount=1 >0 bytes", st.Eval)
		}

		rep, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeEval}, KeepEvalRuns: gcTestIntPtr(1), Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 0 || rep.StrippedEntries != 1 || rep.DeletedFiles != 1 {
			t.Fatalf("Report = %+v, want DeletedDirs=0 StrippedEntries=1 DeletedFiles=1", rep)
		}
		if _, err := os.Lstat(filepath.Join(stripRun, "trial.log")); err != nil {
			t.Fatalf("ModeStrip eval run log deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(stripRun, "home", ".cache")); !os.IsNotExist(err) {
			t.Fatal("ModeStrip eval run cache not stripped")
		}
		if _, err := os.Lstat(childrenRun); err != nil {
			t.Fatalf("ModeChildren eval container deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(childrenRun, "old.log")); !os.IsNotExist(err) {
			t.Fatal("ModeChildren old child not deleted")
		}
		if _, err := os.Lstat(emptyStrip); err != nil {
			t.Fatalf("empty ModeStrip eval dir deleted whole: %v", err)
		}
	})
}

func TestGCTmpSymlinkResolution(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-2 * time.Hour)

	t.Run("L3: resolves default TMPDIR symlink when TmpDir empty, rejects explicit symlink TmpDir", func(t *testing.T) {
		home := t.TempDir()
		realTmp := t.TempDir()
		symParent := t.TempDir()
		symTmp := filepath.Join(symParent, "tmp-link")
		if err := os.Symlink(realTmp, symTmp); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		entry := filepath.Join(realTmp, "fyr-isolate-bin-mac")
		gcTestWriteFile(t, filepath.Join(entry, "fyr"), "bin", oldTS)
		gcTestWriteDirMarker(t, entry, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "isolate", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLTmp,
		}, oldTS)

		// Explicit symlink TmpDir MUST fail closed!
		repExplicit, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeTmp}, TmpDir: symTmp, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(repExplicit.Errors) == 0 || repExplicit.DeletedDirs != 0 {
			t.Fatalf("explicit symlink TmpDir did not fail closed: %+v", repExplicit)
		}

		// Empty opts.TmpDir resolves default OS temp dir (TMPDIR) via EvalSymlinks.
		t.Setenv("TMPDIR", symTmp)
		repDefault, err := Run(context.Background(), Options{
			Home: home, Scopes: []string{ScopeTmp}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(repDefault.Errors) != 0 || repDefault.DeletedDirs != 1 {
			t.Fatalf("default TMPDIR symlink sweep = %+v, want 0 errors, DeletedDirs=1", repDefault)
		}
	})
}
