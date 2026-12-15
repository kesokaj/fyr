package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/gc"
)

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func mustWriteFile(t *testing.T, p, body string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustSymlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
}

func mustExistAll(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("expected path missing %s: %v", p, err)
		}
	}
}

func mustMissingAll(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("expected path absent %s: %v", p, err)
		}
	}
}

func readMarkerFile(t *testing.T, path string) gc.DirMarker {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var m gc.DirMarker
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return m
}

func buildTrialFixture(t *testing.T, trialDir string, pid int, outsideSkills string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(trialDir, "out.txt"), "session stdout\n")
	mustWriteFile(t, filepath.Join(trialDir, "err.txt"), "session stderr\n")
	mustWriteFile(t, filepath.Join(trialDir, "check.log"), "check failed\n")
	mustWriteFile(t, filepath.Join(trialDir, "install.log"), "installed\n")
	mustWriteFile(t, filepath.Join(trialDir, "setup.log"), "setup\n")
	mustWriteFile(t, filepath.Join(trialDir, "home", ".gemini", "antigravity-cli", "conversations", "main.db"), "conv-db")
	mustWriteFile(t, filepath.Join(trialDir, "home", ".cache", "go-build", "00", "obj"), strings.Repeat("c", 64))
	mustWriteFile(t, filepath.Join(trialDir, "home", ".local", "bin", "fyr"), strings.Repeat("b", 128))
	mustWriteFile(t, filepath.Join(trialDir, "app", ".git", "objects", "pack"), strings.Repeat("g", 96))
	mustWriteFile(t, filepath.Join(trialDir, "app", "README.md"), "repo file\n")
	mustWriteFile(t, filepath.Join(trialDir, "tmp", "scratch.txt"), strings.Repeat("t", 32))
	if outsideSkills != "" {
		mustSymlinkOrSkip(t, outsideSkills, filepath.Join(trialDir, "app", ".agents", "skills"))
	}
	err := gc.WriteDirMarker(trialDir, gc.DirMarker{
		Version:    gc.MarkerVersion,
		Mode:       gc.ModeDir,
		Producer:   "eval-trial",
		TTL:        gc.TTLEval,
		OwnerPID:   pid,
		StripPaths: []string{"home/.cache", "home/.local/bin/fyr", "app/.git", "tmp"},
	})
	if err != nil {
		t.Fatalf("WriteDirMarker(%s): %v", trialDir, err)
	}
}

