package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

// The binary × place × command matrix of PLAN.md item 37 (BUG-203): every
// binary kind (a release, a development build) at every kind of place (one
// installed from a checkout, one from a release binary's embedded files, one
// from a zip) running status, update and update --from-zip. borken was the
// development build at a zip place: neither status nor update could resolve a
// source, and the one verb that still ran, --from-zip, never moves a binary.

const (
	matrixRelease = "v1.2.3"
	matrixDevel   = "b9cae29346b2"
)

// matrixRig is what every cell shares: a harness checkout with an upstream,
// a zip of the harness, and a PATH holding only git, so a release update
// stops at its missing gh and a development update never builds. Built place
// templates (one per kind) are cached under base and cloned into each caller's
// TempDir so repeated cells skip redundant full installs.
type matrixRig struct {
	checkout, zip string
	base          string
	templates     map[string]string
}

func newMatrixRig(t *testing.T) matrixRig {
	t.Helper()
	setOfflineReleaseHTTP(t)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	t.Setenv("FYR_REPO", "")
	base := t.TempDir()
	cfg := filepath.Join(base, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[user]\n\temail = fixture@example.invalid\n\tname = fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, kv := range gitCleanEnvStrip() {
		t.Setenv(kv, "") // restored after the test; unset for its length
		os.Unsetenv(kv)
	}
	bin := filepath.Join(base, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	// A git build that keeps its pack helpers beside the binary rather than
	// in its exec-path (this Mac's /usr/local/git) needs them on the PATH
	// too, or a local push fails "git-receive-pack: command not found".
	if real, err := filepath.EvalSymlinks(gitPath); err == nil {
		for _, helper := range []string{"git-receive-pack", "git-upload-pack"} {
			p := filepath.Join(filepath.Dir(real), helper)
			if _, err := os.Stat(p); err != nil {
				continue
			}
			if err := os.Symlink(p, filepath.Join(bin, helper)); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("PATH", bin)
	t.Chdir(t.TempDir())

	repo := copyPlainRepo(t)
	origin := filepath.Join(base, "origin.git")
	for _, args := range [][]string{
		{"init", "--quiet", "--bare", "-b", "main", origin},
		{"-C", repo, "init", "--quiet", "-b", "main"},
		{"-C", repo, "add", "-A"},
		{"-C", repo, "commit", "--quiet", "-m", "harness"},
		{"-C", repo, "remote", "add", "origin", origin},
		{"-C", repo, "push", "--quiet", "-u", "origin", "main"},
		{"-C", repo, "status", "--porcelain"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	r := matrixRig{checkout: repo, zip: cachedMarkedZip(t), base: base, templates: map[string]string{}}
	return r
}

// gitCleanEnvStrip names the GIT_* variables that would point a fixture's git
// at another repository.
func gitCleanEnvStrip() []string {
	return []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR"}
}

// place makes a fresh home of the named kind, cloned from a per-rig template
// installed the way such a place is: a development build's install --repo, a
// release binary's install, or a release binary's update --from-zip.
func (r matrixRig) place(t *testing.T, kind string) string {
	t.Helper()
	tpl, ok := r.templates[kind]
	if !ok {
		tpl = r.buildPlaceTemplate(t, kind)
		r.templates[kind] = tpl
	}
	home := t.TempDir()
	clonePlaceTree(t, tpl, home)
	return home
}

func (r matrixRig) buildPlaceTemplate(t *testing.T, kind string) string {
	t.Helper()
	tpl := filepath.Join(r.base, "tpl-"+kind)
	if err := os.MkdirAll(tpl, 0o755); err != nil {
		t.Fatal(err)
	}
	args := map[string][]string{
		"checkout": {"install", "--repo", r.checkout},
		"binary":   {"install"},
		"zip":      {"update", "--from-zip", r.zip},
	}[kind]
	build := matrixRelease
	if kind == "checkout" {
		build = matrixDevel
	}
	if out, code := runAs(t, build, append(args, "--home", tpl)...); code != 0 {
		t.Fatalf("making the %s place: exit %d\n%s", kind, code, out)
	}
	return tpl
}

// clonePlaceTree clones a cached template home into dst preserving exact file
// and directory permissions (notably 0700 on ~/.config/fyr and 0755 on the
// installed binary). The installed test binary is hard-linked because
// harness.Install always replaces files via WriteAtomic (temp+rename) and
// never mutates an existing binary inode in place.
func clonePlaceTree(t *testing.T, src, dst string) {
	t.Helper()
	binRel := filepath.FromSlash(harness.BinPath)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil || rel == "." {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if err := os.MkdirAll(target, info.Mode().Perm()); err != nil {
				return err
			}
			return os.Chmod(target, info.Mode().Perm())
		}
		if rel == binRel {
			if err := os.Link(p, target); err == nil {
				return nil
			}
		}
		return copyPlaceFile(p, target, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("cloning template %s: %v", src, err)
	}
}

func copyPlaceFile(src, dst string, perm fs.FileMode) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, b, perm); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

// runAs runs fyr as the named build and returns what a terminal shows (the
// error line main prints included) and the exit code main would return.
func runAs(t *testing.T, build string, args ...string) (string, int) {
	t.Helper()
	if home := cliHomeArg(args); home != "" {
		restore := withCLITestOverride(home, func(ov *cliTestOverride) {
			ov.version = build
		})
		defer restore()
	} else {
		defer func(v string) { version = v }(version)
		version = build
	}
	var out bytes.Buffer
	err := run(args, &out)
	var code exitCode
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &code):
		return out.String(), int(code)
	}
	return out.String() + "fyr: " + err.Error() + "\n", 1
}

// matrixCell is one command at one kind of place, run by one build.
type matrixCell struct {
	build, place string
	args         []string // before --home; "ZIP" and "CHECKOUT" stand for the rig's
	exit         int
	want, not    []string // substrings of the output, "CHECKOUT" again the rig's
	origin       string   // the manifest's origin kind afterwards: "path", "release" or "zip"
}

// The cells (PLAN.md § Item 37 § Cells, D5). A release binary's cells and the
// development build's at a checkout or binary-only place keep the output
// they had before the fix (recorded from a run of the tree at 73efcfb); the
// development build's at a zip place, and its --from-zip at a checkout place,
// are the fix.
var placeCells = []matrixCell{
	{matrixRelease, "checkout", []string{"status"}, 0, []string{"source     embedded v1.2.3", "from commit ", "drift      none"}, nil, "path"},
	{matrixRelease, "checkout", []string{"update"}, 1, []string{"offline test network disabled"}, nil, "path"},
	{matrixRelease, "checkout", []string{"update", "--from-zip", "ZIP"}, 0, []string{"installing its harness and the running binary v1.2.3; nothing is downloaded and nothing in the zip replaces the binary"}, []string{"did not move"}, "zip"},
	{matrixRelease, "binary", []string{"status"}, 0, []string{"from release v1.2.3", "drift      none"}, nil, "release"},
	{matrixRelease, "binary", []string{"update"}, 1, []string{"offline test network disabled"}, nil, "release"},
	{matrixRelease, "binary", []string{"update", "--from-zip", "ZIP"}, 0, []string{"the running binary v1.2.3"}, []string{"did not move"}, "zip"},
	{matrixRelease, "zip", []string{"status"}, 0, []string{"source     embedded v1.2.3", "from zip sha256:", "drift      not compared"}, nil, "zip"},
	{matrixRelease, "zip", []string{"update"}, 1, []string{"offline test network disabled"}, nil, "zip"},
	{matrixRelease, "zip", []string{"update", "--from-zip", "ZIP"}, 0, []string{"the running binary v1.2.3"}, []string{"did not move"}, "zip"},
	{matrixRelease, "zip", []string{"install", "--repo", "CHECKOUT"}, 1, []string{"this is the release binary v1.2.3", "--repo=CHECKOUT is refused"}, nil, "zip"},

	{matrixDevel, "checkout", []string{"status"}, 0, []string{"repo       CHECKOUT (main @", "drift      none"}, nil, "path"},
	{matrixDevel, "checkout", []string{"update"}, 1, []string{"up to date with upstream", "go is not on PATH"}, nil, "path"},
	{matrixDevel, "checkout", []string{"update", "--from-zip", "ZIP"}, 1, []string{"`fyr update`", "`fyr install --repo 'CHECKOUT'`"}, []string{"installing its harness"}, "path"},
	{matrixDevel, "checkout", []string{"update", "--from-zip", "ZIP", "--dry-run"}, 1, []string{"`fyr install --repo 'CHECKOUT'`"}, []string{"installing its harness"}, "path"},
	{matrixDevel, "binary", []string{"status"}, 1, []string{"harness repo not found and this build is b9cae29346b2"}, nil, "release"},
	{matrixDevel, "binary", []string{"update"}, 1, []string{"harness repo not found and this build is b9cae29346b2"}, nil, "release"},
	{matrixDevel, "binary", []string{"update", "--from-zip", "ZIP"}, 0, []string{"the running binary b9cae29346b2", "did not move", "`fyr install --repo <checkout>`"}, nil, "zip"},
	{matrixDevel, "zip", []string{"status"}, 0, []string{"source     none", "from zip sha256:", "drift      not compared", "`fyr install --repo <checkout>`"}, []string{"harness repo not found"}, "zip"},
	{matrixDevel, "zip", []string{"update"}, 1, []string{"installed from a zip", "release binary", "--from-zip", "`fyr install --repo <checkout>`"}, []string{"harness repo not found"}, "zip"},
	{matrixDevel, "zip", []string{"update", "--check"}, 1, []string{"`fyr install --repo <checkout>`"}, []string{"harness repo not found"}, "zip"},
	{matrixDevel, "zip", []string{"update", "--dry-run"}, 1, []string{"`fyr install --repo <checkout>`"}, []string{"harness repo not found"}, "zip"},
	{matrixDevel, "zip", []string{"update", "--from-zip", "ZIP"}, 0, []string{"the running binary b9cae29346b2", "did not move", "`fyr install --repo <checkout>`"}, nil, "zip"},
	{matrixDevel, "zip", []string{"install", "--repo", "CHECKOUT"}, 0, nil, nil, "path"},
}

func TestPlaceMatrix(t *testing.T) {
	r := newMatrixRig(t)
	for _, kind := range []string{"checkout", "binary", "zip"} {
		r.templates[kind] = r.buildPlaceTemplate(t, kind)
	}
	kinds := map[harness.OriginKind]string{harness.OriginPath: "path", harness.OriginRelease: "release", harness.OriginZip: "zip"}
	for _, c := range placeCells {
		c := c
		name := c.build + "/" + c.place + "/" + strings.Join(c.args, " ")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := r.place(t, c.place)
			sub := strings.NewReplacer("ZIP", r.zip, "CHECKOUT", r.checkout)
			var args []string
			for _, a := range c.args {
				args = append(args, sub.Replace(a))
			}
			out, code := runAs(t, c.build, append(args, "--home", home)...)
			if code != c.exit {
				t.Errorf("exit %d, want %d\n%s", code, c.exit, out)
			}
			for _, w := range c.want {
				if w = sub.Replace(w); !strings.Contains(out, w) {
					t.Errorf("output lacks %q\n%s", w, out)
				}
			}
			for _, n := range c.not {
				if strings.Contains(out, n) {
					t.Errorf("output holds %q\n%s", n, out)
				}
			}
			st, _, err := harness.LoadState(home)
			if err != nil {
				t.Fatal(err)
			}
			if got := kinds[st.Origin().Kind]; got != c.origin {
				t.Errorf("the place is a %s place afterwards (%q), want %s", got, st.Repo, c.origin)
			}
		})
	}
}

// The way back from a zip place (§ Cells' last row): a development build's
// install --repo makes it a checkout place, and status then names the
// checkout and exits 0.
func TestZipPlaceWayBack(t *testing.T) {
	r := newMatrixRig(t)
	home := r.place(t, "zip")
	if out, code := runAs(t, matrixDevel, "install", "--repo", r.checkout, "--home", home); code != 0 {
		t.Fatalf("install --repo: exit %d\n%s", code, out)
	}
	out, code := runAs(t, matrixDevel, "status", "--home", home)
	if code != 0 || !strings.Contains(out, "repo       "+r.checkout+" (main @") || strings.Contains(out, "zip") {
		t.Errorf("status after the way back: exit %d, want 0 naming the checkout and no zip\n%s", code, out)
	}
}

// A development build's status at a zip place still exits 1 on a missing
// manifest file, as a release binary's does.
func TestZipPlaceDevelStatusMissing(t *testing.T) {
	r := newMatrixRig(t)
	home := r.place(t, "zip")
	st, _, err := harness.LoadState(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, st.Files[0])); err != nil {
		t.Fatal(err)
	}
	out, code := runAs(t, matrixDevel, "status", "--home", home)
	if code != 1 || !strings.Contains(out, "missing  ~/"+st.Files[0]) {
		t.Errorf("exit %d, want 1 listing ~/%s\n%s", code, st.Files[0], out)
	}
}

