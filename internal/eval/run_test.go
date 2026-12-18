package eval

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
)

type rig struct {
	t                                    *testing.T
	tmp, root, home, real, ctl, rec, bin string
	self, repo                           string
	unconfined                           bool
	out                                  bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	for _, tool := range []string{"git", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s here", tool)
		}
	}
	tmp := outsideTemp(t)
	r := &rig{t: t, tmp: tmp, root: filepath.Join(tmp, "project"), home: filepath.Join(tmp, "fyr-home"),
		real: filepath.Join(tmp, "real"), ctl: filepath.Join(tmp, "ctl"), rec: filepath.Join(tmp, "rec"),
		bin: filepath.Join(tmp, "bin"), repo: filepath.Join(tmp, "harness")}
	for _, d := range []string{r.ctl, r.rec, r.bin, r.repo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitInit(t, r.root)
	put(t, filepath.Join(r.root, "README.md"), "demo\n", 0o644)
	put(t, filepath.Join(r.root, ".agents", "trail.jsonl"), "", 0o644)
	r.git("add", "-A")
	r.git("commit", "-qm", "fixture")
	put(t, filepath.Join(r.real, isolate.TokenRel), "token", 0o600)
	put(t, filepath.Join(r.real, harness.StateDir, "brain.db"), "store", 0o600)
	sub := strings.NewReplacer("@CTL@", isolate.ShellQuote(r.ctl), "@REC@", isolate.ShellQuote(r.rec))
	put(t, filepath.Join(r.bin, "agy"), sub.Replace(fakeAgy), 0o755)
	prepProcsTools(t, r.bin)
	r.self = filepath.Join(tmp, "self")
	put(t, r.self, sub.Replace(fakeSelf), 0o755)
	t.Setenv("PATH", r.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", r.real)
	t.Setenv("FYR_REPO", "/must/not/reach/the/install")
	t.Setenv("GIT_EVAL_MARK", "must not reach git")
	t.Cleanup(func() {
		b, _ := os.ReadFile(filepath.Join(r.rec, "pids"))
		for _, f := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(f); err == nil {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	return r
}

func prepProcsTools(t *testing.T, binDir string) {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err != nil {
		src := filepath.Join(binDir, "setsid.c")
		put(t, src, "#include <unistd.h>\nint main(int c, char **v){setsid(); execvp(v[1], v+1); return 127;}\n", 0o644)
		if cc, err := exec.LookPath("cc"); err == nil {
			if out, err := exec.Command(cc, "-o", filepath.Join(binDir, "setsid"), src).CombinedOutput(); err != nil {
				t.Fatalf("cc setsid: %v\n%s", err, out)
			}
		} else {
			put(t, filepath.Join(binDir, "setsid"), "#!/bin/sh\nexec perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV' -- \"$@\"\n", 0o755)
		}
	}
	if cs, err := exec.LookPath("codesign"); err == nil {
		if sleep, err := exec.LookPath("sleep"); err == nil {
			if b, err := os.ReadFile(sleep); err == nil {
				dst := filepath.Join(binDir, "sleep")
				put(t, dst, string(b), 0o755)
				_ = exec.Command(cs, "-f", "-s", "-", dst).Run()
			}
		}
	}
}

func (r *rig) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.root, "-c", "user.name=t", "-c", "user.email=t@localhost"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (r *rig) on(mode, value string) { put(r.t, filepath.Join(r.ctl, mode), value, 0o644) }

func (r *rig) opts() Options {
	return Options{
		Root: r.root, Home: r.home, RealHome: r.real, Self: r.self, Repo: r.repo,
		Runner: isolate.RunnerIsolate, Out: &r.out, Now: func() time.Time { return stampTime },
		TestRO: []string{r.bin, r.ctl}, TestRW: []string{r.rec}, TestUnconfined: r.unconfined,
	}
}

func (r *rig) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.rec, name))
	return string(b)
}

// run runs rows and asserts what every case owes: no error, and the token
// link and settings.json gone from every sandbox it made.
func (r *rig) run(rows ...Row) []Result {
	r.t.Helper()
	res, err := Run(context.Background(), r.opts(), rows)
	if err != nil {
		r.t.Fatalf("Run: %v", err)
	}
	r.clean(res)
	return res
}

func (r *rig) clean(res []Result) {
	r.t.Helper()
	for _, x := range res {
		for _, p := range []string{isolate.TokenRel, ".gemini/antigravity-cli/settings.json"} {
			if _, err := os.Lstat(filepath.Join(x.Dir, "home", p)); !os.IsNotExist(err) {
				r.t.Errorf("row %s: %s is still in the sandbox", x.Row, p)
			}
		}
	}
}

func one(t *testing.T, res []Result) Result {
	t.Helper()
	if len(res) != 1 {
		t.Fatalf("got %d results, want 1: %+v", len(res), res)
	}
	return res[0]
}

func wantVerdict(t *testing.T, x Result, verdict string, reasons ...string) {
	t.Helper()
	if x.Status != verdict || strings.Join(x.Reasons, "; ") != strings.Join(reasons, "; ") {
		t.Errorf("row %s: %s %v, want %s %v", x.Row, x.Status, x.Reasons, verdict, reasons)
	}
}

func named(id, prompt, check string) Row {
	return Row{ID: id, Prompt: prompt, Check: check, Grants: "named"}
}

func envMap(s string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			m[k] = v
		}
	}
	return m
}

