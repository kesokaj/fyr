package gc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestGCLabelDirMarker(t *testing.T) {
	t.Parallel()

	t.Run("roundtrip dir children strip and mode 0600", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []DirMarker{
			{Version: 1, Mode: ModeDir, Producer: "eval-run", CreatedAt: "2026-12-15T12:00:00Z", TTL: TTLEval, OwnerPID: 0},
			{Version: 1, Mode: ModeChildren, Producer: "agents", CreatedAt: "2026-12-15T12:00:00Z", TTL: TTLDraft, OwnerPID: 1234},
			{Version: 1, Mode: ModeStrip, Producer: "eval-trial", CreatedAt: "2026-12-15T12:00:00Z", TTL: TTLEval, StripPaths: []string{"home/.cache", "app/.git"}},
		} {
			dir := t.TempDir()
			if err := WriteDirMarker(dir, tc); err != nil {
				t.Fatalf("WriteDirMarker(%s): %v", tc.Mode, err)
			}
			info, err := os.Lstat(DirMarkerPath(dir))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("marker stat/perm = (%v, %v)", info, err)
			}
			got, err := ReadDirMarker(dir)
			if err != nil {
				t.Fatalf("ReadDirMarker(%s): %v", tc.Mode, err)
			}
			if got.Mode != tc.Mode || got.Producer != tc.Producer || got.TTL != tc.TTL || got.OwnerPID != tc.OwnerPID || len(got.StripPaths) != len(tc.StripPaths) {
				t.Fatalf("ReadDirMarker = %+v, want %+v", got, tc)
			}
		}
	})

	t.Run("rejects invalid and symlink markers", func(t *testing.T) {
		t.Parallel()
		badBodies := []struct {
			name string
			body string
		}{
			{"wrong version", `{"version":2,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`},
			{"bad mode", `{"version":1,"mode":"bogus","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`},
			{"empty producer", `{"version":1,"mode":"dir","producer":"","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`},
			{"bad created_at", `{"version":1,"mode":"dir","producer":"x","created_at":"yesterday","ttl":"1h"}`},
			{"bad ttl", `{"version":1,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"-1h"}`},
			{"negative pid", `{"version":1,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","owner_pid":-5}`},
			{"strip without paths", `{"version":1,"mode":"strip","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`},
			{"strip traversal", `{"version":1,"mode":"strip","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","strip_paths":["../etc"]}`},
			{"strip absolute", `{"version":1,"mode":"strip","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","strip_paths":["/tmp/x"]}`},
			{"strip keep file", `{"version":1,"mode":"strip","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","strip_paths":[".fyr-keep"]}`},
			{"strip keep suffix", `{"version":1,"mode":"strip","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","strip_paths":["sub/data.txt.fyr-keep"]}`},
			{"strip marker file", `{"version":1,"mode":"strip","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","strip_paths":["sub/.fyr-gc.json"]}`},
			{"unknown key", `{"version":1,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","extra":1}`},
			{"duplicate key", `{"version":1,"mode":"dir","mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`},
			{"null strip_paths", `{"version":1,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h","strip_paths":null}`},
			{"trailing token", `{"version":1,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}{}`},
			{"oversized", `{"version":1,"mode":"dir","producer":"` + strings.Repeat("a", 9000) + `","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`},
		}
		for _, tc := range badBodies {
			dir := t.TempDir()
			if err := os.WriteFile(DirMarkerPath(dir), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadDirMarker(dir); err == nil {
				t.Errorf("%s: ReadDirMarker succeeded, want error", tc.name)
			}
		}

		// Symlinked dir and symlinked marker file.
		parent := t.TempDir()
		realDir := filepath.Join(parent, "real")
		linkDir := filepath.Join(parent, "link")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := WriteDirMarker(linkDir, DirMarker{Mode: ModeDir, Producer: "x", TTL: "1h"}); err == nil {
			t.Error("WriteDirMarker(symlink dir) succeeded")
		}
		targetMarker := filepath.Join(parent, "m.json")
		if err := os.WriteFile(targetMarker, []byte(`{"version":1,"mode":"dir","producer":"x","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetMarker, DirMarkerPath(realDir)); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDirMarker(realDir); err == nil {
			t.Error("ReadDirMarker(symlink marker) succeeded")
		}
		if err := WriteDirMarker(realDir, DirMarker{Mode: ModeDir, Producer: "x", TTL: "1h"}); err == nil {
			t.Error("WriteDirMarker(over symlink marker) succeeded")
		}
	})
}

func TestGCLabelManifest(t *testing.T) {
	t.Parallel()

	t.Run("mark read remove and concurrent safety", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		if _, found, err := ReadManifest(repo); err != nil || found {
			t.Fatalf("ReadManifest(missing) = (%v, %v)", found, err)
		}
		scratch := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}
		f1 := filepath.Join(scratch, "plan-auto-gc.md")
		if err := os.WriteFile(f1, []byte("hi"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := MarkFile(repo, f1, ManifestEntry{Producer: "record-get", TTL: TTLDraft}); err != nil {
			t.Fatalf("MarkFile(abs): %v", err)
		}

		// Concurrent marks must not drop entries.
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				name := filepath.Join("sub", "draft-"+string(rune('a'+idx))+".md")
				_ = MarkFile(repo, name, ManifestEntry{Producer: "test", TTL: TTLDraft, ConvID: "conv-1"})
			}(i)
		}
		wg.Wait()

		m, found, err := ReadManifest(repo)
		if err != nil || !found {
			t.Fatalf("ReadManifest = (%v, %v)", found, err)
		}
		if len(m.Entries) != 9 {
			t.Fatalf("got %d manifest entries, want 9: %+v", len(m.Entries), m.Entries)
		}
		info, err := os.Lstat(ManifestPath(repo))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("manifest perm = (%v, %v)", info, err)
		}
		if err := RemoveManifestEntry(repo, "plan-auto-gc.md"); err != nil {
			t.Fatalf("RemoveManifestEntry: %v", err)
		}
		m, _, err = ReadManifest(repo)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.Entries["plan-auto-gc.md"]; ok {
			t.Fatal("plan-auto-gc.md still present after RemoveManifestEntry")
		}
	})

	t.Run("refuses protected files, outside paths, symlinks, and oversize", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		scratch := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, protected := range []string{"verify.stamp", ".gitkeep", "search.db", "release.lock", "no-gc"} {
			if err := MarkFile(repo, protected, ManifestEntry{Producer: "test", TTL: "1h"}); err == nil {
				t.Errorf("MarkFile(%q) succeeded, want protected refusal", protected)
			}
		}
		if err := MarkFile(repo, filepath.Join(repo, "outside.md"), ManifestEntry{Producer: "test", TTL: "1h"}); err == nil {
			t.Error("MarkFile(outside scratch) succeeded")
		}
		if err := MarkFile(repo, "../escape.md", ManifestEntry{Producer: "test", TTL: "1h"}); err == nil {
			t.Error("MarkFile(../escape.md) succeeded")
		}
		target := filepath.Join(repo, "real.md")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(scratch, "link.md")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := MarkFile(repo, "link.md", ManifestEntry{Producer: "test", TTL: "1h"}); err == nil {
			t.Error("MarkFile(symlink target) succeeded")
		}

		// Oversized manifest > 256 KiB.
		if err := os.WriteFile(ManifestPath(repo), []byte(`{"version":1,"entries":{"big.md":{"producer":"`+strings.Repeat("x", 270000)+`","created_at":"2026-12-15T12:00:00Z","ttl":"1h"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadManifest(repo); err == nil {
			t.Error("ReadManifest(>256KiB) succeeded, want error")
		}

		// Symlinked repoRoot refused by MarkFile (without mutating target) and ReadManifest.
		freshTarget := t.TempDir()
		linkRepo := filepath.Join(t.TempDir(), "repo-link")
		if err := os.Symlink(freshTarget, linkRepo); err == nil {
			if err := MarkFile(linkRepo, "x.md", ManifestEntry{Producer: "test", TTL: "1h"}); err == nil {
				t.Error("MarkFile(symlink repoRoot) succeeded")
			}
			if _, err := os.Lstat(filepath.Join(freshTarget, ".agents")); !os.IsNotExist(err) {
				t.Errorf("MarkFile(symlink repoRoot) created .agents in symlink target: %v", err)
			}
			if _, _, err := ReadManifest(linkRepo); err == nil {
				t.Error("ReadManifest(symlink repoRoot) succeeded")
			}
		}
	})
}

func TestGCLabelEnsureAgentsMarker(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := EnsureAgentsDirMarker(repo); err != nil {
		t.Fatalf("EnsureAgentsDirMarker: %v", err)
	}
	agentsDir := filepath.Join(repo, ".agents", "scratch", "agents")
	m, err := ReadDirMarker(agentsDir)
	if err != nil {
		t.Fatalf("ReadDirMarker(agents): %v", err)
	}
	if m.Mode != ModeChildren || m.TTL != TTLDraft {
		t.Fatalf("agents marker = %+v, want mode=children ttl=7d", m)
	}

	// Idempotent: existing marker with fixed past timestamp is preserved.
	const pastStamp = "2025-01-01T00:00:00Z"
	repoKeep := t.TempDir()
	agentsKeep := filepath.Join(repoKeep, ".agents", "scratch", "agents")
	if err := os.MkdirAll(agentsKeep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteDirMarker(agentsKeep, DirMarker{
		Version: MarkerVersion, Mode: ModeChildren, Producer: "agents", CreatedAt: pastStamp, TTL: TTLDraft,
	}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgentsDirMarker(repoKeep); err != nil {
		t.Fatal(err)
	}
	m2, err := ReadDirMarker(agentsKeep)
	if err != nil || m2.CreatedAt != pastStamp {
		t.Fatalf("EnsureAgentsDirMarker overwrote existing marker: %q vs %q (%v)", m2.CreatedAt, pastStamp, err)
	}

	// Wrong mode (mode: "dir") must fail.
	repoWrong := t.TempDir()
	agentsWrong := filepath.Join(repoWrong, ".agents", "scratch", "agents")
	if err := os.MkdirAll(agentsWrong, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteDirMarker(agentsWrong, DirMarker{
		Version: MarkerVersion, Mode: ModeDir, Producer: "agents", CreatedAt: pastStamp, TTL: TTLDraft,
	}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgentsDirMarker(repoWrong); err == nil {
		t.Error("EnsureAgentsDirMarker(mode=dir) succeeded, want error")
	}

	// Symlinked .agents/scratch and symlinked repoRoot refused.
	repo2 := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo2, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo2, ".agents", "scratch")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := EnsureAgentsDirMarker(repo2); err == nil {
		t.Error("EnsureAgentsDirMarker(symlink scratch) succeeded")
	}
	linkRepo := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(t.TempDir(), linkRepo); err == nil {
		if err := EnsureAgentsDirMarker(linkRepo); err == nil {
			t.Error("EnsureAgentsDirMarker(symlink repoRoot) succeeded")
		}
	}
}

func TestGCPinPathAndIsPinned(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	scratch := filepath.Join(repo, ".agents", "scratch")
	subDir := filepath.Join(scratch, "mybox")
	subFile := filepath.Join(subDir, "nested.txt")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsPinned(subDir) || IsPinned(subFile) {
		t.Fatal("IsPinned = true before PinPath")
	}
	if err := PinPath(subDir); err != nil {
		t.Fatalf("PinPath(dir): %v", err)
	}
	if !IsPinned(subDir) || !IsPinned(subFile) {
		t.Fatal("IsPinned = false after PinPath(dir)")
	}

	plainFile := filepath.Join(scratch, "keepme.md")
	otherFile := filepath.Join(scratch, "unpinned.md")
	for _, f := range []string{plainFile, otherFile} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := PinPath(plainFile); err != nil {
		t.Fatalf("PinPath(file): %v", err)
	}
	if !IsPinned(plainFile) {
		t.Fatal("IsPinned(pinned file) = false")
	}
	if IsPinned(otherFile) {
		t.Fatal("IsPinned(unpinned file) = true")
	}

	// Manifest keep: true pins file.
	keepManifestFile := filepath.Join(scratch, "manifest-keep.md")
	if err := os.WriteFile(keepManifestFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MarkFile(repo, keepManifestFile, ManifestEntry{Producer: "test", TTL: "0s", Keep: true}); err != nil {
		t.Fatal(err)
	}
	if !IsPinned(keepManifestFile) {
		t.Fatal("IsPinned(manifest keep:true) = false")
	}

	// Must-fail PinPath cases.
	if err := PinPath(filepath.Join(scratch, "missing")); err == nil {
		t.Error("PinPath(missing) succeeded")
	}
	link := filepath.Join(scratch, "link-pin")
	if err := os.Symlink(plainFile, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := PinPath(link); err == nil {
		t.Error("PinPath(symlink) succeeded")
	}
	fifo := filepath.Join(scratch, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	if err := PinPath(fifo); err == nil {
		t.Error("PinPath(fifo) succeeded")
	}

	// Pinning <home>/<StateDir>/dev/fyr-eval pins nested runs under .config/fyr/eval/fyr/<run>.
	evalHome := t.TempDir()
	devEval := filepath.Join(evalHome, harness.StateDir, "dev", "fyr-eval")
	nestedRun := filepath.Join(devEval, harness.StateDir, "eval", "fyr", "run-1")
	nestedFile := filepath.Join(nestedRun, "artifact.txt")
	if err := os.MkdirAll(nestedRun, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsPinned(nestedRun) || IsPinned(nestedFile) {
		t.Fatal("IsPinned = true for unpinned nested eval run")
	}
	if err := PinPath(devEval); err != nil {
		t.Fatalf("PinPath(dev/fyr-eval): %v", err)
	}
	if !IsPinned(nestedRun) || !IsPinned(nestedFile) {
		t.Error("IsPinned = false for nested run under pinned dev/fyr-eval")
	}

	// Unreadable path and walk-cap overflow both fail closed (true).
	if os.Geteuid() != 0 {
		locked := filepath.Join(t.TempDir(), "locked")
		if err := os.MkdirAll(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(locked, 0o700) }()
		if !IsPinned(filepath.Join(locked, "child")) {
			t.Error("IsPinned(unreadable dir child) = false, want fail-closed true")
		}
	}
	// Non-directory parent causes non-ErrNotExist Lstat error (ENOTDIR) -> fail closed.
	if !IsPinned(filepath.Join(plainFile, "child")) {
		t.Error("IsPinned(ENOTDIR) = false, want fail-closed true")
	}
	deep := t.TempDir()
	for i := 0; i < 70; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if !IsPinned(filepath.Join(deep, "leaf.txt")) {
		t.Error("IsPinned(overflow > gcMaxPinWalk) = false, want fail-closed true")
	}
}

func TestGCProtectedAllowlists(t *testing.T) {
	t.Parallel()

	scratchProtected := []string{
		".gitkeep", "search.db", "search.db-wal", "search.db-shm",
		"verify.stamp", "intent.stamp", "intent-check.stamp",
		"no-hooks", "no-gc", "coordinator-only",
		"release.lock", "preflight.lock", "verify.lock",
		".gc-manifest.json", ".gc-manifest.lock", ".fyr-gc.json", ".fyr-keep",
		"foo.md.fyr-keep",
	}
	for _, base := range scratchProtected {
		if !IsProtectedScratchBase(base) {
			t.Errorf("IsProtectedScratchBase(%q) = false, want true", base)
		}
	}
	for _, ok := range []string{"plan.md", "compact-ledger-abc.md", "release-v11", "agents"} {
		if IsProtectedScratchBase(ok) {
			t.Errorf("IsProtectedScratchBase(%q) = true, want false", ok)
		}
	}

	configProtected := []string{
		"brain.db", "brain.db-wal", "brain.db-shm",
		"metrics.db", "metrics.db-wal",
		"search.db", "search.db-shm",
		"auto", "auto.json", "retention", "retention.json",
		"continuation", "continuation.json", "gc",
		"gc.json", "models-policy.json", "models-overrides.json", "state.json",
		"no-hooks", "no-gc", "coordinator-only",
		".fyr-keep", "foo.json.fyr-keep",
	}
	for _, base := range configProtected {
		if !IsProtectedConfigEntry(base) {
			t.Errorf("IsProtectedConfigEntry(%q) = false, want true", base)
		}
	}
	for _, ok := range []string{"eval", "dev", "tmp-dir"} {
		if IsProtectedConfigEntry(ok) {
			t.Errorf("IsProtectedConfigEntry(%q) = true, want false", ok)
		}
	}
}

func TestGCMarkFilePreserveKeepAndPinnedAbsError(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	scratch := filepath.Join(repo, ".agents", "scratch")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(scratch, "draft-keep.md")
	f2 := filepath.Join(scratch, "draft-fresh.md")
	for _, p := range []string{f1, f2} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := MarkFile(repo, f1, ManifestEntry{Producer: "first", TTL: "1d", Keep: true}); err != nil {
		t.Fatal(err)
	}
	if err := MarkFilePreserveKeep(repo, f1, ManifestEntry{Producer: "second", TTL: "7d", Keep: false}); err != nil {
		t.Fatal(err)
	}
	if err := MarkFilePreserveKeep(repo, f2, ManifestEntry{Producer: "fresh", TTL: "7d", Keep: false}); err != nil {
		t.Fatal(err)
	}
	m, found, err := ReadManifest(repo)
	if err != nil || !found {
		t.Fatalf("ReadManifest = (%v, %v)", found, err)
	}
	if got := m.Entries["draft-keep.md"]; !got.Keep || got.Producer != "second" || got.TTL != "7d" {
		t.Fatalf("MarkFilePreserveKeep did not preserve Keep=true: %+v", got)
	}
	if got := m.Entries["draft-fresh.md"]; got.Keep || got.Producer != "fresh" {
		t.Fatalf("MarkFilePreserveKeep on fresh entry = %+v, want Keep=false", got)
	}

	// MarkFile without preserveKeep overwrites Keep=true with Keep=false.
	if err := MarkFile(repo, f1, ManifestEntry{Producer: "reset", TTL: "1d", Keep: false}); err != nil {
		t.Fatal(err)
	}
	m, _, err = ReadManifest(repo)
	if err != nil {
		t.Fatal(err)
	}
	if m.Entries["draft-keep.md"].Keep {
		t.Fatalf("MarkFile did not clear Keep: %+v", m.Entries["draft-keep.md"])
	}

	// gcPinnedInScratchManifestWith must fail closed (true) on filepath.Abs error.
	if !gcPinnedInScratchManifestWith("relative/path.md", func(string) (string, error) {
		return "", errors.New("getwd failed")
	}) {
		t.Fatal("gcPinnedInScratchManifestWith(abs error) = false, want fail-closed true")
	}
}

func TestProtectedScratchBase(t *testing.T) {
	t.Parallel()
	protected := []string{
		"index.lock",
		"index-hook.stamp",
		"search.db",
		"search.db-wal",
		"search.db-shm",
		"verify.stamp",
		"intent.stamp",
		"intent-check.stamp",
		"no-hooks",
		"no-gc",
		"release.lock",
		"verify.lock",
		ManifestFile,
		ManifestLockFile,
		DirMarkerFile,
		KeepFile,
		"artifact.fyr-keep",
	}
	for _, name := range protected {
		if !IsProtectedScratchBase(name) {
			t.Errorf("IsProtectedScratchBase(%q) = false, want true", name)
		}
	}
	unprotected := []string{
		"plan-draft.md",
		"index.lock.bak",
		"index-hook.stamp.tmp",
		"random.log",
	}
	for _, name := range unprotected {
		if IsProtectedScratchBase(name) {
			t.Errorf("IsProtectedScratchBase(%q) = true, want false", name)
		}
	}
}
