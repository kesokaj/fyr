package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/harness"
	fyrisolate "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
)

// evalAgy is the CLI the verb tests drive. Session n (counted across the
// test) copies the template $TPL/n over the sandbox's Antigravity directory,
// so the metrics ingest finds real conversation files; --version answers
// for the record. The internal/eval tests cover the CLI's every other shape.
const evalAgy = `#!/bin/bash
REC=@REC@; TPL=@TPL@; CTL=@CTL@
if [ "$1" = --version ]; then echo "agy-fake 9.9"; echo second line; exit 0; fi
if [ "$1" = models ]; then printf 'gemini-4-carbon-high\tGemini 4 Carbon (High)\nclaude-opus-5-5-high\tClaude Opus 5.5 (High)\n'; exit 0; fi
while ! (set -C; : > "$REC/agy.lock") 2>/dev/null; do sleep 0.01; done
n=$(( $(cat "$REC/agy.n" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$REC/agy.n"
rm -f "$REC/agy.lock"
if [ -e "$CTL/hang" ]; then touch "$REC/started"; exec sleep 300; fi
if [ -e "$CTL/pair" ] && [ "$n" -le 2 ]; then touch "$REC/pair.$n"; for _ in $(seq 1 300); do [ -e "$REC/pair.1" ] && [ -e "$REC/pair.2" ] && break; sleep 0.01; done; [ -e "$REC/pair.1" ] && [ -e "$REC/pair.2" ] || exit 1; fi
if [ -d "$TPL/$n" ]; then cp -r "$TPL/$n/." "$HOME/.gemini/antigravity-cli/"; fi
env > "$REC/agy.env.$n"
echo "agy says ok"
`

// evalSelfScript stands in for the fyr each sandbox installs: install makes
// the binary the wrapper execs, and record list prints one record.
const evalSelfScript = `#!/bin/bash
case "$1" in
install) mkdir -p "$3/.local/bin"; printf '#!/bin/bash\necho "fyr $*"\n' > "$3/.local/bin/fyr"; chmod +x "$3/.local/bin/fyr" ;;
record) echo "GUIDE-eval  guide  current  2026-10-26  suite" ;;
esac
`

const evalSuite = "The suite of the verb tests.\n\n" +
	"| id | setup | prompt | prompt2 | check | agent | grants |\n" +
	"|---|---|---|---|---|---|---|\n" +
	"| `ok` |  | say ok |  | `grep -q 'agy says ok' \"$OUT\"` |  | named |\n" +
	"| `two` |  | first |  | `grep -q 'agy says ok' \"$OUT2\"` |  | named |\n" +
	"| `bad` |  | say ok |  | `false` |  | named |\n"

// evalRig is a project with a committed GUIDE-eval, a real home with a
// login, a fyr home, a fake agy on PATH and a fake fyr as the sandbox's.
type evalRig struct {
	t                                       *testing.T
	project, dir, home, real, rec, tpl, ctl string
	bin, self, harness                      string
}

func setEvalTestOverride(t *testing.T, home string, ov evalTestOverride) {
	t.Helper()
	key := convHomeKey(home)
	evalTestHomes.Store(key, ov)
	t.Cleanup(func() { evalTestHomes.Delete(key) })
}

func (r *evalRig) setOverride(fn func(*evalTestOverride)) {
	r.t.Helper()
	ov, _ := evalTestOverrideFor(r.home)
	if ov.env != nil {
		ov.env = maps.Clone(ov.env)
	}
	fn(&ov)
	setEvalTestOverride(r.t, r.home, ov)
}