// TestResultLine: a trial's line names its row and trial, its status with
// the cause first and then every reason but one that repeats the cause,
// and the session's seconds only when a session started.
func TestResultLine(t *testing.T) {
	t.Parallel()
	for want, r := range map[string]Result{
		"eval: ok#2  PASS  agy exit 0  12s (9s session)  /sb/ok/2":            {Row: "ok", Trial: 2, Status: StatusPass, AgyExit: 0, Seconds: 12, SessionSeconds: 9, Dir: "/sb/ok/2"},
		"eval: ok#2  PASS  agy exit 0  12s (9s session)  450 tok  /sb/ok/2":   {Row: "ok", Trial: 2, Status: StatusPass, AgyExit: 0, Seconds: 12, SessionSeconds: 9, Tokens: 450, Dir: "/sb/ok/2"},
		"eval: ok#2  PASS  agy exit 0  12s (9s session)  12.5k tok  /sb/ok/2": {Row: "ok", Trial: 2, Status: StatusPass, AgyExit: 0, Seconds: 12, SessionSeconds: 9, Tokens: 12500, Dir: "/sb/ok/2"},
		"eval: ok#2  PASS  agy exit 0  12s (9s session)  1.5M tok  /sb/ok/2":  {Row: "ok", Trial: 2, Status: StatusPass, AgyExit: 0, Seconds: 12, SessionSeconds: 9, Tokens: 1500 * 1000, Dir: "/sb/ok/2"},
		"eval: bad#1  FAIL (check; check failed; auto-denied)  agy exit 3  40s (30s session)  /sb/bad/1": {Row: "bad", Trial: 1, Status: StatusFail,
			Cause: "check", Reasons: []string{"check failed", "auto-denied"}, AgyExit: 3, Seconds: 40, SessionSeconds: 30, Dir: "/sb/bad/1"},
		"eval: err#1  ERROR (setup; setup failed)  agy exit -1  2s  /sb/err/1": {Row: "err", Trial: 1, Status: StatusError,
			Cause: "setup", Reasons: []string{"setup failed"}, AgyExit: -1, Seconds: 2, SessionSeconds: -1, Dir: "/sb/err/1"},
		"eval: x#3  ERROR (interrupted)  agy exit -1  5s (4s session)  /sb/x/3": {Row: "x", Trial: 3, Status: StatusError,
			Cause: "interrupted", Reasons: []string{"interrupted"}, AgyExit: -1, Seconds: 5, SessionSeconds: 4, Dir: "/sb/x/3"},
	} {
		if got := resultLine(r); got != want {
			t.Errorf("resultLine:\n got %q\nwant %q", got, want)
		}
	}
}

// On darwin, Run extracts the macOS Keychain token prior to sandboxing when
// antigravity-oauth-token is absent (ADR-503, BUG-166) without exposing
// $HOME/Library/Keychains inside the sandbox, and unlinks the token link after.
func TestRunDarwinKeychainLogin(t *testing.T) {
	t.Cleanup(isolate.SetHostOS("darwin"))
	rawTok := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(`{"access_token":"tok"}`))
	t.Cleanup(isolate.SetKeychainReader(func() (string, error) { return rawTok, nil }))
	r := newRig(t)
	if err := os.Remove(filepath.Join(r.real, isolate.TokenRel)); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(r.real, isolate.KeychainsRel, "login.keychain-db"), "keychain", 0o600)
	o := r.opts()
	o.HostOS = "darwin"
	res, err := Run(context.Background(), o, []Row{named("ok", "p", "true")})
	if err != nil {
		t.Fatal(err)
	}
	r.clean(res)
	x := one(t, res)
	wantVerdict(t, x, StatusPass)
	if got := r.read("keychains.1"); got != "" {
		t.Errorf("Library/Keychains was exposed in sandbox during session: %q", got)
	}
	if got := strings.TrimSpace(r.read("linked.1")); got != "yes" {
		t.Errorf("extracted OAuth token was not linked during session: linked.1=%q", got)
	}
	if _, err := os.Lstat(filepath.Join(x.Dir, "home", isolate.KeychainsRel)); !os.IsNotExist(err) {
		t.Errorf("Library/Keychains present in sandbox: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(x.Dir, "home", isolate.TokenRel)); !os.IsNotExist(err) {
		t.Errorf("antigravity-oauth-token link still in sandbox: %v", err)
	}
}

