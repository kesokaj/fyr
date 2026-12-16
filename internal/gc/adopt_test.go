package gc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

func TestGCAdoptClosedAllowlist(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-14 * 24 * time.Hour)

	t.Run("adopts closed legacy allowlist across project, eval, tmp and ignores arbitrary user files/dirs", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		tmpDir := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")

		// 1. Project scratch --home install (.gemini/ + .local/bin/fyr or <StateDir>/state.json).
		sbBin := filepath.Join(scratch, "scratch-home-1")
		gcTestWriteFile(t, filepath.Join(sbBin, ".gemini", "settings.json"), "{}", oldTS)
		gcTestWriteFile(t, filepath.Join(sbBin, harness.BinPath), "bin", oldTS)

		sbState := filepath.Join(scratch, "scratch-home-2")
		gcTestWriteFile(t, filepath.Join(sbState, ".gemini", "settings.json"), "{}", oldTS)
		gcTestWriteFile(t, filepath.Join(sbState, harness.StateDir, "state.json"), "{}", oldTS)

		// 2. Exact prefix dirs.
		prefixDirs := []string{
			"release-v11.5.0",
			"rel-v11.5.0",
			"zipcheck-stage",
			"verify-release-v11",
			"verify-v11.5.0",
			"relcheck-tmp",
			"fyr-build-123-1",
		}
		for _, d := range prefixDirs {
			gcTestWriteFile(t, filepath.Join(scratch, d, "artifact.txt"), "data", oldTS)
		}

		// 3. agents/ container.
		gcTestWriteFile(t, filepath.Join(scratch, "agents", "builder-old.md"), "report", oldTS)

		// 4. Legacy scratch files.
		legacyFiles := []string{
			"compact-ledger-oldconv.md",
			"zipcheck-v11.out",
			"verify-darwin-arm64",
			"verify-linux-arm64",
			"relcheck-darwin",
			"plan-old.md",
			"handoff-old.md",
			"adr-001.md",
			"SPEC-old.md",
			"spec-old.md",
			"release-v11.md",
			"change-release-v11.md",
			"verify-v11.md",
			"review-v11.md",
			"triage-todo-1.md",
			"fix.diff",
			"fix.patch",
		}
		for _, f := range legacyFiles {
			gcTestWriteFile(t, filepath.Join(scratch, f), "legacy-content", oldTS)
		}

		// Active compact-ledger MUST NOT be adopted.
		activeLedger := trail.CompactLedgerPath(repo, "active-conv-99")
		gcTestWriteFile(t, activeLedger, "active-ledger", oldTS)

		// Protected files MUST NOT be adopted.
		gcTestWriteFile(t, filepath.Join(scratch, "verify.stamp"), "ok", oldTS)
		gcTestWriteFile(t, filepath.Join(scratch, "search.db"), "db", oldTS)

		// Arbitrary user files/dirs MUST NOT be adopted!
		userItems := []string{
			filepath.Join(scratch, "drawio-research", "notes.md"),
			filepath.Join(scratch, "mock-server", "app.go"),
			filepath.Join(scratch, "release-notes", "draft.txt"),
			filepath.Join(scratch, "fake-gemini", ".gemini", "settings.json"), // missing bin/state.json!
			filepath.Join(scratch, "notes.md"),
			filepath.Join(scratch, "research.txt"),
			filepath.Join(scratch, "todo.md"),
		}
		for _, p := range userItems {
			gcTestWriteFile(t, p, "user-data", oldTS)
		}

		// Eval YYYY-MM-DD-HHMMSS dirs (primary + dev/*).
		evalRunPrimary := filepath.Join(home, harness.StateDir, "eval", "fyr", "2026-12-01-120000")
		evalRunDev := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "eval", "fyr", "2026-12-02-120000")
		evalNonStamp := filepath.Join(home, harness.StateDir, "eval", "fyr", "manual-notes")
		gcTestWriteFile(t, filepath.Join(evalRunPrimary, "row1", "1", "log.txt"), "eval1", oldTS)
		gcTestWriteFile(t, filepath.Join(evalRunDev, "row1", "1", "log.txt"), "eval2", oldTS)
		gcTestWriteFile(t, filepath.Join(evalNonStamp, "keep.txt"), "manual", oldTS)

		// Tmp UID-owned fyr-isolate-bin-*.
		tmpLegacy := filepath.Join(tmpDir, "fyr-isolate-bin-999")
		tmpUser := filepath.Join(tmpDir, "user-bin-999")
		gcTestWriteFile(t, filepath.Join(tmpLegacy, "fyr"), "tmpbin", oldTS)
		gcTestWriteFile(t, filepath.Join(tmpUser, "fyr"), "userbin", oldTS)

		// Dry-run must create zero markers/manifest.
		dryRep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, TmpDir: tmpDir, ActiveConvID: "active-conv-99", DryRun: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		wantDirs := 2 + len(prefixDirs) + 1 + 2 + 1 // 2 sb + 7 prefix + agents + 2 eval + 1 tmp = 13
		if !dryRep.DryRun || dryRep.AdoptedDirs != wantDirs || dryRep.AdoptedFiles != len(legacyFiles) {
			t.Fatalf("dryRep = %+v, want dirs=%d files=%d", dryRep, wantDirs, len(legacyFiles))
		}
		if _, err := os.Lstat(ManifestPath(repo)); !os.IsNotExist(err) {
			t.Fatal("dry-run Adopt created .gc-manifest.json")
		}
		if _, err := os.Lstat(DirMarkerPath(evalRunPrimary)); !os.IsNotExist(err) {
			t.Fatal("dry-run Adopt created .fyr-gc.json")
		}

		// Real Adopt writes markers & manifest.
		rep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, TmpDir: tmpDir, ActiveConvID: "active-conv-99", Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.AdoptedDirs != wantDirs || rep.AdoptedFiles != len(legacyFiles) {
			t.Fatalf("Adopt = %+v, want dirs=%d files=%d", rep, wantDirs, len(legacyFiles))
		}

		// Verify agents marker is ModeChildren 7d, eval/tmp markers are ttl 0, and fyr-build is 1h.
		agMarker, err := ReadDirMarker(filepath.Join(scratch, "agents"))
		gcMust(t, err)
		if agMarker.Mode != ModeChildren || agMarker.TTL != TTLDraft {
			t.Fatalf("agents marker = %+v, want children/7d", agMarker)
		}
		evMarker, err := ReadDirMarker(evalRunDev)
		gcMust(t, err)
		if evMarker.Mode != ModeDir || evMarker.TTL != "0" {
			t.Fatalf("eval marker = %+v, want dir/0", evMarker)
		}
		tmpMarker, err := ReadDirMarker(tmpLegacy)
		gcMust(t, err)
		if tmpMarker.Mode != ModeDir || tmpMarker.TTL != "0" {
			t.Fatalf("tmp marker = %+v, want dir/0", tmpMarker)
		}
		buildMarker, err := ReadDirMarker(filepath.Join(scratch, "fyr-build-123-1"))
		gcMust(t, err)
		if buildMarker.TTL != TTLPrepareSelf {
			t.Fatalf("fyr-build marker TTL = %q, want %q", buildMarker.TTL, TTLPrepareSelf)
		}

		// Verify user dirs/files, active ledger, evalNonStamp, tmpUser have NO markers and are NOT in manifest.
		m, found, err := ReadManifest(repo)
		gcMust(t, err)
		if !found || len(m.Entries) != len(legacyFiles) {
			t.Fatalf("manifest entries = %d, want %d", len(m.Entries), len(legacyFiles))
		}
		if _, ok := m.Entries[filepath.Base(activeLedger)]; ok {
			t.Fatal("active compact-ledger was adopted into manifest")
		}
		for _, forbidden := range []string{
			filepath.Join(scratch, "drawio-research"),
			filepath.Join(scratch, "mock-server"),
			filepath.Join(scratch, "release-notes"),
			filepath.Join(scratch, "fake-gemini"),
			evalNonStamp,
			tmpUser,
		} {
			if _, err := os.Lstat(DirMarkerPath(forbidden)); !os.IsNotExist(err) {
				t.Fatalf("forbidden dir %s was adopted", forbidden)
			}
		}
		for _, forbiddenFile := range []string{"notes.md", "research.txt", "todo.md", "verify.stamp", "search.db"} {
			if _, ok := m.Entries[forbiddenFile]; ok {
				t.Fatalf("forbidden file %s was adopted", forbiddenFile)
			}
		}

		// Second Adopt is idempotent (0 newly adopted).
		rep2, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, TmpDir: tmpDir, ActiveConvID: "active-conv-99", Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep2.AdoptedDirs != 0 || rep2.AdoptedFiles != 0 {
			t.Fatalf("second Adopt = %+v, want 0 adopted", rep2)
		}

		// Check FormatAdopt output.
		txt := FormatAdopt(rep)
		if !strings.Contains(txt, "gc adopt: done") || !strings.Contains(txt, "eval") {
			t.Fatalf("FormatAdopt unexpected:\n%s", txt)
		}
	})

	t.Run("must-fail guards: pinned, symlinks, release.lock, invalid scope", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")

		// Unknown scope or db scope refused.
		if _, err := Adopt(context.Background(), AdoptOptions{Home: home, Scopes: []string{ScopeDB}}); err == nil {
			t.Fatal("Adopt(scope=db) succeeded, want error")
		}

		// Pinned legacy dir/file skipped.
		pinDir := filepath.Join(scratch, "release-v9.9.9")
		gcTestWriteFile(t, filepath.Join(pinDir, "a.txt"), "x", oldTS)
		gcMust(t, PinPath(pinDir))

		pinFile := filepath.Join(scratch, "plan-pinned.md")
		gcTestWriteFile(t, pinFile, "x", oldTS)
		gcMust(t, PinPath(pinFile))

		// Symlinked target skipped.
		outside := t.TempDir()
		gcTestWriteFile(t, filepath.Join(outside, "secret.md"), "s", oldTS)
		if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(scratch, "plan-sym.md")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		rep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.AdoptedDirs != 0 || rep.AdoptedFiles != 0 {
			t.Fatalf("pinned/symlink items were adopted: %+v", rep)
		}

		// Active release.lock skips project adoption.
		gcTestWriteFile(t, filepath.Join(scratch, "plan-unlocked.md"), "u", oldTS)
		gcTestWriteFile(t, filepath.Join(scratch, "release.lock"), "busy", now.Add(-5*time.Minute))
		repLock, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if !repLock.ProjectSkipped || repLock.AdoptedFiles != 0 {
			t.Fatalf("Adopt with active release.lock = %+v, want ProjectSkipped=true", repLock)
		}

		// Preserving legacy mtime during Adopt allows immediate sweep without waiting 24h.
		gcMust(t, os.Remove(filepath.Join(scratch, "release.lock")))
		legacyRel := filepath.Join(scratch, "release-v10.0.0")
		gcTestWriteFile(t, filepath.Join(legacyRel, "bundle.tar"), "legacy-bytes", oldTS)
		gcMust(t, os.Chtimes(legacyRel, oldTS, oldTS))
		repOld, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if repOld.AdoptedDirs != 1 || repOld.AdoptedFiles != 1 {
			t.Fatalf("Adopt legacy = %+v", repOld)
		}
		sweepRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if sweepRep.DeletedDirs != 1 || sweepRep.DeletedFiles != 1 {
			t.Fatalf("Run immediately after Adopt = %+v, want 1 dir + 1 file deleted", sweepRep)
		}
	})
}

