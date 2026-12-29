package main

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
)

// TestRecordBodyFileAndOut tests --body-file on record add and edit, and
// --out on record get: regular-file and scratch-path guards, symlink and FIFO
// refusals, piped-stdin refusal, size and redactor parity with stdin, and
// round-trip editing without the get header line.
func TestRecordBodyFileAndOut(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	dir := t.TempDir()
	writeFile := func(name, text string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	body1 := "# Plan\n\n- [ ] first box\n"
	good := writeFile("plan.md", body1)
	id, err := recordCmd(t, "", "record", "add", "plan", "--id", "PLAN-2026-11-03-speed", "--title", "Speed plan", "--body-file", good, "-C", root, "--home", home)
	if err != nil || strings.TrimSpace(id) != "PLAN-2026-11-03-speed" {
		t.Fatalf("add --body-file: %v %q", err, id)
	}

	// record get --out writes the body only, creating subdirectories under
	// .agents/scratch/, and round-trips through record edit --body-file.
	relOut := ".agents/scratch/sub/plan.md"
	if out, err := recordCmd(t, "", "record", "get", "PLAN-2026-11-03-speed", "--out", relOut, "-C", root, "--home", home); err != nil || out != "" {
		t.Fatalf("get --out relative: %v %q", err, out)
	}
	gotBytes, err := os.ReadFile(filepath.Join(root, relOut))
	if err != nil {
		t.Fatalf("read --out file: %v", err)
	}
	if string(gotBytes) != body1 {
		t.Fatalf("--out wrote %q, want body only %q", string(gotBytes), body1)
	}

	// Absolute path under the checkout's .agents/scratch/ also works (even on
	// macOS where root is /var/... and git's toplevel is /private/var/...).
	absOut := filepath.Join(root, ".agents", "scratch", "abs-plan.md")
	edited := strings.Replace(string(gotBytes), "- [ ] first box", "- [x] first box", 1)
	if err := os.WriteFile(filepath.Join(root, relOut), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "record", "edit", "PLAN-2026-11-03-speed", "--body-file", filepath.Join(root, relOut), "-C", root, "--home", home); err != nil {
		t.Fatalf("edit --body-file: %v %q", err, out)
	}
	if out, err := recordCmd(t, "", "record", "get", "PLAN-2026-11-03-speed", "--out", absOut, "-C", root, "--home", home); err != nil || out != "" {
		t.Fatalf("get --out absolute: %v %q", err, out)
	}
	if b, err := os.ReadFile(absOut); err != nil || string(b) != edited {
		t.Fatalf("after edit --body-file, get --out = %q (%v), want %q", string(b), err, edited)
	}
	oldF, err := os.Open(absOut)
	if err != nil {
		t.Fatal(err)
	}
	defer oldF.Close()
	oldFi, err := oldF.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "record", "get", "PLAN-2026-11-03-speed", "--out", absOut, "-C", root, "--home", home); err != nil || out != "" {
		t.Fatalf("get --out overwrite: %v %q", err, out)
	}
	if newFi, err := os.Lstat(absOut); err != nil || os.SameFile(oldFi, newFi) {
		t.Errorf("get --out overwrite reused the old inode instead of Remove + O_CREATE|O_EXCL: err=%v", err)
	}

	// Redactor warning parity with stdin on both add and edit.
	var warnBuf bytes.Buffer
	restoreWarn := withCLITestOverride(home, func(ov *cliTestOverride) { ov.stderr = &warnBuf })
	defer restoreWarn()
	secretFile := writeFile("secret.md", "line one\n-----BEGIN OPENSSH PRIVATE KEY-----\n")
	if out, err := recordCmd(t, "", "record", "add", "change", "--title", "c", "--body-file", secretFile, "-C", root, "--home", home); err != nil {
		t.Fatalf("add with redactable body-file: %v %q", err, out)
	}
	if !strings.Contains(warnBuf.String(), "first at line 2") {
		t.Errorf("add --body-file did not warn on redactable body: %q", warnBuf.String())
	}
	warnBuf.Reset()
	if out, err := recordCmd(t, "", "record", "edit", "PLAN-2026-11-03-speed", "--body-file", secretFile, "-C", root, "--home", home); err != nil {
		t.Fatalf("edit with redactable body-file: %v %q", err, out)
	}
	if !strings.Contains(warnBuf.String(), "first at line 2") {
		t.Errorf("edit --body-file did not warn on redactable body: %q", warnBuf.String())
	}

	// Refusals for --body-file on add and edit: symlink, directory, FIFO,
	// missing file, empty file, over 1 MiB, NUL byte, control char, piped stdin,
	// and --body + --body-file together on edit.
	linkPath := filepath.Join(dir, "link.md")
	if err := os.Symlink(good, linkPath); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(dir, "fifo.md")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"symlink":   linkPath,
		"directory": dir,
		"fifo":      fifoPath,
		"missing":   filepath.Join(dir, "missing.md"),
		"empty":     writeFile("empty.md", "  \n"),
		"over 1MiB": writeFile("big.md", strings.Repeat("a", (1<<20)+1)),
		"nul byte":  writeFile("nul.md", "hello\x00world\n"),
		"ctrl char": writeFile("ctrl.md", "hello\x07world\n"),
		"empty arg": "",
	} {
		if out, err := recordCmd(t, "", "record", "add", "bug", "--title", "t", "--body-file", p, "-C", root, "--home", home); err == nil {
			t.Errorf("add --body-file %s: succeeded with %q", name, out)
		}
		if out, err := recordCmd(t, "", "record", "edit", "PLAN-2026-11-03-speed", "--body-file", p, "-C", root, "--home", home); err == nil {
			t.Errorf("edit --body-file %s: succeeded with %q", name, out)
		}
	}
	if out, err := recordCmd(t, "piped stdin\n", "record", "add", "bug", "--title", "t", "--body-file", good, "-C", root, "--home", home); exitOf(err) != 1 || !strings.Contains(out, "piped stdin") {
		t.Errorf("add --body-file with piped stdin: exit %d %q", exitOf(err), out)
	}
	if out, err := recordCmd(t, "piped stdin\n", "record", "edit", "PLAN-2026-11-03-speed", "--body-file", good, "-C", root, "--home", home); exitOf(err) != 1 || !strings.Contains(out, "piped stdin") {
		t.Errorf("edit --body-file with piped stdin: exit %d %q", exitOf(err), out)
	}
	// Redirected regular file on stdin (even empty) is also refused with --body-file.
	emptyRedirect := writeFile("redirect.md", "")
	rf, err := os.Open(emptyRedirect)
	if err != nil {
		t.Fatal(err)
	}
	defer rf.Close()
	restoreRF := withCLITestOverride(home, func(ov *cliTestOverride) { ov.stdin = rf })
	var redirectOut bytes.Buffer
	if rerr := run([]string{"record", "add", "bug", "--title", "t", "--body-file", good, "-C", root, "--home", home}, &redirectOut); exitOf(rerr) != 1 || !strings.Contains(redirectOut.String(), "piped stdin") {
		t.Errorf("add --body-file with redirected file stdin: exit %d %q", exitOf(rerr), redirectOut.String())
	}
	restoreRF()

	// An open pipe on stdin with no bytes written must not block --body-file.
	// Keep the write end open until run completes (guarded by a generous deadlock
	// watchdog) so non-blocking completion is proven deterministically under -race.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	restorePipe := withCLITestOverride(home, func(ov *cliTestOverride) { ov.stdin = pr })
	var pipeOut bytes.Buffer
	pipeDone := make(chan error, 1)
	go func() {
		pipeDone <- run([]string{"record", "add", "change", "--title", "idle-pipe", "--body-file", good, "-C", root, "--home", home}, &pipeOut)
	}()
	var pipeErr error
	select {
	case pipeErr = <-pipeDone:
		_ = pw.Close()
	case <-time.After(5 * time.Second):
		_ = pw.Close()
		pipeErr = <-pipeDone
		t.Errorf("add --body-file blocked on idle open pipe on stdin until writer closed: err=%v out=%q", pipeErr, pipeOut.String())
	}
	restorePipe()
	if pipeErr != nil {
		t.Errorf("add --body-file with idle open pipe on stdin: err=%v out=%q", pipeErr, pipeOut.String())
	}

	if out, err := recordCmd(t, "", "record", "edit", "PLAN-2026-11-03-speed", "--body", "--body-file", good, "-C", root, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "not both") {
		t.Errorf("edit --body and --body-file: exit %d %q", exitOf(err), out)
	}
	if out, _ := recordCmd(t, "", "record", "list", "--kind", "bug", "-C", root, "--home", home); strings.TrimSpace(out) != "" {
		t.Errorf("refused add stored a bug record: %q", out)
	}

	// Refusals for record get --out: multiple IDs, missing ID (creates no file),
	// paths outside .agents/scratch/, .. traversal, and symlinks at every level.
	if out, err := recordCmd(t, "", "record", "get", "PLAN-2026-11-03-speed", "CHANGE-001", "--out", ".agents/scratch/two.md", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("get --out with two IDs: exit %d %q", exitOf(err), out)
	}
	noSuchOut := filepath.Join(root, ".agents", "scratch", "nosuch.md")
	if out, err := recordCmd(t, "", "record", "get", "BUG-404", "--out", ".agents/scratch/nosuch.md", "-C", root, "--home", home); exitOf(err) != 1 {
		t.Errorf("get --out missing ID: exit %d %q", exitOf(err), out)
	}
	if _, err := os.Lstat(noSuchOut); !os.IsNotExist(err) {
		t.Errorf("get --out on missing ID created %s: %v", noSuchOut, err)
	}

	scratchLink := filepath.Join(root, ".agents", "scratch", "link-out.md")
	if err := os.Symlink(good, scratchLink); err != nil {
		t.Fatal(err)
	}
	scratchLinkDir := filepath.Join(root, ".agents", "scratch", "linkdir")
	if err := os.Symlink(dir, scratchLinkDir); err != nil {
		t.Fatal(err)
	}
	outsideSecret := writeFile("outside-secret.txt", "do not overwrite\n")
	scratchHardlink := filepath.Join(root, ".agents", "scratch", "hardlink.md")
	if err := os.Link(outsideSecret, scratchHardlink); err != nil {
		t.Fatal(err)
	}
	for name, badOut := range map[string]string{
		"empty":           "",
		"repo root":       "outside.md",
		"dot-agents":      ".agents/outside.md",
		"scratch root":    ".agents/scratch",
		"trailing slash":  ".agents/scratch/sub/",
		"dotdot":          ".agents/scratch/../outside.md",
		"deep dotdot":     ".agents/scratch/sub/../../outside.md",
		"other abs dir":   filepath.Join(dir, ".agents", "scratch", "out.md"),
		"symlink target":  ".agents/scratch/link-out.md",
		"symlink subdir":  ".agents/scratch/linkdir/out.md",
		"hardlink target": ".agents/scratch/hardlink.md",
		"existing subdir": ".agents/scratch/sub",
	} {
		if out, err := recordCmd(t, "", "record", "get", "PLAN-2026-11-03-speed", "--out", badOut, "-C", root, "--home", home); err == nil {
			t.Errorf("get --out %s (%q): succeeded with %q", name, badOut, out)
		}
	}
	if b, err := os.ReadFile(outsideSecret); err != nil || string(b) != "do not overwrite\n" {
		t.Errorf("hardlink target was modified: %q (%v)", string(b), err)
	}
	if helpOut, err := recordCmd(t, "", "help", "record"); err != nil || !strings.Contains(helpOut, "(provenance P) on memory and feedback") {
		t.Errorf("help record missing provenance note: %v %q", err, helpOut)
	}

	// Symlinked .agents/scratch itself is refused.
	if err := os.RemoveAll(filepath.Join(root, ".agents", "scratch")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(root, ".agents", "scratch")); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "record", "get", "PLAN-2026-11-03-speed", "--out", ".agents/scratch/escaped.md", "-C", root, "--home", home); exitOf(err) != 1 {
		t.Errorf("get --out through symlinked .agents/scratch: exit %d %q", exitOf(err), out)
	}
	if _, err := os.Lstat(filepath.Join(dir, "escaped.md")); !os.IsNotExist(err) {
		t.Errorf("get --out wrote through symlinked .agents/scratch")
	}
}

