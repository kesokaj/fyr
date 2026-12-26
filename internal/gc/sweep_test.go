package gc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

func gcTestWriteFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	gcMust(t, os.MkdirAll(filepath.Dir(path), 0o700))
	gcMust(t, os.WriteFile(path, []byte(content), 0o600))
	if !mtime.IsZero() {
		gcMust(t, os.Chtimes(path, mtime, mtime))
	}
}

func gcTestMkDirAge(t *testing.T, dir string, mtime time.Time) {
	t.Helper()
	gcMust(t, os.MkdirAll(dir, 0o700))
	if !mtime.IsZero() {
		gcMust(t, os.Chtimes(dir, mtime, mtime))
	}
}

func gcTestWriteDirMarker(t *testing.T, dir string, m DirMarker, mtime time.Time) {
	t.Helper()
	gcMust(t, WriteDirMarker(dir, m))
	if !mtime.IsZero() {
		gcMust(t, os.Chtimes(DirMarkerPath(dir), mtime, mtime))
		gcMust(t, os.Chtimes(dir, mtime, mtime))
	}
}

func gcTestIntPtr(v int) *int                     { return &v }
func gcTestDurPtr(d time.Duration) *time.Duration { return &d }

func TestGCSweepProjectAndSafety(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	t.Run("dry-run is strictly read-only and matches real-run byte count", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		oldTS := now.Add(-10 * 24 * time.Hour)

		expFile := filepath.Join(repo, ".agents", "scratch", "plan-exp.md")
		gcTestWriteFile(t, expFile, "1234567890", oldTS)
		gcMust(t, MarkFile(repo, "plan-exp.md", ManifestEntry{
			Producer: "record-get", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
		}))
		unlabeled := filepath.Join(repo, ".agents", "scratch", "drawio-research", "notes.txt")
		gcTestWriteFile(t, unlabeled, "keep-me-forever", oldTS)

		dryRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, DryRun: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if !dryRep.DryRun || dryRep.DeletedFiles != 1 || dryRep.ReclaimedBytes != 10 || dryRep.UnlabeledBytes != 15 {
			t.Fatalf("dryRun Report = %+v, want DeletedFiles=1 ReclaimedBytes=10 UnlabeledBytes=15", dryRep)
		}
		if _, err := os.Lstat(Dir(home)); !os.IsNotExist(err) {
			t.Fatalf("dry-run created %s", Dir(home))
		}
		if _, err := os.Lstat(expFile); err != nil {
			t.Fatalf("dry-run deleted file: %v", err)
		}

		realRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if realRep.DeletedFiles != 1 || realRep.ReclaimedBytes != 10 || realRep.UnlabeledBytes != 15 {
			t.Fatalf("realRun Report = %+v, want DeletedFiles=1 ReclaimedBytes=10 UnlabeledBytes=15", realRep)
		}
		if _, err := os.Lstat(expFile); !os.IsNotExist(err) {
			t.Fatalf("expired file still exists: %v", err)
		}
		if _, err := os.Lstat(unlabeled); err != nil {
			t.Fatalf("unlabeled file deleted: %v", err)
		}
		// Manifest entry was pruned.
		m, found, err := ReadManifest(repo)
		gcMust(t, err)
		if !found || len(m.Entries) != 0 {
			t.Fatalf("manifest after sweep = (%+v, %v), want empty entries", m, found)
		}
	})

	t.Run("release.lock and preflight.lock skip project scope fail-closed", func(t *testing.T) {
		for _, lockName := range []string{"release.lock", "preflight.lock"} {
			home := t.TempDir()
			repo := t.TempDir()
			oldTS := now.Add(-10 * 24 * time.Hour)
			expFile := filepath.Join(repo, ".agents", "scratch", "plan-locked.md")
			gcTestWriteFile(t, expFile, "hello", oldTS)
			gcMust(t, MarkFile(repo, "plan-locked.md", ManifestEntry{
				Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
			}))
			gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", lockName), "locked", now.Add(-10*time.Minute))

			rep, err := Run(context.Background(), Options{
				Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Force: true, Now: func() time.Time { return now },
			})
			gcMust(t, err)
			if !rep.ProjectSkipped || rep.DeletedCount() != 0 {
				t.Fatalf("%s active: Report = %+v, want ProjectSkipped=true and 0 deletions", lockName, rep)
			}
			if _, err := os.Lstat(expFile); err != nil {
				t.Fatalf("%s active: deleted file: %v", lockName, err)
			}
		}
	})

	t.Run("pins, protected basenames, live PID, active compact-ledger, and non-force grace cannot be bypassed", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		oldTS := now.Add(-30 * 24 * time.Hour)
		recentTS := now.Add(-5 * time.Minute) // inside 15m default grace window

		// 1. Pinned file via manifest keep:true.
		fKeepManifest := filepath.Join(repo, ".agents", "scratch", "plan-keep-m.md")
		gcTestWriteFile(t, fKeepManifest, "keep", oldTS)
		gcMust(t, MarkFile(repo, "plan-keep-m.md", ManifestEntry{
			Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", Keep: true,
		}))

		// 2. Pinned dir via .fyr-keep and dir with descendant .fyr-keep.
		dirKeep := filepath.Join(repo, ".agents", "scratch", "box-keep")
		gcTestWriteFile(t, filepath.Join(dirKeep, "data.txt"), "keep", oldTS)
		gcMust(t, WriteDirMarker(dirKeep, DirMarker{Version: 1, Mode: ModeDir, Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0"}))
		gcMust(t, PinPath(dirKeep))

		dirChildKeep := filepath.Join(repo, ".agents", "scratch", "box-child-keep")
		gcTestWriteFile(t, filepath.Join(dirChildKeep, "sub", "important.txt"), "keep", oldTS)
		gcMust(t, WriteDirMarker(dirChildKeep, DirMarker{Version: 1, Mode: ModeDir, Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0"}))
		gcMust(t, PinPath(filepath.Join(dirChildKeep, "sub", "important.txt")))

		// 3. Live PID dir (current process PID).
		dirLivePID := filepath.Join(repo, ".agents", "scratch", "box-live-pid")
		gcTestWriteFile(t, filepath.Join(dirLivePID, "work.txt"), "live", oldTS)
		gcMust(t, WriteDirMarker(dirLivePID, DirMarker{Version: 1, Mode: ModeDir, Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid()}))

		// 4. Active conversation compact-ledger.
		activeLedger := trail.CompactLedgerPath(repo, "conv-active-1")
		gcTestWriteFile(t, activeLedger, "active", oldTS)
		gcMust(t, MarkFile(repo, activeLedger, ManifestEntry{
			Producer: "checkpoint", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", ConvID: "conv-active-1",
		}))

		// 5. Recent mtime inside grace window with --max-age 0s (non-force must keep!).
		graceFile := filepath.Join(repo, ".agents", "scratch", "plan-grace.md")
		gcTestWriteFile(t, graceFile, "fresh", recentTS)
		gcMust(t, MarkFile(repo, "plan-grace.md", ManifestEntry{
			Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
		}))

		// 6. Protected files remain untouched.
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "verify.stamp"), "ok", oldTS)
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "search.db"), "db", oldTS)

		// Run with --max-age 0s WITHOUT --force -> none of 1..6 may be deleted!
		rep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject},
			MaxAge: gcTestDurPtr(0), ActiveConvID: "conv-active-1", Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedCount() != 0 {
			t.Fatalf("non-force --max-age 0s deleted protected/grace entries: %+v", rep)
		}

		// Run with --force and --max-age 0s -> only graceFile is deleted; pins, live PID, active ledger stay!
		repForce, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Force: true,
			MaxAge: gcTestDurPtr(0), ActiveConvID: "conv-active-1", Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if repForce.DeletedFiles != 1 {
			t.Fatalf("force --max-age 0s Report = %+v, want only graceFile deleted", repForce)
		}
		if _, err := os.Lstat(graceFile); !os.IsNotExist(err) {
			t.Fatalf("graceFile still exists after --force --max-age 0s")
		}
		for _, keepP := range []string{fKeepManifest, dirKeep, dirChildKeep, dirLivePID, activeLedger} {
			if _, err := os.Lstat(keepP); err != nil {
				t.Fatalf("protected path %s deleted by --force: %v", keepP, err)
			}
		}
	})

	t.Run("dir recursive Lstat mtime, mode=children, mode=strip, and manifest missing-entry prune", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		oldTS := now.Add(-10 * 24 * time.Hour)
		freshTS := now.Add(-2 * time.Minute)

		// Dir with old marker CreatedAt, old parent dir mtime, but fresh nested file -> must KEEP!
		dirFreshLeaf := filepath.Join(repo, ".agents", "scratch", "sandbox-fresh")
		gcTestWriteFile(t, filepath.Join(dirFreshLeaf, "a", "b", "leaf.txt"), "recent", freshTS)
		gcMust(t, WriteDirMarker(dirFreshLeaf, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "install", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLSandbox,
		}))
		gcMust(t, os.Chtimes(dirFreshLeaf, oldTS, oldTS))

		// ModeChildren: agents/ stays, old child deleted, fresh child and pinned child kept.
		agentsDir := filepath.Join(repo, ".agents", "scratch", "agents")
		gcTestWriteFile(t, filepath.Join(agentsDir, "old-builder.md"), "old-report", oldTS)
		gcTestWriteFile(t, filepath.Join(agentsDir, "fresh-builder.md"), "new-report", freshTS)
		gcTestWriteFile(t, filepath.Join(agentsDir, "pinned-builder.md"), "keep-report", oldTS)
		gcMust(t, PinPath(filepath.Join(agentsDir, "pinned-builder.md")))
		gcMust(t, WriteDirMarker(agentsDir, DirMarker{
			Version: 1, Mode: ModeChildren, Producer: "agents", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
		}))

		// ModeStrip: removes strip_paths when expired while keeping container and log file.
		stripDir := filepath.Join(repo, ".agents", "scratch", "trial-strip")
		gcTestWriteFile(t, filepath.Join(stripDir, "home", ".cache", "blob.bin"), "12345678", oldTS)
		gcTestWriteFile(t, filepath.Join(stripDir, "trial.log"), "keep-log", oldTS)
		gcTestWriteDirMarker(t, stripDir, DirMarker{
			Version: 1, Mode: ModeStrip, Producer: "eval-trial", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLEval,
			StripPaths: []string{"home/.cache"},
		}, oldTS)
		gcMust(t, os.Chtimes(filepath.Join(stripDir, "home", ".cache"), oldTS, oldTS))
		gcMust(t, os.Chtimes(filepath.Join(stripDir, "home"), oldTS, oldTS))
		gcMust(t, os.Chtimes(stripDir, oldTS, oldTS))

		// Missing manifest entry gets pruned.
		ghostFile := filepath.Join(repo, ".agents", "scratch", "plan-ghost.md")
		gcTestWriteFile(t, ghostFile, "ghost", oldTS)
		gcMust(t, MarkFile(repo, "plan-ghost.md", ManifestEntry{
			Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft,
		}))
		gcMust(t, os.Remove(ghostFile))

		rep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedFiles != 1 || rep.StrippedEntries != 1 || rep.PrunedManifest != 1 {
			t.Fatalf("Report = %+v, want DeletedFiles=1 StrippedEntries=1 PrunedManifest=1", rep)
		}
		if _, err := os.Lstat(dirFreshLeaf); err != nil {
			t.Fatalf("dir with fresh nested leaf deleted: %v", err)
		}
		if _, err := os.Lstat(agentsDir); err != nil {
			t.Fatalf("ModeChildren container deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(agentsDir, "old-builder.md")); !os.IsNotExist(err) {
			t.Fatalf("old child still exists")
		}
		if _, err := os.Lstat(filepath.Join(agentsDir, "fresh-builder.md")); err != nil {
			t.Fatalf("fresh child deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(agentsDir, "pinned-builder.md")); err != nil {
			t.Fatalf("pinned child deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(stripDir, "home", ".cache")); !os.IsNotExist(err) {
			t.Fatalf("strip path still exists")
		}
		if _, err := os.Lstat(filepath.Join(stripDir, "trial.log")); err != nil {
			t.Fatalf("ModeStrip deleted non-strip file: %v", err)
		}
		m, _, err := ReadManifest(repo)
		gcMust(t, err)
		if _, ok := m.Entries["plan-ghost.md"]; ok {
			t.Fatal("missing manifest entry was not pruned")
		}
	})

	t.Run("symlinked scratch and corrupt marker fail closed", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")
		gcMust(t, os.MkdirAll(scratch, 0o700))
		corruptDir := filepath.Join(scratch, "corrupt-box")
		gcTestWriteFile(t, filepath.Join(corruptDir, DirMarkerFile), "{bad json", now.Add(-10*24*time.Hour))
		gcTestWriteFile(t, filepath.Join(corruptDir, "data.txt"), "keep", now.Add(-10*24*time.Hour))

		rep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Force: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(rep.Errors) == 0 {
			t.Fatal("expected error for corrupt marker")
		}
		if _, statErr := os.Lstat(filepath.Join(corruptDir, "data.txt")); statErr != nil {
			t.Fatalf("corrupt marker dir deleted: %v", statErr)
		}
		// Ensure LastRun did NOT advance when errors occurred (D8).
		st, has, err := LoadState(home)
		gcMust(t, err)
		if has && !st.LastRun.IsZero() {
			t.Fatalf("LastRun advanced despite errors: %v", st.LastRun)
		}

		// Symlinked .agents/scratch must fail closed with error and withhold LastRun (M5).
		symRepo := t.TempDir()
		gcMust(t, os.MkdirAll(filepath.Join(symRepo, ".agents"), 0o700))
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(symRepo, ".agents", "scratch")); err == nil {
			symHome := t.TempDir()
			rep2, err := Run(context.Background(), Options{
				Home: symHome, RepoRoot: symRepo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
			})
			gcMust(t, err)
			if len(rep2.Errors) == 0 || rep2.ProjectSkipped {
				t.Fatalf("symlinked scratch = %+v, want Errors>0 and ProjectSkipped=false", rep2)
			}
			st2, has2, err := LoadState(symHome)
			gcMust(t, err)
			if has2 && !st2.LastRun.IsZero() {
				t.Fatalf("LastRun advanced on symlinked scratch: %v", st2.LastRun)
			}
		}
	})
}

