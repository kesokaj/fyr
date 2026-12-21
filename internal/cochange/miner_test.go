package cochange

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			os.Unsetenv(k)
		}
	}
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

func gitEnv(ts int64) []string {
	env := append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if ts > 0 {
		date := fmt.Sprintf("@%d +0000", ts)
		env = append(env, "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	}
	return env
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnv(0)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	return dir
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func commitWithTime(t *testing.T, dir string, ts int64, msg string) string {
	t.Helper()
	gitRun(t, dir, "add", "-A")
	cmd := exec.Command("git", "-C", dir, "commit", "-q", "-m", msg)
	cmd.Env = gitEnv(ts)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit %q: %v\n%s", msg, err, string(out))
	}
	return gitRun(t, dir, "rev-parse", "HEAD")
}

func fileDeltaMap(files []FileDelta) map[string]FileDelta {
	m := make(map[string]FileDelta, len(files))
	for _, f := range files {
		m[f.File] = f
	}
	return m
}

func pairDeltaMap(pairs []PairDelta) map[string]PairDelta {
	m := make(map[string]PairDelta, len(pairs))
	for _, p := range pairs {
		m[p.FileA+"|"+p.FileB] = p
	}
	return m
}

func TestDirectionalProb(t *testing.T) {
	t.Parallel()
	cases := []struct {
		co, target int
		want       float64
	}{
		{0, 5, 0},
		{-1, 5, 0},
		{3, 0, 0},
		{3, -2, 0},
		{3, 5, 0.6},
		{4, 4, 1.0},
		{1, 4, 0.25},
	}
	for _, tc := range cases {
		got := DirectionalProb(tc.co, tc.target)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("DirectionalProb(%d, %d) = %v, want %v", tc.co, tc.target, got, tc.want)
		}
	}
}

func TestMineIncrementalInitialAndIncremental(t *testing.T) {
	t.Parallel()
	if MaxHistoryCommits != 1000 || MaxFilesPerCommit != 25 || MinCoCommits != 3 {
		t.Fatalf("constants = (%d, %d, %d), want (1000, 25, 3)", MaxHistoryCommits, MaxFilesPerCommit, MinCoCommits)
	}
	dir := initTestRepo(t)
	writeTestFile(t, dir, "pkg/a.go", "package pkg\n// v1\n")
	writeTestFile(t, dir, "pkg/b.go", "package pkg\n// v1\n")
	commitWithTime(t, dir, 1700000100, "c1")

	writeTestFile(t, dir, "pkg/a.go", "package pkg\n// v2\n")
	writeTestFile(t, dir, "pkg/b.go", "package pkg\n// v2\n")
	commitWithTime(t, dir, 1700000200, "c2")

	writeTestFile(t, dir, "pkg/a.go", "package pkg\n// v3\n")
	sha3 := commitWithTime(t, dir, 1700000300, "c3 solo a")

	d1, err := MineIncremental(context.Background(), dir, "")
	if err != nil {
		t.Fatalf("initial MineIncremental: %v", err)
	}
	if !d1.Reset || d1.Skipped || d1.HeadSHA != sha3 {
		t.Fatalf("initial delta flags = (Reset=%v Skipped=%v HeadSHA=%q), want (true, false, %q)", d1.Reset, d1.Skipped, d1.HeadSHA, sha3)
	}
	fm := fileDeltaMap(d1.Files)
	if fm["pkg/a.go"].Commits != 3 || fm["pkg/a.go"].LastCommitTS != 1700000300 {
		t.Fatalf("pkg/a.go = %+v, want commits=3 ts=1700000300", fm["pkg/a.go"])
	}
	if fm["pkg/b.go"].Commits != 2 || fm["pkg/b.go"].LastCommitTS != 1700000200 {
		t.Fatalf("pkg/b.go = %+v, want commits=2 ts=1700000200", fm["pkg/b.go"])
	}
	pm := pairDeltaMap(d1.Pairs)
	if p := pm["pkg/a.go|pkg/b.go"]; p.CoCommits != 2 || p.LastCommitTS != 1700000200 {
		t.Fatalf("pair a|b = %+v, want co=2 ts=1700000200", p)
	}

	// Same HEAD returns empty delta without Reset.
	same, err := MineIncremental(context.Background(), dir, sha3)
	if err != nil {
		t.Fatalf("unchanged HEAD: %v", err)
	}
	if same.Reset || same.Skipped || same.HeadSHA != sha3 || len(same.Files) != 0 || len(same.Pairs) != 0 {
		t.Fatalf("unchanged HEAD delta = %+v, want empty HeadSHA=%q", same, sha3)
	}

	// Incremental commit after sha3.
	writeTestFile(t, dir, "pkg/a.go", "package pkg\n// v4\n")
	writeTestFile(t, dir, "pkg/b.go", "package pkg\n// v4\n")
	writeTestFile(t, dir, "pkg/c.go", "package pkg\n// v4\n")
	sha4 := commitWithTime(t, dir, 1700000400, "c4")

	d2, err := MineIncremental(context.Background(), dir, sha3)
	if err != nil {
		t.Fatalf("incremental MineIncremental: %v", err)
	}
	if d2.Reset || d2.Skipped || d2.HeadSHA != sha4 {
		t.Fatalf("incremental flags = (Reset=%v Skipped=%v HeadSHA=%q), want (false, false, %q)", d2.Reset, d2.Skipped, d2.HeadSHA, sha4)
	}
	fm2 := fileDeltaMap(d2.Files)
	if len(fm2) != 3 || fm2["pkg/a.go"].Commits != 1 || fm2["pkg/b.go"].Commits != 1 || fm2["pkg/c.go"].Commits != 1 {
		t.Fatalf("incremental files = %+v, want 1 each for a/b/c", fm2)
	}
	pm2 := pairDeltaMap(d2.Pairs)
	if len(pm2) != 3 || pm2["pkg/a.go|pkg/b.go"].CoCommits != 1 || pm2["pkg/a.go|pkg/c.go"].CoCommits != 1 || pm2["pkg/b.go|pkg/c.go"].CoCommits != 1 {
		t.Fatalf("incremental pairs = %+v, want 3 pairs with co=1", pm2)
	}
}

func TestMineIncrementalFiltersBulkVendorLockfilesAndMerges(t *testing.T) {
	t.Parallel()
	dir := initTestRepo(t)

	// Commit 1: valid pair + ignored scratch/vendor/lockfiles.
	writeTestFile(t, dir, "app/x.go", "package app\n// 1\n")
	writeTestFile(t, dir, "app/y.go", "package app\n// 1\n")
	writeTestFile(t, dir, ".agents/scratch/tmp.txt", "scratch\n")
	writeTestFile(t, dir, "vendor/lib/v.go", "package lib\n")
	writeTestFile(t, dir, "web/node_modules/pkg/index.js", "module.exports = {}\n")
	writeTestFile(t, dir, "go.sum", "mod v1.0.0 h1:abc\n")
	writeTestFile(t, dir, "package-lock.json", "{}\n")
	writeTestFile(t, dir, "yarn.lock", "# yarn\n")
	writeTestFile(t, dir, "pnpm-lock.yaml", "lockfileVersion: 6\n")
	writeTestFile(t, dir, "Cargo.lock", "# cargo\n")
	writeTestFile(t, dir, "poetry.lock", "# poetry\n")
	commitWithTime(t, dir, 1700001000, "c1 valid plus ignored")

	// Commit 2: bulk commit touching 26 qualifying files (> MaxFilesPerCommit) -> skipped completely.
	for i := 0; i < MaxFilesPerCommit+1; i++ {
		writeTestFile(t, dir, fmt.Sprintf("bulk/f%02d.go", i), fmt.Sprintf("package bulk\nconst V%d = %d\n", i, i))
	}
	commitWithTime(t, dir, 1700001100, "c2 bulk refactor")

	// Commit 3: exactly 25 qualifying files + 3 ignored lockfiles -> kept!
	for i := 0; i < MaxFilesPerCommit; i++ {
		writeTestFile(t, dir, fmt.Sprintf("edge/e%02d.go", i), fmt.Sprintf("package edge\nconst E%d = %d\n", i, i))
	}
	writeTestFile(t, dir, "go.sum", "mod v1.0.1 h1:def\n")
	writeTestFile(t, dir, "vendor/lib/v.go", "package lib\n// 2\n")
	commitWithTime(t, dir, 1700001200, "c3 boundary 25")

	// Create a branch and merge it with --no-ff to confirm merge commit itself is skipped.
	gitRun(t, dir, "checkout", "-q", "-b", "feat")
	writeTestFile(t, dir, "app/x.go", "package app\n// feat\n")
	writeTestFile(t, dir, "app/z.go", "package app\n// feat\n")
	commitWithTime(t, dir, 1700001300, "c4 feat")

	gitRun(t, dir, "checkout", "-q", "main")
	writeTestFile(t, dir, "app/main_only.go", "package app\n// main\n")
	commitWithTime(t, dir, 1700001400, "c5 main")

	gitRun(t, dir, "merge", "--no-ff", "-q", "-m", "merge feat", "feat")

	d, err := MineIncremental(context.Background(), dir, "")
	if err != nil {
		t.Fatalf("MineIncremental: %v", err)
	}
	fm := fileDeltaMap(d.Files)
	for _, forbidden := range []string{
		".agents/scratch/tmp.txt",
		"vendor/lib/v.go",
		"web/node_modules/pkg/index.js",
		"go.sum",
		"package-lock.json",
		"yarn.lock",
		"pnpm-lock.yaml",
		"Cargo.lock",
		"poetry.lock",
		"bulk/f00.go",
		"bulk/f25.go",
	} {
		if _, exists := fm[forbidden]; exists {
			t.Errorf("forbidden/bulk file leaked into FileDelta: %s", forbidden)
		}
	}
	if fm["app/x.go"].Commits != 2 {
		t.Errorf("app/x.go commits = %d, want 2 (c1 + c4; merge skipped)", fm["app/x.go"].Commits)
	}
	if fm["edge/e00.go"].Commits != 1 || fm["edge/e24.go"].Commits != 1 {
		t.Errorf("boundary 25-file commit was incorrectly skipped: e00=%+v e24=%+v", fm["edge/e00.go"], fm["edge/e24.go"])
	}
	pm := pairDeltaMap(d.Pairs)
	if _, exists := pm["app/main_only.go|app/z.go"]; exists {
		t.Errorf("merge commit falsely paired app/main_only.go and app/z.go")
	}
	if pm["app/x.go|app/y.go"].CoCommits != 1 || pm["app/x.go|app/z.go"].CoCommits != 1 {
		t.Errorf("expected x|y=1 and x|z=1, got %+v", pm)
	}
}

func TestMineIncrementalForcePushResetAndEdgeRepos(t *testing.T) {
	t.Parallel()

	t.Run("unreachable_and_rebased_last_sha_triggers_reset", func(t *testing.T) {
		t.Parallel()
		dir := initTestRepo(t)
		writeTestFile(t, dir, "a.go", "package p\n// 1\n")
		writeTestFile(t, dir, "b.go", "package p\n// 1\n")
		sha1 := commitWithTime(t, dir, 1700002000, "c1")

		writeTestFile(t, dir, "a.go", "package p\n// 2\n")
		sha2 := commitWithTime(t, dir, 1700002100, "c2")

		// Amend c2 so sha2 is no longer an ancestor of HEAD.
		writeTestFile(t, dir, "b.go", "package p\n// 2 amended\n")
		gitRun(t, dir, "add", "-A")
		cmd := exec.Command("git", "-C", dir, "commit", "--amend", "-q", "-m", "c2 amended")
		cmd.Env = gitEnv(1700002200)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("amend: %v\n%s", err, string(out))
		}
		amendedHead := gitRun(t, dir, "rev-parse", "HEAD")
		if amendedHead == sha2 || amendedHead == sha1 {
			t.Fatalf("expected amended head distinct from %s/%s", sha1, sha2)
		}

		d, err := MineIncremental(context.Background(), dir, sha2)
		if err != nil {
			t.Fatalf("MineIncremental after amend: %v", err)
		}
		if !d.Reset || d.Skipped || d.HeadSHA != amendedHead {
			t.Fatalf("after amend: Reset=%v Skipped=%v HeadSHA=%q, want (true, false, %q)", d.Reset, d.Skipped, d.HeadSHA, amendedHead)
		}
		fm := fileDeltaMap(d.Files)
		if fm["a.go"].Commits != 2 || fm["b.go"].Commits != 2 {
			t.Fatalf("full reset files = %+v, want 2 commits each for a.go and b.go", fm)
		}

		// Non-existent / bogus / flag-like lastSHA also resets safely.
		for _, badSHA := range []string{"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", "--all"} {
			dBad, err := MineIncremental(context.Background(), dir, badSHA)
			if err != nil {
				t.Fatalf("MineIncremental(%q): %v", badSHA, err)
			}
			if !dBad.Reset || dBad.HeadSHA != amendedHead {
				t.Fatalf("MineIncremental(%q): Reset=%v HeadSHA=%q, want Reset=true", badSHA, dBad.Reset, dBad.HeadSHA)
			}
		}
	})

	t.Run("non_git_empty_and_shallow_graceful_skip", func(t *testing.T) {
		t.Parallel()
		// Non-git directory.
		nonGit := t.TempDir()
		d, err := MineIncremental(context.Background(), nonGit, "")
		if err != nil || !d.Skipped {
			t.Fatalf("non-git dir = (%+v, %v), want Skipped=true err=nil", d, err)
		}

		// Empty git repo (0 commits).
		emptyRepo := initTestRepo(t)
		d, err = MineIncremental(context.Background(), emptyRepo, "")
		if err != nil || !d.Skipped {
			t.Fatalf("empty git repo = (%+v, %v), want Skipped=true err=nil", d, err)
		}

		// Shallow clone.
		src := initTestRepo(t)
		writeTestFile(t, src, "a.go", "package p\n// 1\n")
		commitWithTime(t, src, 1700003000, "c1")
		writeTestFile(t, src, "a.go", "package p\n// 2\n")
		commitWithTime(t, src, 1700003100, "c2")

		shallow := filepath.Join(t.TempDir(), "shallow")
		cmd := exec.Command("git", "clone", "--depth=1", "-q", "file://"+src, shallow)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("shallow clone: %v\n%s", err, string(out))
		}
		d, err = MineIncremental(context.Background(), shallow, "")
		if err != nil || !d.Skipped {
			t.Fatalf("shallow repo = (%+v, %v), want Skipped=true err=nil", d, err)
		}
	})
}

