package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

// The arms of runEval that its split moves into helpers, pinned before the
// split (PLAN-2026-10-27-funclen Phase 6, D13). Exempt (D12): the --fixture
// path's filepath.Abs error, which needs getcwd to fail.

// --list in a checkout whose trail holds no suite is a refusal.
func TestEvalListWithoutSuite(t *testing.T) {
	r := newEvalRig(t, "", true)
	out, code := r.eval("--list")
	if code != 2 || !strings.HasPrefix(out, "eval: ") {
		t.Errorf("exit %d, want 2 and a refusal:\n%s", code, out)
	}
}

// No home directory is a refusal, before any row runs.
func TestEvalRefusesWithoutHome(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	t.Setenv("HOME", "")
	out, code := r.eval("ok")
	if code != 2 || !strings.HasPrefix(out, "eval: no home directory: ") {
		t.Errorf("exit %d: %q", code, out)
	}
}

// No running fyr to install in the sandboxes is a refusal, before any row
// runs.
func TestEvalRefusesWithoutSelf(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	evalSelf = func() (string, error) { return "", errors.New("no executable") }
	out, code := r.eval("ok")
	if code != 2 || out != "eval: the running fyr: no executable\n" {
		t.Errorf("exit %d: %q", code, out)
	}
}

func (r *evalRig) evalNoRepo(args ...string) (string, int) {
	r.t.Helper()
	var out bytes.Buffer
	err := run(append([]string{"eval", "--home", r.home}, args...), &out)
	var code exitCode
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &code):
		return out.String(), int(code)
	}
	r.t.Fatalf("eval %v: %v\n%s", args, err, out.String())
	return "", -1
}