func TestGCSweepProjectSafetyRegressions(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	oldTS := now.Add(-14 * 24 * time.Hour)

	t.Run("H1: multi-segment manifest and strip_paths never follow intermediate symlinks", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")
		outside := t.TempDir()
		gcTestWriteFile(t, filepath.Join(outside, "secret.md"), "outside-secret", oldTS)
		gcTestWriteFile(t, filepath.Join(outside, ".cache", "blob.bin"), "outside-cache", oldTS)

		// Manifest entry pointing through intermediate symlink dir.
		gcMust(t, os.MkdirAll(scratch, 0o700))
		if err := os.Symlink(outside, filepath.Join(scratch, "symdir")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		gcMust(t, gcWriteJSONAtomic(ManifestPath(repo), Manifest{
			Version: ManifestVersion,
			Entries: map[string]ManifestEntry{
				"symdir/secret.md": {Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0"},
			},
		}, gcManifestLimit))

		// ModeStrip with strip_paths pointing through intermediate symlink dir.
		stripDir := filepath.Join(scratch, "trial-sym")
		gcMust(t, os.MkdirAll(stripDir, 0o700))
		gcMust(t, os.Symlink(outside, filepath.Join(stripDir, "home")))
		gcTestWriteDirMarker(t, stripDir, DirMarker{
			Version: 1, Mode: ModeStrip, Producer: "eval", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0",
			StripPaths: []string{"home/.cache"},
		}, oldTS)

		dryRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, DryRun: true, Force: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(dryRep.Errors) < 2 || dryRep.DeletedFiles != 0 || dryRep.StrippedEntries != 0 || len(dryRep.Items) != 0 {
			t.Fatalf("dryRun followed intermediate symlink: %+v", dryRep)
		}
		realRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Force: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(realRep.Errors) < 2 || realRep.PrunedManifest != 0 {
			t.Fatalf("realRun did not fail closed or wrongly pruned manifest: %+v", realRep)
		}
		if _, err := os.Lstat(filepath.Join(outside, "secret.md")); err != nil {
			t.Fatalf("outside secret damaged: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(outside, ".cache", "blob.bin")); err != nil {
			t.Fatalf("outside cache damaged: %v", err)
		}
	})

	t.Run("H2: manifest entries inside ModeChildren and ModeDir stay protected and never double-count", func(t *testing.T) {
		runNow := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
		runOld := runNow.Add(-14 * 24 * time.Hour)
		home := t.TempDir()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")

		// ModeChildren agents/ with active ledger + live PID + expired manifest file (100B).
		agentsDir := filepath.Join(scratch, "agents")
		activeLedger := filepath.Join(agentsDir, "compact-ledger-conv-live.md")
		liveFile := filepath.Join(agentsDir, "worker.md")
		expFile := filepath.Join(agentsDir, "old.md")
		gcTestWriteFile(t, activeLedger, strings.Repeat("a", 30), runOld)
		gcTestWriteFile(t, liveFile, strings.Repeat("b", 40), runOld)
		gcTestWriteFile(t, expFile, strings.Repeat("c", 100), runOld)
		gcTestWriteDirMarker(t, agentsDir, DirMarker{
			Version: 1, Mode: ModeChildren, Producer: "agents", CreatedAt: runOld.Format(time.RFC3339), TTL: "1h",
		}, runOld)

		// ModeDir box/ containing manifest entry with longer TTL (30d) blocking whole dir deletion.
		boxBlocked := filepath.Join(scratch, "box-blocked")
		gcTestWriteFile(t, filepath.Join(boxBlocked, "long.md"), strings.Repeat("d", 50), runOld)
		gcTestWriteFile(t, filepath.Join(boxBlocked, "other.txt"), strings.Repeat("e", 20), runOld)
		gcTestWriteDirMarker(t, boxBlocked, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "box", CreatedAt: runOld.Format(time.RFC3339), TTL: "1h",
		}, runOld)

		// ModeDir box-exp/ containing expired manifest file (60B) + other.txt (25B): dryRun must match realRun!
		boxExp := filepath.Join(scratch, "box-exp")
		gcTestWriteFile(t, filepath.Join(boxExp, "done.md"), strings.Repeat("f", 60), runOld)
		gcTestWriteFile(t, filepath.Join(boxExp, "extra.txt"), strings.Repeat("g", 25), runOld)
		gcTestWriteDirMarker(t, boxExp, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "box", CreatedAt: runOld.Format(time.RFC3339), TTL: "0",
		}, runOld)

		for rel, ent := range map[string]ManifestEntry{
			"agents/compact-ledger-conv-live.md": {Producer: "ckpt", CreatedAt: runOld.Format(time.RFC3339), TTL: "0", ConvID: "conv-live"},
			"agents/worker.md":                   {Producer: "agent", CreatedAt: runOld.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid()},
			"agents/old.md":                      {Producer: "agent", CreatedAt: runOld.Format(time.RFC3339), TTL: "0"},
			"box-blocked/long.md":                {Producer: "note", CreatedAt: runOld.Format(time.RFC3339), TTL: "30d"},
			"box-exp/done.md":                    {Producer: "note", CreatedAt: runOld.Format(time.RFC3339), TTL: "0"},
		} {
			gcMust(t, MarkFile(repo, rel, ent))
		}

		// Verify Status does not double-count manifest files inside ModeDir/ModeChildren.
		t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "conv-live")
		stRep := gcStatus(home, repo, nil, t.TempDir(), runNow)
		if stRep.Project.PinnedCount != 0 || stRep.Project.UnlabeledCount != 0 {
			t.Fatalf("unexpected pinned/unlabeled in H2 Status = %+v", stRep.Project)
		}

		dryRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, DryRun: true,
			ActiveConvID: "conv-live", Now: func() time.Time { return runNow },
		})
		gcMust(t, err)
		if stRep.Project.ReclaimableBytes != dryRep.ReclaimedBytes {
			t.Fatalf("Status reclaimable (%d) != dryRun reclaimed (%d)", stRep.Project.ReclaimableBytes, dryRep.ReclaimedBytes)
		}
		realRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject},
			ActiveConvID: "conv-live", Now: func() time.Time { return runNow },
		})
		gcMust(t, err)
		if dryRep.DeletedFiles != 2 || dryRep.DeletedDirs != 1 || dryRep.ReclaimedBytes != realRep.ReclaimedBytes {
			t.Fatalf("dry=%+v vs real=%+v mismatch (want files=2 dirs=1 equal reclaimed)", dryRep, realRep)
		}
		for _, kept := range []string{activeLedger, liveFile, filepath.Join(boxBlocked, "long.md"), filepath.Join(boxBlocked, "other.txt")} {
			if _, statErr := os.Lstat(kept); statErr != nil {
				t.Fatalf("protected path %s deleted: %v", kept, statErr)
			}
		}
	})

	t.Run("H3 and L2: deep depth-18 pin, live descendant PID in ModeChildren, and dedup strip_paths", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")

		// Depth 18 .fyr-keep pin inside ModeDir must block deletion.
		deepBox := filepath.Join(scratch, "deep-pin")
		cur := deepBox
		for range 18 {
			cur = filepath.Join(cur, "sub")
		}
		gcTestWriteFile(t, filepath.Join(cur, "keep.txt"), "pinned", oldTS)
		gcMust(t, PinPath(filepath.Join(cur, "keep.txt")))
		gcTestWriteDirMarker(t, deepBox, DirMarker{
			Version: 1, Mode: ModeDir, Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0",
		}, oldTS)

		// ModeChildren agents/ containing unmarked subdir child with live descendant PID marker.
		agentsDir := filepath.Join(scratch, "agents")
		childWork := filepath.Join(agentsDir, "worktree-1")
		gcTestWriteFile(t, filepath.Join(childWork, "nested", "state.txt"), "busy", oldTS)
		gcTestWriteDirMarker(t, filepath.Join(childWork, "nested"), DirMarker{
			Version: 1, Mode: ModeDir, Producer: "sub", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid(),
		}, oldTS)
		gcTestWriteDirMarker(t, agentsDir, DirMarker{
			Version: 1, Mode: ModeChildren, Producer: "agents", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0",
		}, oldTS)

		// Duplicate normalized strip_paths must count once in dry-run and real-run.
		dupStrip := filepath.Join(scratch, "dup-strip")
		gcTestWriteFile(t, filepath.Join(dupStrip, "home", ".cache", "a.bin"), "12345678", oldTS)
		gcTestWriteDirMarker(t, dupStrip, DirMarker{
			Version: 1, Mode: ModeStrip, Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0",
			StripPaths: []string{"home/.cache", "./home/.cache", "home/.cache/"},
		}, oldTS)
		gcMust(t, os.Chtimes(filepath.Join(dupStrip, "home", ".cache"), oldTS, oldTS))
		gcMust(t, os.Chtimes(filepath.Join(dupStrip, "home"), oldTS, oldTS))
		gcMust(t, os.Chtimes(dupStrip, oldTS, oldTS))

		dryRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, DryRun: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if dryRep.StrippedEntries != 1 || dryRep.ReclaimedBytes != 8 {
			t.Fatalf("duplicate strip_paths dryRep = %+v, want StrippedEntries=1 ReclaimedBytes=8", dryRep)
		}

		rep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Force: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.DeletedDirs != 0 || rep.StrippedEntries != 1 {
			t.Fatalf("rep = %+v, want DeletedDirs=0 StrippedEntries=1", rep)
		}
		if _, err := os.Lstat(filepath.Join(cur, "keep.txt")); err != nil {
			t.Fatalf("depth-18 pinned file deleted: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(childWork, "nested", "state.txt")); err != nil {
			t.Fatalf("child with live descendant PID deleted: %v", err)
		}
	})

	t.Run("scope root confinement refuses symlinked intermediate ancestor in tree child and strip removals", func(t *testing.T) {
		base := t.TempDir()
		scopeRoot := filepath.Join(base, "scope")
		outside := filepath.Join(base, "outside")
		targetTree := filepath.Join(outside, "tree-target")
		targetChild := filepath.Join(outside, "child-target")
		targetStrip := filepath.Join(outside, "strip-target")
		now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
		old := now.Add(-48 * time.Hour)
		gcTestWriteFile(t, filepath.Join(targetTree, "keep.txt"), "precious-tree", old)
		gcTestWriteFile(t, filepath.Join(targetChild, "keep.txt"), "precious-child", old)
		gcTestWriteFile(t, filepath.Join(targetStrip, "sub", "keep.txt"), "precious-strip", old)
		gcMust(t, os.Chtimes(filepath.Join(targetStrip, "sub"), old, old))
		gcMust(t, os.Chtimes(targetStrip, old, old))
		gcMust(t, os.MkdirAll(scopeRoot, 0o700))
		gcMust(t, os.Symlink(outside, filepath.Join(scopeRoot, "mid")))

		s := &gcRunState{opts: Options{Force: true}, now: now, grace: 15 * time.Minute}

		gcRemoveMarkedTree(s, ScopeProject, scopeRoot, "mid/tree-target", targetTree, "manual", 13)
		gcRemoveMarkedChild(s, ScopeProject, scopeRoot, "mid/child-target", targetChild, "manual", true, 14)
		gcSweepMarkedStrip(s, ScopeEval, scopeRoot, targetStrip, "mid/strip-target", nil, DirMarker{
			Version: MarkerVersion, Mode: ModeStrip, Producer: "eval-trial",
			CreatedAt: old.Format(time.RFC3339), TTL: "0", StripPaths: []string{"sub"},
		})

		if s.rep.DeletedDirs != 0 || s.rep.DeletedFiles != 0 || s.rep.StrippedEntries != 0 {
			t.Fatalf("expected zero deletions/strips across symlink ancestor, got %+v", s.rep)
		}
		if len(s.rep.Errors) < 3 {
			t.Fatalf("expected errors for all 3 symlink-ancestor refusals, got %v", s.rep.Errors)
		}
		for _, p := range []string{
			filepath.Join(targetTree, "keep.txt"),
			filepath.Join(targetChild, "keep.txt"),
			filepath.Join(targetStrip, "sub", "keep.txt"),
		} {
			if _, err := os.Lstat(p); err != nil {
				t.Fatalf("outside file %s was removed across symlink ancestor: %v", p, err)
			}
		}
	})
}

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