func (r *evalRig) withFakeAgy() {
	r.t.Helper()
	r.t.Setenv("PATH", r.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newParallelEvalRig(t *testing.T, suite string, commit bool) *evalRig {
	t.Helper()
	for _, tool := range []string{"git", "bash", "cp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s here", tool)
		}
	}
	checkout, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if r, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = r
	}
	if out, err := exec.Command("git", "-C", tmp, "rev-parse", "--git-dir").CombinedOutput(); err == nil {
		t.Skipf("the test's temporary directory is inside a git checkout (%s): eval refuses that by design", strings.TrimSpace(string(out)))
	}
	r := &evalRig{
		t: t, project: filepath.Join(tmp, "project"), dir: filepath.Join(tmp, "project"),
		home: filepath.Join(tmp, "fyr-home"), real: filepath.Join(tmp, "real"),
		rec: filepath.Join(tmp, "rec"), tpl: filepath.Join(tmp, "tpl"), ctl: filepath.Join(tmp, "ctl"),
		bin: filepath.Join(tmp, "bin"), self: filepath.Join(tmp, "self"), harness: checkout,
	}
	for _, d := range []string{r.project, r.home, r.rec, r.tpl, r.ctl, r.bin, filepath.Join(r.real, ".gemini", "antigravity-cli")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(r.real, ".gemini", "antigravity-cli", "antigravity-oauth-token"), []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := strings.NewReplacer("@REC@", r.rec, "@TPL@", r.tpl, "@CTL@", r.ctl)
	if err := os.WriteFile(filepath.Join(r.bin, "agy"), []byte(sub.Replace(evalAgy)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.self, []byte(evalSelfScript), 0o755); err != nil {
		t.Fatal(err)
	}
	setEvalTestOverride(t, r.home, evalTestOverride{
		self: func() (string, error) { return r.self, nil },
		testHook: func(o *eval.Options) {
			o.Runner = fyrisolate.RunnerIsolate
			o.TestRO = append(o.TestRO, r.bin, r.ctl, r.tpl)
			o.TestRW = append(o.TestRW, r.rec)
		},
		env: map[string]string{"HOME": r.real},
	})

	r.git("init", "-q")
	if err := os.WriteFile(filepath.Join(r.project, "README.md"), []byte("demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if suite != "" {
		r.mustRun(strings.NewReader(suite), "record", "add", "guide", "--id", "GUIDE-eval", "--title", "suite", "--home", r.home)
	} else {
		r.mustRun(strings.NewReader("not the suite"), "record", "add", "guide", "--id", "GUIDE-other", "--title", "other", "--home", r.home)
	}
	r.mustRun(nil, "record", "export", "--home", r.home)
	if commit {
		r.git("add", "-A")
		r.git("commit", "-qm", "fixture")
	} else {
		r.git("add", "README.md")
		r.git("commit", "-qm", "fixture")
	}
	return r
}

func newEvalRig(t *testing.T, suite string, commit bool) *evalRig {
	t.Helper()
	r := newParallelEvalRig(t, suite, commit)
	r.withFakeAgy()
	return r
}

func (r *evalRig) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.project, "-c", "user.name=t", "-c", "user.email=t@localhost"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func hasDirArg(args []string) bool {
	for _, a := range args {
		if a == "--dir" || a == "-dir" || a == "-C" || strings.HasPrefix(a, "--dir=") || strings.HasPrefix(a, "-C=") {
			return true
		}
	}
	return false
}

// mustRun runs a verb against r.project (using --dir and --body-file instead
// of process-wide chdir or global stdin) and fails the test on any error.
func (r *evalRig) mustRun(in *strings.Reader, args ...string) string {
	r.t.Helper()
	call := append([]string(nil), args...)
	if in != nil {
		b, err := io.ReadAll(in)
		if err != nil {
			r.t.Fatal(err)
		}
		f := filepath.Join(r.t.TempDir(), "body.md")
		if err := os.WriteFile(f, b, 0o600); err != nil {
			r.t.Fatal(err)
		}
		filtered := make([]string, 0, len(call)+2)
		for _, a := range call {
			if a == "--body" {
				continue
			}
			filtered = append(filtered, a)
		}
		call = append(filtered, "--body-file", f)
	}
	if !hasDirArg(call) {
		call = append(call, "--dir", r.project)
	}
	var out bytes.Buffer
	if err := run(call, &out); err != nil {
		r.t.Fatalf("%v: %v\n%s", call, err, out.String())
	}
	return out.String()
}

// eval runs `fyr eval` with the rig's home, directory and harness and returns
// the output and the exit status.
func (r *evalRig) eval(args ...string) (string, int) {
	r.t.Helper()
	var out bytes.Buffer
	base := []string{"eval", "--repo", r.harness, "--home", r.home}
	if !hasDirArg(args) {
		base = append(base, "--dir", r.dir)
	}
	err := run(append(base, args...), &out)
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

// template makes session n's conversations: every id in ids, in one home.
func (r *evalRig) template(n string, ids ...string) { r.templateModel(n, "", ids...) }

// templateModel is template with each conversation's model call naming model.
func (r *evalRig) templateModel(n, model string, ids ...string) {
	for _, id := range ids {
		agyHomeModel(r.t, filepath.Join(r.tpl, n), id, "/p", model)
	}
	// agyHome writes under <home>/.gemini/antigravity-cli; the fake copies
	// the template's contents over the sandbox's directory of that name.
	src := filepath.Join(r.tpl, n, ".gemini", "antigravity-cli")
	tmp := filepath.Join(r.tpl, n+".tmp")
	if err := os.Rename(src, tmp); err != nil {
		r.t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.tpl, n)); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(r.tpl, n)); err != nil {
		r.t.Fatal(err)
	}
}

var recordIDLine = regexp.MustCompile(`(?m)^eval: (\d+) of (\d+) PASS, \d+ errors?; record (TEST-\S+)$`)

func (r *evalRig) passK(label string) (k, passed int) {
	r.t.Helper()
	return passK(r.t, r.home, label)
}

func passK(t *testing.T, home, label string) (k, passed int) {
	t.Helper()
	a := a6(t, home, label)
	return a.K, a.Passed
}

// a6Row is one label's A6 keys in show --json.
type a6Row struct {
	K      int `json:"k"`
	Passed int `json:"passed"`
	N      int `json:"n"`
	Errors int `json:"errors"`
}

func a6(t *testing.T, home, label string) a6Row {
	t.Helper()
	if _, err := os.Stat(metrics.Path(home)); os.IsNotExist(err) {
		return a6Row{} // nothing was ever ingested into this home
	}
	var buf bytes.Buffer
	if err := run([]string{"metrics", "show", "--label", label, "--since", "2026-10-01", "--json", "--home", home}, &buf); err != nil {
		t.Fatalf("metrics show: %v\n%s", err, buf.String())
	}
	out := buf.String()
	var sum struct {
		A struct {
			PassK map[string]a6Row `json:"pass_k"`
		} `json:"A"`
	}
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatalf("metrics show --json: %v\n%s", err, out)
	}
	return sum.A.PassK[label]
}