func TestEvalVerbBareArmAndStageModelsPolicy(t *testing.T) {
	t.Run("bare defaults arm=bare and harness=none with bare-check.log", func(t *testing.T) {
		r := newEvalRig(t, evalSuite, true)
		// Strip any host dirs holding fyr; put a fake fyr inside r.real/.local/bin to verify confinedPATH strips it.
		realBin := filepath.Join(r.real, ".local", "bin")
		if err := os.MkdirAll(realBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realBin, "fyr"), []byte("#!/bin/sh\necho host\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		r.t.Setenv("PATH", filepath.Dir(filepath.Join(r.project, "..", "bin", "agy"))+string(os.PathListSeparator)+realBin+string(os.PathListSeparator)+"/usr/bin:/bin")
		r.template("1", "C1")
		out, code := r.evalNoRepo("--bare", "ok")
		if code != 0 {
			t.Fatalf("eval --bare ok: exit %d\n%s", code, out)
		}
		trials := exported(t, r.home, "trials")
		if len(trials) != 1 {
			t.Fatalf("trials count = %d, want 1", len(trials))
		}
		if trials[0]["harness"] != "none" || trials[0]["arm"] != "bare" {
			t.Errorf("trial row = (harness=%v, arm=%v), want (none, bare)", trials[0]["harness"], trials[0]["arm"])
		}
		m := recordIDLine.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("missing record line:\n%s", out)
		}
		rec := r.mustRun(nil, "record", "get", m[3], "--home", r.home)
		if !strings.Contains(rec, "- install source: none (bare)") || !strings.Contains(rec, "; harness: none; arm: bare") {
			t.Errorf("bare testing record missing metadata:\n%s", rec)
		}
	})

	t.Run("bare with explicit --arm overrides default bare arm", func(t *testing.T) {
		r := newEvalRig(t, evalSuite, true)
		realBin := filepath.Join(r.real, ".local", "bin")
		if err := os.MkdirAll(realBin, 0o755); err != nil {
			t.Fatal(err)
		}
		r.t.Setenv("PATH", filepath.Dir(filepath.Join(r.project, "..", "bin", "agy"))+string(os.PathListSeparator)+realBin+string(os.PathListSeparator)+"/usr/bin:/bin")
		r.template("1", "C1")
		out, code := r.evalNoRepo("--bare", "--arm", "control-v0", "ok")
		if code != 0 {
			t.Fatalf("eval --bare --arm control-v0 ok: exit %d\n%s", code, out)
		}
		trials := exported(t, r.home, "trials")
		if len(trials) != 1 || trials[0]["harness"] != "none" || trials[0]["arm"] != "control-v0" {
			t.Fatalf("trial row = %v, want harness=none arm=control-v0", trials)
		}
	})

	t.Run("explicit --arm and --stage-models-policy from bench --home only", func(t *testing.T) {
		r := newEvalRig(t, evalSuite, true)
		r.template("1", "C1")
		realPol := `{"version":1,"disabled_families":["real-must-not-stage"]}` + "\n"
		benchPol := `{"version":1,"disabled_families":["anthropic"]}` + "\n"
		for _, p := range []struct{ home, body string }{{r.real, realPol}, {r.home, benchPol}} {
			dir := filepath.Join(p.home, harness.StateDir)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "models-policy.json"), []byte(p.body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		out, code := r.eval("--arm", "v11-policy", "--stage-models-policy", "--keep-sandboxes", "ok")
		if code != 0 {
			t.Fatalf("eval --arm --stage-models-policy ok: exit %d\n%s", code, out)
		}
		trials := exported(t, r.home, "trials")
		if len(trials) != 1 || trials[0]["arm"] != "v11-policy" {
			t.Fatalf("trial arm = %v, want v11-policy", trials)
		}
		sbDir := filepath.Join(r.home, harness.StateDir, "eval", filepath.Base(r.project), str(trials[0]["run"]))
		staged := filepath.Join(sbDir, "home", harness.StateDir, "models-policy.json")
		st, err := os.Lstat(staged)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o400 {
			t.Fatalf("staged policy = (err=%v, mode=%v), want regular 0400", err, st)
		}
		got, err := os.ReadFile(staged)
		if err != nil || string(got) != benchPol {
			t.Fatalf("staged policy = (%q, %v), want %q", string(got), err, benchPol)
		}
	})

	t.Run("refusals exit 2", func(t *testing.T) {
		for name, tc := range map[string]struct {
			withRepo bool
			args     []string
			want     string
		}{
			"bare with repo":                {true, []string{"--bare", "ok"}, "--bare cannot be combined with --repo"},
			"bare with stage-models-policy": {false, []string{"--bare", "--stage-models-policy", "ok"}, "--bare cannot be combined with --stage-models-policy"},
			"invalid arm uppercase":         {true, []string{"--arm", "V11", "ok"}, `invalid --arm "V11"`},
			"invalid arm empty":             {true, []string{"--arm", "", "ok"}, `invalid --arm ""`},
			"invalid arm dotdot":            {true, []string{"--arm", "..", "ok"}, `invalid --arm ".."`},
			"invalid arm leading dash":      {true, []string{"--arm", "-v11", "ok"}, `invalid --arm "-v11"`},
			"invalid arm too long":          {true, []string{"--arm", strings.Repeat("a", 33), "ok"}, "invalid --arm"},
			"missing policy file in home":   {true, []string{"--stage-models-policy", "ok"}, "--stage-models-policy: missing"},
			"list with bare":                {false, []string{"--list", "--bare"}, "--list takes no --bare"},
			"list with arm":                 {true, []string{"--list", "--arm", "v11"}, "--list takes no --arm"},
			"list with stage-models-policy": {true, []string{"--list", "--stage-models-policy"}, "--list takes no --stage-models-policy"},
		} {
			t.Run(name, func(t *testing.T) {
				r := newEvalRig(t, evalSuite, true)
				var out string
				var code int
				if tc.withRepo {
					out, code = r.eval(tc.args...)
				} else {
					out, code = r.evalNoRepo(tc.args...)
				}
				if code != 2 || !strings.Contains(out, tc.want) {
					t.Fatalf("exit %d, want 2 containing %q:\n%s", code, tc.want, out)
				}
			})
		}
	})
}
