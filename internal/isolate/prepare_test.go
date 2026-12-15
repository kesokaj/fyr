package isolate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
)

func writeTempPrepareRepo(t *testing.T, mainSrc string) string {
	t.Helper()
	repo := t.TempDir()
	gitInit(t, repo)
	put(t, filepath.Join(repo, "go.mod"), "module example.com/testfyr\n\ngo 1.24\n", 0o644)
	put(t, filepath.Join(repo, "cmd", "fyr", "main.go"), mainSrc, 0o644)
	return repo
}

func TestPrepareSelfGCMarker(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("stamps dir marker with owner_pid and cleans up", func(t *testing.T) {
		repo := writeTempPrepareRepo(t, "package main\nfunc main() {}\n")
		before := time.Now().UTC().Truncate(time.Second)

		bin, cleanup := PrepareSelf(context.Background(), repo, exe)
		after := time.Now().UTC().Add(time.Second)
		if bin == exe {
			t.Fatalf("PrepareSelf returned fallback %q, want newly built binary", bin)
		}
		dir := filepath.Dir(bin)
		if !strings.HasPrefix(filepath.Base(dir), "fyr-build-") {
			t.Fatalf("build dir %q does not start with fyr-build-", dir)
		}
		info, err := os.Lstat(gc.DirMarkerPath(dir))
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 {
			t.Fatalf("marker Lstat = (%v, %v), want regular 0600", info, err)
		}
		marker, err := gc.ReadDirMarker(dir)
		if err != nil {
			t.Fatalf("ReadDirMarker(%s): %v", dir, err)
		}
		if marker.Version != gc.MarkerVersion || marker.Mode != gc.ModeDir ||
			marker.Producer != "prepare-self" || marker.TTL != gc.TTLPrepareSelf ||
			marker.OwnerPID != os.Getpid() {
			t.Fatalf("unexpected marker fields: %+v (want pid=%d)", marker, os.Getpid())
		}
		ts, err := time.Parse(time.RFC3339, marker.CreatedAt)
		if err != nil || ts.Before(before) || ts.After(after) {
			t.Fatalf("marker CreatedAt = %q (%v), want within [%v, %v]", marker.CreatedAt, err, before, after)
		}

		cleanup()
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Fatalf("cleanup() left build dir behind: %v", err)
		}
	})

	t.Run("refuses symlinked scratch without writing target", func(t *testing.T) {
		for _, mode := range []string{"symlink-agents", "symlink-scratch"} {
			t.Run(mode, func(t *testing.T) {
				repo := writeTempPrepareRepo(t, "package main\nfunc main() {}\n")
				outside := t.TempDir()
				if mode == "symlink-agents" {
					if err := os.Symlink(outside, filepath.Join(repo, ".agents")); err != nil {
						t.Skipf("symlink unsupported: %v", err)
					}
				} else {
					if err := os.MkdirAll(filepath.Join(repo, ".agents"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(outside, filepath.Join(repo, ".agents", "scratch")); err != nil {
						t.Skipf("symlink unsupported: %v", err)
					}
				}
				bin, cleanup := PrepareSelf(context.Background(), repo, exe)
				defer cleanup()
				if bin != exe {
					t.Fatalf("PrepareSelf followed %s and returned %q, want fallback %q", mode, bin, exe)
				}
				entries, err := os.ReadDir(outside)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatalf("PrepareSelf wrote into symlink target %s: %v", outside, entries)
				}
			})
		}
	})

	t.Run("build failure removes build dir and returns fallback", func(t *testing.T) {
		repo := writeTempPrepareRepo(t, "package main\nthis is invalid go\n")
		bin, cleanup := PrepareSelf(context.Background(), repo, exe)
		cleanup()
		if bin != exe {
			t.Fatalf("PrepareSelf on broken build returned %q, want %q", bin, exe)
		}
		scratch := filepath.Join(repo, ".agents", "scratch")
		entries, err := os.ReadDir(scratch)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("broken build left entries in scratch: %v", entries)
		}
	})
}