func TestGCAdoptSecurityRegressions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-14 * 24 * time.Hour)

	t.Run("H1: crafted .gemini plus symlinked .local/.config is never classified as legacy scratch install", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		outsideHome := t.TempDir()
		gcTestWriteFile(t, filepath.Join(outsideHome, "bin", "fyr"), "real-bin", oldTS)
		gcTestWriteFile(t, filepath.Join(outsideHome, "fyr", "state.json"), "{}", oldTS)

		crafted := filepath.Join(repo, ".agents", "scratch", "crafted-home")
		gcTestWriteFile(t, filepath.Join(crafted, ".gemini", "settings.json"), "{}", oldTS)
		if err := os.Symlink(outsideHome, filepath.Join(crafted, ".local")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		gcMust(t, os.Symlink(outsideHome, filepath.Join(crafted, ".config")))

		rep, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if rep.AdoptedDirs != 0 {
			t.Fatalf("crafted symlinked scratch dir was falsely adopted: %+v", rep)
		}
		if _, statErr := os.Lstat(DirMarkerPath(crafted)); !os.IsNotExist(statErr) {
			t.Fatal("crafted dir received .fyr-gc.json")
		}
	})

	t.Run("M2 and M5: auto.lock held, live descendant PID, flush failure rollback, MaxMtime error, symlinked scratch", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")

		// auto.lock held blocks non-dry-run Adopt with ErrLockHeld.
		autoDir := filepath.Join(home, harness.StateDir, "auto")
		gcMust(t, os.MkdirAll(autoDir, 0o700))
		af, err := os.OpenFile(filepath.Join(autoDir, "auto.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		gcMust(t, err)
		gcMust(t, syscall.Flock(int(af.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
		if _, err := Adopt(context.Background(), AdoptOptions{Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}}); !errors.Is(err, ErrLockHeld) {
			t.Fatalf("Adopt while auto.lock held err = %v, want ErrLockHeld", err)
		}
		_ = syscall.Flock(int(af.Fd()), syscall.LOCK_UN)
		_ = af.Close()

		// Live descendant PID inside legacy release dir, eval run, and tmp dir skips adoption.
		liveRel := filepath.Join(scratch, "release-v12.0.0")
		gcTestMkDirAge(t, filepath.Join(liveRel, "sub"), oldTS)
		gcTestWriteDirMarker(t, filepath.Join(liveRel, "sub"), DirMarker{
			Version: 1, Mode: ModeDir, Producer: "sub", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid(),
		}, oldTS)
		evalRun := filepath.Join(home, harness.StateDir, "eval", "fyr", "2026-12-01-120000")
		gcTestMkDirAge(t, filepath.Join(evalRun, "r1"), oldTS)
		gcTestWriteDirMarker(t, filepath.Join(evalRun, "r1"), DirMarker{
			Version: 1, Mode: ModeDir, Producer: "sub", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid(),
		}, oldTS)
		tmpDir := t.TempDir()
		tmpEntry := filepath.Join(tmpDir, "fyr-isolate-bin-live")
		gcTestMkDirAge(t, filepath.Join(tmpEntry, "sub"), oldTS)
		gcTestWriteDirMarker(t, filepath.Join(tmpEntry, "sub"), DirMarker{
			Version: 1, Mode: ModeDir, Producer: "sub", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid(),
		}, oldTS)

		repLive, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repo, TmpDir: tmpDir, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if repLive.AdoptedDirs != 0 || repLive.Skipped < 3 {
			t.Fatalf("live descendant PID dirs were adopted: %+v", repLive)
		}

		// Manifest flush failure (symlinked .gc-manifest.lock) must NOT report AdoptedFiles > 0!
		repoFlush := t.TempDir()
		gcTestWriteFile(t, filepath.Join(repoFlush, ".agents", "scratch", "plan-fail.md"), "abc", oldTS)
		outside := t.TempDir()
		gcTestWriteFile(t, filepath.Join(outside, "lock"), "", oldTS)
		gcMust(t, os.Symlink(filepath.Join(outside, "lock"), ManifestLockPath(repoFlush)))
		repFlush, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: repoFlush, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(repFlush.Errors) == 0 || repFlush.AdoptedFiles != 0 || repFlush.AdoptedBytes != 0 || len(repFlush.Items) != 0 {
			t.Fatalf("manifest flush failure falsely reported adopted files: %+v", repFlush)
		}

		// MaxMtimeRecursive failure on unreadable subdir (non-root) must fail closed (no marker written).
		if os.Geteuid() != 0 {
			repoMtime := t.TempDir()
			relUnreadable := filepath.Join(repoMtime, ".agents", "scratch", "release-v13.0.0")
			sub := filepath.Join(relUnreadable, "locked-sub")
			gcTestWriteFile(t, filepath.Join(sub, "f.txt"), "x", oldTS)
			gcMust(t, os.Chmod(sub, 0o000))
			defer func() { _ = os.Chmod(sub, 0o700) }()
			repMtime, err := Adopt(context.Background(), AdoptOptions{
				Home: home, RepoRoot: repoMtime, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
			})
			gcMust(t, err)
			if len(repMtime.Errors) == 0 || repMtime.AdoptedDirs != 0 {
				t.Fatalf("MaxMtimeRecursive error did not fail closed: %+v", repMtime)
			}
			if _, statErr := os.Lstat(DirMarkerPath(relUnreadable)); !os.IsNotExist(statErr) {
				t.Fatal("marker written despite MaxMtimeRecursive failure")
			}

			// Direct gcAdoptDirWithMarker check ensures MaxMtimeRecursive error path itself fails closed.
			stDirect := &gcAdoptState{opts: AdoptOptions{Home: home, RepoRoot: repoMtime}, now: now}
			gcAdoptDirWithMarker(stDirect, ScopeProject, relUnreadable, ModeDir, "adopt-release", TTLRelease, false)
			if len(stDirect.rep.Errors) == 0 || stDirect.rep.AdoptedDirs != 0 {
				t.Fatalf("gcAdoptDirWithMarker swallowed MaxMtime error: %+v", stDirect.rep)
			}
			if _, statErr := os.Lstat(DirMarkerPath(relUnreadable)); !os.IsNotExist(statErr) {
				t.Fatal("gcAdoptDirWithMarker wrote marker despite MaxMtime failure")
			}
		}

		// Symlinked .agents/scratch must record error and ProjectSkipped=false (M5).
		symRepo := t.TempDir()
		gcMust(t, os.MkdirAll(filepath.Join(symRepo, ".agents"), 0o700))
		gcMust(t, os.Symlink(outside, filepath.Join(symRepo, ".agents", "scratch")))
		repSym, err := Adopt(context.Background(), AdoptOptions{
			Home: home, RepoRoot: symRepo, Scopes: []string{ScopeProject}, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		if len(repSym.Errors) == 0 || repSym.ProjectSkipped {
			t.Fatalf("symlinked scratch Adopt = %+v, want Errors>0 ProjectSkipped=false", repSym)
		}
	})
}

func TestGCSetAdoptedMtimeSymlinkRefused(t *testing.T) {
	t.Parallel()
	origTS := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	wantTS := time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC)

	t.Run("happy path sets marker and directory mtime via verified fds", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "release-v1")
		gcTestWriteFile(t, DirMarkerPath(dir), `{"version":1}`, origTS)
		gcMust(t, os.Chtimes(dir, origTS, origTS))
		gcMust(t, gcSetAdoptedMtime(dir, wantTS))
		for _, p := range []string{DirMarkerPath(dir), dir} {
			fi, err := os.Lstat(p)
			gcMust(t, err)
			if !fi.ModTime().UTC().Equal(wantTS) {
				t.Fatalf("mtime(%s) = %v, want %v", p, fi.ModTime().UTC(), wantTS)
			}
		}
	})

	t.Run("refuses symlinked directory without modifying target", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		realDir := filepath.Join(base, "real")
		gcTestWriteFile(t, DirMarkerPath(realDir), `{"version":1}`, origTS)
		gcMust(t, os.Chtimes(realDir, origTS, origTS))
		linkDir := filepath.Join(base, "link")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := gcSetAdoptedMtime(linkDir, wantTS); err == nil {
			t.Fatal("gcSetAdoptedMtime(symlink dir) succeeded, want error")
		}
		for _, p := range []string{DirMarkerPath(realDir), realDir} {
			fi, err := os.Lstat(p)
			gcMust(t, err)
			if !fi.ModTime().UTC().Equal(origTS) {
				t.Fatalf("symlink target %s mtime mutated to %v, want %v", p, fi.ModTime().UTC(), origTS)
			}
		}
	})

	t.Run("refuses external and intra-root symlinked marker and fifo", func(t *testing.T) {
		t.Parallel()
		outside := filepath.Join(t.TempDir(), "secret.txt")
		gcTestWriteFile(t, outside, "secret", origTS)
		dirExt := filepath.Join(t.TempDir(), "ext")
		gcMust(t, os.MkdirAll(dirExt, 0o700))
		if err := os.Symlink(outside, DirMarkerPath(dirExt)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := gcSetAdoptedMtime(dirExt, wantTS); err == nil {
			t.Fatal("gcSetAdoptedMtime(external symlink marker) succeeded, want error")
		}
		fi, err := os.Lstat(outside)
		gcMust(t, err)
		if !fi.ModTime().UTC().Equal(origTS) {
			t.Fatalf("external target mtime changed: %v, want %v", fi.ModTime().UTC(), origTS)
		}

		dirIntra := filepath.Join(t.TempDir(), "intra")
		sibling := filepath.Join(dirIntra, "sibling.txt")
		gcTestWriteFile(t, sibling, "keep", origTS)
		gcMust(t, os.Symlink("sibling.txt", DirMarkerPath(dirIntra)))
		if err := gcSetAdoptedMtime(dirIntra, wantTS); err == nil {
			t.Fatal("gcSetAdoptedMtime(intra-root symlink marker) succeeded, want error")
		}
		fi, err = os.Lstat(sibling)
		gcMust(t, err)
		if !fi.ModTime().UTC().Equal(origTS) {
			t.Fatalf("intra-root target mtime changed: %v, want %v", fi.ModTime().UTC(), origTS)
		}

		dirFifo := filepath.Join(t.TempDir(), "fifo-dir")
		gcMust(t, os.MkdirAll(dirFifo, 0o700))
		if err := syscall.Mkfifo(DirMarkerPath(dirFifo), 0o600); err == nil {
			if err := gcSetAdoptedMtime(dirFifo, wantTS); err == nil {
				t.Fatal("gcSetAdoptedMtime(fifo marker) succeeded, want error")
			}
		}
	})
}