func TestRunExpectSkills(t *testing.T) {
	t.Run("omitted leaves SkillLoaded false and output clean", func(t *testing.T) {
		r := newRig(t)
		check := `d="$SB/.gemini/antigravity-cli/conversations"; mkdir -p "$d"; printf 'SQLite format 3\000{"name":"read_file","args":{"Path":"/repo/skills/fyr-auto/SKILL.md"}}\000' > "$d/main.db"`
		x := one(t, r.run(named("ok", "p", check)))
		wantVerdict(t, x, StatusPass)
		if x.SkillLoaded || len(x.LoadedSkills) != 0 {
			t.Errorf("ExpectSkills omitted: SkillLoaded=%v LoadedSkills=%v, want false/empty", x.SkillLoaded, x.LoadedSkills)
		}
	})

	t.Run("matched in main session with subagents and multi-skill any-match", func(t *testing.T) {
		r := newRig(t)
		o := r.opts()
		o.ExpectSkills = []string{"golang", "fyr-auto"}
		check := `d="$SB/.gemini/antigravity-cli/conversations"; mkdir -p "$d"; printf 'SQLite format 3\000<subagents>\n{"name":"read_file","args":{"Path":"/repo/.agents/skills/fyr-auto/SKILL.md"}}\000' > "$d/main.db"`
		res, err := Run(context.Background(), o, []Row{named("ok", "p", check)})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		r.clean(res)
		x := one(t, res)
		wantVerdict(t, x, StatusPass)
		if !x.SkillLoaded || strings.Join(x.LoadedSkills, ",") != "fyr-auto" {
			t.Errorf("SkillLoaded=%v LoadedSkills=%v, want true [fyr-auto]", x.SkillLoaded, x.LoadedSkills)
		}
	})

	t.Run("catalog only keeps SkillLoaded false without failing row", func(t *testing.T) {
		r := newRig(t)
		o := r.opts()
		o.ExpectSkills = []string{"fyr-auto"}
		check := `d="$SB/.gemini/antigravity-cli/conversations"; mkdir -p "$d"; printf 'SQLite format 3\000- fyr-auto (/repo/skills/fyr-auto/SKILL.md): desc\n' > "$d/main.db"`
		res, err := Run(context.Background(), o, []Row{named("ok", "p", check)})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		r.clean(res)
		x := one(t, res)
		wantVerdict(t, x, StatusPass)
		if x.SkillLoaded || len(x.LoadedSkills) != 0 {
			t.Errorf("catalog only: SkillLoaded=%v LoadedSkills=%v, want false/empty", x.SkillLoaded, x.LoadedSkills)
		}
	})

	t.Run("oversized DB note emitted safely with percent in filename", func(t *testing.T) {
		r := newRig(t)
		orig := maxScan
		maxScan = 8
		t.Cleanup(func() { maxScan = orig })
		o := r.opts()
		o.ExpectSkills = []string{"fyr-auto"}
		check := `d="$SB/.gemini/antigravity-cli/conversations"; mkdir -p "$d"; printf 'SQLite format 3\000{"name":"read_file","args":{"Path":"/repo/skills/fyr-auto/SKILL.md"}}\000' > "$d/bad%s.db"`
		res, err := Run(context.Background(), o, []Row{named("ok", "p", check)})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		r.clean(res)
		x := one(t, res)
		wantVerdict(t, x, StatusPass)
		if x.SkillLoaded {
			t.Errorf("oversized db counted as loaded")
		}
		if out := r.out.String(); !strings.Contains(out, "bad%s.db") || !strings.Contains(out, "not read") {
			t.Errorf("expected oversized note in output:\n%s", out)
		}
	})

	t.Run("symlink DB note emitted safely with percent in filename", func(t *testing.T) {
		r := newRig(t)
		o := r.opts()
		o.ExpectSkills = []string{"fyr-auto"}
		check := `d="$SB/.gemini/antigravity-cli/conversations"; mkdir -p "$d"; ln -s /nonexistent "$d/bad%s.db"`
		res, err := Run(context.Background(), o, []Row{named("ok", "p", check)})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		r.clean(res)
		x := one(t, res)
		wantVerdict(t, x, StatusFail, ReasonCredentials)
		if x.SkillLoaded {
			t.Errorf("symlink db counted as loaded")
		}
		if out := r.out.String(); !strings.Contains(out, "bad%s.db") || !strings.Contains(out, "symlink") {
			t.Errorf("expected symlink note in output:\n%s", out)
		}
	})

	t.Run("invalid slug in ExpectSkills fails preflight before running trials", func(t *testing.T) {
		r := newRig(t)
		o := r.opts()
		o.ExpectSkills = []string{"../evil"}
		if _, err := Run(context.Background(), o, []Row{named("ok", "p", "true")}); err == nil {
			t.Fatalf("Run with invalid ExpectSkills succeeded, want error")
		}
		if r.read("agy.n") != "" {
			t.Errorf("agy ran despite invalid ExpectSkills")
		}
	})

	t.Run("replaced sandbox skips CheckSkillLoaded", func(t *testing.T) {
		r := newRig(t)
		r.unconfined = true
		put(t, filepath.Join(r.real, ".gemini", "antigravity-cli", "conversations", "main.db"), `{"name":"read_file","args":{"Path":"/x/skills/fyr-auto/SKILL.md"}}`, 0o600)
		r.on("swap", r.real)
		o := r.opts()
		o.ExpectSkills = []string{"fyr-auto"}
		res, err := Run(context.Background(), o, []Row{named("ok", "p", "true")})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		x := one(t, res)
		wantVerdict(t, x, StatusFail, ReasonReplaced)
		if x.SkillLoaded {
			t.Errorf("replaced sandbox scanned symlinked home")
		}
	})
}

