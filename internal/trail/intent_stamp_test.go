package trail

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testSHA256Bytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func mustWriteStampTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@localhost"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestIntentStampReadWriteAndRefusals(t *testing.T) {
	t.Parallel()
	if IntentStampRelPath != ".agents/scratch/intent-check.stamp" {
		t.Fatalf("IntentStampRelPath = %q", IntentStampRelPath)
	}

	t.Run("round trip 0600 and all fields", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		want := IntentStamp{
			TreeSHA256: strings.Repeat("a", 64), IntentSHA256: strings.Repeat("b", 64),
			ScopeSHA256: strings.Repeat("f", 64),
			Head:        strings.Repeat("c", 40), GitIndexSHA256: strings.Repeat("d", 64),
			Branch: "work/slice-1a", ConversationID: "conv-1", TurnNum: 3,
			Verdict: "DRIFT", Confidence: "high", Summary: "modified out-of-scope file",
			Drifts: []string{"touched pkg/b.go"}, CourseCorrection: "revert pkg/b.go",
			Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-xhigh", WorkerSessionID: "sess-9",
			TouchedFiles: []IntentTouchedFile{
				{Path: "pkg/a.go", SHA256: strings.Repeat("e", 64)},
				{Path: "pkg/old.go", SHA256: "DELETED"},
			},
			TouchedTruncated: true, UpdatedAt: "2026-11-29T00:00:00Z", UpdatedAtMS: 1764374400123,
		}
		dst, err := WriteIntentStamp(root, want)
		if err != nil {
			t.Fatalf("WriteIntentStamp: %v", err)
		}
		if fi, err := os.Lstat(dst); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("Lstat(%s) perm=%v err=%v", dst, fi, err)
		}
		got, err := ReadIntentStamp(root)
		if err != nil || got.TreeSHA256 != want.TreeSHA256 || got.IntentSHA256 != want.IntentSHA256 ||
			got.ScopeSHA256 != want.ScopeSHA256 ||
			got.Head != want.Head || got.GitIndexSHA256 != want.GitIndexSHA256 || got.Verdict != want.Verdict ||
			got.CourseCorrection != want.CourseCorrection || got.UpdatedAtMS != want.UpdatedAtMS ||
			len(got.TouchedFiles) != 2 || got.TouchedFiles[1].SHA256 != "DELETED" || !got.TouchedTruncated {
			t.Fatalf("ReadIntentStamp = %+v err=%v, want %+v", got, err, want)
		}
	})

	t.Run("missing corrupt oversized and boundary", func(t *testing.T) {
		t.Parallel()
		if _, err := ReadIntentStamp(" "); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("blank ReadIntentStamp = %v", err)
		}
		if _, err := WriteIntentStamp("", IntentStamp{}); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("blank WriteIntentStamp = %v", err)
		}
		root := t.TempDir()
		if _, err := ReadIntentStamp(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing ReadIntentStamp = %v", err)
		}
		_ = os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755)
		stampPath := filepath.Join(root, filepath.FromSlash(IntentStampRelPath))
		for _, bad := range []string{"", "{", "null", "[]", `{"verdict":"ALIGNED"}{}`} {
			mustWriteStampTestFile(t, stampPath, []byte(bad))
			if _, err := ReadIntentStamp(root); err == nil {
				t.Errorf("ReadIntentStamp(%q) succeeded, want error", bad)
			}
		}
		prefix, suffix := `{"verdict":"ALIGNED","summary":"`, `"}`
		exact := prefix + strings.Repeat("x", maxIntentStampBytes-len(prefix)-len(suffix)) + suffix
		mustWriteStampTestFile(t, stampPath, []byte(exact))
		if st, err := ReadIntentStamp(root); err != nil || st.Verdict != "ALIGNED" {
			t.Fatalf("ReadIntentStamp(16 KiB) = %+v, err=%v", st, err)
		}
		mustWriteStampTestFile(t, stampPath, []byte(exact+" "))
		if _, err := ReadIntentStamp(root); err == nil {
			t.Fatal("ReadIntentStamp accepted > 16 KiB")
		}
	})

	t.Run("symlink and non-regular refusals", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		scratch := filepath.Join(root, ".agents", "scratch")
		_ = os.MkdirAll(scratch, 0o755)
		stampPath := filepath.Join(root, filepath.FromSlash(IntentStampRelPath))
		_ = os.Mkdir(stampPath, 0o755)
		if _, err := ReadIntentStamp(root); !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("ReadIntentStamp(dir) = %v", err)
		}
		if _, err := WriteIntentStamp(root, IntentStamp{Verdict: "ALIGNED"}); !errors.Is(err, ErrStampNotRegular) {
			t.Fatalf("WriteIntentStamp(dir) = %v", err)
		}
		_ = os.Remove(stampPath)
		outside := filepath.Join(t.TempDir(), "out.json")
		mustWriteStampTestFile(t, outside, []byte(`{"verdict":"ALIGNED"}`))
		if err := os.Symlink(outside, stampPath); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := ReadIntentStamp(root); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("ReadIntentStamp(symlink) = %v", err)
		}
		if _, err := WriteIntentStamp(root, IntentStamp{Verdict: "ALIGNED"}); !errors.Is(err, ErrStampSymlink) {
			t.Fatalf("WriteIntentStamp(symlink) = %v", err)
		}
		_ = os.RemoveAll(scratch)
		if err := os.Symlink(t.TempDir(), scratch); err == nil {
			if _, err := ReadIntentStamp(root); !errors.Is(err, ErrStampSymlink) {
				t.Fatalf("ReadIntentStamp(symlink scratch) = %v", err)
			}
			if _, err := WriteIntentStamp(root, IntentStamp{Verdict: "ALIGNED"}); !errors.Is(err, ErrStampSymlink) {
				t.Fatalf("WriteIntentStamp(symlink scratch) = %v", err)
			}
		}
	})
}

