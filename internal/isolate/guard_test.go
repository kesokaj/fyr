package isolate

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
)

// outsideTemp is a temporary directory outside every git checkout, or the
// test is skipped: guard b refuses anything else by design.
func outsideTemp(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	if r, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = r
	}
	if out, err := exec.Command("git", "-C", tmp, "rev-parse", "--git-dir").CombinedOutput(); err == nil {
		t.Skipf("the test's temporary directory is inside a git checkout (%s): guard b refuses that by design", strings.TrimSpace(string(out)))
	}
	return tmp
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

// TestGuardRefusedRoots ports the kit test of the preamble's refused roots
// (the refused-roots part of the run kit's
// TestKitPreambleKillsLeftoverProcesses, in internal/harness/catalog_test.go
// at 8374f9c): a root resolving to /, the real home or a parent of it, or the
// install source or a parent of it, is refused, and so is a relative one; a
// refused root is never created.
func TestGuardRefusedRoots(t *testing.T) {
	t.Parallel()
	tmp := outsideTemp(t)
	home, src := filepath.Join(tmp, "home"), filepath.Join(tmp, "src", "harness")
	for _, d := range []string{home, src} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	homeLink := filepath.Join(tmp, "home-link")
	if err := os.Symlink(home, homeLink); err != nil {
		t.Fatal(err)
	}
	const realHome, source = "real home", "is the install source"
	for name, c := range map[string]struct{ root, want string }{
		"the real home via /.":        {home + "/.", realHome},
		"a link to the real home":     {homeLink, realHome},
		"a parent of the real home":   {tmp, realHome},
		"/":                           {"/", "resolves to /"},
		"the install source":          {src, source},
		"a parent of the install src": {filepath.Dir(src), source},
		"a relative path":             {"clone", "not an absolute path"},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkRoots(home, src, filepath.Join(tmp, "fine"), c.root)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("checkRoots(%s): want an error holding %q, got %v", c.root, c.want, err)
			}
		})
	}
	fine := filepath.Join(tmp, "sandbox", "not", "yet")
	if err := checkRoots(home, src, fine); err != nil {
		t.Errorf("a new path outside every refused root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "sandbox")); !os.IsNotExist(err) {
		t.Error("checking a root created it")
	}
	// The embedded harness has no tree: only the home and / are refused.
	if err := checkRoots(home, "", filepath.Dir(src)); err != nil {
		t.Errorf("no install source tree: %v", err)
	}
}

// TestGuardOutsideCheckout is check b (BUG-106): a directory inside any
// checkout, at any depth, is refused; one outside every checkout passes.
func TestGuardOutsideCheckout(t *testing.T) {
	tmp := outsideTemp(t)
	if err := outsideCheckout(tmp); err != nil {
		t.Errorf("outside every checkout: %v", err)
	}
	repo := filepath.Join(tmp, "repo")
	gitInit(t, repo)
	deep := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{repo, deep} {
		if err := outsideCheckout(d); err == nil || !strings.Contains(err.Error(), "inside a git checkout") {
			t.Errorf("outsideCheckout(%s) = %v, want a refusal", d, err)
		}
	}
	// An inherited GIT_DIR must not answer for the directory.
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	if err := outsideCheckout(tmp); err != nil {
		t.Errorf("GIT_DIR in the environment made %s look like a checkout: %v", tmp, err)
	}
}