func TestMineIncrementalCommitPrefixFilenameNoSpoofing(t *testing.T) {
	t.Parallel()
	dir := initTestRepo(t)

	// Commit 1: COMMIT:123 as the only (first) file.
	writeTestFile(t, dir, "COMMIT:123", "first\n")
	commitWithTime(t, dir, 1700004100, "c1 commit-named file")

	// Commit 2: 00a.go sorts before COMMIT:123 so COMMIT:123 appears as the second NUL-delimited path (no leading newline).
	writeTestFile(t, dir, "00a.go", "package p\n// 2\n")
	writeTestFile(t, dir, "COMMIT:123", "second\n")
	commitWithTime(t, dir, 1700004200, "c2 pair with commit-named file")

	// Commit 3: empty commit between normal commits must not desync framing.
	cmd := exec.Command("git", "-C", dir, "commit", "--allow-empty", "-q", "-m", "c3 empty")
	cmd.Env = gitEnv(1700004300)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("allow-empty commit: %v\n%s", err, string(out))
	}

	d, err := MineIncremental(context.Background(), dir, "")
	if err != nil {
		t.Fatalf("MineIncremental: %v", err)
	}
	fm := fileDeltaMap(d.Files)
	got := fm["COMMIT:123"]
	if got.Commits != 2 || got.LastCommitTS != 1700004200 {
		t.Fatalf("COMMIT:123 = %+v, want Commits=2 LastCommitTS=1700004200 (zero spoofing)", got)
	}
	if fm["00a.go"].Commits != 1 || fm["00a.go"].LastCommitTS != 1700004200 {
		t.Fatalf("00a.go = %+v, want Commits=1 LastCommitTS=1700004200", fm["00a.go"])
	}
	pm := pairDeltaMap(d.Pairs)
	if p := pm["00a.go|COMMIT:123"]; p.CoCommits != 1 || p.LastCommitTS != 1700004200 {
		t.Fatalf("pair 00a.go|COMMIT:123 = %+v, want CoCommits=1 LastCommitTS=1700004200", p)
	}

	// Malformed timestamp in stream fails cleanly.
	if _, _, err := parseCoChangeLogStream(strings.NewReader("\x00COMMIT:notanumber\x00\x00\na.go\x00")); err == nil {
		t.Fatalf("expected parse error on non-integer commit timestamp, got nil")
	}
}