func TestEvalRunAndTrialMarkerStamping(t *testing.T) {
	t.Run("stamps owner_pid while running and clears to 0 on completion", func(t *testing.T) {
		r := newRig(t)
		check := `cp ../.fyr-gc.json "$SB/during-trial.json" && cp ../../../.fyr-gc.json "$SB/during-run.json"`
		x := one(t, r.run(named("ok", "p", check)))
		wantVerdict(t, x, StatusPass)

		wantPID := os.Getpid()
		wantStrip := []string{"home/.cache", "home/.local/bin/fyr", "app/.git", "tmp"}

		duringTrial := readMarkerFile(t, filepath.Join(x.Dir, "home", "during-trial.json"))
		if duringTrial.Version != gc.MarkerVersion || duringTrial.Mode != gc.ModeDir ||
			duringTrial.Producer != "eval-trial" || duringTrial.TTL != gc.TTLEval ||
			duringTrial.OwnerPID != wantPID || !slices.Equal(duringTrial.StripPaths, wantStrip) {
			t.Fatalf("during-trial marker = %+v, want pid=%d strip=%v", duringTrial, wantPID, wantStrip)
		}

		duringRun := readMarkerFile(t, filepath.Join(x.Dir, "home", "during-run.json"))
		if duringRun.Version != gc.MarkerVersion || duringRun.Mode != gc.ModeDir ||
			duringRun.Producer != "eval-run" || duringRun.TTL != gc.TTLEval ||
			duringRun.OwnerPID != wantPID {
			t.Fatalf("during-run marker = %+v, want pid=%d", duringRun, wantPID)
		}

		afterTrial, err := gc.ReadDirMarker(x.Dir)
		if err != nil {
			t.Fatalf("ReadDirMarker(trial): %v", err)
		}
		if afterTrial.OwnerPID != 0 || afterTrial.Producer != "eval-trial" || !slices.Equal(afterTrial.StripPaths, wantStrip) {
			t.Fatalf("after-trial marker = %+v, want owner_pid=0", afterTrial)
		}

		runDir := filepath.Dir(filepath.Dir(x.Dir))
		afterRun, err := gc.ReadDirMarker(runDir)
		if err != nil {
			t.Fatalf("ReadDirMarker(run): %v", err)
		}
		if afterRun.OwnerPID != 0 || afterRun.Producer != "eval-run" || afterRun.Mode != gc.ModeDir || afterRun.TTL != gc.TTLEval {
			t.Fatalf("after-run marker = %+v, want owner_pid=0", afterRun)
		}
	})

	t.Run("fails open when marker write fails", func(t *testing.T) {
		r := newRig(t)
		runDir := filepath.Join(ProjectSandboxRoot(r.home, r.root), "2026-10-26-080000")
		mustMkdir(t, filepath.Join(runDir, gc.DirMarkerFile))
		x := one(t, r.run(named("ok", "p", "true")))
		wantVerdict(t, x, StatusPass)
	})

	t.Run("preserves existing run and trial markers on ReasonExists and same-second collisions", func(t *testing.T) {
		r := newRig(t)
		x := one(t, r.run(named("ok", "p", "true")))
		wantVerdict(t, x, StatusPass)

		// Overwrite trial and run markers with custom owner_pid, then trigger ReasonExists in same stamp second.
		custom := gc.DirMarker{
			Version:   gc.MarkerVersion,
			Mode:      gc.ModeDir,
			Producer:  "custom-existing",
			CreatedAt: "2026-10-26T08:00:00Z",
			TTL:       gc.TTLEval,
			OwnerPID:  424242,
		}
		if err := gc.WriteDirMarker(x.Dir, custom); err != nil {
			t.Fatal(err)
		}
		existingRunDir := filepath.Dir(filepath.Dir(x.Dir))
		customRun := custom
		customRun.Producer = "custom-run"
		if err := gc.WriteDirMarker(existingRunDir, customRun); err != nil {
			t.Fatal(err)
		}
		dup := one(t, r.run(named("ok", "p", "true")))
		wantVerdict(t, dup, StatusError, ReasonExists)
		got, err := gc.ReadDirMarker(x.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.Producer != "custom-existing" || got.OwnerPID != 424242 {
			t.Fatalf("ReasonExists overwrote existing trial marker: %+v", got)
		}
		gotRun, err := gc.ReadDirMarker(existingRunDir)
		if err != nil {
			t.Fatal(err)
		}
		if gotRun.Producer != "custom-run" || gotRun.OwnerPID != 424242 {
			t.Fatalf("same-second collision overwrote existing run marker: %+v", gotRun)
		}

		// A distinct row colliding on the same stamp runDir must also preserve existing runDir/.fyr-gc.json.
		second := one(t, r.run(named("second", "p", "true")))
		wantVerdict(t, second, StatusPass)
		gotRunAfter, err := gc.ReadDirMarker(existingRunDir)
		if err != nil {
			t.Fatal(err)
		}
		if gotRunAfter.Producer != "custom-run" || gotRunAfter.OwnerPID != 424242 {
			t.Fatalf("same-second second row overwrote existing run marker: %+v", gotRunAfter)
		}
	})
}

func TestCleanupTrialSandboxPassAndSymlinks(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	outsideSkills := filepath.Join(base, "repo-skills")
	mustWriteFile(t, filepath.Join(outsideSkills, "golang", "SKILL.md"), "keep skill\n")

	trialDir := filepath.Join(base, "eval", "proj", "2026-12-15-120000", "row-a", "1")
	buildTrialFixture(t, trialDir, os.Getpid(), outsideSkills)

	out, err := CleanupTrialSandbox(trialDir, StatusPass, false)
	if err != nil {
		t.Fatalf("CleanupTrialSandbox(PASS): %v", err)
	}
	if out.Action != "deleted" || out.ReclaimedBytes <= 0 || out.DeletedCount <= 0 {
		t.Fatalf("CleanupTrialSandbox(PASS) = %+v, want deleted with positive counts", out)
	}
	if _, err := os.Lstat(trialDir); !os.IsNotExist(err) {
		t.Fatalf("trialDir still exists after PASS cleanup: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(outsideSkills, "golang", "SKILL.md")); err != nil || string(got) != "keep skill\n" {
		t.Fatalf("outside symlink target altered: (%q, %v)", got, err)
	}
}

func TestCleanupTrialSandboxReadOnlyGoCacheDirs(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0555 directory permissions")
	}
	restorePerms := func(root string) {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	}
	mustChmod := func(mode os.FileMode, paths ...string) {
		for _, p := range paths {
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("PASS deletes trial dir containing 0555 Go module cache dirs", func(t *testing.T) {
		t.Parallel()
		trialDir := filepath.Join(t.TempDir(), "eval", "proj", "2026-12-15-120000", "row-a", "1")
		t.Cleanup(func() { restorePerms(trialDir) })
		buildTrialFixture(t, trialDir, 0, "")
		modPkg := filepath.Join(trialDir, "home", "go", "pkg", "mod", "example.com", "pkg@v1.0.0")
		modFile := filepath.Join(modPkg, "go.mod")
		mustWriteFile(t, modFile, "module example.com/pkg\n")
		mustChmod(0o444, modFile)
		mustChmod(0o555, modPkg, filepath.Dir(modPkg), filepath.Dir(filepath.Dir(modPkg)))

		out, err := CleanupTrialSandbox(trialDir, StatusPass, false)
		if err != nil || out.Action != "deleted" {
			t.Fatalf("CleanupTrialSandbox(PASS with 0555 mod cache) = (%+v, %v), want deleted", out, err)
		}
		mustMissingAll(t, trialDir)
	})

	t.Run("FAIL strips 0555 cache/git dirs and 0555 bin parent while preserving logs", func(t *testing.T) {
		t.Parallel()
		trialDir := filepath.Join(t.TempDir(), "eval", "proj", "2026-12-15-120000", "row-b", "1")
		t.Cleanup(func() { restorePerms(trialDir) })
		buildTrialFixture(t, trialDir, 1234, "")
		cacheLeaf := filepath.Join(trialDir, "home", ".cache", "go-build", "00")
		mustChmod(0o555,
			cacheLeaf, filepath.Dir(cacheLeaf),
			filepath.Join(trialDir, "home", ".local", "bin"),
			filepath.Join(trialDir, "app", ".git", "objects"),
			filepath.Join(trialDir, "app", ".git"),
		)

		out, err := CleanupTrialSandbox(trialDir, StatusFail, false)
		if err != nil || out.Action != "stripped" {
			t.Fatalf("CleanupTrialSandbox(FAIL with 0555 dirs) = (%+v, %v), want stripped", out, err)
		}
		mustMissingAll(t,
			filepath.Join(trialDir, "home", ".cache"),
			filepath.Join(trialDir, "home", ".local", "bin", "fyr"),
			filepath.Join(trialDir, "app", ".git"),
			filepath.Join(trialDir, "tmp"),
		)
		mustExistAll(t, filepath.Join(trialDir, "out.txt"))
		if m, err := gc.ReadDirMarker(trialDir); err != nil || m.OwnerPID != 0 {
			t.Fatalf("marker after strip = (%+v, %v), want owner_pid=0", m, err)
		}
	})
}

func TestCleanupTrialSandboxFailAndErrorStrip(t *testing.T) {
	t.Parallel()
	for _, status := range []string{StatusFail, StatusError} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			outsideSkills := filepath.Join(base, "repo-skills")
			mustWriteFile(t, filepath.Join(outsideSkills, "fyr-auto", "SKILL.md"), "keep skill\n")

			trialDir := filepath.Join(base, "eval", "proj", "2026-12-15-120000", "row-b", "1")
			buildTrialFixture(t, trialDir, 99999, outsideSkills)

			out, err := CleanupTrialSandbox(trialDir, status, false)
			if err != nil {
				t.Fatalf("CleanupTrialSandbox(%s): %v", status, err)
			}
			if out.Action != "stripped" || out.ReclaimedBytes <= 0 || out.DeletedCount <= 0 {
				t.Fatalf("CleanupTrialSandbox(%s) = %+v, want stripped with positive counts", status, out)
			}
			mustMissingAll(t,
				filepath.Join(trialDir, "home", ".cache"),
				filepath.Join(trialDir, "home", ".local", "bin", "fyr"),
				filepath.Join(trialDir, "app", ".git"),
				filepath.Join(trialDir, "tmp"),
			)
			mustExistAll(t,
				filepath.Join(trialDir, "out.txt"),
				filepath.Join(trialDir, "err.txt"),
				filepath.Join(trialDir, "check.log"),
				filepath.Join(trialDir, "install.log"),
				filepath.Join(trialDir, "setup.log"),
				filepath.Join(trialDir, "home", ".gemini", "antigravity-cli", "conversations", "main.db"),
				filepath.Join(trialDir, "app", "README.md"),
				filepath.Join(trialDir, "app", ".agents", "skills"),
			)
			if _, err := os.ReadFile(filepath.Join(outsideSkills, "fyr-auto", "SKILL.md")); err != nil {
				t.Fatalf("outside skills target altered: %v", err)
			}
			m, err := gc.ReadDirMarker(trialDir)
			if err != nil {
				t.Fatalf("ReadDirMarker after strip: %v", err)
			}
			if m.OwnerPID != 0 || m.Producer != "eval-trial" {
				t.Fatalf("marker after strip = %+v, want owner_pid=0", m)
			}
		})
	}

	t.Run("handles missing optional strip subpaths cleanly", func(t *testing.T) {
		t.Parallel()
		trialDir := filepath.Join(t.TempDir(), "trial")
		mustWriteFile(t, filepath.Join(trialDir, "out.txt"), "ok\n")
		mustWriteFile(t, filepath.Join(trialDir, "tmp", "a"), "123")
		if err := gc.WriteDirMarker(trialDir, gc.DirMarker{
			Version: gc.MarkerVersion, Mode: gc.ModeDir, Producer: "eval-trial",
			TTL: gc.TTLEval, OwnerPID: 1234, StripPaths: []string{"home/.cache", "home/.local/bin/fyr", "app/.git", "tmp"},
		}); err != nil {
			t.Fatal(err)
		}
		out, err := CleanupTrialSandbox(trialDir, StatusError, false)
		if err != nil || out.Action != "stripped" || out.ReclaimedBytes != 3 {
			t.Fatalf("got (%+v, %v), want stripped 3 bytes", out, err)
		}
	})
}