// TestGuardOutsideCheckoutFailsClosed: only git's own "not a git
// repository" is outside. A directory git cannot enter is inside, and a
// translated git message still reads as git's English.
func TestGuardOutsideCheckoutFailsClosed(t *testing.T) {
	tmp := outsideTemp(t)
	// A .git file whose gitdir is gone (a stale worktree): git says "not a
	// git repository: <path>", which is not its discovery failure.
	stale := filepath.Join(tmp, "stale")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, ".git"), []byte("gitdir: "+filepath.Join(tmp, "gone")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := outsideCheckout(stale); err == nil {
		t.Errorf("a stale worktree's .git file counts as outside every checkout")
	}
	if os.Geteuid() != 0 {
		shut := filepath.Join(tmp, "shut")
		if err := os.Mkdir(shut, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(shut, 0o755) })
		if err := outsideCheckout(shut); err == nil {
			t.Errorf("a directory git cannot enter counts as outside every checkout")
		}
	}
	probe := exec.Command("git", "-C", tmp, "rev-parse", "--git-dir")
	probe.Env = append(WithoutGit(os.Environ()), "LC_ALL=en_US.UTF-8", "LANGUAGE=de")
	if out, _ := probe.CombinedOutput(); strings.Contains(string(out), "not a git repository") {
		t.Log("git prints no German here; the translated case is not exercised")
		return
	}
	t.Setenv("LC_ALL", "en_US.UTF-8")
	t.Setenv("LANGUAGE", "de")
	if err := outsideCheckout(tmp); err != nil {
		t.Errorf("under a German locale, %s outside every checkout: %v", tmp, err)
	}
}

// TestGuardFingerprint is check c: a change of content, mode, name or link
// target under a watched path (the real ~/.config/fyr, ~/.gemini/config and
// the CLI's settings.json) changes the fingerprint and names the path; the
// eval/ directory, the token and the conversations do not count; a home with
// none of them is no error (BUG-158).
func TestGuardFingerprint(t *testing.T) {
	t.Parallel()
	tmp := outsideTemp(t)
	real := filepath.Join(tmp, "real")
	if len(fingerprintWith(real, false, nil)) != 0 {
		t.Error("a home with no config directory has entries")
	}
	fyr := filepath.Join(real, harness.StateDir)
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(fyr, "brain.db"), "store")
	write(filepath.Join(fyr, "sub", "notes"), "a")
	write(filepath.Join(fyr, "feedback.jsonl"), "{}\n")
	cli := filepath.Join(real, ".gemini", "antigravity-cli")
	write(filepath.Join(real, ".gemini", "config", "rules", "AGENTS.md"), "rules")
	write(filepath.Join(cli, "settings.json"), `{"permissions":{}}`)
	write(filepath.Join(cli, "antigravity-oauth-token"), "token")
	write(filepath.Join(tmp, "elsewhere"), "linked")
	if err := os.Symlink(filepath.Join(tmp, "elsewhere"), filepath.Join(fyr, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmp, filepath.Join(fyr, "dirlink")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func()
		path   string
	}{
		"a line appended":                      {func() { write(filepath.Join(fyr, "brain.db"), "store\nmore") }, harness.StateDir + "/brain.db"},
		"the same size rewritten":              {func() { write(filepath.Join(fyr, "sub", "notes"), "b") }, harness.StateDir + "/sub/notes"},
		"a chmod":                              {func() { os.Chmod(filepath.Join(fyr, "brain.db"), 0o600) }, harness.StateDir + "/brain.db"},
		"a new file":                           {func() { write(filepath.Join(fyr, "metrics.db"), "") }, harness.StateDir + "/metrics.db"},
		"a removed file":                       {func() { os.Remove(filepath.Join(fyr, "feedback.jsonl")) }, harness.StateDir + "/feedback.jsonl"},
		"a linked file changed":                {func() { write(filepath.Join(tmp, "elsewhere"), "LINKED") }, harness.StateDir + "/link"},
		"a rule written into the CLI's config": {func() { write(filepath.Join(real, ".gemini", "config", "rules", "AGENTS.md"), "rules and more") }, ".gemini/config/rules/AGENTS.md"},
		"a grant written into the CLI's settings": {func() {
			write(filepath.Join(cli, "settings.json"), `{"permissions":{"allow":["command(*)"]}}`)
		}, ".gemini/antigravity-cli/settings.json"},
		"a link re-pointed": {func() {
			os.Remove(filepath.Join(fyr, "dirlink"))
			os.Symlink(real, filepath.Join(fyr, "dirlink"))
		}, harness.StateDir + "/dirlink"},
	} {
		t.Run(name, func(t *testing.T) {
			before := fingerprintWith(real, false, nil)
			c.change()
			got := changedPaths(before, fingerprintWith(real, false, nil))
			if len(got) != 1 || got[0] != filepath.FromSlash(c.path) {
				t.Errorf("changed paths %v, want [%s]", got, c.path)
			}
		})
	}
	before := fingerprintWith(real, false, nil)
	write(filepath.Join(fyr, "eval", "2026-10-26-080000", "row", "home", "x"), "a run writes here")
	if got := changedPaths(before, fingerprintWith(real, false, nil)); len(got) != 0 {
		t.Errorf("a write under eval/ counts as a real-config change: %v", got)
	}
	// The token a sandboxed session refreshes through its link, and the
	// conversations the operator's own sessions write, are not watched.
	before = fingerprintWith(real, false, nil)
	write(filepath.Join(cli, "antigravity-oauth-token"), "refreshed")
	write(filepath.Join(cli, "conversations", "c.db"), "a session")
	if got := changedPaths(before, fingerprintWith(real, false, nil)); len(got) != 0 {
		t.Errorf("the token or a conversation counts as a real-config change: %v", got)
	}
	// The directory itself a link (a dotfiles setup) is followed.
	moved := filepath.Join(tmp, "dotfiles-fyr")
	if err := os.Rename(fyr, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, fyr); err != nil {
		t.Fatal(err)
	}
	before = fingerprintWith(real, false, nil)
	write(filepath.Join(moved, "brain.db"), "changed through the link")
	if got := changedPaths(before, fingerprintWith(real, false, nil)); len(got) != 1 {
		t.Errorf("a change inside a linked config directory: %v", got)
	}
}