func TestMineIncrementalCapForcesReset(t *testing.T) {
	t.Parallel()
	dir := initTestRepo(t)

	shas := make([]string, 0, 5)
	for i := 1; i <= 5; i++ {
		writeTestFile(t, dir, fmt.Sprintf("f%d.go", i), fmt.Sprintf("package p\n// %d\n", i))
		writeTestFile(t, dir, "shared.go", fmt.Sprintf("package p\n// %d\n", i))
		shas = append(shas, commitWithTime(t, dir, int64(1700005000+i*100), fmt.Sprintf("c%d", i)))
	}

	// 4 commits after shas[0] with limit 3 -> hits cap -> must force Reset=true with exact newest 3 commits (c3, c4, c5).
	dOver, err := mineIncrementalWithLimit(context.Background(), dir, shas[0], 3)
	if err != nil {
		t.Fatalf("mineIncrementalWithLimit over cap: %v", err)
	}
	if !dOver.Reset || dOver.HeadSHA != shas[4] {
		t.Fatalf("over-cap delta = (Reset=%v HeadSHA=%q), want (true, %q)", dOver.Reset, dOver.HeadSHA, shas[4])
	}
	fm := fileDeltaMap(dOver.Files)
	if fm["shared.go"].Commits != 3 {
		t.Fatalf("over-cap shared.go commits = %d, want 3", fm["shared.go"].Commits)
	}
	if _, ok := fm["f2.go"]; ok {
		t.Fatalf("over-cap included f2.go outside newest 3 commits: %+v", fm)
	}
	for _, want := range []string{"f3.go", "f4.go", "f5.go"} {
		if fm[want].Commits != 1 {
			t.Fatalf("over-cap missing %s: %+v", want, fm)
		}
	}

	// Exactly 3 commits after shas[1] with limit 3 -> hits cap -> Reset=true.
	dExact, err := mineIncrementalWithLimit(context.Background(), dir, shas[1], 3)
	if err != nil {
		t.Fatalf("mineIncrementalWithLimit exact cap: %v", err)
	}
	if !dExact.Reset {
		t.Fatalf("exact-cap delta Reset = false, want true")
	}

	// 2 commits after shas[2] with limit 3 -> below cap -> Reset=false (incremental).
	dUnder, err := mineIncrementalWithLimit(context.Background(), dir, shas[2], 3)
	if err != nil {
		t.Fatalf("mineIncrementalWithLimit under cap: %v", err)
	}
	if dUnder.Reset || fileDeltaMap(dUnder.Files)["shared.go"].Commits != 2 {
		t.Fatalf("under-cap delta = (Reset=%v shared=%+v), want (false, commits=2)", dUnder.Reset, fileDeltaMap(dUnder.Files)["shared.go"])
	}
}