func TestCleanupTrialSandboxKeepSandboxes(t *testing.T) {
	t.Parallel()
	for _, status := range []string{StatusPass, StatusFail} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			trialDir := filepath.Join(t.TempDir(), "trial")
			buildTrialFixture(t, trialDir, 555, "")
			out, err := CleanupTrialSandbox(trialDir, status, true)
			if err != nil {
				t.Fatalf("CleanupTrialSandbox(keepSandboxes=true): %v", err)
			}
			if out.Action != "kept" || out.ReclaimedBytes != 0 || out.DeletedCount != 0 {
				t.Fatalf("got %+v, want kept with zero counts", out)
			}
			mustExistAll(t,
				filepath.Join(trialDir, "out.txt"),
				filepath.Join(trialDir, "home", ".cache", "go-build", "00", "obj"),
				filepath.Join(trialDir, "app", ".git", "objects", "pack"),
			)
		})
	}
}

func TestCleanupTrialSandboxMustFailRefusals(t *testing.T) {
	t.Parallel()

	t.Run("refuses .fyr-keep pins on trial, sibling, ancestor, and strip child", func(t *testing.T) {
		t.Parallel()
		// Pin inside trialDir on PASS and FAIL.
		for _, tc := range []struct {
			name   string
			status string
			pinRel string
		}{
			{"pass trial pin", StatusPass, filepath.Join("row", "1", gc.KeepFile)},
			{"fail trial pin", StatusFail, filepath.Join("row", "1", gc.KeepFile)},
			{"sibling pin", StatusPass, filepath.Join("row", "1"+gc.KeepFile)},
			{"ancestor row pin", StatusPass, filepath.Join("row", gc.KeepFile)},
			{"strip child pin", StatusFail, filepath.Join("row", "1", "home", ".cache", gc.KeepFile)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				runDir := filepath.Join(t.TempDir(), "run")
				trialDir := filepath.Join(runDir, "row", "1")
				buildTrialFixture(t, trialDir, 0, "")
				mustWriteFile(t, filepath.Join(runDir, tc.pinRel), "pinned\n")

				if _, err := CleanupTrialSandbox(trialDir, tc.status, false); err == nil {
					t.Fatalf("CleanupTrialSandbox(%s) succeeded despite pin %s", tc.status, tc.pinRel)
				}
				if _, err := os.Lstat(filepath.Join(trialDir, "home", ".cache", "go-build", "00", "obj")); err != nil {
					t.Fatalf("pinned sandbox was modified: %v", err)
				}
			})
		}
	})

	t.Run("refuses symlinked trial dir, parent dir, marker, and strip paths", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		mustWriteFile(t, filepath.Join(outside, "victim.txt"), "do not touch\n")

		// Symlink trialDir on PASS.
		parent := filepath.Join(base, "row1")
		mustMkdir(t, parent)
		linkTrial := filepath.Join(parent, "1")
		mustSymlinkOrSkip(t, outside, linkTrial)
		if _, err := CleanupTrialSandbox(linkTrial, StatusPass, false); err == nil {
			t.Fatal("CleanupTrialSandbox deleted symlink trialDir")
		}
		if _, err := os.Lstat(filepath.Join(outside, "victim.txt")); err != nil {
			t.Fatalf("outside victim deleted: %v", err)
		}

		// Symlink parent dir (rowDir).
		linkRow := filepath.Join(base, "link-row")
		mustSymlinkOrSkip(t, outside, linkRow)
		if _, err := CleanupTrialSandbox(filepath.Join(linkRow, "victim.txt"), StatusPass, false); err == nil {
			t.Fatal("CleanupTrialSandbox followed symlink parent")
		}

		// Symlink .fyr-gc.json on FAIL.
		symMarkerTrial := filepath.Join(base, "sym-marker")
		buildTrialFixture(t, symMarkerTrial, 10, "")
		if err := os.Remove(gc.DirMarkerPath(symMarkerTrial)); err != nil {
			t.Fatal(err)
		}
		mustSymlinkOrSkip(t, filepath.Join(outside, "victim.txt"), gc.DirMarkerPath(symMarkerTrial))
		if _, err := CleanupTrialSandbox(symMarkerTrial, StatusFail, false); err == nil {
			t.Fatal("CleanupTrialSandbox succeeded with symlink .fyr-gc.json")
		}
		if _, err := os.Lstat(filepath.Join(symMarkerTrial, "tmp", "scratch.txt")); err != nil {
			t.Fatalf("tmp was stripped despite symlink marker: %v", err)
		}

		// Corrupt .fyr-gc.json on FAIL.
		badMarkerTrial := filepath.Join(base, "bad-marker")
		buildTrialFixture(t, badMarkerTrial, 10, "")
		mustWriteFile(t, gc.DirMarkerPath(badMarkerTrial), "{not json")
		if _, err := CleanupTrialSandbox(badMarkerTrial, StatusFail, false); err == nil {
			t.Fatal("CleanupTrialSandbox succeeded with corrupt .fyr-gc.json")
		}
		if _, err := os.Lstat(filepath.Join(badMarkerTrial, "tmp", "scratch.txt")); err != nil {
			t.Fatalf("tmp was stripped despite corrupt marker: %v", err)
		}

		// Symlink strip path (app/.git -> outside) on FAIL must leave both outside and tmp untouched.
		symStripTrial := filepath.Join(base, "sym-strip")
		buildTrialFixture(t, symStripTrial, 10, "")
		if err := os.RemoveAll(filepath.Join(symStripTrial, "app", ".git")); err != nil {
			t.Fatal(err)
		}
		mustSymlinkOrSkip(t, outside, filepath.Join(symStripTrial, "app", ".git"))
		if _, err := CleanupTrialSandbox(symStripTrial, StatusFail, false); err == nil {
			t.Fatal("CleanupTrialSandbox succeeded with symlink app/.git")
		}
		if _, err := os.Lstat(filepath.Join(outside, "victim.txt")); err != nil {
			t.Fatalf("outside victim deleted through symlink strip path: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(symStripTrial, "home", ".cache", "go-build", "00", "obj")); err != nil {
			t.Fatalf("home/.cache stripped despite symlink escape in app/.git: %v", err)
		}
	})

	t.Run("refuses invalid inputs and status", func(t *testing.T) {
		t.Parallel()
		trialDir := filepath.Join(t.TempDir(), "trial")
		buildTrialFixture(t, trialDir, 0, "")
		for _, tc := range []struct{ dir, status string }{
			{"", StatusPass}, {".", StatusPass},
			{filepath.Join(t.TempDir(), "does-not-exist"), StatusPass},
			{trialDir, "BOGUS"},
		} {
			if _, err := CleanupTrialSandbox(tc.dir, tc.status, false); err == nil {
				t.Errorf("CleanupTrialSandbox(%q, %q) succeeded, want refusal", tc.dir, tc.status)
			}
		}
	})
}