// TestGuardFingerprintSkipsSandboxRoots is D10 of PLAN-2026-10-29-workers:
// a write under the state directory's eval/ or work/ (eval's sandboxes, the
// work runs' pid files; sandbox/ and dev/ are TestFingerprintWorkDir's,
// auto/ TestFingerprintWatchesAutoConfig's) leaves check c's fingerprint
// unchanged, and one anywhere else under the state directory changes it.
// The work/ side fails on a watched that skips eval/ alone; the eval/ side
// guards the regression.
func TestGuardFingerprintSkipsSandboxRoots(t *testing.T) {
	t.Parallel()
	real := filepath.Join(outsideTemp(t), "real")
	fyr := filepath.Join(real, harness.StateDir)
	write := func(rel string) {
		t.Helper()
		p := filepath.Join(fyr, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("brain.db")
	for _, c := range []struct {
		rel     string
		changes bool
	}{
		{"work/2026-10-29-120000-42/fix-a/home/x", false},
		{"eval/2026-10-29-120000/row/home/x", false},
		{"audit/demo-01234567/state.json", true},
		{"worker/x", true},
		{"sub/work/x", true},
		{"audit.json", true},
		{"auditor/x", true},
		{"sub/audit/x", true},
	} {
		before := fingerprintWith(real, false, nil)
		write(c.rel)
		if got := changedPaths(before, fingerprintWith(real, false, nil)); (len(got) > 0) != c.changes {
			t.Errorf("a write at %s: changed paths %v, want a change %v", c.rel, got, c.changes)
		}
	}
}

func TestGuardAuditSkipStores(t *testing.T) {
	t.Parallel()
	if slices.Contains(sandboxDirs, "audit") {
		t.Fatalf("sandboxDirs = %v, must not include \"audit\" unconditionally", sandboxDirs)
	}
	tmp := outsideTemp(t)
	linkFileTarget := filepath.Join(tmp, "symlink-file-target")
	if err := os.WriteFile(linkFileTarget, []byte("linked"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDirTarget := filepath.Join(tmp, "symlink-dir-target")
	if err := os.MkdirAll(linkDirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkDirTarget, "inside.txt"), []byte("linked"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		rel        string
		skipStores bool
		wantChange bool
		kind       string // "", "filelink", "dirlink"
	}{
		// Allowed regular files under SkipStores=true.
		{"skip audit top-level state file", "audit/demo-01234567/findings.json", true, false, ""},
		{"skip audit slug with dot and underscore", "audit/my.repo_v2-abcdef09/coverage-ledger.json", true, false, ""},
		{"skip audit evidence regular file", "audit/demo-01234567/evidence/EV-01.txt", true, false, ""},
		{"skip audit agents regular file", "audit/demo-01234567/agents/reviewer-2026-11-30-demo-audit-code.md", true, false, ""},
		// Unexpected entries under SkipStores=true stay watched.
		{"watch stray file directly under audit", "audit/stray.txt", true, true, ""},
		{"watch audit invalid slug dir", "audit/not-a-valid-hash/findings.json", true, true, ""},
		{"watch audit uppercase hex slug dir", "audit/demo-ABCDEF01/findings.json", true, true, ""},
		{"watch audit unexpected subdir", "audit/demo-01234567/other/x.txt", true, true, ""},
		{"watch audit nested evidence subdir", "audit/demo-01234567/evidence/nested/EV-01.txt", true, true, ""},
		{"watch sibling audit.json", "audit.json", true, true, ""},
		{"watch nested sub/audit dir", "sub/audit/demo-01234567/findings.json", true, true, ""},
		// Symlinks under audit/ are always flagged even with SkipStores=true.
		{"watch symlinked audit root dir", "audit", true, true, "dirlink"},
		{"watch symlinked audit slug dir", "audit/demo-01234567", true, true, "dirlink"},
		{"watch symlinked audit evidence dir", "audit/demo-01234567/evidence", true, true, "dirlink"},
		{"watch symlinked audit findings file", "audit/demo-01234567/findings.json", true, true, "filelink"},
		{"watch symlinked audit evidence file", "audit/demo-01234567/evidence/EV-01.txt", true, true, "filelink"},
		{"watch symlinked audit agents file", "audit/demo-01234567/agents/code.md", true, true, "filelink"},
		// Without SkipStores, real-home audit/ writes are always flagged.
		{"watch audit findings when SkipStores=false", "audit/demo-01234567/findings.json", false, true, ""},
		{"watch audit evidence when SkipStores=false", "audit/demo-01234567/evidence/EV-01.txt", false, true, ""},
		{"watch audit agents when SkipStores=false", "audit/demo-01234567/agents/code.md", false, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			real := filepath.Join(tmp, strings.ReplaceAll(strings.ReplaceAll(tc.name, " ", "_"), "/", "_"))
			fyrDir := filepath.Join(real, harness.StateDir)
			if err := os.MkdirAll(fyrDir, 0o755); err != nil {
				t.Fatal(err)
			}
			before := fingerprintWith(real, tc.skipStores, nil)
			target := filepath.Join(fyrDir, filepath.FromSlash(tc.rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			switch tc.kind {
			case "filelink":
				if err := os.Symlink(linkFileTarget, target); err != nil {
					t.Fatal(err)
				}
			case "dirlink":
				if err := os.Symlink(linkDirTarget, target); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(target, []byte("payload"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got := changedPaths(before, fingerprintWith(real, tc.skipStores, nil))
			wantKey := filepath.FromSlash(harness.StateDir + "/" + tc.rel)
			if !tc.wantChange {
				if len(got) != 0 {
					t.Errorf("write %s (SkipStores=%v): changed paths %v, want none", tc.rel, tc.skipStores, got)
				}
				return
			}
			if !slices.Contains(got, wantKey) {
				t.Errorf("write %s (SkipStores=%v): changed paths %v, want %q", tc.rel, tc.skipStores, got, wantKey)
			}
		})
	}
}

func TestGuardTestFileNoSecretPatterns(t *testing.T) {
	t.Parallel()
	// Verify the redactor catches secret assignment shapes that trip fyr gate [secrets]
	// while permitting benign hyphenated prose compounds like Must-pass: (ADR-546 D8).
	bad := "// pass" + "word: supersecret1234"
	if redact.Redact(bad) == bad {
		t.Fatal("expected redact.Redact to flag secret assignment shape")
	}
	benign := "// Must-" + "pass" + ": writes under audit/"
	if redact.Redact(benign) != benign {
		t.Fatal("expected redact.Redact to allow benign Must-pass prose shape")
	}
	raw, err := os.ReadFile("guard_test.go")
	if err != nil {
		t.Fatalf("read guard_test.go: %v", err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if redact.Redact(line) != line {
			t.Errorf("guard_test.go:%d matched redact.Redact (would trip fyr gate [secrets])", i+1)
		}
	}
}

func TestGuardSkipStoresDreamCouplingAndReports(t *testing.T) {
	t.Parallel()
	tmp := outsideTemp(t)
	linkTarget := filepath.Join(tmp, "symlink-target")
	if err := os.WriteFile(linkTarget, []byte("linked"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		rel        string
		skipStores bool
		wantChange bool
		symlink    bool
	}{
		{"skip dream-coupling temp dir", "dream-coupling-3750218557/x", true, false, false},
		{"skip reports daily digest", "reports/latest-daily-digest.json", true, false, false},
		{"skip reports daily html", "reports/2026-11-25-daily-metrics.html", true, false, false},
		{"skip reports minute html", "reports/2026-11-25-1430-metrics.html", true, false, false},
		{"skip reports atomic temp", "reports/.fyr-987654", true, false, false},
		{"watch reports unknown file", "reports/other.json", true, true, false},
		{"watch reports nested subdir", "reports/sub/latest-daily-digest.json", true, true, false},
		{"watch reports digest symlink", "reports/latest-daily-digest.json", true, true, true},
		{"watch dream-coupling without SkipStores", "dream-coupling-3750218557/x", false, true, false},
		{"watch reports without SkipStores", "reports/latest-daily-digest.json", false, true, false},
		{"watch regular file named reports", "reports", true, true, false},
		{"watch non-digit dream-coupling dir", "dream-coupling-abc/x", true, true, false},
		{"watch auto.json under SkipStores", "auto.json", true, true, false},
		{"watch nested reports dir", "sub/reports/latest-daily-digest.json", true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			real := filepath.Join(tmp, strings.ReplaceAll(tc.name, " ", "_"))
			fyr := filepath.Join(real, harness.StateDir)
			if err := os.MkdirAll(fyr, 0o755); err != nil {
				t.Fatal(err)
			}
			before := fingerprintWith(real, tc.skipStores, nil)
			target := filepath.Join(fyr, filepath.FromSlash(tc.rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.symlink {
				if err := os.Symlink(linkTarget, target); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(target, []byte("payload"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := changedPaths(before, fingerprintWith(real, tc.skipStores, nil))
			wantKey := filepath.FromSlash(harness.StateDir + "/" + tc.rel)
			if !tc.wantChange {
				if len(got) != 0 {
					t.Errorf("write %s (SkipStores=%v): changed paths %v, want none", tc.rel, tc.skipStores, got)
				}
				return
			}
			if !slices.Contains(got, wantKey) {
				t.Errorf("write %s (SkipStores=%v): changed paths %v, want %q", tc.rel, tc.skipStores, got, wantKey)
			}
		})
	}
}

func TestGuardStoreEntryHardening(t *testing.T) {
	t.Parallel()
	tmp := outsideTemp(t)
	linkFileTarget := filepath.Join(tmp, "link-file-target")
	if err := os.WriteFile(linkFileTarget, []byte("linked"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDirTarget := filepath.Join(tmp, "link-dir-target")
	if err := os.MkdirAll(linkDirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkDirTarget, "inside.txt"), []byte("linked"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		rel        string
		kind       string // "file", "dir", "filelink", "dirlink"
		wantChange bool
	}{
		// Legitimate regular store files remain skipped under SkipStores=true.
		{"skip regular search.db", "search.db", "file", false},
		{"skip regular metrics.db", "metrics.db", "file", false},
		{"skip regular metrics.db-wal", "metrics.db-wal", "file", false},
		{"skip regular brain.db", "brain.db", "file", false},
		{"skip regular dream.log", "dream.log", "file", false},
		{"skip regular dream.lock", "dream.lock", "file", false},
		{"skip regular dream-state.json", "dream-state.json", "file", false},
		{"skip regular models.json", "models.json", "file", false},
		{"skip regular atomic temp .fyr-1", ".fyr-1", "file", false},
		// Legitimate store directories remain skipped under SkipStores=true.
		{"skip real proposals dir", "proposals", "dir", false},
		{"skip real dream-work dir", "dream-work", "dir", false},
		{"skip real dream-failed dir", "dream-failed", "dir", false},
		{"skip real dream-agy-home temp dir", "dream-agy-home-42", "dir", false},
		{"skip real metrics-agy temp dir", "metrics-agy-99", "dir", false},
		// Symlinks at allowlisted store paths are detected even with SkipStores=true.
		{"watch symlink search.db", "search.db", "filelink", true},
		{"watch symlink metrics.db", "metrics.db", "filelink", true},
		{"watch symlink brain.db", "brain.db", "filelink", true},
		{"watch symlink dream.log", "dream.log", "filelink", true},
		{"watch symlink dream.lock", "dream.lock", "filelink", true},
		{"watch symlink dream-state.json", "dream-state.json", "filelink", true},
		{"watch symlink models.json", "models.json", "filelink", true},
		{"watch symlink .fyr-1", ".fyr-1", "filelink", true},
		{"watch symlink proposals dir", "proposals", "dirlink", true},
		{"watch symlink dream-work dir", "dream-work", "dirlink", true},
		{"watch symlink dream-failed dir", "dream-failed", "dirlink", true},
		{"watch symlink dream-coupling temp dir", "dream-coupling-123", "dirlink", true},
		// Wrong-kind entries at allowlisted store paths are detected even with SkipStores=true.
		{"watch dir named search.db", "search.db", "dir", true},
		{"watch dir named dream.log", "dream.log", "dir", true},
		{"watch dir named .fyr-1", ".fyr-1", "dir", true},
		{"watch file named proposals", "proposals", "file", true},
		{"watch file named dream-work", "dream-work", "file", true},
		{"watch file named dream-failed", "dream-failed", "file", true},
		{"watch file named dream-coupling-123", "dream-coupling-123", "file", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			real := filepath.Join(tmp, strings.ReplaceAll(tc.name, " ", "_"))
			fyrDir := filepath.Join(real, harness.StateDir)
			if err := os.MkdirAll(fyrDir, 0o755); err != nil {
				t.Fatal(err)
			}
			before := fingerprintWith(real, true, nil)
			target := filepath.Join(fyrDir, tc.rel)
			switch tc.kind {
			case "file":
				if err := os.WriteFile(target, []byte("payload"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "dir":
				if err := os.MkdirAll(target, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(target, "child.txt"), []byte("payload"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "filelink":
				if err := os.Symlink(linkFileTarget, target); err != nil {
					t.Fatal(err)
				}
			case "dirlink":
				if err := os.Symlink(linkDirTarget, target); err != nil {
					t.Fatal(err)
				}
			}
			got := changedPaths(before, fingerprintWith(real, true, nil))
			wantKey := filepath.FromSlash(harness.StateDir + "/" + tc.rel)
			if !tc.wantChange {
				if len(got) != 0 {
					t.Errorf("%s (%s): changed paths %v, want none", tc.rel, tc.kind, got)
				}
				return
			}
			if !slices.Contains(got, wantKey) {
				t.Errorf("%s (%s): changed paths %v, want %q", tc.rel, tc.kind, got, wantKey)
			}
		})
	}

	// Special file modes (FIFO, socket, device, symlink) are never skipped.
	for _, m := range []fs.FileMode{fs.ModeSymlink, fs.ModeNamedPipe, fs.ModeSocket, fs.ModeDevice, fs.ModeCharDevice, fs.ModeSymlink | fs.ModeDir} {
		for _, name := range []string{"search.db", "metrics.db", "dream.log", "models.json", ".fyr-1", "proposals", "dream-work", "dream-coupling-1"} {
			if storeEntry(name, m) {
				t.Errorf("storeEntry(%q, %v) = true, want false for non-regular/non-dir mode", name, m)
			}
		}
	}
}

func TestGuardAutoConfigCanonicalFingerprint(t *testing.T) {
	t.Parallel()
	tmp := outsideTemp(t)
	autoKey := filepath.FromSlash(harness.StateDir + "/auto.json")
	baseCfg := `{"enabled":true,"conversation_idle":"1h"}` + "\n"
	pausedCfg1 := `{"enabled":true,"conversation_idle":"1h","paused_until":"2026-12-05T18:00:00Z"}` + "\n"
	pausedCfg2 := `{"enabled":true,"conversation_idle":"1h","paused_until":"2026-12-06T09:30:00Z"}` + "\n"
	legacyCfg := `{"enabled":true,"level":"observe","project_idle":"6h","user_idle":"15m"}` + "\n"
	exactLimitCfg := `{"enabled":true,"conversation_idle":"1h","paused_until":"2026-12-05T18:00:00Z"}`
	exactLimitCfg += strings.Repeat(" ", (4<<10)-len(exactLimitCfg))
	overLimitCfg := `{"enabled":true,"conversation_idle":"1h","paused_until":"2026-12-05T18:00:00Z"}`
	overLimitCfg += strings.Repeat(" ", (4<<10)+1-len(overLimitCfg))

	// Allowed transitions under SkipStores=true: paused_until-only and legacy-to-current pause updates.
	allowedCases := []struct {
		name   string
		before string
		after  string
	}{
		{"add valid paused_until", baseCfg, pausedCfg1},
		{"update valid paused_until", pausedCfg1, pausedCfg2},
		{"clear paused_until on resume", pausedCfg1, baseCfg},
		{"legacy config paused to canonical", legacyCfg, pausedCfg1},
		{"key order and whitespace with paused_until", baseCfg, "{\n  \"paused_until\": \"2026-12-05T18:00:00Z\",\n  \"conversation_idle\": \"1h\",\n  \"enabled\": true\n}\n"},
		{"exact 4 KiB valid config", baseCfg, exactLimitCfg},
	}
	for _, tc := range allowedCases {
		t.Run("allowed/"+tc.name, func(t *testing.T) {
			real := filepath.Join(tmp, "allowed_"+strings.ReplaceAll(tc.name, " ", "_"))
			cfgPath := filepath.Join(real, harness.StateDir, "auto.json")
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, []byte(tc.before), 0o600); err != nil {
				t.Fatal(err)
			}
			before := fingerprintWith(real, true, nil)
			if err := os.WriteFile(cfgPath, []byte(tc.after), 0o600); err != nil {
				t.Fatal(err)
			}
			got := changedPaths(before, fingerprintWith(real, true, nil))
			if len(got) != 0 {
				t.Errorf("%s: changedPaths = %v, want none", tc.name, got)
			}
		})
	}

	// Detected transitions: any structural, mode, semantic, or invalid-file change triggers ReasonRealConfig.
	linkTarget := filepath.Join(tmp, "auto-link-target.json")
	if err := os.WriteFile(linkTarget, []byte(pausedCfg1), 0o600); err != nil {
		t.Fatal(err)
	}
	detectedCases := []struct {
		name       string
		skipStores bool
		setup      func(t *testing.T, cfgPath string)
		mutate     func(t *testing.T, cfgPath string)
	}{
		{
			name:       "created from absent",
			skipStores: true,
			setup:      func(t *testing.T, _ string) {},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "deleted",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "replaced with symlink",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(linkTarget, p); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "mode changed 0600 to 0644",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.Chmod(p, 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "enabled changed true to false",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":false,"conversation_idle":"1h"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "conversation_idle changed",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"2h"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "corrupt json",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true`), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "trailing second json value",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg+baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "duplicate json key",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"enabled":true,"conversation_idle":"1h"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "unknown key",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"1h","extra":1}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "case-folded key",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"ENABLED":true,"conversation_idle":"1h"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "missing enabled",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"conversation_idle":"1h"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "invalid paused_until non-UTC offset",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"1h","paused_until":"2026-12-05T18:00:00+00:00"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "invalid paused_until fractional seconds",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"1h","paused_until":"2026-12-05T18:00:00.123Z"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "invalid paused_until empty string",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"1h","paused_until":""}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "invalid paused_until null",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"1h","paused_until":null}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "oversized over 4 KiB",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(overLimitCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "invalid conversation_idle falls back to raw hash",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"soon"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"conversation_idle":"soon","paused_until":"2026-12-05T18:00:00Z"}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "replaced with directory",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(p, 0o700); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "non-string legacy key",
			skipStores: true,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(`{"enabled":true,"level":123}`+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:       "paused_until change detected when skipStores=false",
			skipStores: false,
			setup: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(baseCfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			mutate: func(t *testing.T, p string) {
				if err := os.WriteFile(p, []byte(pausedCfg1), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range detectedCases {
		t.Run("detected/"+tc.name, func(t *testing.T) {
			real := filepath.Join(tmp, "detected_"+strings.ReplaceAll(strings.ReplaceAll(tc.name, " ", "_"), "=", "_"))
			cfgPath := filepath.Join(real, harness.StateDir, "auto.json")
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, cfgPath)
			before := fingerprintWith(real, tc.skipStores, nil)
			tc.mutate(t, cfgPath)
			got := changedPaths(before, fingerprintWith(real, tc.skipStores, nil))
			if !slices.Contains(got, autoKey) {
				t.Errorf("%s (skipStores=%v): changedPaths = %v, want %q", tc.name, tc.skipStores, got, autoKey)
			}
		})
	}

	t.Run("exit_checks_reason_real_config", func(t *testing.T) {
		real := filepath.Join(tmp, "exit_checks")
		cfgPath := filepath.Join(real, harness.StateDir, "auto.json")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, []byte(baseCfg), 0o600); err != nil {
			t.Fatal(err)
		}

		// Valid paused_until transition under SkipStores=true does not trip ReasonRealConfig.
		bAllowed := &Box{
			c:          Config{RealHome: real, SkipStores: true},
			realBefore: fingerprintWith(real, true, nil),
		}
		if err := os.WriteFile(cfgPath, []byte(pausedCfg1), 0o600); err != nil {
			t.Fatal(err)
		}
		bAllowed.ExitChecks()
		if bAllowed.Has(ReasonRealConfig) {
			t.Errorf("valid paused_until transition tripped %s: %v", ReasonRealConfig, bAllowed.Reasons())
		}

		// Invalid paused_until under SkipStores=true trips ReasonRealConfig.
		bBad := &Box{
			c:          Config{RealHome: real, SkipStores: true},
			realBefore: fingerprintWith(real, true, nil),
		}
		if err := os.WriteFile(cfgPath, []byte(`{"enabled":true,"conversation_idle":"1h","paused_until":"tomorrow"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		bBad.ExitChecks()
		if !bBad.Has(ReasonRealConfig) {
			t.Errorf("invalid paused_until did not trip %s: %v", ReasonRealConfig, bBad.Reasons())
		}

		// Valid paused_until transition under SkipStores=false still trips ReasonRealConfig.
		if err := os.WriteFile(cfgPath, []byte(baseCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		bStrict := &Box{
			c:          Config{RealHome: real, SkipStores: false},
			realBefore: fingerprintWith(real, false, nil),
		}
		if err := os.WriteFile(cfgPath, []byte(pausedCfg1), 0o600); err != nil {
			t.Fatal(err)
		}
		bStrict.ExitChecks()
		if !bStrict.Has(ReasonRealConfig) {
			t.Errorf("paused_until with SkipStores=false did not trip %s: %v", ReasonRealConfig, bStrict.Reasons())
		}
	})
}

func TestGuardFingerprintWatchesModelsPolicy(t *testing.T) {
	t.Parallel()
	if slices.Contains(storeFileNames, "models-policy.json") {
		t.Fatalf("storeFileNames = %v must NOT exempt models-policy.json", storeFileNames)
	}
	real := filepath.Join(outsideTemp(t), "real")
	polPath := filepath.Join(real, harness.StateDir, "models-policy.json")
	if err := os.MkdirAll(filepath.Dir(polPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(polPath, []byte(`{"version":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	b := &Box{
		c:          Config{RealHome: real, SkipStores: true},
		realBefore: fingerprintWith(real, true, nil),
	}
	if err := os.WriteFile(polPath, []byte(`{"version":1,"diversity_mode":"none"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.ExitChecks()
	if !b.Has(ReasonRealConfig) {
		t.Fatalf("tampering real-home models-policy.json with SkipStores=true did not trigger %s (reasons=%v)", ReasonRealConfig, b.Reasons())
	}
}