// Inside a checkout a development build resolves that checkout, so status and
// diff run at a zip place; their advice must still be the way back, never
// "--from-zip again", which keeps this build and leaves the place as it is
// (BUG-203). A release binary's advice stays --from-zip: that is how its zip
// place moves.
func TestZipPlaceAdviceByBuild(t *testing.T) {
	r := newMatrixRig(t)
	home := r.place(t, "zip")
	t.Chdir(r.checkout)
	// zipAdvice() in status.go / verb_install.go still reads buildVersion(),
	// so this serial test sets version alongside cliTestHomes.
	defer func(v string) { version = v }(version)
	for _, verb := range []string{"status", "diff"} {
		version = matrixDevel
		out, _ := runAs(t, matrixDevel, verb, "--home", home)
		if !strings.Contains(out, "`fyr install --repo <checkout>`") || strings.Contains(out, "again") {
			t.Errorf("development %s: want the way back and no --from-zip again\n%s", verb, out)
		}
		version = matrixRelease
		out, _ = runAs(t, matrixRelease, verb, "--home", home)
		if !strings.Contains(out, "update --from-zip <file> again") {
			t.Errorf("release %s: want --from-zip again\n%s", verb, out)
		}
	}
}

// A manifest that cannot be read refuses a development build's --from-zip:
// the check failing is not evidence the place is not a checkout's, and nothing
// is written.
func TestDevelZipRefusesUnreadableManifest(t *testing.T) {
	t.Parallel()
	home := copyInstallFixture(t)
	isolateZipHome(t, home, "")
	state := filepath.Join(home, harness.StateDir, "state.json")
	if err := os.WriteFile(state, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code := runAs(t, matrixDevel, "update", "--from-zip", cachedMarkedZip(t), "--home", home)
	if code != 1 || !strings.Contains(out, "reading the manifest before --from-zip") || strings.Contains(out, "installing its harness") {
		t.Errorf("exit %d, want 1 naming the manifest and installing nothing\n%s", code, out)
	}
	if b, _ := os.ReadFile(state); string(b) != "{not json" {
		t.Errorf("the manifest was rewritten: %q", b)
	}
}

// The path a refusal suggests pasting is quoted: a space or a $ in a
// manifest's path must not change the command (finding 3).
func TestDevelZipRefusalQuotesThePath(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	isolateZipHome(t, home, "")
	if err := harness.SaveState(home, harness.State{Repo: "/srv/my checkout$x"}); err != nil {
		t.Fatal(err)
	}
	out, code := runAs(t, matrixDevel, "update", "--from-zip", filepath.Join(t.TempDir(), "x.zip"), "--home", home)
	if code != 1 || !strings.Contains(out, "`fyr install --repo '/srv/my checkout$x'`") {
		t.Errorf("exit %d, want 1 with the path single-quoted\n%s", code, out)
	}
}

// A path the operator named keeps its own error at a zip place: the
// zip-place answers never replace a refusal of what was typed (D15).
func TestZipPlaceNamedPathKeepsItsError(t *testing.T) {
	r := newMatrixRig(t)
	home := r.place(t, "zip")
	bogus := filepath.Join(t.TempDir(), "no-harness")
	for name, setup := range map[string]func() []string{
		"--repo":    func() []string { return []string{"--repo", bogus} },
		"$FYR_REPO": func() []string { t.Setenv("FYR_REPO", bogus); return nil },
	} {
		for _, verb := range []string{"status", "update"} {
			args := append([]string{verb, "--home", home}, setup()...)
			out, code := runAs(t, matrixDevel, args...)
			if code != 1 || !strings.Contains(out, bogus+" is not a harness checkout") || strings.Contains(out, "source     none") || strings.Contains(out, "no zip replaces") {
				t.Errorf("%s %s: exit %d, want 1 refusing the named path\n%s", name, verb, code, out)
			}
		}
		t.Setenv("FYR_REPO", "")
	}
}
