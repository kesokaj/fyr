package isolate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestBoxSession(t *testing.T) {
	r := newRig(t)
	b := r.prepared(r.config("ok"))
	ctx := context.Background()
	if rc := b.Session(ctx, r.agy, filepath.Join(r.real, TokenRel), "hello", "out.txt"); rc != 0 {
		t.Fatalf("rc %d\n%s", rc, r.out.String())
	}
	if rc := b.Session(ctx, r.agy, filepath.Join(r.real, TokenRel), "again", "out2.txt"); rc != 0 {
		t.Fatalf("second rc %d", rc)
	}
	args := strings.Split(strings.TrimSpace(r.read("agy.args.1")), "\n")
	want := []string{"-p", "The project root is the current directory, " + b.App() + "; ignore any other checkout. This is a print-mode run (`agy -p`): the turn's end is the run's end. hello", "--mode", "accept-edits", "--print-timeout", "20m"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("agy args %q, want %q", args, want)
	}
	env := r.read("agy.env.1")
	for _, kv := range []string{
		"HOME=" + b.Home(),
		"TMPDIR=" + filepath.Join(b.Dir(), "tmp"),
		"GIT_AUTHOR_NAME=w",
		"GIT_COMMITTER_EMAIL=w@localhost",
		"PATH=" + filepath.Join(b.Home(), "bin") + ":",
	} {
		if !strings.Contains(env, "\n"+kv) && !strings.HasPrefix(env, kv) {
			t.Errorf("agy env lacks %q", kv)
		}
	}
	if strings.Contains(env, "GIT_AUTHOR_NAME=agy-rel") {
		t.Error("agy got eval's identity, not Config's")
	}
	if got := strings.TrimSpace(r.read("agy.cwd.1")); got != b.App() {
		t.Errorf("agy ran in %s, want the clone %s", got, b.App())
	}
	if r.read("linked.1") == "" || r.read("linked.2") == "" {
		t.Error("the token was not linked for both sessions")
	}
	if !strings.Contains(r.read("settings.1"), `"command(git)"`) || !strings.Contains(r.read("settings.1"), b.App()) {
		t.Errorf("settings: %s", r.read("settings.1"))
	}
	if errs, _ := os.ReadFile(filepath.Join(b.Dir(), "err.txt")); string(errs) != "stderr 1\nstderr 2\n" {
		t.Errorf("err.txt %q, want both sessions' stderr", errs)
	}
	if out, _ := os.ReadFile(filepath.Join(b.Dir(), "out2.txt")); string(out) != "session 2\n" {
		t.Errorf("out2.txt %q", out)
	}
	if !b.After() {
		t.Fatal("After: the sandbox is not intact")
	}
	b.ExitChecks()
	if len(b.Reasons()) != 0 || b.TimedOut() {
		t.Errorf("reasons %v, timed out %v\n%s", b.Reasons(), b.TimedOut(), r.out.String())
	}
	for _, p := range []string{TokenRel, ".gemini/antigravity-cli/settings.json"} {
		if _, err := os.Lstat(filepath.Join(b.Home(), p)); !os.IsNotExist(err) {
			t.Errorf("%s is still in the sandbox", p)
		}
	}
	if b, err := os.ReadFile(filepath.Join(r.real, TokenRel)); err != nil || string(b) != "token" {
		t.Errorf("the real token: %q %v", b, err)
	}
}

func TestBoxTimedOut(t *testing.T) {
	r := newRig(t)
	c := r.config("slow")
	c.Timeout = 300 * time.Millisecond
	b := r.prepared(c)
	put(t, filepath.Join(r.rec, "hang"), "", 0o644)
	if rc := b.Session(context.Background(), r.agy, filepath.Join(r.real, TokenRel), "p", "out.txt"); rc != -1 {
		t.Errorf("rc %d, want -1 for a killed agy", rc)
	}
	b.After()
	b.ExitChecks()
	if !b.TimedOut() || len(b.Reasons()) != 0 {
		t.Errorf("timed out %v, reasons %v", b.TimedOut(), b.Reasons())
	}
	if !strings.Contains(r.out.String(), "test: slow: agy timed out after 300ms; agy itself was killed\n") {
		t.Errorf("no timeout note:\n%s", r.out.String())
	}
}

func TestBoxMakeAndNote(t *testing.T) {
	r := newRig(t)
	c := r.config("twice")
	if b := r.box(c); !b.Make() {
		t.Fatalf("first Make: %v", b.Reasons())
	}
	b := r.box(c)
	if b.Make() || strings.Join(b.Reasons(), "; ") != ReasonExists {
		t.Errorf("a second Make: reasons %v, want [%s]", b.Reasons(), ReasonExists)
	}
	var out bytes.Buffer
	c.Prefix, c.Out = "work: fix-a", &out
	New(c).Note("line %s", "one\ntwo")
	if out.String() != "work: fix-a: line one?two\n" {
		t.Errorf("note %q", out.String())
	}
}