func TestIntentStampLiveOnDisk(t *testing.T) {
	t.Parallel()
	setupRepo := func(t *testing.T, extraInit ...string) (string, IntentStamp) {
		t.Helper()
		repo := t.TempDir()
		runTestGit(t, repo, append([]string{"init", "-q"}, extraInit...)...)
		mustWriteStampTestFile(t, filepath.Join(repo, "a.go"), []byte("package a\n"))
		mustWriteStampTestFile(t, filepath.Join(repo, "gone.go"), []byte("package gone\n"))
		runTestGit(t, repo, "add", "a.go", "gone.go")
		runTestGit(t, repo, "commit", "-qm", "init")
		mustWriteStampTestFile(t, filepath.Join(repo, "a.go"), []byte("package a\nvar x = 1\n"))
		_ = os.Remove(filepath.Join(repo, "gone.go"))
		gitDir := runTestGit(t, repo, "rev-parse", "--absolute-git-dir")
		idxBytes, _ := os.ReadFile(filepath.Join(gitDir, "index"))
		aBytes, _ := os.ReadFile(filepath.Join(repo, "a.go"))
		return repo, IntentStamp{
			TreeSHA256: strings.Repeat("1", 64), IntentSHA256: strings.Repeat("2", 64),
			Head: runTestGit(t, repo, "rev-parse", "HEAD"), GitIndexSHA256: testSHA256Bytes(idxBytes),
			Verdict: "ALIGNED", Confidence: "high", Summary: "ok",
			TouchedFiles: []IntentTouchedFile{
				{Path: "a.go", SHA256: testSHA256Bytes(aBytes)},
				{Path: "gone.go", SHA256: "DELETED"},
			},
			UpdatedAt: "2026-11-29T00:00:00Z", UpdatedAtMS: 1764374400000,
		}
	}

	t.Run("standard repo matches and detects drift", func(t *testing.T) {
		t.Parallel()
		repo, st := setupRepo(t)
		if !IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected live stamp")
		}
		for _, bad := range []IntentStamp{
			func() IntentStamp { c := st; c.Head = ""; return c }(),
			func() IntentStamp { c := st; c.GitIndexSHA256 = ""; return c }(),
			func() IntentStamp {
				c := st
				c.TouchedFiles = []IntentTouchedFile{{Path: "../out", SHA256: st.TouchedFiles[0].SHA256}}
				return c
			}(),
		} {
			if IsIntentStampLiveOnDisk(repo, bad) {
				t.Fatalf("expected false for %+v", bad)
			}
		}
		mustWriteStampTestFile(t, filepath.Join(repo, "a.go"), []byte("package a\nvar x = 2\n"))
		if IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected false after touched file edit")
		}
		mustWriteStampTestFile(t, filepath.Join(repo, "a.go"), []byte("package a\nvar x = 1\n"))
		mustWriteStampTestFile(t, filepath.Join(repo, "gone.go"), []byte("back"))
		if IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected false after DELETED file recreated")
		}
		_ = os.Remove(filepath.Join(repo, "gone.go"))
		target := filepath.Join(t.TempDir(), "ext.go")
		mustWriteStampTestFile(t, target, []byte("package a\nvar x = 1\n"))
		_ = os.Remove(filepath.Join(repo, "a.go"))
		if err := os.Symlink(target, filepath.Join(repo, "a.go")); err == nil && IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected false when touched file replaced with symlink")
		}
		_ = os.Remove(filepath.Join(repo, "a.go"))
		mustWriteStampTestFile(t, filepath.Join(repo, "a.go"), []byte("package a\nvar x = 1\n"))
		runTestGit(t, repo, "add", "a.go")
		if IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected false after git add changed index")
		}
		runTestGit(t, repo, "commit", "-qm", "second")
		idxBytes, _ := os.ReadFile(filepath.Join(repo, ".git", "index"))
		st.GitIndexSHA256 = testSHA256Bytes(idxBytes)
		if IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected false after HEAD advanced")
		}
	})

	t.Run("packed-refs detached HEAD and corrupt reftable", func(t *testing.T) {
		t.Parallel()
		repo, st := setupRepo(t)
		runTestGit(t, repo, "tag", "-a", "v0.1.0", "-m", "annotated")
		runTestGit(t, repo, "pack-refs", "--all")
		if !IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected true for packed-refs branch")
		}
		runTestGit(t, repo, "checkout", "--detach", "HEAD")
		if !IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected true for detached HEAD")
		}
		// Corrupt tables.list path traversal must fail closed.
		_ = os.MkdirAll(filepath.Join(repo, ".git", "reftable"), 0o755)
		mustWriteStampTestFile(t, filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/.invalid\n"))
		mustWriteStampTestFile(t, filepath.Join(repo, ".git", "reftable", "tables.list"), []byte("../evil.ref\n"))
		if IsIntentStampLiveOnDisk(repo, st) {
			t.Fatal("expected false for unsafe tables.list entry")
		}
	})

	t.Run("linked worktree and reftable", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			args []string
		}{{"files", nil}, {"reftable", []string{"--ref-format=reftable"}}} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo, st := setupRepo(t, tc.args...)
				if !IsIntentStampLiveOnDisk(repo, st) {
					t.Fatalf("%s: expected true on main repo", tc.name)
				}
				wt := filepath.Join(t.TempDir(), "wt")
				runTestGit(t, repo, "worktree", "add", "-b", "work/wt", wt)
				mustWriteStampTestFile(t, filepath.Join(wt, "a.go"), []byte("package a\nvar wt = 1\n"))
				wtGD := runTestGit(t, wt, "rev-parse", "--absolute-git-dir")
				wtIdx, _ := os.ReadFile(filepath.Join(wtGD, "index"))
				aB, _ := os.ReadFile(filepath.Join(wt, "a.go"))
				wtSt := IntentStamp{
					TreeSHA256: st.TreeSHA256, IntentSHA256: st.IntentSHA256,
					Head: runTestGit(t, wt, "rev-parse", "HEAD"), GitIndexSHA256: testSHA256Bytes(wtIdx),
					Verdict: "ALIGNED", Confidence: "high", Summary: "wt",
					TouchedFiles: []IntentTouchedFile{{Path: "a.go", SHA256: testSHA256Bytes(aB)}},
					UpdatedAt:    st.UpdatedAt, UpdatedAtMS: st.UpdatedAtMS,
				}
				if !IsIntentStampLiveOnDisk(wt, wtSt) {
					t.Fatalf("%s: expected true on linked worktree", tc.name)
				}
				runTestGit(t, wt, "add", "a.go")
				runTestGit(t, wt, "commit", "-qm", "wt commit")
				wtIdx2, _ := os.ReadFile(filepath.Join(wtGD, "index"))
				wtSt.GitIndexSHA256 = testSHA256Bytes(wtIdx2)
				if IsIntentStampLiveOnDisk(wt, wtSt) {
					t.Fatalf("%s: expected false after linked worktree commit", tc.name)
				}
			})
		}
	})

	t.Run("symlink parity", func(t *testing.T) {
		t.Parallel()
		repo, baseSt := setupRepo(t)
		assertIntentStampSymlinkParity(t, repo, baseSt)
	})
}