// TestMemoryAddBodyFile tests --body-file on fyr memory add and its refusals on
// memory add and memory show.
func TestMemoryAddBodyFile(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	dir := t.TempDir()
	bodyFile := filepath.Join(dir, "mem.md")
	if err := os.WriteFile(bodyFile, []byte("Integration tests use the real database.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := recordCmd(t, "", "memory", "add", "--type", "feedback", "--name", "no-db-mocks", "--description", "integration tests hit the real database", "--body-file", bodyFile, "-C", root, "--home", home)
	if err != nil || out != "saved MEMORY-no-db-mocks\n" {
		t.Fatalf("memory add --body-file: %v %q", err, out)
	}
	show, err := recordCmd(t, "", "memory", "show", "-C", root, "--home", home)
	if err != nil || !strings.Contains(show, "no-db-mocks (procedural, 1.00)") {
		t.Fatalf("memory show: %v %q", err, show)
	}

	linkFile := filepath.Join(dir, "link.md")
	if err := os.Symlink(bodyFile, linkFile); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "memory", "add", "--type", "feedback", "--name", "bad-link", "--description", "d", "--body-file", linkFile, "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("memory add symlink --body-file: exit %d %q", exitOf(err), out)
	}
	if out, err := recordCmd(t, "piped\n", "memory", "add", "--type", "feedback", "--name", "bad-pipe", "--description", "d", "--body-file", bodyFile, "-C", root, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "piped stdin") {
		t.Errorf("memory add piped stdin + --body-file: exit %d %q", exitOf(err), out)
	}
	if out, err := recordCmd(t, "", "memory", "show", "--body-file", bodyFile, "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("memory show --body-file: exit %d %q", exitOf(err), out)
	}
	if out, err := recordCmd(t, "", "memory", "bogus", "--body-file", filepath.Join(dir, "missing.md"), "-C", root, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "usage: fyr memory") {
		t.Errorf("memory bogus --body-file: exit %d %q, want usage error before opening file", exitOf(err), out)
	}
}

// TestNoRedirectedFyrInstructions pins Item 5 of PLAN-2026-11-02-1806-fyr-speed
// and BUG-501: no harness instruction redirects a file (`< file`) or unquoted
// heredoc (`<<EOF`) into fyr (single-quoted `<<'EOF'` is the ADR-513 1-call
// shell-safe stdin protocol), none tells the caller to strip the header line of
// fyr record get instead of using --out, and handoff's record add passes --id
// so the Kickoff names the stored handoff ID.
func TestNoRedirectedFyrInstructions(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	redirectRe := regexp.MustCompile("`[^`]*\\bfyr\\s+(?:record|memory)\\b[^`]*(?:\\s<\\s|<<)[^`]*`|^\\s*fyr\\s+(?:record|memory)\\b.*(?:\\s<\\s|<<)")
	if !redirectRe.MatchString("fyr memory add <<'EOF' < input.txt") {
		t.Fatal("redirectRe must match mixed heredoc + file redirection")
	}
	if redirectRe.MatchString(strings.ReplaceAll("fyr memory add <<'EOF'", "<<'EOF'", "")) {
		t.Fatal("cleaned single-quoted <<'EOF' must not match redirectRe")
	}
	if !redirectRe.MatchString(strings.ReplaceAll("fyr memory add <<'EOF' < input.txt", "<<'EOF'", "")) {
		t.Fatal("cleaned line with extra < input.txt must still match redirectRe")
	}
	bareBodyRe := regexp.MustCompile(`--body(?:[^-]|$)`)
	for _, root := range []string{"context", "agents", "skills", "rules", "commands"} {
		err := filepath.WalkDir(filepath.Join(repo, root), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repo, path)
			for i, line := range strings.Split(string(data), "\n") {
				if redirectRe.MatchString(strings.ReplaceAll(line, "<<'EOF'", "")) {
					t.Errorf("%s:%d redirects input into fyr instead of --body-file or <<'EOF': %s", rel, i+1, strings.TrimSpace(line))
				}
				if bareBodyRe.MatchString(line) {
					t.Errorf("%s:%d uses bare --body (stdin pipe) instead of --body-file: %s", rel, i+1, strings.TrimSpace(line))
				}
				if strings.Contains(line, "drop the header line") || strings.Contains(line, "header line dropped") || strings.Contains(line, "drop the first line, the record's header") {
					t.Errorf("%s:%d tells the caller to drop the header line instead of fyr record get --out: %s", rel, i+1, strings.TrimSpace(line))
				}
				if strings.Contains(line, "the body on stdin") {
					t.Errorf("%s:%d tells the caller to pass the body on stdin instead of --body-file: %s", rel, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	handoffBytes, err := os.ReadFile(filepath.Join(repo, "skills", "fyr-handoff", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	handoff := string(handoffBytes)
	if !strings.Contains(handoff, "fyr record add handoff --id HANDOFF-<stamp>-<slug>") || !strings.Contains(handoff, "--body-file .agents/scratch/handoff-<stamp>.md") {
		t.Errorf("skills/fyr-handoff/SKILL.md does not store the handoff with --id HANDOFF-<stamp>-<slug> and --body-file (BUG-501)")
	}
	specBytes, err := os.ReadFile(filepath.Join(repo, "skills", "fyr-spec", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(specBytes), "[a-z0-9-]") {
		t.Errorf("skills/fyr-spec/SKILL.md does not constrain <app> and <topic> to [a-z0-9-]")
	}
}

func BenchmarkRecordAddBodyFileIdlePipe(b *testing.B) {
	root := b.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "bench@example.invalid"},
		{"config", "user.name", "bench"},
		{"config", "commit.gpgsign", "false"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			b.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	b.Chdir(root)
	home := b.TempDir()
	good := filepath.Join(b.TempDir(), "body.md")
	if err := os.WriteFile(good, []byte("# Bench\n\nBody.\n"), 0o600); err != nil {
		b.Fatal(err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		b.Fatal(err)
	}
	origStdin := stdin
	stdin = pr
	b.Cleanup(func() {
		stdin = origStdin
		_ = pw.Close()
		_ = pr.Close()
	})
	args := []string{"record", "add", "change", "--title", "bench-idle-pipe", "--body-file", good, "--home", home}
	var out bytes.Buffer
	b.ResetTimer()
	for range b.N {
		out.Reset()
		if err := run(args, &out); err != nil {
			b.Fatalf("record add --body-file: %v (%s)", err, out.String())
		}
	}
}

func TestRecordBodyFileGCAndRemove(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	scratch := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(filepath.Join(scratch, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeScratch := func(rel, body string) string {
		t.Helper()
		p := filepath.Join(scratch, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// record add --body-file inside .agents/scratch/ auto-labels in .gc-manifest.json.
	draftAdd := writeScratch("draft-add.md", "# Draft\n\n## Alpha\nBody.\n")
	if out, err := recordCmd(t, "", "record", "add", "plan", "--id", "PLAN-2026-12-15-gc-body", "--title", "GC body", "--body-file", draftAdd, "-C", root, "--home", home); err != nil {
		t.Fatalf("add scratch --body-file: %v (%s)", err, out)
	}
	m, found, err := gc.ReadManifest(root)
	if err != nil || !found {
		t.Fatalf("ReadManifest after add: found=%v err=%v", found, err)
	}
	if ent := m.Entries["draft-add.md"]; ent.Producer != "record-body-file" || ent.TTL != gc.TTLDraft {
		t.Errorf("draft-add.md manifest entry = %+v", ent)
	}

	// record get --out (full, --toc, --section) auto-labels with producer=record-get.
	for _, tc := range []struct {
		rel  string
		args []string
	}{
		{"sub/full.md", []string{"record", "get", "PLAN-2026-12-15-gc-body", "--out", ".agents/scratch/sub/full.md", "-C", root, "--home", home}},
		{"sub/toc.md", []string{"record", "get", "PLAN-2026-12-15-gc-body", "--toc", "--out", ".agents/scratch/sub/toc.md", "-C", root, "--home", home}},
		{"sub/sec.md", []string{"record", "get", "PLAN-2026-12-15-gc-body", "--section", "Alpha", "--out", ".agents/scratch/sub/sec.md", "-C", root, "--home", home}},
	} {
		if out, err := recordCmd(t, "", tc.args...); err != nil {
			t.Fatalf("get --out %s: %v (%s)", tc.rel, err, out)
		}
		m, found, err = gc.ReadManifest(root)
		if err != nil || !found {
			t.Fatalf("ReadManifest after get --out %s: found=%v err=%v", tc.rel, found, err)
		}
		if ent := m.Entries[tc.rel]; ent.Producer != "record-get" || ent.TTL != gc.TTLDraft {
			t.Errorf("manifest[%s] = %+v, want producer=record-get ttl=%s", tc.rel, ent, gc.TTLDraft)
		}
	}

	// record add/edit --body-file --rm-body-file removes scratch file and prunes manifest.
	rmAdd := writeScratch("rm-add.md", "# Remove on add\n")
	if out, err := recordCmd(t, "", "record", "add", "change", "--id", "CHANGE-2026-12-15-rm", "--title", "RM add", "--body-file", rmAdd, "--rm-body-file", "-C", root, "--home", home); err != nil {
		t.Fatalf("add --rm-body-file: %v (%s)", err, out)
	}
	if _, err := os.Lstat(rmAdd); !os.IsNotExist(err) {
		t.Errorf("rmAdd still exists after --rm-body-file: %v", err)
	}
	rmEdit := writeScratch("sub/rm-edit.md", "# Updated body\n")
	if err := gc.MarkFile(root, rmEdit, gc.ManifestEntry{Producer: "record-get", TTL: gc.TTLDraft}); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "record", "edit", "PLAN-2026-12-15-gc-body", "--body-file", rmEdit, "--rm-body-file", "-C", root, "--home", home); err != nil {
		t.Fatalf("edit --rm-body-file: %v (%s)", err, out)
	}
	if _, err := os.Lstat(rmEdit); !os.IsNotExist(err) {
		t.Errorf("rmEdit still exists after --rm-body-file: %v", err)
	}
	m, _, _ = gc.ReadManifest(root)
	if _, ok := m.Entries["sub/rm-edit.md"]; ok {
		t.Errorf("manifest still contains removed sub/rm-edit.md")
	}

	// Failed write (duplicate ID) must NEVER remove --body-file even with --rm-body-file.
	dupDraft := writeScratch("dup.md", "# Duplicate\n")
	if out, err := recordCmd(t, "", "record", "add", "change", "--id", "CHANGE-2026-12-15-rm", "--title", "Dup", "--body-file", dupDraft, "--rm-body-file", "-C", root, "--home", home); exitOf(err) != 1 {
		t.Fatalf("duplicate add exit=%d out=%q, want 1", exitOf(err), out)
	}
	if _, err := os.Lstat(dupDraft); err != nil {
		t.Errorf("dupDraft was deleted despite failed brain.Add: %v", err)
	}

	// --rm-body-file without --body-file and --json-in + --body-file + --rm-body-file are exit 2 usage errors.
	if out, err := recordCmd(t, "# body\n", "record", "add", "change", "--title", "No file", "--rm-body-file", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("--rm-body-file without --body-file: exit=%d out=%q, want 2", exitOf(err), out)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("# Outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, `{"title":"x","body":"y"}`, "record", "add", "change", "--json-in", "--body-file", outside, "--rm-body-file", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("--json-in --body-file --rm-body-file: exit=%d out=%q, want 2", exitOf(err), out)
	}

	// Must-fail refusals for --rm-body-file (all exit 1, file untouched):
	// outside scratch, protected basename, pinned sidecar, pinned manifest, symlink leaf, symlink dir.
	protected := writeScratch("verify.stamp", "stamp body\n")
	pinned := writeScratch("pinned.md", "# Pinned\n")
	if err := gc.PinPath(pinned); err != nil {
		t.Fatal(err)
	}
	manifestPinned := writeScratch("manifest-pinned.md", "# Manifest Pinned\n")
	if err := gc.MarkFile(root, manifestPinned, gc.ManifestEntry{Producer: "record-get", TTL: gc.TTLDraft, Keep: true}); err != nil {
		t.Fatal(err)
	}
	symLeaf := filepath.Join(scratch, "sym-leaf.md")
	if err := os.Symlink(outside, symLeaf); err != nil {
		t.Fatal(err)
	}
	symTargetDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(symTargetDir, "escape.md"), []byte("# Escape\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(scratch, "symdir")
	if err := os.Symlink(symTargetDir, symDir); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"outside":         outside,
		"protected":       protected,
		"pinned":          pinned,
		"manifest_pinned": manifestPinned,
		"symlink_leaf":    symLeaf,
		"symlinkdir":      filepath.Join(symDir, "escape.md"),
	} {
		if out, err := recordCmd(t, "", "record", "add", "change", "--title", "Refuse "+name, "--body-file", path, "--rm-body-file", "-C", root, "--home", home); exitOf(err) != 1 {
			t.Errorf("--rm-body-file %s: exit=%d out=%q, want 1", name, exitOf(err), out)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("--rm-body-file %s deleted refused target %s: %v", name, path, err)
		}
	}
}