func TestBoxMakeTrialPath(t *testing.T) {
	r := newRig(t)
	c1, c2 := r.config(filepath.Join("stamp", "row", "1")), r.config(filepath.Join("stamp", "row", "2"))
	for _, c := range []Config{c1, c2} {
		if b := r.box(c); !b.Make() {
			t.Fatalf("Make %s: %v", c.Dir, b.Reasons())
		}
		if st, err := os.Stat(c.Dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v, want a 0700 directory", c.Dir, st, err)
		}
	}
	if b := r.box(c1); b.Make() || strings.Join(b.Reasons(), "; ") != ReasonExists {
		t.Errorf("trial 1 again: reasons %v, want [%s]", b.Reasons(), ReasonExists)
	}
}

func TestBoxTokenLinkRefused(t *testing.T) {
	r := newRig(t)
	b := r.prepared(r.config("tok"))
	put(t, filepath.Join(b.Home(), TokenRel), "in the way", 0o600)
	if rc := b.Session(context.Background(), r.agy, filepath.Join(r.real, TokenRel), "p", "out.txt"); rc != -1 {
		t.Errorf("rc %d, want -1", rc)
	}
	b.After()
	b.ExitChecks()
	if strings.Join(b.Reasons(), "; ") != ReasonToken || r.read("agy.n") != "" {
		t.Errorf("reasons %v, agy runs %q", b.Reasons(), r.read("agy.n"))
	}
	if strings.Contains(r.out.String(), "is no longer a regular file") {
		t.Errorf("a false warning about the real token:\n%s", r.out.String())
	}
	if err := os.Remove(filepath.Join(r.real, TokenRel)); err != nil {
		t.Fatal(err)
	}
	b2 := r.prepared(r.config("tok2"))
	put(t, filepath.Join(b2.Home(), TokenRel), "in the way", 0o600)
	b2.Session(context.Background(), r.agy, filepath.Join(r.real, TokenRel), "p", "out.txt")
	b2.After()
	if !strings.Contains(r.out.String(), "WARNING "+filepath.Join(r.real, TokenRel)+" is no longer a regular file") {
		t.Errorf("no warning for a real token that is gone:\n%s", r.out.String())
	}
}

func TestBoxLaterSessionNeedsIntact(t *testing.T) {
	r := newRig(t)
	b := r.prepared(r.config("swap"))
	tok := filepath.Join(r.real, TokenRel)
	if rc := b.Session(context.Background(), r.agy, tok, "p", "out.txt"); rc != 0 {
		t.Fatalf("rc %d", rc)
	}
	if err := os.Rename(b.App(), b.App()+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.tmp, b.App()); err != nil {
		t.Fatal(err)
	}
	if rc := b.Session(context.Background(), r.agy, tok, "p", "out2.txt"); rc != -1 || !b.Has(ReasonReplaced) {
		t.Errorf("rc %d, reasons %v", rc, b.Reasons())
	}
	if n := strings.TrimSpace(r.read("agy.n")); n != "1" {
		t.Errorf("agy ran %s times, want 1", n)
	}
	b.After()
	b.ExitChecks()
}

func TestBoxAgyArgsRejectsInvalidModel(t *testing.T) {
	t.Parallel()
	bGood := &Box{c: Config{Model: "gemini-4-neon-xhigh", PrintTimeout: "5m"}, app: "/app"}
	argsGood := bGood.agyArgs("hi")
	if !strings.Contains(strings.Join(argsGood, " "), "--model gemini-4-neon-xhigh") {
		t.Fatalf("valid model missing from agyArgs: %v", argsGood)
	}
	for _, bad := range []string{"-leading", "--evil", strings.Repeat("m", 65), "gemini-pro-orchestrator"} {
		bBad := &Box{c: Config{Model: bad, PrintTimeout: "5m"}, app: "/app"}
		if args := bBad.agyArgs("hi"); strings.Contains(strings.Join(args, " "), "--model") {
			t.Errorf("agyArgs(%q) included --model: %v", bad, args)
		}
		if rc := bBad.agy(context.Background(), "agy", "hi", "", "", false); rc != -1 {
			t.Errorf("agy(%q) rc = %d, want -1", bad, rc)
		}
		bBadEval := &Box{c: Config{EvalModel: bad, PrintTimeout: "5m"}, app: "/app"}
		if rc := bBadEval.agy(context.Background(), "agy", "hi", "", "", false); rc != -1 {
			t.Errorf("agy(EvalModel=%q) rc = %d, want -1", bad, rc)
		}
	}
}