// TestEvalVerb is the golden path: the row's line, one testing record with
// the body the spec names, and the sandbox ingested with its label and
// outcome.
func TestEvalVerb(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	r.template("1", "C1")
	out, code := r.eval("ok")
	if code != 0 {
		t.Fatalf("eval ok: exit %d\n%s", code, out)
	}
	if !regexp.MustCompile(`(?m)^eval: ok#1  PASS  agy exit 0  \d+s \(\d+s session\)  6 tok  ` + regexp.QuoteMeta(filepath.Join(r.home, harness.StateDir, "eval", filepath.Base(r.project))) + `/\d{4}-\d\d-\d\d-\d{6}/ok/1$`).MatchString(out) {
		t.Errorf("the row line is missing or misshapen:\n%s", out)
	}
	m := recordIDLine.FindStringSubmatch(out)
	if m == nil || m[1] != "1" || m[2] != "1" {
		t.Fatalf("no summary line naming the record:\n%s", out)
	}
	got := r.mustRun(nil, "record", "get", m[3], "--home", r.home)
	for _, want := range []string{"Eval — 1 of 1 PASS at ", "testing  closed", "- fyr: ", "- project: " + r.project + " at ", "- fixture: " + r.project + " at ",
		"- install source: " + r.harness, "; agy: agy-fake 9.9; harness: ", "| row | trial | status | cause | reasons | agy exit | seconds | session s | tokens | sandbox |", "| `ok` | 1 | PASS | - | - | 0 | ", "| 6 | `"} {
		if !strings.Contains(got, want) {
			t.Errorf("the record lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "agy says ok") {
		t.Errorf("the CLI's output reached the record:\n%s", got)
	}
	if named := strings.Contains(got, "the leftover-process check did not run"); named == eval.ProcsChecked {
		t.Errorf("the record names the skipped process check: %v, want %v (eval.ProcsChecked %v):\n%s", named, !eval.ProcsChecked, eval.ProcsChecked, got)
	}
	if k, passed := r.passK("eval=ok"); k != 1 || passed != 1 {
		t.Errorf("pass^k of eval=ok: k %d passed %d, want 1 and 1", k, passed)
	}
	trials := exported(t, r.home, "trials")
	if len(trials) != 1 {
		t.Fatalf("%d trials rows, want 1: %v", len(trials), trials)
	}
	tr := trials[0]
	wantKey := harnessKey(harness.Source{Dir: r.harness})
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d-\d{6}/ok/1$`).MatchString(str(tr["run"])) || tr["label"] != "eval=ok" || tr["status"] != "pass" || tr["cause"] != "" ||
		tr["harness"] != wantKey || tr["cli"] != "agy-fake 9.9" || tr["session_seconds"] == nil || tr["started_at"] == nil || tr["tokens"] != float64(6) {
		t.Errorf("the trial row: %v (want harness %q, tokens 6)", tr, wantKey)
	}
	for _, x := range exported(t, r.home, "sessions") {
		if x["run"] != tr["run"] {
			t.Errorf("session %v: run %v, want the trial's %v", x["id"], x["run"], tr["run"])
		}
	}
}

// TestEvalVerbPrompt2 runs a two-session row: both sessions are ingested
// under the row's label with its outcome and one run, the trial's, so
// pass^k counts one trial, not two (D12 closed for new data; the
// eval-metrics plan A2).
func TestEvalVerbPrompt2(t *testing.T) {
	suite := strings.Replace(evalSuite, "| `two` |  | first |  |", "| `two` |  | first | second |", 1)
	r := newEvalRig(t, suite, true)
	r.template("1", "C1")
	r.template("2", "C1", "C2")
	out, code := r.eval("two")
	if code != 0 {
		t.Fatalf("eval two: exit %d\n%s", code, out)
	}
	if n := strings.TrimSpace(readFile(t, filepath.Join(r.rec, "agy.n"))); n != "2" {
		t.Fatalf("agy ran %s times, want 2", n)
	}
	if k, passed := r.passK("eval=two"); k != 1 || passed != 1 {
		t.Errorf("pass^k of eval=two: k %d passed %d, want 1 and 1 (one trial)", k, passed)
	}
	trials := exported(t, r.home, "trials")
	sessions := exported(t, r.home, "sessions")
	if len(trials) != 1 || len(sessions) != 2 {
		t.Fatalf("%d trials and %d sessions, want 1 and 2", len(trials), len(sessions))
	}
	if trials[0]["tokens"] != float64(12) {
		t.Errorf("prompt2 trial tokens = %v, want 12 (sum across both sessions)", trials[0]["tokens"])
	}
	for _, x := range sessions {
		if x["run"] != trials[0]["run"] || x["outcome"] != "pass" {
			t.Errorf("session %v: run %v outcome %v, want %v and pass", x["id"], x["run"], x["outcome"], trials[0]["run"])
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A failing row exits 1, is recorded as such, and is ingested as fail, never
// skipped (D6).
func TestEvalVerbFail(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	r.template("1", "C1")
	r.template("2", "C2")
	out, code := r.eval("ok", "bad")
	if code != 1 {
		t.Fatalf("eval ok bad: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "eval: bad#1  FAIL (check; check failed)  agy exit 0") {
		t.Errorf("no FAIL line for bad:\n%s", out)
	}
	m := recordIDLine.FindStringSubmatch(out)
	if m == nil || m[1] != "1" || m[2] != "2" {
		t.Fatalf("summary: want 1 of 2 PASS:\n%s", out)
	}
	got := r.mustRun(nil, "record", "get", m[3], "--home", r.home)
	if !strings.Contains(got, "| `bad` | 1 | FAIL | check | check failed | 0 | ") || !strings.Contains(got, "| `ok` | 1 | PASS | - | - | 0 | ") {
		t.Errorf("the record's table:\n%s", got)
	}
	if k, passed := r.passK("eval=bad"); k != 1 || passed != 0 {
		t.Errorf("pass^k of eval=bad: k %d passed %d, want 1 and 0", k, passed)
	}
	for _, tr := range exported(t, r.home, "trials") {
		want := map[string]string{"eval=ok": "pass/", "eval=bad": "fail/check"}[str(tr["label"])]
		if str(tr["status"])+"/"+str(tr["cause"]) != want {
			t.Errorf("the trial row: %v, want %s", tr, want)
		}
	}
}

// An ingest or a trial write that fails is named and makes the invocation
// exit 1; the verdict stands and the record is still written.
func TestEvalVerbIngestFails(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	if err := os.MkdirAll(filepath.Join(r.home, harness.StateDir, "metrics.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, code := r.eval("ok")
	if code != 1 || !strings.Contains(out, "eval: ok#1  PASS") || !strings.Contains(out, "eval: ok#1 ingest: ") || recordIDLine.FindString(out) == "" {
		t.Fatalf("exit %d, want 1 with the PASS line, the ingest error and the record:\n%s", code, out)
	}
	// The same store holds the trials: its write fails first and is named
	// with the trial, and the verdict stands (the eval-metrics plan § Failure
	// modes).
	if !strings.Contains(out, "eval: ok#1 trial: ") {
		t.Errorf("no trial-write error line:\n%s", out)
	}
}

// A record that cannot be written: every row line, then the error, exit 1.
func TestEvalVerbRecordFails(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	// The rig's record add made the store; a directory in its place cannot
	// be opened.
	stores, _ := filepath.Glob(filepath.Join(r.home, harness.StateDir, "brain.db*"))
	for _, p := range stores {
		os.Remove(p)
	}
	if err := os.MkdirAll(filepath.Join(r.home, harness.StateDir, "brain.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, code := r.eval("ok")
	if code != 1 || !strings.Contains(out, "eval: ok#1  PASS") || !strings.Contains(out, "eval: record: ") {
		t.Fatalf("exit %d, want 1 with the row line and the record error:\n%s", code, out)
	}
}

// SIGINT during a row: the trial is an ERROR (interrupted), the row's other
// trials and the rows after it do not run, and the started one is still
// recorded as a trial, ingested and written to the record (D22).
func TestEvalVerbInterrupted(t *testing.T) {
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) { evalInterrupted(t, s) })
	}
}

func evalInterrupted(t *testing.T, s syscall.Signal) {
	r := newEvalRig(t, evalSuite, true)
	if err := os.WriteFile(filepath.Join(r.ctl, "hang"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		for i := 0; i < 600; i++ {
			if _, err := os.Stat(filepath.Join(r.rec, "started")); err == nil {
				syscall.Kill(os.Getpid(), s)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	out, code := r.eval("--runs", "3", "ok", "bad")
	if code != 1 || !strings.Contains(out, "eval: ok#1  ERROR (interrupted)  ") || strings.Contains(out, "eval: bad") || strings.Contains(out, "/ok/2") {
		t.Fatalf("exit %d, want 1 with ok's first trial interrupted, its others and bad not run:\n%s", code, out)
	}
	trials := exported(t, r.home, "trials")
	if len(trials) != 1 || trials[0]["status"] != "error" || trials[0]["cause"] != "interrupted" || !strings.HasSuffix(str(trials[0]["run"]), "/ok/1") {
		t.Errorf("the trials rows: %v, want one, ok/1 error interrupted", trials)
	}
	m := recordIDLine.FindStringSubmatch(out)
	if m == nil || m[1] != "0" || m[2] != "0" || !strings.Contains(m[0], ", 1 error;") {
		t.Fatalf("summary: want 0 of 0 PASS, 1 error (an ERROR is not graded):\n%s", out)
	}
	if k, passed := r.passK("eval=ok"); k != 0 || passed != 0 {
		// No conversation was written before the hang: nothing to count,
		// and the ingest itself must not have failed (it would print).
		t.Errorf("pass^k of eval=ok: k %d passed %d, want none", k, passed)
	}
	if strings.Contains(out, "ingest:") {
		t.Errorf("the interrupted row's ingest failed:\n%s", out)
	}
}

// A signal that lands after the refusals and before the first row starts
// runs nothing, so it writes no record: exit 1, the export unchanged.
func TestEvalVerbInterruptedBeforeFirstRow(t *testing.T) {
	r := newEvalRig(t, evalSuite, true)
	export := filepath.Join(r.project, ".agents", "trail.jsonl")
	before, err := os.ReadFile(export)
	if err != nil {
		t.Fatal(err)
	}
	r.setOverride(func(ov *evalTestOverride) {
		ov.run = func(ctx context.Context, o eval.Options, rows []eval.Row) ([]eval.Result, error) {
			syscall.Kill(os.Getpid(), syscall.SIGINT)
			<-ctx.Done()
			return eval.Run(ctx, o, rows)
		}
	})
	out, code := r.eval("ok")
	if code != 1 || !strings.Contains(out, "eval: interrupted before the first row; no record written") || recordIDLine.MatchString(out) {
		t.Fatalf("exit %d, want 1 with no row run and no record:\n%s", code, out)
	}
	if after, err := os.ReadFile(export); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the export changed (err %v):\n%s", err, after)
	}
}

func assertEvalRefusal(t *testing.T, r *evalRig, args []string, want string) {
	t.Helper()
	trailBefore, _ := os.ReadFile(filepath.Join(r.project, ".agents", "trail.jsonl"))
	out, code := r.eval(args...)
	if code != 2 || !strings.Contains(out, want) {
		t.Fatalf("exit %d, want 2 naming %q:\n%s", code, want, out)
	}
	if _, err := os.Stat(filepath.Join(r.home, harness.StateDir, "eval")); !os.IsNotExist(err) {
		t.Errorf("the sandbox root was created: %v", err)
	}
	if trailAfter, _ := os.ReadFile(filepath.Join(r.project, ".agents", "trail.jsonl")); !bytes.Equal(trailBefore, trailAfter) {
		t.Error("a refusal wrote the trail export")
	}
	if n, err := os.ReadFile(filepath.Join(r.rec, "agy.n")); err == nil {
		t.Errorf("agy ran %s times", n)
	}
}

// Every refusal exits 2 before anything is created: no sandbox root and no
// record (the export unchanged).
func TestEvalVerbRefusals(t *testing.T) {
	// "no agy" mutates process PATH for internal/eval's exec.LookPath("agy"),
	// so run it synchronously before the 26 parallel refusal subtests.
	t.Run("no agy", func(t *testing.T) {
		r := newParallelEvalRig(t, evalSuite, true)
		t.Setenv("PATH", "/usr/bin:/bin")
		if _, err := exec.LookPath("agy"); err == nil {
			t.Skip("an agy on /usr/bin or /bin")
		}
		assertEvalRefusal(t, r, []string{"ok"}, "eval: agy not found on PATH")
	})
	for name, tc := range map[string]struct {
		suite  string
		commit bool
		setup  func(r *evalRig) []string // the arguments after eval's own --repo and --home
		want   string
	}{
		"no row":                 {evalSuite, true, func(*evalRig) []string { return nil }, "usage: fyr eval"},
		"--list with a row":      {evalSuite, true, func(*evalRig) []string { return []string{"--list", "ok"} }, "--list takes no row"},
		"unknown flag":           {evalSuite, true, func(*evalRig) []string { return []string{"--no-such-flag", "ok"} }, "flag provided but not defined: -no-such-flag"},
		"--runs 0":               {evalSuite, true, func(*evalRig) []string { return []string{"--runs", "0", "ok"} }, "fyr eval: --runs 0: want 1 to 25"},
		"--runs 26":              {evalSuite, true, func(*evalRig) []string { return []string{"--runs", "26", "ok"} }, "fyr eval: --runs 26: want 1 to 25"},
		"--runs -1":              {evalSuite, true, func(*evalRig) []string { return []string{"--runs", "-1", "ok"} }, "fyr eval: --runs -1: want 1 to 25"},
		"--runs not a number":    {evalSuite, true, func(*evalRig) []string { return []string{"--runs", "two", "ok"} }, `invalid value "two" for flag -runs`},
		"--list with --runs":     {evalSuite, true, func(*evalRig) []string { return []string{"--list", "--runs", "2"} }, "--list takes no --runs"},
		"--parallel 0":           {evalSuite, true, func(*evalRig) []string { return []string{"--parallel", "0", "ok"} }, "fyr eval: --parallel 0: want 1 to 25"},
		"--parallel 26":          {evalSuite, true, func(*evalRig) []string { return []string{"--parallel", "26", "ok"} }, "fyr eval: --parallel 26: want 1 to 25"},
		"--list with --parallel": {evalSuite, true, func(*evalRig) []string { return []string{"--list", "--parallel", "2"} }, "--list takes no --parallel"},
		"unknown row":            {evalSuite, true, func(*evalRig) []string { return []string{"ok", "nope"} }, `eval: no row "nope" in GUIDE-eval`},
		"row named twice":        {evalSuite, true, func(*evalRig) []string { return []string{"ok", "ok"} }, "eval: row ok is named twice"},
		"not a checkout": {evalSuite, true, func(r *evalRig) []string {
			r.dir = r.t.TempDir()
			return []string{"ok"}
		}, "is not a git checkout"},
		"no install source": {evalSuite, true, func(r *evalRig) []string { r.harness = filepath.Join(r.real, "no-such-tree"); return []string{"ok"} }, "eval: "},
		"home inside a checkout": {evalSuite, true, func(r *evalRig) []string {
			ov, _ := evalTestOverrideFor(r.home)
			r.home = filepath.Join(r.project, ".agents", "scratch", "home")
			setEvalTestOverride(r.t, r.home, ov)
			return []string{"ok"}
		}, "is inside a git checkout (BUG-106); use a --home outside every checkout"},
		"no suite":       {"", true, func(*evalRig) []string { return []string{"ok"} }, "eval: no GUIDE-eval record in "},
		"not committed":  {evalSuite, false, func(*evalRig) []string { return []string{"ok"} }, "eval: GUIDE-eval is not committed; commit it first"},
		"does not parse": {"| id | setup | prompt | prompt2 | check | agent | grants |\n|---|---|---|---|---|---|---|\n| `x` |  |  |  | `true` |  | named |\n", true, func(*evalRig) []string { return []string{"x"} }, "eval: GUIDE-eval line 3"},
		"uncommitted change": {evalSuite, true, func(r *evalRig) []string {
			r.mustRun(strings.NewReader(evalSuite+"\nmore prose\n"), "record", "edit", "GUIDE-eval", "--body", "--home", r.home)
			return []string{"ok"}
		}, "eval: GUIDE-eval has uncommitted changes; commit them first"},
		"no login": {evalSuite, true, func(r *evalRig) []string {
			os.Remove(filepath.Join(r.real, ".gemini", "antigravity-cli", "antigravity-oauth-token"))
			return []string{"ok"}
		}, "eval: no Antigravity login"}, // darwin adds "neither … nor a Keychain folder"
		"login is a link": {evalSuite, true, func(r *evalRig) []string {
			tok := filepath.Join(r.real, ".gemini", "antigravity-cli", "antigravity-oauth-token")
			os.Rename(tok, tok+".real")
			os.Symlink(tok+".real", tok)
			return []string{"ok"}
		}, "eval: no Antigravity login at "},
		"fixture not a repository": {evalSuite, true, func(r *evalRig) []string { return []string{"--fixture", r.t.TempDir(), "ok"} }, "is not a git repository"},
		"invalid --model":          {evalSuite, true, func(*evalRig) []string { return []string{"--model", "bad;model", "ok"} }, `fyr eval: invalid --model "bad;model"`},
		"empty --model":            {evalSuite, true, func(*evalRig) []string { return []string{"--model", "", "ok"} }, `fyr eval: invalid --model ""`},
		"interactive-only --model": {evalSuite, true, func(*evalRig) []string { return []string{"--model", "gemini-pro-orchestrator", "ok"} }, `is interactive-only and cannot run headless`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newParallelEvalRig(t, tc.suite, tc.commit)
			args := tc.setup(r)
			assertEvalRefusal(t, r, args, tc.want)
		})
	}
}

// --list prints one line per row from the working export, even when it
// differs from HEAD's, and runs nothing (D19).
func TestEvalVerbList(t *testing.T) {
	t.Parallel()
	suite := strings.Replace(evalSuite, "| `bad` |  | say ok |  | `false` |  | named |", "| `bad` |  | say ok |  | `false` | reviewer | wide: needs bash |", 1)
	r := newParallelEvalRig(t, suite, false)
	out, code := r.eval("--list")
	if code != 0 || out != "ok  -  named  v1  capability\ntwo  -  named  v1  capability\nbad  reviewer  wide  v1  capability\n" {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(r.home, harness.StateDir, "eval")); !os.IsNotExist(err) {
		t.Errorf("--list created the sandbox root: %v", err)
	}
}

// An install source Dirty cannot read is labelled unknown, never shown as a
// clean tree (security review of the 2026-10-27 fix).
func TestEvalBodyLabelsAnUnreadableSource(t *testing.T) {
	t.Parallel()
	notRepo := t.TempDir()
	body := evalRecord{root: t.TempDir(), src: harness.Source{Dir: notRepo}, cli: "agy"}.body()
	if !strings.Contains(body, notRepo+" (dirty: unknown") {
		t.Errorf("source line not labelled unknown:\n%s", body)
	}
}

func TestEvalVerbDefaultRunner(t *testing.T) {
	t.Parallel()
	c := &runtimeCtx{cmd: "eval", fs: flag.NewFlagSet("eval", flag.ContinueOnError), out: &bytes.Buffer{}}
	allVerbs()["eval"].flags(c)
	if err := c.fs.Parse([]string{"ok"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if evalOptsOf(c).runner != fyrisolate.DefaultRunner {
		t.Errorf("default --runner = %q, want %q", evalOptsOf(c).runner, fyrisolate.DefaultRunner)
	}
	if err := evalUsage(c, c.fs.Args()); err != nil {
		t.Errorf("evalUsage default: %v", err)
	}
	c2 := &runtimeCtx{cmd: "eval", fs: flag.NewFlagSet("eval", flag.ContinueOnError), out: &bytes.Buffer{}}
	allVerbs()["eval"].flags(c2)
	_ = c2.fs.Parse([]string{"--runner", "auto", "ok"})
	if err := evalUsage(c2, c2.fs.Args()); err == nil {
		t.Error("expected evalUsage to reject --runner auto")
	}
	if evalOptsOf(c).runner != fyrisolate.DefaultRunner {
		t.Errorf("second invocation mutated first evalOpts: runner = %q, want %q", evalOptsOf(c).runner, fyrisolate.DefaultRunner)
	}
}

func TestEvalAndDreamAutoWatchGraphOptsIsolation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// eval writesState: normal row with scratch home writes; --list does not.
	cEval := newCtx("eval", allVerbs()["eval"], &bytes.Buffer{})
	cEval.home, cEval.homeFlag = home, home
	if err := cEval.fs.Parse([]string{"ok"}); err != nil {
		t.Fatalf("eval parse: %v", err)
	}
	if !cEval.writesState() {
		t.Error("eval ok writesState() = false, want true")
	}
	cEvalList := newCtx("eval", allVerbs()["eval"], &bytes.Buffer{})
	cEvalList.home, cEvalList.homeFlag = home, home
	if err := cEvalList.fs.Parse([]string{"--list"}); err != nil {
		t.Fatalf("eval --list parse: %v", err)
	}
	if cEvalList.writesState() {
		t.Error("eval --list writesState() = true, want false")
	}
	if evalOptsOf(cEval).list {
		t.Error("second eval invocation mutated first evalOpts.list")
	}
	// dream writesState: real run writes; --dry-run does not.
	cDream := newCtx("dream", allVerbs()["dream"], &bytes.Buffer{})
	if err := cDream.fs.Parse([]string{"--all"}); err != nil {
		t.Fatalf("dream parse: %v", err)
	}
	if !cDream.writesState() {
		t.Error("dream --all writesState() = false, want true")
	}
	cDreamDry := newCtx("dream", allVerbs()["dream"], &bytes.Buffer{})
	if err := cDreamDry.fs.Parse([]string{"--all", "--dry-run"}); err != nil {
		t.Fatalf("dream --dry-run parse: %v", err)
	}
	if cDreamDry.writesState() {
		t.Error("dream --all --dry-run writesState() = true, want false")
	}
	// auto writesState: on/run writes; status and --dry-run do not.
	cAutoOn := newCtx("auto", allVerbs()["auto"], &bytes.Buffer{})
	if err := cAutoOn.fs.Parse([]string{"on"}); err != nil {
		t.Fatalf("auto on parse: %v", err)
	}
	if !cAutoOn.writesState() {
		t.Error("auto on writesState() = false, want true")
	}
	cAutoDry := newCtx("auto", allVerbs()["auto"], &bytes.Buffer{})
	if err := cAutoDry.fs.Parse([]string{"--dry-run", "run"}); err != nil {
		t.Fatalf("auto --dry-run run parse: %v", err)
	}
	if cAutoDry.writesState() {
		t.Error("auto --dry-run run writesState() = true, want false")
	}
	// *OptsOf initializes and stores on nil c.opts.
	blank := &runtimeCtx{}
	evalOptsOf(blank).list = true
	if !evalOptsOf(blank).list {
		t.Error("evalOptsOf(blank) did not persist allocated struct on c.opts")
	}
}

func TestEvalVerbModelEnvPropagation(t *testing.T) {
	t.Run("explicit --model sets FYR_EVAL_MODEL in sandbox", func(t *testing.T) {
		t.Setenv(fyrisolate.EvalModelEnv, "leaked-host-model")
		r := newEvalRig(t, evalSuite, true)
		r.template("1", "C1")
		out, code := r.eval("--model", "gemini-4-carbon-high", "ok")
		if code != 0 {
			t.Fatalf("eval --model ok: exit %d\n%s", code, out)
		}
		env := readFile(t, filepath.Join(r.rec, "agy.env.1"))
		if !strings.Contains(env, fyrisolate.EvalModelEnv+"=gemini-4-carbon-high\n") {
			t.Errorf("sandbox agy env missing %s=gemini-4-carbon-high:\n%s", fyrisolate.EvalModelEnv, env)
		}
	})
	t.Run("omitted --model leaves FYR_EVAL_MODEL unset", func(t *testing.T) {
		t.Setenv(fyrisolate.EvalModelEnv, "leaked-host-model")
		r := newEvalRig(t, evalSuite, true)
		r.template("1", "C1")
		out, code := r.eval("ok")
		if code != 0 {
			t.Fatalf("eval ok: exit %d\n%s", code, out)
		}
		env := readFile(t, filepath.Join(r.rec, "agy.env.1"))
		if strings.Contains(env, fyrisolate.EvalModelEnv+"=") {
			t.Errorf("sandbox agy env leaked %s when --model omitted:\n%s", fyrisolate.EvalModelEnv, env)
		}
	})
}

func TestEvalExpectSkillFlagsAndRefusals(t *testing.T) {
	t.Parallel()
	t.Run("invalid slugs and list conflict exit 2 before touching stores", func(t *testing.T) {
		t.Parallel()
		for name, args := range map[string][]string{
			"empty":          {"--expect-skill", "", "ok"},
			"trailing comma": {"--expect-skill", "golang,", "ok"},
			"leading comma":  {"--expect-skill", ",golang", "ok"},
			"uppercase slug": {"--expect-skill", "Bad_Slug", "ok"},
			"path traversal": {"--expect-skill", "../evil", "ok"},
			"list conflict":  {"--list", "--expect-skill", "golang"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				r := newParallelEvalRig(t, evalSuite, true)
				out, code := r.eval(args...)
				if code != 2 {
					t.Fatalf("eval %v: exit %d, want 2:\n%s", args, code, out)
				}
				if _, err := os.Stat(filepath.Join(r.home, harness.StateDir, "eval")); !os.IsNotExist(err) {
					t.Errorf("refusal created sandbox root: %v", err)
				}
			})
		}
	})

	t.Run("wires normalized deduplicated slugs into eval.Options", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		var gotExpect []string
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, rows []eval.Row) ([]eval.Result, error) {
				gotExpect = append([]string(nil), o.ExpectSkills...)
				return []eval.Result{{
					Row: rows[0].ID, Trial: 1, Run: "2026-12-14-100000/ok/1", Status: eval.StatusPass,
					Started: time.Now().UTC(), Seconds: 1, Dir: filepath.Join(o.Home, "sb1"),
					SkillChecked: true, SkillLoaded: true, LoadedSkills: []string{"golang"},
				}}, nil
			}
		})
		out, code := r.eval("--expect-skill", "golang, fyr-swarm, golang", "ok")
		if code != 0 {
			t.Fatalf("eval --expect-skill ok: exit %d\n%s", code, out)
		}
		if strings.Join(gotExpect, ",") != "golang,fyr-swarm" {
			t.Fatalf("Options.ExpectSkills = %v, want [golang fyr-swarm]", gotExpect)
		}
	})
}

func TestEvalHomeOverrideParallelSeam(t *testing.T) {
	t.Parallel()

	t.Run("unset home falls back cleanly", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if _, ok := evalTestOverrideFor(home); ok {
			t.Fatalf("unexpected override for fresh home %s", home)
		}
		if _, ok := evalTestOverrideFor(""); ok {
			t.Fatal("unexpected override for empty home")
		}
		if got, err := evalUserHomeDir(home); err != nil || got == "" {
			t.Errorf("evalUserHomeDir(unset) = (%q, %v), want non-empty os.UserHomeDir", got, err)
		}
		if got := evalEnvForHome(home, "PATH"); got != os.Getenv("PATH") {
			t.Errorf("evalEnvForHome(unset, PATH) = %q, want os.Getenv(PATH)", got)
		}
		if _, err := evalSelfForHome(home)(); err != nil {
			t.Errorf("evalSelfForHome(unset)() err = %v", err)
		}
		if _, err := evalAccountHomeDirForHome(home)(); err != nil {
			t.Errorf("evalAccountHomeDirForHome(unset)() err = %v", err)
		}
		if evalRunForHome(home) == nil {
			t.Error("evalRunForHome(unset) = nil, want default evalRun")
		}
	})

	t.Run("concurrent isolated overrides do not leak across homes", func(t *testing.T) {
		t.Parallel()
		for i := range 8 {
			i := i
			t.Run(strings.Repeat("w", i+1), func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				realHome := t.TempDir()
				wantSelf := filepath.Join(home, "fake-fyr")
				wantRunID := "run-" + filepath.Base(home)
				hookCalled := false

				setEvalTestOverride(t, home, evalTestOverride{
					self: func() (string, error) { return wantSelf, nil },
					run: func(_ context.Context, _ eval.Options, _ []eval.Row) ([]eval.Result, error) {
						return []eval.Result{{Run: wantRunID, Status: eval.StatusPass}}, nil
					},
					testHook: func(o *eval.Options) {
						hookCalled = true
						o.Runner = fyrisolate.RunnerIsolate
					},
					accountHomeDir: func() (string, error) { return realHome, nil },
					env: map[string]string{
						"HOME":         realHome,
						"EVAL_SEAM_ID": wantRunID,
						"EVAL_EMPTY":   "",
					},
				})

				// Relative/uncleaned spelling of the same home resolves to the same sync.Map key.
				alias := filepath.Join(home, ".", filepath.Base(home), "..")
				if got, err := evalSelfForHome(alias)(); err != nil || got != wantSelf {
					t.Fatalf("evalSelfForHome = (%q, %v), want %q", got, err, wantSelf)
				}
				res, err := evalRunForHome(alias)(context.Background(), eval.Options{}, nil)
				if err != nil || len(res) != 1 || res[0].Run != wantRunID {
					t.Fatalf("evalRunForHome = (%v, %v), want run %q", res, err, wantRunID)
				}
				var opts eval.Options
				if hook := evalTestHookForHome(alias); hook == nil {
					t.Fatal("evalTestHookForHome = nil, want hook")
				} else {
					hook(&opts)
				}
				if !hookCalled || opts.Runner != fyrisolate.RunnerIsolate {
					t.Fatalf("evalTestHookForHome did not run expected hook: called=%v runner=%q", hookCalled, opts.Runner)
				}
				if got, err := evalAccountHomeDirForHome(alias)(); err != nil || got != realHome {
					t.Fatalf("evalAccountHomeDirForHome = (%q, %v), want %q", got, err, realHome)
				}
				if got, err := evalUserHomeDir(alias); err != nil || got != realHome {
					t.Fatalf("evalUserHomeDir = (%q, %v), want %q", got, err, realHome)
				}
				if got := evalEnvForHome(alias, "EVAL_SEAM_ID"); got != wantRunID {
					t.Fatalf("evalEnvForHome(EVAL_SEAM_ID) = %q, want %q", got, wantRunID)
				}
				if got := evalEnvForHome(alias, "EVAL_EMPTY"); got != "" {
					t.Fatalf("evalEnvForHome(EVAL_EMPTY) = %q, want empty", got)
				}
				if _, shared := sharesRealState(home); shared {
					t.Errorf("sharesRealState(isolated home) = true, want false")
				}

				// Must-fail: empty HOME override refuses evalUserHomeDir, and accountHomeDir==home trips sharesRealState.
				badHome := t.TempDir()
				setEvalTestOverride(t, badHome, evalTestOverride{
					accountHomeDir: func() (string, error) { return badHome, nil },
					env:            map[string]string{"HOME": ""},
				})
				if _, err := evalUserHomeDir(badHome); err == nil {
					t.Error("evalUserHomeDir(empty HOME override) = nil error, want error")
				}
				if real, shared := sharesRealState(badHome); !shared || real != badHome {
					t.Errorf("sharesRealState(accountHomeDir==home) = (%q, %v), want (%q, true)", real, shared, badHome)
				}
			})
		}
	})
}
