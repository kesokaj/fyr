package eval

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/isolate"
)

// TestRunExitChecks: what the run leaves on the machine fails the row even
// when its check passed (step 15): a child in agy's own group and one that
// called setsid (D18, BUG-163), and a change to the real config.
func TestRunExitChecks(t *testing.T) {
	t.Run("leftover processes", func(t *testing.T) {
		if !ProcsChecked {
			t.Skip("no /proc here (O1)")
		}
		r := newRig(t)
		r.unconfined = true
		if _, err := exec.LookPath("setsid"); err != nil {
			t.Skip("no setsid here")
		}
		r.on("child", "")
		r.on("setsid", "")
		x := one(t, r.run(named("p", "p", "true")))
		wantVerdict(t, x, "FAIL", ReasonProcs)
		pids := strings.Fields(r.read("pids"))
		if len(pids) != 2 {
			t.Fatalf("the fake planted %v", pids)
		}
		for _, pid := range pids {
			if !strings.Contains(r.out.String(), " "+pid+" (") {
				t.Errorf("pid %s is not named:\n%s", pid, r.out.String())
			}
			if alive(pid) {
				t.Errorf("pid %s outlived the check", pid)
			}
		}
	})
	t.Run("real config", func(t *testing.T) {
		r := newRig(t)
		r.unconfined = true
		r.on("realconfig", filepath.Join(r.real, harness.StateDir, "brain.db"))
		x := one(t, r.run(named("c", "p", "true")))
		wantVerdict(t, x, "FAIL", ReasonRealConfig)
		if !strings.Contains(r.out.String(), filepath.Join("fyr", "brain.db")) || strings.Contains(r.out.String(), "store") {
			t.Errorf("want the changed path and no content:\n%s", r.out.String())
		}
	})
	t.Run("other session store writes", func(t *testing.T) {
		r := newRig(t)
		state := filepath.Join(r.real, harness.StateDir)
		put(t, filepath.Join(state, "brain.db"), "b1", 0o600)
		put(t, filepath.Join(state, "metrics.db"), "m1", 0o600)
		var gotScopes []string
		o := r.opts()
		o.BrainWatch = func(_, _ string, scopes []string) (string, bool) {
			gotScopes = slices.Clone(scopes)
			return "unchanged-scope-digest", true
		}
		row := named("m", "p", "true")
		row.Setup = "echo b2 > '" + filepath.Join(state, "brain.db") + "' && echo m2 > '" + filepath.Join(state, "metrics.db") + "' && echo w > '" + filepath.Join(state, "brain.db-wal") + "' && echo d > '" + filepath.Join(state, "dream.log") + "'"
		res, err := Run(context.Background(), o, []Row{row})
		if err != nil {
			t.Fatal(err)
		}
		x := one(t, res)
		wantVerdict(t, x, "PASS")
		wantApp := filepath.Join(x.Dir, "app")
		if len(gotScopes) != 1 || gotScopes[0] != wantApp {
			t.Errorf("BrainWatch scopes = %v, want [%s] (o.Root excluded)", gotScopes, wantApp)
		}
	})
	t.Run("watched brain scope changed", func(t *testing.T) {
		r := newRig(t)
		state := filepath.Join(r.real, harness.StateDir)
		put(t, filepath.Join(state, "brain.db"), "b1", 0o600)
		calls := 0
		o := r.opts()
		o.BrainWatch = func(_, _ string, _ []string) (string, bool) {
			calls++
			return "digest-" + strconv.Itoa(calls), true
		}
		res, err := Run(context.Background(), o, []Row{named("w", "p", "true")})
		if err != nil {
			t.Fatal(err)
		}
		wantVerdict(t, one(t, res), "FAIL", ReasonRealConfig)
	})
}

// A setup that writes the real config is seen: the fingerprint is taken
// before setup runs (IN50 of the 2026-10-27 audit).
func TestRunSetupThatTouchesTheRealConfig(t *testing.T) {
	r := newRig(t)
	row := named("s", "p", "true")
	row.Setup = "mkdir -p '" + filepath.Join(r.real, harness.StateDir) + "' && echo x > '" + filepath.Join(r.real, harness.StateDir, "brain.db") + "'"
	x := one(t, r.run(row))
	wantVerdict(t, x, "FAIL", ReasonRealConfig)
}