func TestBoxBareAndPolicyHome(t *testing.T) {
	t.Run("bare excludes sb bin and writes bare-check.log", func(t *testing.T) {
		r := newRig(t)
		realBin := filepath.Join(r.real, ".local", "bin")
		put(t, filepath.Join(realBin, "fyr"), "#!/bin/sh\necho host-fyr\n", 0o755)
		t.Setenv("PATH", r.bin+string(os.PathListSeparator)+realBin+string(os.PathListSeparator)+"/usr/bin:/bin")
		c := r.config("bare-ok")
		c.Bare = true
		b := r.box(c)
		if !b.Make() || !b.Clone(context.Background()) {
			t.Fatalf("Make/Clone failed: %v", b.Reasons())
		}
		if gotPATH := b.agyPATH(); strings.Contains(gotPATH, filepath.Join(b.Home(), "bin")) {
			t.Errorf("bare agyPATH included SB/bin: %s", gotPATH)
		}
		if !b.VerifyBare() {
			t.Fatalf("VerifyBare failed: %v\n%s", b.Reasons(), r.out.String())
		}
		logBytes, err := os.ReadFile(filepath.Join(b.Dir(), "bare-check.log"))
		if err != nil || !strings.Contains(string(logBytes), "status=PASS") || !strings.Contains(string(logBytes), "gemini_config=absent") {
			t.Fatalf("bare-check.log = (%q, %v), want status=PASS and gemini_config=absent", string(logBytes), err)
		}
		// Must-fail: existing .gemini/config fails VerifyBare closed.
		if err := os.MkdirAll(filepath.Join(b.Home(), ".gemini", "config"), 0o700); err != nil {
			t.Fatal(err)
		}
		if b.VerifyBare() {
			t.Fatal("VerifyBare succeeded when .gemini/config existed")
		}
		// Must-fail: existing <SB>/.config/fyr state dir fails VerifyBare closed.
		cState := r.config("bare-state-leak")
		cState.Bare = true
		bState := r.box(cState)
		if !bState.Make() || !bState.Clone(context.Background()) {
			t.Fatalf("Make/Clone bState failed: %v", bState.Reasons())
		}
		put(t, filepath.Join(bState.Home(), harness.StateDir, "brain.db"), "planted", 0o600)
		if bState.VerifyBare() {
			t.Fatal("VerifyBare succeeded when SB/.config/fyr existed")
		}
		// Must-fail: fyr on non-home PATH dir fails VerifyBare closed.
		c2 := r.config("bare-fyr-leak")
		c2.Bare = true
		put(t, filepath.Join(r.bin, "fyr"), "#!/bin/sh\nexit 0\n", 0o755)
		b2 := r.box(c2)
		if !b2.Make() || !b2.Clone(context.Background()) {
			t.Fatalf("Make/Clone b2 failed: %v", b2.Reasons())
		}
		if b2.VerifyBare() {
			t.Fatal("VerifyBare succeeded when fyr was reachable on sandbox PATH")
		}
	})

	t.Run("PolicyHome stages policy from PolicyHome never RealHome", func(t *testing.T) {
		base := t.TempDir()
		realHome := filepath.Join(base, "real")
		policyHome := filepath.Join(base, "bench")
		sb := filepath.Join(base, "sb")
		for _, d := range []string{realHome, policyHome, sb} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		realPol := `{"version":1,"disabled_families":["real-must-not-load"]}` + "\n"
		benchPol := `{"version":1,"disabled_families":["anthropic"]}` + "\n"
		put(t, filepath.Join(realHome, harness.StateDir, "models-policy.json"), realPol, 0o600)
		put(t, filepath.Join(policyHome, harness.StateDir, "models-policy.json"), benchPol, 0o600)

		b := &Box{c: Config{RealHome: realHome, PolicyHome: policyHome, StageModelsPolicy: true}, sb: sb}
		if !b.stageSandboxModels() {
			t.Fatalf("stageSandboxModels failed: %v", b.Reasons())
		}
		dst := filepath.Join(sb, harness.StateDir, "models-policy.json")
		st, err := os.Lstat(dst)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o400 {
			t.Fatalf("staged policy = (err=%v, mode=%v), want regular 0400", err, st)
		}
		got, err := os.ReadFile(dst)
		if err != nil || string(got) != benchPol {
			t.Fatalf("staged policy body = (%q, %v), want %q", string(got), err, benchPol)
		}

		// When PolicyHome has no policy file, RealHome's policy must NOT leak in.
		emptyPolicyHome := filepath.Join(base, "empty-bench")
		sb2 := filepath.Join(base, "sb2")
		if err := os.MkdirAll(emptyPolicyHome, 0o700); err != nil {
			t.Fatal(err)
		}
		b2 := &Box{c: Config{RealHome: realHome, PolicyHome: emptyPolicyHome, StageModelsPolicy: true}, sb: sb2}
		if !b2.stageSandboxModels() {
			t.Fatalf("stageSandboxModels empty policyHome failed: %v", b2.Reasons())
		}
		if _, err := os.Lstat(filepath.Join(sb2, harness.StateDir, "models-policy.json")); !os.IsNotExist(err) {
			t.Fatalf("RealHome policy leaked when PolicyHome lacked models-policy.json: err=%v", err)
		}
	})
}