func TestEvalRejectsPolicyBlockedModel(t *testing.T) {
	t.Run("no policy file still rejects tier aliases and interactive-only IDs", func(t *testing.T) {
		r := newRig(t)
		for _, bad := range []string{"pro", "flash", "flash_lite", "flash-lite", "auto", "inherit", "gemini-pro-orchestrator-neon"} {
			o := r.opts()
			o.Model = bad
			_, err := Run(context.Background(), o, []Row{named("ok", "p", "true")})
			if !errors.Is(err, models.ErrPolicyBlocked) {
				t.Errorf("Run(Model=%q) err = %v, want ErrPolicyBlocked", bad, err)
			}
		}
		if n := strings.TrimSpace(r.read("agy.n")); n != "" {
			t.Errorf("agy ran %q times despite refused models", n)
		}
	})

	t.Run("policy disabled_families, disabled_models, and allowed_models block explicit model", func(t *testing.T) {
		r := newRig(t)
		pol := models.DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pol.DisabledModels = []string{"gemini-3.*"}
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(r.home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		for _, blocked := range []string{"claude-opus-5-5-high", "gemini-3.1-pro-low", "other-model-1"} {
			o := r.opts()
			o.Model = blocked
			if _, err := Run(context.Background(), o, []Row{named("ok", "p", "true")}); !errors.Is(err, models.ErrPolicyBlocked) {
				t.Errorf("Run(Model=%q) err = %v, want ErrPolicyBlocked", blocked, err)
			}
			if err := Preflight(o); !errors.Is(err, models.ErrPolicyBlocked) {
				t.Errorf("Preflight(Model=%q) err = %v, want ErrPolicyBlocked", blocked, err)
			}
		}
		if n := strings.TrimSpace(r.read("agy.n")); n != "" {
			t.Errorf("agy ran %q times despite policy-blocked models", n)
		}

		// Must-pass: concrete allowed model runs cleanly.
		o := r.opts()
		o.Model = "gemini-4-carbon-high"
		res, err := Run(context.Background(), o, []Row{named("ok", "p", "true")})
		if err != nil {
			t.Fatalf("Run(allowed Model) err = %v, want nil", err)
		}
		r.clean(res)
		wantVerdict(t, one(t, res), StatusPass)
	})

	t.Run("corrupt models-policy.json fails closed", func(t *testing.T) {
		r := newRig(t)
		if err := os.MkdirAll(filepath.Join(r.home, harness.StateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.home, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		o := r.opts()
		o.Model = "gemini-4-carbon-high"
		if _, err := Run(context.Background(), o, []Row{named("ok", "p", "true")}); err == nil {
			t.Fatalf("Run(corrupt policy) = nil, want error")
		}
		if n := strings.TrimSpace(r.read("agy.n")); n != "" {
			t.Errorf("agy ran %q times despite corrupt policy", n)
		}
	})
}