func mustReplaceStampTestSymlink(t *testing.T, linkPath, target string) {
	t.Helper()
	_ = os.Remove(linkPath)
	if err := os.Symlink(target, linkPath); err != nil {
		t.Fatal(err)
	}
}

func assertIntentStampSymlinkParity(t *testing.T, repo string, baseSt IntentStamp) {
	t.Helper()
	linkPath, target := filepath.Join(repo, "link.go"), "a.go"
	if err := os.Symlink(target, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	st := baseSt
	st.TouchedFiles = append(append([]IntentTouchedFile(nil), baseSt.TouchedFiles...), IntentTouchedFile{
		Path: "link.go", SHA256: "SYMLINK:" + testSHA256Bytes([]byte(target)),
	})
	if !IsIntentStampLiveOnDisk(repo, st) {
		t.Fatal("expected live stamp with matching symlink target digest")
	}
	bareSt := st
	bareSt.TouchedFiles = append([]IntentTouchedFile(nil), st.TouchedFiles...)
	bareSt.TouchedFiles[len(bareSt.TouchedFiles)-1].SHA256 = "SYMLINK"
	if IsIntentStampLiveOnDisk(repo, bareSt) {
		t.Fatal("expected false for bare SYMLINK marker when target is readable")
	}
	mustReplaceStampTestSymlink(t, linkPath, "other.go")
	if IsIntentStampLiveOnDisk(repo, st) {
		t.Fatal("expected false after symlink retargeted")
	}
	_ = os.Remove(linkPath)
	mustWriteStampTestFile(t, linkPath, []byte(target))
	if IsIntentStampLiveOnDisk(repo, st) {
		t.Fatal("expected false when symlink replaced with regular file")
	}
	_ = os.Remove(linkPath)
	if IsIntentStampLiveOnDisk(repo, st) {
		t.Fatal("expected false when symlink removed")
	}
	assertIntentStampRegularReplacedBySymlink(t, repo, baseSt)
}

func assertIntentStampRegularReplacedBySymlink(t *testing.T, repo string, baseSt IntentStamp) {
	t.Helper()
	ext := filepath.Join(t.TempDir(), "ext.go")
	mustWriteStampTestFile(t, ext, []byte("package a\nvar x = 1\n"))
	mustReplaceStampTestSymlink(t, filepath.Join(repo, "a.go"), ext)
	if IsIntentStampLiveOnDisk(repo, baseSt) {
		t.Fatal("expected false when regular file replaced with symlink")
	}
}

func TestIntentStampMatchSymlinkFailsClosedOnReadlinkError(t *testing.T) {
	t.Parallel()
	boom := errors.New("readlink failed")
	failRead := func(string) (string, error) { return "", boom }
	for _, want := range []string{"SYMLINK", "SYMLINK:" + testSHA256Bytes([]byte("a.go"))} {
		if intentStampMatchSymlink(failRead, "link.go", want) {
			t.Errorf("intentStampMatchSymlink(err, %q) = true, want false", want)
		}
	}
	okRead := func(string) (string, error) { return "a.go", nil }
	if !intentStampMatchSymlink(okRead, "link.go", "SYMLINK:"+testSHA256Bytes([]byte("a.go"))) {
		t.Error("expected matching symlink target to return true")
	}
	if intentStampMatchSymlink(okRead, "link.go", "SYMLINK:"+testSHA256Bytes([]byte("other.go"))) {
		t.Error("expected mismatched symlink target to return false")
	}
}

func TestIntentStampReadVarintOverflowBound(t *testing.T) {
	t.Parallel()
	if got, _, ok := intentStampReadVarint([]byte{0x86, 0xfe, 0xff, 0x80, 0x7f}, 0); ok {
		t.Fatalf("intentStampReadVarint(5-byte 32-bit overflow) = (%d, true), want ok=false", got)
	}
	for _, tc := range []struct {
		in   []byte
		want int
	}{
		{in: []byte{0x05}, want: 5},
		{in: []byte{0x80, 0x00}, want: 128},
	} {
		got, idx, ok := intentStampReadVarint(tc.in, 0)
		if !ok || got != tc.want || idx != len(tc.in) {
			t.Fatalf("intentStampReadVarint(%x) = (%d, %d, %v), want (%d, %d, true)", tc.in, got, idx, ok, tc.want, len(tc.in))
		}
	}
}