func TestPruneEmptyRunDirs(t *testing.T) {
	t.Parallel()

	t.Run("prunes empty and marker-only row and run dirs", func(t *testing.T) {
		t.Parallel()
		runDir := filepath.Join(t.TempDir(), "eval", "proj", "2026-12-15-120000")
		mustMkdir(t, filepath.Join(runDir, "row-empty"))
		mustMkdir(t, filepath.Join(runDir, "row-marker"))
		if err := gc.WriteDirMarker(filepath.Join(runDir, "row-marker"), gc.DirMarker{
			Version: gc.MarkerVersion, Mode: gc.ModeDir, Producer: "eval-row", TTL: gc.TTLEval,
		}); err != nil {
			t.Fatal(err)
		}
		if err := gc.WriteDirMarker(runDir, gc.DirMarker{
			Version: gc.MarkerVersion, Mode: gc.ModeDir, Producer: "eval-run", TTL: gc.TTLEval,
		}); err != nil {
			t.Fatal(err)
		}

		PruneEmptyRunDirs(runDir)
		if _, err := os.Lstat(runDir); !os.IsNotExist(err) {
			t.Fatalf("empty/marker-only runDir still exists: %v", err)
		}
	})

	t.Run("prunes empty row dir while preserving non-empty sibling row and run dir", func(t *testing.T) {
		t.Parallel()
		runDir := filepath.Join(t.TempDir(), "2026-12-15-120000")
		mustMkdir(t, filepath.Join(runDir, "row-pass"))
		mustWriteFile(t, filepath.Join(runDir, "row-fail", "1", "check.log"), "fail\n")
		if err := gc.WriteDirMarker(runDir, gc.DirMarker{
			Version: gc.MarkerVersion, Mode: gc.ModeDir, Producer: "eval-run", TTL: gc.TTLEval,
		}); err != nil {
			t.Fatal(err)
		}

		PruneEmptyRunDirs(runDir)
		if _, err := os.Lstat(filepath.Join(runDir, "row-pass")); !os.IsNotExist(err) {
			t.Errorf("empty row-pass still exists: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(runDir, "row-fail", "1", "check.log")); err != nil {
			t.Errorf("preserved row-fail missing: %v", err)
		}
		if _, err := os.Lstat(runDir); err != nil {
			t.Errorf("non-empty runDir was deleted: %v", err)
		}
	})

	t.Run("refuses pinned dirs, symlinks, and unexpected files", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		mustWriteFile(t, filepath.Join(outside, "keep.txt"), "safe\n")

		// Symlink runDir itself.
		symRun := filepath.Join(base, "sym-run")
		mustSymlinkOrSkip(t, outside, symRun)
		PruneEmptyRunDirs(symRun)
		if _, err := os.Lstat(symRun); err != nil {
			t.Errorf("symlink runDir removed: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(outside, "keep.txt")); err != nil {
			t.Errorf("outside target removed: %v", err)
		}

		// Pinned runDir via sibling .fyr-keep and inside .fyr-keep.
		pinnedSibling := filepath.Join(base, "pinned-sib")
		mustMkdir(t, filepath.Join(pinnedSibling, "row-a"))
		mustWriteFile(t, pinnedSibling+gc.KeepFile, "pinned\n")
		PruneEmptyRunDirs(pinnedSibling)
		if _, err := os.Lstat(filepath.Join(pinnedSibling, "row-a")); err != nil {
			t.Errorf("pinned sibling runDir pruned row-a: %v", err)
		}

		// Symlink child row dir and symlink .fyr-gc.json inside runDir.
		runWithLinks := filepath.Join(base, "run-links")
		mustSymlinkOrSkip(t, outside, filepath.Join(runWithLinks, "row-sym"))
		mustSymlinkOrSkip(t, filepath.Join(outside, "keep.txt"), gc.DirMarkerPath(runWithLinks))
		PruneEmptyRunDirs(runWithLinks)
		if _, err := os.Lstat(filepath.Join(runWithLinks, "row-sym")); err != nil {
			t.Errorf("symlink child row removed: %v", err)
		}
		if _, err := os.Lstat(gc.DirMarkerPath(runWithLinks)); err != nil {
			t.Errorf("symlink marker removed: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(outside, "keep.txt")); err != nil {
			t.Errorf("outside keep.txt removed: %v", err)
		}

		// Unexpected file inside row dir keeps row dir and runDir.
		runUnexpected := filepath.Join(base, "run-unexpected")
		mustWriteFile(t, filepath.Join(runUnexpected, "row-a", "notes.txt"), "hi\n")
		PruneEmptyRunDirs(runUnexpected)
		if _, err := os.Lstat(filepath.Join(runUnexpected, "row-a", "notes.txt")); err != nil {
			t.Errorf("non-empty row with notes.txt removed: %v", err)
		}
	})
}

func TestCleanupTrialSandboxRefusesDescendantKeepPins(t *testing.T) {
	t.Parallel()

	t.Run("PASS refuses descendant .fyr-keep inside sandbox", func(t *testing.T) {
		t.Parallel()
		trialDir := filepath.Join(t.TempDir(), "trial-pass")
		pinPath := filepath.Join(trialDir, "app", "nested", gc.KeepFile)
		mustWriteFile(t, pinPath, "keep\n")

		if _, err := CleanupTrialSandbox(trialDir, StatusPass, false); err == nil {
			t.Fatalf("CleanupTrialSandbox PASS succeeded despite descendant %s", pinPath)
		}
		if _, err := os.Lstat(pinPath); err != nil {
			t.Fatalf("descendant pin or trialDir removed: %v", err)
		}
	})

	t.Run("FAIL refuses descendant .fyr-keep inside strip subtree", func(t *testing.T) {
		t.Parallel()
		trialDir := filepath.Join(t.TempDir(), "trial-fail")
		pinPath := filepath.Join(trialDir, "home", ".cache", "nested", gc.KeepFile)
		mustWriteFile(t, pinPath, "keep\n")
		mustWriteFile(t, filepath.Join(trialDir, "app", ".git", "pack.bin"), "gitdata\n")

		if _, err := CleanupTrialSandbox(trialDir, StatusFail, false); err == nil {
			t.Fatalf("CleanupTrialSandbox FAIL succeeded despite descendant %s", pinPath)
		}
		if _, err := os.Lstat(pinPath); err != nil {
			t.Fatalf("descendant pin in strip subtree removed: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(trialDir, "app", ".git", "pack.bin")); err != nil {
			t.Fatalf("other strip subtree was modified before refusal: %v", err)
		}
	})
}