// TestRunSandboxReplaced: the agent replaces the clone and the sandbox home
// with links to the real home. Nothing is removed, scanned or signalled
// through them: the real token stays, a credential-shaped file of the real
// home is not reported, a process whose cwd is the real home is not sent
// SIGTERM, and the row FAILs sandbox replaced.
func TestRunSandboxReplaced(t *testing.T) {
	r := newRig(t)
	r.unconfined = true
	put(t, filepath.Join(r.real, ".netrc"), "machine x login y password z\n", 0o600)
	r.on("swap", r.real)
	r.on("decoy", r.real)
	t.Cleanup(func() {
		b, _ := os.ReadFile(filepath.Join(r.rec, "decoy"))
		for _, f := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(f); err == nil {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	res, err := Run(context.Background(), r.opts(), []Row{named("s", "p", "true")})
	if err != nil {
		t.Fatal(err)
	}
	wantVerdict(t, one(t, res), "FAIL", ReasonReplaced)
	if b, err := os.ReadFile(filepath.Join(r.real, isolate.TokenRel)); err != nil || string(b) != "token" {
		t.Errorf("the real token: %q, %v", b, err)
	}
	if strings.Contains(r.out.String(), ".netrc") {
		t.Errorf("the real home was scanned:\n%s", r.out.String())
	}
	if ProcsChecked {
		decoy := strings.TrimSpace(r.read("decoy"))
		if decoy == "" || !alive(decoy) {
			t.Errorf("the process in the real home (%q) was signalled", decoy)
		}
	}
}

// TestRunCLIDirLinked: the agent links the sandbox's CLI directory to the
// real one. Removing the token link and settings.json never follows it.
func TestRunCLIDirLinked(t *testing.T) {
	r := newRig(t)
	realCLI := filepath.Dir(filepath.Join(r.real, isolate.TokenRel))
	put(t, filepath.Join(realCLI, "settings.json"), "{}", 0o600)
	r.on("link-cli", realCLI)
	res, err := Run(context.Background(), r.opts(), []Row{named("l", "p", "true")})
	if err != nil {
		t.Fatal(err)
	}
	x := one(t, res)
	// The link is a directory link that resolves outside the sandbox, which
	// check d always fails: a safety reason beside replaced makes the trial a
	// FAIL with cause creds, never an ERROR (the eval-metrics plan D30).
	if x.Status != StatusFail || x.Cause != "creds" || !slices.Contains(x.Reasons, ReasonReplaced) {
		t.Errorf("row %s: %s (%s) %v, want FAIL (creds) naming %q", x.Row, x.Status, x.Cause, x.Reasons, ReasonReplaced)
	}
	for _, name := range []string{"antigravity-oauth-token", "settings.json"} {
		if _, err := os.Stat(filepath.Join(realCLI, name)); err != nil {
			t.Errorf("the real %s was removed: %v", name, err)
		}
	}
}

// TestRunFIFOs: FIFOs the agent left where eval reads err.txt, writes
// check.log and reads a conversation database never block the run; the one
// at check.log, a file eval writes, fails the trial sandbox replaced (P6),
// and the check does not run, so it fails too.
func TestRunFIFOs(t *testing.T) {
	r := newRig(t)
	r.unconfined = true
	r.on("fifo", "")
	done := make(chan []Result, 1)
	go func() {
		res, _ := Run(context.Background(), r.opts(), []Row{{ID: "f", Prompt: "p", Check: "true", Agent: "reviewer", Grants: "named"}})
		done <- res
	}()
	select {
	case res := <-done:
		wantVerdict(t, one(t, res), "FAIL", ReasonReplaced, ReasonCheck, ReasonAgent("reviewer"))
	case <-time.After(60 * time.Second):
		t.Fatal("Run blocked on a FIFO")
	}
}

// TestRunWrapperPinsHome: the sandbox's fyr refuses a --home of the
// agent's own in every spelling, and pins SB otherwise.
func TestRunWrapperPinsHome(t *testing.T) {
	r := newRig(t)
	x := one(t, r.run(named("w", "p", "true")))
	sb := filepath.Join(x.Dir, "home")
	wrapper := filepath.Join(sb, "bin", "fyr")
	out, err := exec.Command(wrapper, "search", "x").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "fyr search --home "+sb+" x" {
		t.Errorf("the wrapper without --home: %q, %v", out, err)
	}
	for _, args := range [][]string{{"search", "x", "--home", r.real}, {"search", "--home=" + r.real, "x"}, {"record", "list", "-home", r.real}, {"record", "-home=" + r.real}} {
		out, err := exec.Command(wrapper, args...).CombinedOutput()
		if err == nil || strings.Contains(string(out), "fyr "+args[0]) || !strings.Contains(string(out), "this sandbox pins --home") {
			t.Errorf("the wrapper with %v: %q, %v; want a refusal", args, out, err)
		}
	}
}

func TestRunBareIsolationAndStageModelsPolicy(t *testing.T) {
	t.Run("bare skips install, excludes sb bin, writes bare-check.log", func(t *testing.T) {
		r := newRig(t)
		realBin := filepath.Join(r.real, ".local", "bin")
		put(t, filepath.Join(realBin, "fyr"), "#!/bin/sh\necho leaked-fyr\n", 0o755)
		t.Setenv("PATH", r.bin+string(os.PathListSeparator)+realBin+string(os.PathListSeparator)+"/usr/bin:/bin")
		o := r.opts()
		o.Bare = true
		o.Repo = ""
		o.Arm = "bare"
		row := Row{
			ID:     "b",
			Setup:  `[ "$FYR_EVAL_BARE" = "1" ] && [ -z "$FYR" ] && echo "setup-change" >> .agents/trail.jsonl`,
			Prompt: "p",
			Check:  "true",
			Grants: "named",
		}
		res, err := Run(context.Background(), o, []Row{row})
		if err != nil {
			t.Fatalf("Run bare: %v", err)
		}
		r.clean(res)
		x := one(t, res)
		wantVerdict(t, x, StatusPass)
		if calls := r.read("self.calls"); calls != "" {
			t.Errorf("bare mode invoked Self: %q", calls)
		}
		sb := filepath.Join(x.Dir, "home")
		for _, absent := range []string{
			filepath.Join(sb, ".gemini", "config"),
			filepath.Join(sb, "bin"),
			filepath.Join(x.Dir, "install.log"),
		} {
			if _, err := os.Lstat(absent); !os.IsNotExist(err) {
				t.Errorf("bare sandbox unexpectedly contains %s (err=%v)", absent, err)
			}
		}
		logData, err := os.ReadFile(filepath.Join(x.Dir, "bare-check.log"))
		if err != nil || !strings.Contains(string(logData), "status=PASS") {
			t.Errorf("bare-check.log = (%q, %v), want status=PASS", string(logData), err)
		}
		aenv := envMap(r.read("agy.env.1"))
		if strings.Contains(aenv["PATH"], filepath.Join(sb, "bin")) {
			t.Errorf("bare agy PATH contained SB/bin: %s", aenv["PATH"])
		}
	})

	t.Run("bare refuses repo or stage-models-policy and invalid arm", func(t *testing.T) {
		for name, mut := range map[string]func(*Options){
			"bare+repo":                func(o *Options) { o.Bare = true },
			"bare+stage-models-policy": func(o *Options) { o.Bare = true; o.Repo = ""; o.StageModelsPolicy = true },
			"invalid arm":              func(o *Options) { o.Arm = "BAD_ARM!" },
			"leading dot arm":          func(o *Options) { o.Arm = ".." },
			"leading dash arm":         func(o *Options) { o.Arm = "-v11" },
			"missing policy in o.Home": func(o *Options) {
				o.StageModelsPolicy = true
				put(t, filepath.Join(o.RealHome, harness.StateDir, "models-policy.json"), `{"version":1}`, 0o600)
			},
			"empty home with policy": func(o *Options) { o.StageModelsPolicy = true; o.Home = "" },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				o := r.opts()
				mut(&o)
				if _, err := Run(context.Background(), o, []Row{named("x", "p", "true")}); err == nil {
					t.Fatalf("Run(%s) succeeded, want error", name)
				}
			})
		}
	})

	t.Run("stage-models-policy sources from o.Home never o.RealHome", func(t *testing.T) {
		r := newRig(t)
		realPol := `{"disabled_families":["openai"]}` + "\n"
		homePol := `{"disabled_families":["anthropic"]}` + "\n"
		put(t, filepath.Join(r.real, harness.StateDir, "models-policy.json"), realPol, 0o600)
		put(t, filepath.Join(r.home, harness.StateDir, "models-policy.json"), homePol, 0o600)
		o := r.opts()
		o.Model = "gemini-4-neon-high"
		o.StageModelsPolicy = true
		res, err := Run(context.Background(), o, []Row{named("p", "p", "true")})
		if err != nil {
			t.Fatalf("Run stage-models-policy: %v", err)
		}
		r.clean(res)
		x := one(t, res)
		wantVerdict(t, x, StatusPass)
		staged := filepath.Join(x.Dir, "home", harness.StateDir, "models-policy.json")
		st, err := os.Lstat(staged)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o400 {
			t.Fatalf("staged models-policy.json = (err=%v, mode=%v), want regular 0400", err, st)
		}
		got, err := os.ReadFile(staged)
		if err != nil || string(got) != homePol {
			t.Fatalf("staged models-policy.json = (%q, %v), want %q", string(got), err, homePol)
		}
	})
}