func TestReadHeadSHAFastValidationAndSymlinkRefusal(t *testing.T) {
	t.Parallel()
	const validSHA = "0123456789abcdef0123456789abcdef01234567"

	t.Run("valid_loose_ref_and_detached_head", func(t *testing.T) {
		t.Parallel()
		gitDir := t.TempDir()
		writeTestFile(t, gitDir, "HEAD", "ref: refs/heads/main\n")
		writeTestFile(t, gitDir, "refs/heads/main", validSHA+"\n")
		if got := ReadHeadSHAFast(gitDir, gitDir); got != validSHA {
			t.Fatalf("loose ref = %q, want %q", got, validSHA)
		}

		// Worktree fallback to commonDir when ref lives only in commonDir.
		wtDir := t.TempDir()
		writeTestFile(t, wtDir, "HEAD", "ref: refs/heads/main\n")
		if got := ReadHeadSHAFast(wtDir, gitDir); got != validSHA {
			t.Fatalf("commonDir fallback = %q, want %q", got, validSHA)
		}

		// Detached HEAD hex SHA.
		writeTestFile(t, wtDir, "HEAD", validSHA+"\n")
		if got := ReadHeadSHAFast(wtDir, wtDir); got != validSHA {
			t.Fatalf("detached HEAD = %q, want %q", got, validSHA)
		}
	})

	t.Run("rejects_traversal_bad_refs_symlinks_and_oversized", func(t *testing.T) {
		t.Parallel()
		outer := t.TempDir()
		secretPath := filepath.Join(outer, "secret")
		if err := os.WriteFile(secretPath, []byte(validSHA+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitDir := filepath.Join(outer, "gitdir")
		writeTestFile(t, gitDir, "config", validSHA+"\n")
		writeTestFile(t, gitDir, "refs/heads/real", validSHA+"\n")
		writeTestFile(t, gitDir, "refs/heads/big", strings.Repeat("a", 300)+"\n")
		if err := os.MkdirAll(filepath.Join(gitDir, "refs/heads/adir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secretPath, filepath.Join(gitDir, "refs/heads/sym_escape")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(gitDir, "refs/heads/real"), filepath.Join(gitDir, "refs/heads/sym_internal")); err != nil {
			t.Fatal(err)
		}

		badHEADs := []string{
			"ref: ../secret\n",
			"ref: refs/heads/../../secret\n",
			"ref: refs/heads\\real\n",
			"ref: refs/heads/real\x00\n",
			"ref: config\n",
			"ref: refs/\n",
			"ref: refs/heads/sym_escape\n",
			"ref: refs/heads/sym_internal\n",
			"ref: refs/heads/adir\n",
			"ref: refs/heads/big\n",
			"not-a-sha\n",
		}
		for _, headContent := range badHEADs {
			writeTestFile(t, gitDir, "HEAD", headContent)
			if got := ReadHeadSHAFast(gitDir, gitDir); got != "" {
				t.Errorf("ReadHeadSHAFast(%q) = %q, want empty", headContent, got)
			}
		}

		// Symlinked HEAD itself must also be rejected.
		if err := os.Remove(filepath.Join(gitDir, "HEAD")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secretPath, filepath.Join(gitDir, "HEAD")); err != nil {
			t.Fatal(err)
		}
		if got := ReadHeadSHAFast(gitDir, gitDir); got != "" {
			t.Errorf("ReadHeadSHAFast(symlink HEAD) = %q, want empty", got)
		}
	})

	t.Run("isolated_git_blocks_fsmonitor_and_control_paths", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		gitRun(t, repo, "init", "-q")
		marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
		writeTestFile(t, repo, "a.go", "package a\n")
		writeTestFile(t, repo, "b.go", "package b\n")
		commitWithTime(t, repo, 1700001000, "init")
		gitRun(t, repo, "config", "core.fsmonitor", "touch "+marker)
		gitRun(t, repo, "config", "filter.evil.clean", "touch "+marker+".filter")
		gitRun(t, repo, "config", "filter.evil.required", "true")
		if _, err := MineIncremental(context.Background(), repo, ""); err != nil {
			t.Fatalf("MineIncremental: %v", err)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("MineIncremental executed repo-local core.fsmonitor hook")
		}
		if _, err := os.Stat(marker + ".filter"); err == nil {
			t.Fatalf("MineIncremental executed repo-local filter.evil.clean hook")
		}
		cmd, err := IsolatedGitCommand(context.Background(), repo, "status")
		if err != nil {
			t.Fatalf("IsolatedGitCommand with filter: %v", err)
		}
		joined := strings.Join(cmd.Args, " ")
		if !strings.Contains(joined, "filter.evil.clean=") || !strings.Contains(joined, "filter.evil.required=false") || !strings.Contains(joined, "diff.external=") {
			t.Fatalf("IsolatedGitCommand missing filter/diff.external neutralization: %v", cmd.Args)
		}
		for _, bad := range []string{"foo\nbar.go", "foo\x1b[31m.go", "foo\rbar.go"} {
			if got := normalizeCoChangePath(bad); got != "" {
				t.Errorf("normalizeCoChangePath(%q) = %q, want empty", bad, got)
			}
		}
	})
}
