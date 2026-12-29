package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
)

// verbFlags builds the FlagSet for one verb (global flags + the verb's own
// flags), matching run(). When two verbs share a flag name with different
// kinds (e.g. dream --project DIR vs continue --project bool), per-verb
// FlagSets keep reorder deterministic.
func verbFlags(name string) *flag.FlagSet {
	c := &runtimeCtx{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
	c.fs.StringVar(&c.repoFlag, "repo", "", "")
	c.fs.StringVar(&c.homeFlag, "home", "", "")
	c.fs.StringVar(&c.dirFlag, "dir", "", "")
	c.fs.StringVar(&c.dirFlag, "C", "", "")
	if v, ok := allVerbs()[name]; ok && v.flags != nil {
		v.flags(c)
	}
	return c.fs
}

// allFlags is a FlagSet holding the global flags and every verb's flags, sorted
// deterministically by verb name for callers testing verb-agnostic flags.
func allFlags() *flag.FlagSet {
	c := &runtimeCtx{fs: flag.NewFlagSet("all", flag.ContinueOnError)}
	c.fs.StringVar(&c.repoFlag, "repo", "", "")
	c.fs.StringVar(&c.homeFlag, "home", "", "")
	c.fs.StringVar(&c.dirFlag, "dir", "", "")
	c.fs.StringVar(&c.dirFlag, "C", "", "")
	verbs := allVerbs()
	names := make([]string, 0, len(verbs))
	for name := range verbs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		v := verbs[name]
		if v.flags == nil {
			continue
		}
		// each verb registers only its own flags; a name two verbs share
		// (dry-run, global) would panic on the second definition
		sub := &runtimeCtx{fs: flag.NewFlagSet("verb", flag.ContinueOnError)}
		v.flags(sub)
		sub.fs.VisitAll(func(f *flag.Flag) {
			if c.fs.Lookup(f.Name) == nil {
				c.fs.Var(f.Value, f.Name, f.Usage)
			}
		})
	}
	return c.fs
}

func TestReorder(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		// BUG-002: the flag package stops at the first positional argument.
		"adopt my-skill --home /x":          {"--home", "/x", "adopt", "my-skill"},
		"adopt a --force":                   {"--force", "adopt", "a"},
		"adopt -- --looks-like-a-flag":      {"--", "adopt", "--looks-like-a-flag"}, // one marker, before every positional: the flag package stops there
		"--repo r --home h adopt x --force": {"--repo", "r", "--home", "h", "--force", "adopt", "x"},
		// A value flag reorder does not know swallows the next argument:
		// --project would take "--dry-run" as its value and the run would
		// call the model when a dry run was asked (BUG-002's shape).
		"dream --project /x --dry-run":              {"--project", "/x", "--dry-run", "dream"},
		"dream --dry-run":                           {"--dry-run", "dream"},
		"continue on --project --dry-run":           {"--project", "--dry-run", "continue", "on"},
		"ast --slice Reconcile --budget 1800":       {"--slice", "Reconcile", "--budget", "1800", "ast"},
		"ast --path EntryPoint LeafTarget":          {"--path", "EntryPoint", "ast", "LeafTarget"},
		"ast --affected CoreStore --home /x":        {"--affected", "CoreStore", "--home", "/x", "ast"},
		"vet --global Reconcile --home /x":          {"--global", "--home", "/x", "vet", "Reconcile"},
		"hook pre-invocation --json --home /x":      {"--json", "--home", "/x", "hook", "pre-invocation"},
		"auto on --conversation-idle 2h --home /x":  {"--conversation-idle", "2h", "--home", "/x", "auto", "on"},
		"metrics show --since-tag v9.6.3 --home /x": {"--since-tag", "v9.6.3", "--home", "/x", "metrics", "show"},
		"report --since-tag v9.6.3 --md --home /x":  {"--since-tag", "v9.6.3", "--md", "--home", "/x", "report"},
		"report --daily-digest --json --home /x":    {"--daily-digest", "--json", "--home", "/x", "report"},
	}
	verbs := allVerbs()
	for in, want := range cases {
		fields := strings.Fields(in)
		verbName := ""
		for _, tok := range fields {
			if _, ok := verbs[tok]; ok {
				verbName = tok
				break
			}
		}
		if verbName == "" {
			t.Fatalf("test case %q names no known verb", in)
		}
		if got := reorder(verbFlags(verbName), fields); !reflect.DeepEqual(got, want) {
			t.Errorf("reorder(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestVerbRefusesAnotherVerbsFlag: every verb has its own FlagSet (IN5), so a
// flag that belongs to another verb is a usage error — exit 2, named on the
// caller's writer — instead of being parsed and silently ignored.
func TestVerbRefusesAnotherVerbsFlag(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"list", "--check", "--force"},
		{"version", "--dry-run"},
		{"index", "--kind", "bug"},
		{"status", "--rebuild"},
		// The CLI refuses these before search.validate sees them, so its
		// index and --rebuild refusals were removed as unreachable (project
		// review 2026-10-09, row 23).
		{"index", "--refs", "BUG-001"},
		{"index", "--open"},
		{"search", "--rebuild", "x"},
		{"search", "--include-vendored", "x"},
		{"list", "--include-vendored"},
		{"list", "--daily-digest"},
		{"search", "--daily-digest", "x"},
	} {
		home := t.TempDir()
		restore := withCLITestOverride(home, func(ov *cliTestOverride) {
			ov.env = map[string]string{harness.ChildEnv: "1"}
		})
		var out bytes.Buffer
		err := run(append(args, "--repo", repo, "--home", home), &out)
		restore()
		var code exitCode
		if !errors.As(err, &code) || code != 2 {
			t.Errorf("%q: err = %v, want exit 2", args, err)
		}
		if !strings.Contains(out.String(), "flag provided but not defined") {
			t.Errorf("%q: the refusal should name the flag on the writer, got:\n%s", args, out.String())
		}
	}
	// index takes no words either.
	var words bytes.Buffer
	var code exitCode
	if err := run([]string{"index", "some", "words", "--repo", repo, "--home", t.TempDir()}, &words); !errors.As(err, &code) || code != 2 {
		t.Errorf("index with words: err = %v, want exit 2\n%s", err, words.String())
	}
	// The verb's own flags still parse, in any order around positionals.
	home := t.TempDir()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{harness.ChildEnv: "1"}
	})
	defer restore()
	var out bytes.Buffer
	if err := run([]string{"list", "--repo", repo, "--home", home}, &out); err != nil {
		t.Fatalf("list with only global flags: %v\n%s", err, out.String())
	}
}

// `--` ends the flags for the flag package and for reorder alike: what follows
// is positional, so a verb-scoped flag after it is never parsed (security
// review 2026-10-01, f2), and a verb that takes no positional arguments
// refuses it instead of ignoring it.
func TestDoubleDashKeepsFollowingArgumentsPositional(t *testing.T) {
	t.Parallel()
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.String("from-zip", "", "")
	fs.String("home", "", "") // the global flags sit on every verb's FlagSet in run()
	got := reorder(fs, []string{"--home", "h", "--", "--from-zip", "z"})
	want := []string{"--home", "h", "--", "--from-zip", "z"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("reorder dropped the -- marker: got %q", got)
	}
	// A positional before the marker: the marker still moves ahead of every
	// positional, so Args() is exactly the words (`search foo -- bar` searches
	// "foo bar", not "foo -- bar").
	got = reorder(fs, []string{"foo", "--", "bar", "--from-zip"})
	want = []string{"--", "foo", "bar", "--from-zip"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("a positional before -- left the marker in place: got %q", got)
	}
}

// A verb that takes no positional arguments refuses a stray one with a usage
// error: `list - --check` and `version extra` exit 2 instead of running with
// the argument silently ignored (security review 2026-10-01, f3).
func TestVerbRefusesStrayArguments(t *testing.T) {
	isolate(t) // no PATH, a scratch cwd: a regression here must never reach the real home or run git
	t.Setenv("HOME", t.TempDir())
	t.Setenv(harness.ChildEnv, "1")
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"version", "extra"},
		{"list", "-", "--check"},
		{"update", "--", "--from-zip", "nowhere.zip"},
	} {
		var out bytes.Buffer
		err := run(append([]string{args[0], "--repo", repo, "--home", t.TempDir()}, args[1:]...), &out)
		var code exitCode
		if !errors.As(err, &code) || code != 2 {
			t.Errorf("%v: want exit 2 for a stray argument, got %v (output %q)", args, err, out.String())
		}
	}
}

// `update --home -- --from-zip FILE`: the flag package takes `--` as --home's
// value, so a scan of the raw arguments that stops at `--` never sees the zip
// flag; the branch is decided from the parsed FlagSet instead, and the zip path
// refuses the missing file rather than running a normal update.
func TestUpdateFromZipDecidedByParsedFlags(t *testing.T) {
	isolate(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(harness.ChildEnv, "1")
	var out bytes.Buffer
	err := run([]string{"update", "--home", "--", "--from-zip", "nowhere.zip"}, &out)
	if err == nil {
		t.Fatalf("a missing zip was accepted (output %q)", out.String())
	}
	if !strings.Contains(err.Error(), "nowhere.zip") && !strings.Contains(out.String(), "nowhere.zip") {
		t.Fatalf("the zip branch did not run: err %v, output %q", err, out.String())
	}
}

// TestOneRepositoryName: the clone URL a reader is told to use names the
// repository a release binary updates from (harness.ReleaseRepo), never the
// name before the rename (code review of v2.7.0..881389a, 2026-10-25).
func TestOneRepositoryName(t *testing.T) {
	t.Parallel()
	_, name, _ := strings.Cut(harness.ReleaseRepo, "/")
	want := "git@github.com:" + name + ".git"
	checkContent := func(t *testing.T, rel string, data []byte) {
		t.Helper()
		if strings.Contains(string(data), "kesokaj/styrman-harness") {
			t.Errorf("%s names kesokaj/styrman-harness, the repository before the rename", rel)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s does not give the clone URL %s", rel, want)
		}
	}
	for _, rel := range []string{"README.md", "docs/deploy.md", "cmd/fyr/verb_install.go", "internal/harness/repo_git.go"} {
		data, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatal(err)
		}
		checkContent(t, rel, data)
	}
	t.Run("DEPLOY-remote", func(t *testing.T) {
		// The deploy guide is a record since the trail's migration; isolate in a
		// subtest so missing .agents/trail.jsonl never skips tracked-file checks.
		checkContent(t, "DEPLOY-remote", []byte(trailRecord(t, "DEPLOY-remote")))
	})
}

func TestSearchGraphModesCLI(t *testing.T) {
	t.Parallel()
	repo := checkRepoDir(t, map[string]string{
		".gitignore": ".agents/scratch/*\n",
		"svc.go":     "package main\n\n// Reconcile runs sync (BUG-007).\nfunc Reconcile() error {\n\treturn Helper()\n}\n\nfunc Helper() error {\n\treturn nil\n}\n",
	})
	home := t.TempDir()

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ast", "--slice", "Reconcile", "--budget", "1800", "-C", repo, "--home", home}, "[Hop 0]"},
		{[]string{"ast", "--skeleton", "svc.go", "-C", repo, "--home", home}, "4-6  func Reconcile() error"},
		{[]string{"ast", "--path", "Reconcile", "--to", "Helper", "-C", repo, "--home", home}, "Reconcile -> Helper"},
		{[]string{"ast", "--path", "Reconcile", "Helper", "-C", repo, "--home", home}, "Reconcile -> Helper"},
		{[]string{"ast", "--affected", "Helper", "-C", repo, "--home", home}, "direct_callers:"},
		{[]string{"ast", "--map", "-C", repo, "--home", home}, "god_nodes"},
		{[]string{"vet", "Fix panic in Reconcile in svc.go", "-C", repo, "--home", home}, "[FYR_TURN_CONTRACT]"},
	} {
		var out bytes.Buffer
		if err := run(tc.args, &out); err != nil {
			t.Fatalf("run(%v): %v\n%s", tc.args, err, out.String())
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("run(%v) missing %q in:\n%s", tc.args, tc.want, out.String())
		}
	}

	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.stdin = strings.NewReader(`{"conversationId":"cli-hook","workspacePaths":["` + filepath.ToSlash(repo) + `"],"invocationNum":1,"lastUserInput":"Fix Reconcile behavior in svc.go"}`)
	})
	defer restore()
	var hookOut bytes.Buffer
	if err := run([]string{"hook", "pre-invocation", "-C", repo, "--home", home}, &hookOut); err != nil {
		t.Fatalf("hook pre-invocation: %v\n%s", err, hookOut.String())
	}
	if !strings.Contains(hookOut.String(), `"injectSteps"`) || !strings.Contains(hookOut.String(), "[FYR_TURN_CONTRACT] PRE_INVOCATION") || !strings.Contains(hookOut.String(), "svc.go") {
		t.Errorf("hook pre-invocation output missing turn contract/target:\n%s", hookOut.String())
	}
}

// classifyTurnRecord is a test-only convenience wrapper over classifyTurnRecordWithFTS
// with nil FTS IDs (removed from production verb_search_hook.go under B6).
func classifyTurnRecord(ctx *search.TurnBrainContext, dir, prompt string, files, terms []string, r brain.Record) {
	classifyTurnRecordWithFTS(ctx, dir, prompt, files, terms, nil, r)
}

func TestClassifyTurnRecordSkipsUnrelatedADRs(t *testing.T) {
	t.Parallel()
	recs := []brain.Record{
		{ID: "ADR-001", Kind: "adr", Status: "accepted", Title: "Unrelated one", Body: "We never use XML soap envelopes."},
		{ID: "ADR-002", Kind: "adr", Status: "accepted", Title: "Unrelated two", Body: "Rejected: soap envelopes."},
		{ID: "ADR-003", Kind: "adr", Status: "accepted", Title: "Unrelated three", Body: "Never commit binaries."},
		{ID: "ADR-004", Kind: "adr", Status: "accepted", Title: "Cache architecture", Body: "Rejected: memcached cluster."},
	}
	prompt := "Build a new memcached cluster client"
	terms := extractTurnQueryTerms(prompt)
	var turnCtx search.TurnBrainContext
	for _, r := range recs {
		classifyTurnRecord(&turnCtx, "", prompt, nil, terms, r)
	}
	if len(turnCtx.ADRs) != 1 || turnCtx.ADRs[0].ID != "ADR-004" {
		t.Fatalf("got ADRs=%+v, want only [ADR-004]", turnCtx.ADRs)
	}
	if len(turnCtx.Conflicts) != 1 || !strings.Contains(turnCtx.Conflicts[0], "ADR-004") {
		t.Fatalf("got Conflicts=%v, want ADR-004 conflict", turnCtx.Conflicts)
	}
	// An unrelated prompt should match 0 ADRs so constraints anchor is not falsely satisfied.
	var emptyCtx search.TurnBrainContext
	unrelated := "Build a new dashboard widget"
	uTerms := extractTurnQueryTerms(unrelated)
	for _, r := range recs {
		classifyTurnRecord(&emptyCtx, "", unrelated, nil, uTerms, r)
	}
	if len(emptyCtx.ADRs) != 0 {
		t.Fatalf("expected 0 matched ADRs for unrelated prompt, got %+v", emptyCtx.ADRs)
	}
}

func TestProjectDirFlagAcrossVerbs(t *testing.T) {
	t.Setenv(harness.ChildEnv, "1")
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	proj := recordRepo(t)
	if err := os.WriteFile(filepath.Join(proj, "AGENTS.md"), []byte("# AGENTS.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "PRD.md"), []byte("# PRD.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "svc.go"), []byte("package main\nfunc RunSvc() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	t.Chdir(outside)
	home := t.TempDir()

	out, err := recordCmd(t, "Title: Scoped bug\n\nSymptom: x.\nRule: y.\n", "record", "add", "bug", "-C", proj, "--home", home)
	if err != nil || out != "BUG-001\n" {
		t.Fatalf("record add -C: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "record", "list", "--dir", proj, "--home", home)
	if err != nil || !strings.Contains(out, "BUG-001") {
		t.Fatalf("record list --dir: %q %v", out, err)
	}
	out, err = recordCmd(t, "Type: project\nName: scoped-mem\nDescription: via -C\n\nMemory body.\n", "memory", "add", "-C", proj, "--home", home)
	if err != nil || out != "saved MEMORY-scoped-mem\n" {
		t.Fatalf("memory add -C: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "memory", "show", "--dir", proj, "--home", home)
	if err != nil || !strings.Contains(out, "scoped-mem") {
		t.Fatalf("memory show --dir: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "resume", "-C", proj, "--home", home)
	if err != nil || !strings.Contains(out, "BUG-001") || !strings.Contains(out, "scoped-mem") {
		t.Fatalf("resume -C: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "git-check", "-C", proj, "--home", home)
	if err != nil || !strings.Contains(out, "## git status") {
		t.Fatalf("git-check -C: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "index", "-C", proj, "--home", home)
	if err != nil || !strings.Contains(out, "files") {
		t.Fatalf("index -C: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "search", "RunSvc", "--dir", proj, "--json", "--home", home)
	if err != nil || !strings.Contains(out, `"records"`) || !strings.Contains(out, "svc.go") {
		t.Fatalf("search --dir --json: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "check", "-C", proj, "--home", home)
	if err != nil || !strings.Contains(out, "check: 0 findings") {
		t.Fatalf("check -C: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "eval", "--list", "-C", repoRoot, "--home", home)
	if err != nil || !strings.Contains(out, "v1") {
		t.Fatalf("eval --list -C: %q %v", out, err)
	}
	dreamAgy(t)
	out, err = recordCmd(t, "", "dream", "-C", proj, "--dry-run", "--home", home)
	if err != nil || !strings.Contains(out, "[dry-run]") {
		t.Fatalf("dream -C --dry-run: %q %v", out, err)
	}
}

func TestStatusJSON(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{harness.ChildEnv: "1"}
	})
	defer restore()
	var out bytes.Buffer
	err = run([]string{"status", "--json", "--repo", repo, "--home", home}, &out)
	if exitOf(err) != 1 {
		t.Fatalf("status --json uninstalled: want exit 1, got %v", err)
	}
	var sum statusSummary
	if jerr := json.Unmarshal(out.Bytes(), &sum); jerr != nil {
		t.Fatalf("unmarshal status --json: %v\n%s", jerr, out.String())
	}
	if !sum.Drifted || !strings.Contains(sum.Installed, "nothing") {
		t.Errorf("unexpected statusSummary: %+v", sum)
	}
}

func TestV910CLIErgonomicsAndCloseStdin(t *testing.T) {
	t.Run("leading_global_flags", testV910LeadingGlobalFlags)
	t.Run("auto_log_and_memory_show_limit", testV910AutoLogAndMemoryShowLimit)
	t.Run("models_explain_flag_aware", testV910ModelsExplainFlagAware)
	t.Run("report_auto_ingest_and_no_ingest", testV910ReportAutoIngest)
	t.Run("record_sync_stale_hint", testV910RecordSyncStaleHint)
	t.Run("local_bin_agy_lookup", testV910LocalBinAgyLookup)
}

func testV910LeadingGlobalFlags(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	proj := recordRepoDir(t)
	home := t.TempDir()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.env = map[string]string{harness.ChildEnv: "1"}
	})
	defer restore()
	out, err := recordCmd(t, "Title: Lead flag bug\n\nBody.\n", "-C", proj, "--home", home, "record", "add", "bug")
	if err != nil || out != "BUG-001\n" {
		t.Fatalf("leading -C --home record add: %q %v", out, err)
	}
	for _, args := range [][]string{
		{"--dir=" + proj, "--home=" + home, "record", "list"},
		{"-dir", proj, "-home", home, "record", "list"},
		{"-C=" + proj, "--home", home, "record", "list"},
	} {
		got, rerr := recordCmd(t, "", args...)
		if rerr != nil || !strings.Contains(got, "BUG-001") {
			t.Errorf("%v: got=%q err=%v", args, got, rerr)
		}
	}
	var buf bytes.Buffer
	if err := run([]string{"--repo", repoRoot, "--home", home, "list"}, &buf); err != nil || !strings.Contains(buf.String(), "skills") {
		t.Errorf("leading --repo --home list: err=%v out=%q", err, buf.String())
	}
	for _, hArgs := range [][]string{
		{"--home", home, "help", "record"},
		{"-C", proj, "-h", "record"},
		{"--dir=" + proj, "--help", "record"},
		{"--home", home, "-h"},
	} {
		buf.Reset()
		if err := run(hArgs, &buf); err != nil {
			t.Errorf("%v: err=%v out=%q", hArgs, err, buf.String())
		}
	}
	buf.Reset()
	if err := run(nil, &buf); err != nil || buf.String() != shortPage {
		t.Errorf("empty args: err=%v", err)
	}
	for _, bad := range [][]string{
		{"-C"},
		{"--dir"},
		{"--home"},
		{"--repo"},
		{"--home="},
		{"-C", "--home", home, "version"},
		{"--home", home},
		{"--home", home, "no-such-verb"},
	} {
		buf.Reset()
		if err := run(bad, &buf); exitOf(err) != 2 {
			t.Errorf("%v: exit=%d want 2 (out=%q)", bad, exitOf(err), buf.String())
		}
	}
}

func testV910AutoLogAndMemoryShowLimit(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	logPath := filepath.Join(home, harness.StateDir, "auto", "auto.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("l1\nl2\nl3\nl4\nl5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"auto", "log", "--limit", "2", "--home", home}, &out); err != nil {
		t.Fatalf("auto log --limit 2: %v (%q)", err, out.String())
	}
	if out.String() != "l4\nl5\n" {
		t.Errorf("auto log --limit 2 = %q, want l4\\nl5\\n", out.String())
	}
	for _, bad := range [][]string{
		{"auto", "log", "--limit", "0"},
		{"auto", "log", "--limit", "-1"},
		{"auto", "log", "--limit", "2", "--all"},
		{"auto", "log", "--limit", "2", "--lines", "2"},
		{"auto", "status", "--limit", "2"},
		{"auto", "run", "--dry-run", "--limit", "2"},
	} {
		out.Reset()
		if err := run(append(bad, "--home", home), &out); exitOf(err) != 2 {
			t.Errorf("%v: exit=%d want 2 (out=%q)", bad, exitOf(err), out.String())
		}
	}

	proj := recordRepoDir(t)
	for _, n := range []string{"m-one", "m-two", "m-three"} {
		if got, err := recordCmd(t, "body "+n+"\n", "memory", "add", "--type", "semantic", "--name", n, "--description", "desc "+n, "-C", proj, "--home", home); err != nil {
			t.Fatalf("memory add %s: %v %q", n, err, got)
		}
	}
	gotText, err := recordCmd(t, "", "memory", "show", "--limit", "2", "-C", proj, "--home", home)
	if err != nil || strings.Count(strings.TrimSpace(gotText), "\n") != 1 {
		t.Errorf("memory show --limit 2: err=%v out=%q", err, gotText)
	}
	gotJSON, err := recordCmd(t, "", "memory", "show", "--limit", "2", "--json", "-C", proj, "--home", home)
	if err != nil {
		t.Fatalf("memory show --limit 2 --json: %v %q", err, gotJSON)
	}
	var memItems []map[string]any
	if err := json.Unmarshal([]byte(gotJSON), &memItems); err != nil || len(memItems) != 2 {
		t.Errorf("memory show --limit 2 --json: len=%d err=%v out=%q", len(memItems), err, gotJSON)
	}
	for _, bad := range [][]string{
		{"memory", "add", "--type", "semantic", "--name", "x", "--description", "d", "--limit", "1"},
		{"memory", "show", "--limit", "-1"},
	} {
		out.Reset()
		if err := run(append(bad, "-C", proj, "--home", home), &out); exitOf(err) != 2 {
			t.Errorf("%v: exit=%d want 2 (out=%q)", bad, exitOf(err), out.String())
		}
	}
}

func testV910ModelsExplainFlagAware(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	catDir := filepath.Join(home, harness.StateDir)
	if err := os.MkdirAll(catDir, 0o700); err != nil {
		t.Fatal(err)
	}
	catJSON := `{"updated_at":"2026-11-22T10:00:00Z","entries":[` +
		`{"id":"gemini-4-carbon-high","family":"google","subfamily":"carbon","tier":"pro","status":"active"},` +
		`{"id":"claude-opus-5-5-high","family":"anthropic","subfamily":"opus","tier":"pro","status":"active"}]}`
	if err := os.WriteFile(filepath.Join(catDir, "models.json"), []byte(catJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	outStr, errStr, code := runCLIWithErr("models", "--explain", "--json", "--home", home)
	if code != 0 || errStr != "" {
		t.Fatalf("models --explain --json: code=%d out=%q err=%q", code, outStr, errStr)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(outStr), &items); err != nil || len(items) != 2 {
		t.Fatalf("models --explain --json decode: len=%d err=%v out=%q", len(items), err, outStr)
	}
	outStr, errStr, code = runCLIWithErr("models", "--home", home, "--explain")
	if code != 0 || !strings.Contains(outStr, "ID: gemini-4-carbon-high") || !strings.Contains(outStr, "ID: claude-opus-5-5-high") {
		t.Fatalf("bare models --explain: code=%d out=%q err=%q", code, outStr, errStr)
	}
	for _, bad := range [][]string{
		{"models", "--explain", "--pick", "builder", "--home", home},
		{"models", "--explain", "--bench", "--home", home},
	} {
		if _, _, c := runCLIWithErr(bad...); c != 2 {
			t.Errorf("%v: exit=%d want 2", bad, c)
		}
	}
}

func testV910ReportAutoIngest(t *testing.T) {
	freshHome := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	proj := recordRepo(t)
	agyHomeIn(t, freshHome, "33333333-3333-3333-3333-333333333333", proj)

	// --no-ingest skips auto-ingest and fails with exit 1 "no metrics store".
	outStr, _, code := runCLIWithErr("report", "--no-ingest", "--md", "--dir", proj, "--home", freshHome)
	if code != 1 || !strings.Contains(outStr, "no metrics store") {
		t.Fatalf("report --no-ingest on fresh home: code=%d out=%q", code, outStr)
	}
	if _, err := os.Stat(filepath.Join(freshHome, harness.StateDir, "metrics.db")); !os.IsNotExist(err) {
		t.Fatalf("report --no-ingest created metrics.db")
	}

	// Default report auto-ingests incrementally and renders without manual prior ingest.
	outStr, errStr, code := runCLIWithErr("report", "--md", "--since", "2026-10-01", "--dir", proj, "--home", freshHome)
	if code != 0 || !strings.Contains(outStr, "| Sessions | 1 |") {
		t.Fatalf("report auto-ingest: code=%d out=%q err=%q", code, outStr, errStr)
	}
	if _, _, c := runCLIWithErr("metrics", "show", "--no-ingest", "--home", freshHome); c != 2 {
		t.Errorf("metrics show --no-ingest: exit=%d want 2", c)
	}
}

func testV910RecordSyncStaleHint(t *testing.T) {
	t.Parallel()
	proj := recordRepoDir(t)
	home := t.TempDir()
	if _, err := recordCmd(t, "body 1\n", "record", "add", "bug", "--title", "bug one", "-C", proj, "--home", home); err != nil {
		t.Fatal(err)
	}
	if _, err := recordCmd(t, "", "record", "export", "-C", proj, "--home", home); err != nil {
		t.Fatal(err)
	}
	// Matching counts: no stderr hint.
	_, errStr, code := runCLIWithErr("record", "sync", "-C", proj, "--home", home)
	if code != 0 || errStr != "" {
		t.Fatalf("matching sync: code=%d stderr=%q", code, errStr)
	}
	// Add another record in brain.db without exporting: trail.jsonl is now stale.
	if _, err := recordCmd(t, "body 2\n", "record", "add", "bug", "--title", "bug two", "-C", proj, "--home", home); err != nil {
		t.Fatal(err)
	}
	outStr, errStr, code := runCLIWithErr("record", "sync", "-C", proj, "--home", home)
	if code != 0 || outStr != "sync: 1 records loaded from .agents/trail.jsonl\n" {
		t.Fatalf("stale sync: code=%d out=%q", code, outStr)
	}
	if !strings.Contains(errStr, "fyr record export") {
		t.Errorf("stale sync missing export hint on stderr: %q", errStr)
	}
}

func testV910LocalBinAgyLookup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	agy := "#!/bin/sh\nif [ \"$1\" = \"models\" ]; then printf 'gemini-4-carbon-high\\tGemini 4 Carbon (High)\\n'; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(localBin, "agy"), []byte(agy), 0o755); err != nil {
		t.Fatal(err)
	}
	outStr, errStr, code := runCLIWithErr("dream", "--all", "--dry-run", "--home", home)
	if code != 0 {
		t.Fatalf("bare-PATH dream --all --dry-run with ~/.local/bin/agy: code=%d out=%q err=%q", code, outStr, errStr)
	}
	outStr, errStr, code = runCLIWithErr("models", "--home", home)
	if code != 0 || !strings.Contains(outStr, "gemini-4-carbon-high") {
		t.Fatalf("bare-PATH models with ~/.local/bin/agy: code=%d out=%q err=%q", code, outStr, errStr)
	}
}

func TestReportNoIngestWritesState(t *testing.T) {
	t.Parallel()
	// report --no-ingest writesState: true for --daily-digest --no-ingest; false for read-only report --no-ingest.
	for _, tc := range []struct {
		name string
		cmd  string
		args []string
		want bool
	}{
		{"report_default_no_ingest", "report", []string{"--no-ingest"}, false},
		{"report_daily_digest_no_ingest", "report", []string{"--daily-digest", "--no-ingest"}, true},
		{"report_md_no_ingest", "report", []string{"--md", "--no-ingest"}, false},
		{"report_json_no_ingest", "report", []string{"--json", "--no-ingest"}, false},
		{"report_web_no_ingest", "report", []string{"--web", "--no-ingest"}, false},
		{"report_out_no_ingest", "report", []string{"--out", "/tmp/r.html", "--no-ingest"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCtx(tc.cmd, allVerbs()[tc.cmd], &bytes.Buffer{})
			if stop, err := c.parse(allVerbs()[tc.cmd], tc.args); stop || err != nil {
				t.Fatalf("parse %v: stop=%v err=%v", tc.args, stop, err)
			}
			if got := c.writesState(); got != tc.want {
				t.Errorf("%s writesState() = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestRecordAndReportOptsOfCacheOnNil(t *testing.T) {
	t.Parallel()
	rc := &runtimeCtx{}
	rec1 := recordOptsOf(rc)
	if rc.opts != rec1 {
		t.Fatalf("recordOptsOf did not cache fallback on nil c.opts: got %T", rc.opts)
	}
	rec1.dryRun = true
	if rec2 := recordOptsOf(rc); rec2 != rec1 || !rec2.dryRun {
		t.Fatalf("recordOptsOf did not return cached opts: same=%v dryRun=%v", rec2 == rec1, rec2.dryRun)
	}

	pc := &runtimeCtx{}
	rep1 := reportOptsOf(pc)
	if pc.opts != rep1 {
		t.Fatalf("reportOptsOf did not cache fallback on nil c.opts: got %T", pc.opts)
	}
	rep1.noIngest = true
	if rep2 := reportOptsOf(pc); rep2 != rep1 || !rep2.noIngest {
		t.Fatalf("reportOptsOf did not return cached opts: same=%v noIngest=%v", rep2 == rep1, rep2.noIngest)
	}

	other := &jsonOpts{jsonOut: true}
	oc := &runtimeCtx{opts: other}
	if _ = recordOptsOf(oc); oc.opts != other {
		t.Fatalf("recordOptsOf overwrote non-nil foreign c.opts: got %T", oc.opts)
	}
	if _ = reportOptsOf(oc); oc.opts != other {
		t.Fatalf("reportOptsOf overwrote non-nil foreign c.opts: got %T", oc.opts)
	}

	mc := &metricsOpts{}
	mctx := &runtimeCtx{opts: mc}
	if got := reportOptsOf(mctx); got != &mc.reportOpts || mctx.opts != mc {
		t.Fatalf("reportOptsOf on *metricsOpts returned unexpected ptr or mutated opts")
	}
}

func TestD1ASTVetHookVerbsAndShims(t *testing.T) {
	t.Parallel()
	repo := checkRepoDir(t, map[string]string{
		".gitignore": ".agents/scratch/*\n",
		"svc.go":     "package main\n\n// Reconcile runs sync (BUG-007).\nfunc Reconcile() error {\n\treturn Helper()\n}\n\nfunc Helper() error {\n\treturn nil\n}\n",
	})
	home := t.TempDir()

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ast", "--map", "-C", repo, "--home", home}, "god_nodes"},
		{[]string{"ast", "--skeleton", "svc.go", "-C", repo, "--home", home}, "4-6  func Reconcile() error"},
		{[]string{"ast", "--symbol", "svc.go", "-C", repo, "--home", home}, "# symbol: svc.go (exported, budget: 2000 tokens)"},
		{[]string{"ast", "--symbol", "svc.go", "Helper", "Reconcile", "-C", repo, "--home", home}, "[Symbol] svc.go:8-10 (Helper)  func"},
		{[]string{"ast", "--symbol", "svc.go", "Reconcile", "--budget", "60", "-C", repo, "--home", home}, "# symbol: svc.go (Reconcile, budget: 60 tokens)"},
		{[]string{"ast", "--slice", "Reconcile", "--budget", "1800", "-C", repo, "--home", home}, "[Hop 0]"},
		{[]string{"ast", "--path", "Reconcile", "Helper", "-C", repo, "--home", home}, "Reconcile -> Helper"},
		{[]string{"ast", "--affected", "Helper", "-C", repo, "--home", home}, "direct_callers:"},
		{[]string{"vet", "Fix panic in Reconcile in svc.go", "-C", repo, "--home", home}, "[FYR_TURN_CONTRACT]"},
		{[]string{"vet", "Fix", "panic", "in", "Reconcile", "-C", repo, "--home", home}, "[FYR_TURN_CONTRACT]"},
	} {
		var out bytes.Buffer
		if err := run(tc.args, &out); err != nil {
			t.Fatalf("run(%v): %v\n%s", tc.args, err, out.String())
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("run(%v) missing %q in:\n%s", tc.args, tc.want, out.String())
		}
	}

	for i, args := range [][]string{
		{"hook", "pre-invocation", "-C", repo, "--home", home},
		{"hook", "pre-invocation", "--json", "-C", repo, "--home", home},
	} {
		hookPayload := fmt.Sprintf(`{"conversationId":"d1-hook-%d","workspacePaths":[%q],"invocationNum":1,"lastUserInput":"Fix Reconcile behavior in svc.go"}`, i, filepath.ToSlash(repo))
		restore := withCLITestOverride(home, func(ov *cliTestOverride) {
			ov.stdin = strings.NewReader(hookPayload)
		})
		var out bytes.Buffer
		err := run(args, &out)
		restore()
		if err != nil {
			t.Fatalf("run(%v): %v\n%s", args, err, out.String())
		}
		if !strings.Contains(out.String(), `"injectSteps"`) || !strings.Contains(out.String(), "[FYR_TURN_CONTRACT] PRE_INVOCATION") || !strings.Contains(out.String(), "svc.go") {
			t.Errorf("run(%v) missing turn contract/target:\n%s", args, out.String())
		}
		var obj map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &obj); err != nil {
			t.Errorf("run(%v) not valid JSON (%v):\n%s", args, err, out.String())
		}
	}

	// Verify fyr ast --symbol --json skips brain record hits and wraps body in JSON.
	{
		if !isGraphSearchMode(search.Options{Symbol: "svc.go"}) {
			t.Fatalf("isGraphSearchMode(Symbol) = false, want true")
		}
		var batchOut bytes.Buffer
		if err := run([]string{"ast", "--symbol", "svc.go", "Helper", "Reconcile", "-C", repo, "--home", home}, &batchOut); err != nil {
			t.Fatalf("run(ast --symbol batch): %v\n%s", err, batchOut.String())
		}
		for _, want := range []string{"[Symbol] svc.go:4-6 (Reconcile)  func", "[Symbol] svc.go:8-10 (Helper)  func"} {
			if !strings.Contains(batchOut.String(), want) {
				t.Errorf("ast --symbol batch missing %q:\n%s", want, batchOut.String())
			}
		}
		var out bytes.Buffer
		if err := run([]string{"ast", "--symbol", "svc.go", "Reconcile", "--json", "-C", repo, "--home", home}, &out); err != nil {
			t.Fatalf("run(ast --symbol --json): %v\n%s", err, out.String())
		}
		var obj struct {
			Records []any    `json:"records"`
			Files   []string `json:"files"`
			Output  string   `json:"output"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &obj); err != nil {
			t.Fatalf("ast --symbol --json invalid JSON (%v):\n%s", err, out.String())
		}
		if len(obj.Records) != 0 || len(obj.Files) == 0 || !strings.Contains(obj.Output, "[Symbol] svc.go:4-6 (Reconcile)  func") {
			t.Errorf("ast --symbol --json unexpected payload: records=%d files=%d output=%q", len(obj.Records), len(obj.Files), obj.Output)
		}
	}

	// Must-fail exit 1 cases: unmatched symbol or unindexed file on fyr ast --symbol.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ast", "--symbol", "svc.go", "NoSuchSymbol", "-C", repo, "--home", home}, "no symbol matching"},
		{[]string{"ast", "--symbol", "missing.go", "-C", repo, "--home", home}, "no indexed symbols"},
	} {
		var out bytes.Buffer
		err := run(tc.args, &out)
		if err == nil || exitOf(err) == 2 || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("run(%v): err=%v exit=%d, want non-usage error containing %q", tc.args, err, exitOf(err), tc.want)
		}
	}

	// Must-fail cases: 0-mode ast refusal (including bare words), empty vet prompt, bad hook args/event.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ast", "-C", repo, "--home", home}, "fyr ast: give --slice, --contracts, --skeleton, --symbol, --path, --affected, --impact, --impact-diff or --map"},
		{[]string{"ast", "Reconcile", "-C", repo, "--home", home}, "fyr ast: give --slice, --contracts, --skeleton, --symbol, --path, --affected, --impact, --impact-diff or --map"},
		{[]string{"ast", "--map", "--skeleton", "svc.go", "-C", repo, "--home", home}, "exclude each other"},
		{[]string{"ast", "--symbol", "svc.go", "--skeleton", "svc.go", "-C", repo, "--home", home}, "exclude each other"},
		{[]string{"ast", "--symbol", "svc.go", "--budget", "10", "-C", repo, "--home", home}, "at least 50"},
		{[]string{"vet", "-C", repo, "--home", home}, "usage: fyr vet"},
		{[]string{"hook", "-C", repo, "--home", home}, "usage: fyr hook"},
		{[]string{"hook", "session-start", "extra", "-C", repo, "--home", home}, "usage: fyr hook"},
		{[]string{"hook", "not-an-event", "-C", repo, "--home", home}, "must be one of"},
	} {
		var out bytes.Buffer
		err := run(tc.args, &out)
		if exitOf(err) != 2 || !strings.Contains(out.String(), tc.want) {
			t.Errorf("run(%v): exit=%d want 2, want %q in:\n%s", tc.args, exitOf(err), tc.want, out.String())
		}
	}

	// Verify astOptsOf and vetOptsOf cache on nil without overwriting foreign opts.
	ac := &runtimeCtx{}
	if a1 := astOptsOf(ac); ac.opts != a1 || astOptsOf(ac) != a1 {
		t.Fatalf("astOptsOf did not cache fallback on nil c.opts")
	}
	vc := &runtimeCtx{}
	if v1 := vetOptsOf(vc); vc.opts != v1 || vetOptsOf(vc) != v1 {
		t.Fatalf("vetOptsOf did not cache fallback on nil c.opts")
	}
	foreign := &jsonOpts{jsonOut: true}
	fc := &runtimeCtx{opts: foreign}
	if _ = astOptsOf(fc); fc.opts != foreign {
		t.Fatalf("astOptsOf overwrote foreign opts")
	}
	if _ = vetOptsOf(fc); fc.opts != foreign {
		t.Fatalf("vetOptsOf overwrote foreign opts")
	}
}

func TestMainIOHomeOverrideParallelSeam(t *testing.T) {
	t.Parallel()

	// Fallback when unset or empty.
	unsetHome := t.TempDir()
	for _, h := range []string{"", unsetHome} {
		if got := cliStderr(h); got != stderr {
			t.Errorf("cliStderr(%q) = %v, want package stderr", h, got)
		}
		if got := cliStdin(h); got != stdin {
			t.Errorf("cliStdin(%q) = %v, want package stdin", h, got)
		}
		if got := cliVersion(h); got != buildVersion() {
			t.Errorf("cliVersion(%q) = %q, want %q", h, got, buildVersion())
		}
		if got := cliEnv(h, "PATH"); got != os.Getenv("PATH") {
			t.Errorf("cliEnv(%q, PATH) = %q, want os.Getenv", h, got)
		}
		if err := cliIndexSpawnDetached(h, unsetHome); err != nil {
			t.Errorf("cliIndexSpawnDetached(%q) = %v, want nil", h, err)
		}
	}

	// Non-clean path key normalizes identically to filepath.Abs(home).
	normHome := t.TempDir()
	var normErr bytes.Buffer
	cliTestHomes.Store(cliHomeKey(normHome+string(filepath.Separator)+"."), cliTestOverride{
		stderr:  &normErr,
		version: "v9.9.9-norm",
	})
	t.Cleanup(func() { cliTestHomes.Delete(cliHomeKey(normHome)) })
	if cliStderr(normHome) != &normErr || cliVersion(normHome) != "v9.9.9-norm" {
		t.Fatalf("normalized key lookup failed: version=%q", cliVersion(normHome))
	}

	// Concurrent isolated overrides across goroutines + end-to-end version/check/runCLIWithErr.
	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan string, workers*4)
	for i := range workers {
		home := t.TempDir()
		nonGit := t.TempDir()
		wg.Add(1)
		go func(id int, home, nonGit string) {
			defer wg.Done()
			<-start
			var errBuf bytes.Buffer
			wantVer := fmt.Sprintf("v0.0.test-%d", id)
			wantVal := fmt.Sprintf("val-%d", id)
			var spawnedRoot string
			inReader := strings.NewReader(fmt.Sprintf("stdin-%d", id))
			key := cliHomeKey(home)
			cliTestHomes.Store(key, cliTestOverride{
				stderr:  &errBuf,
				stdin:   inReader,
				version: wantVer,
				env: map[string]string{
					harness.ChildEnv: "1",
					"FYR_TEST_KEY":   wantVal,
					"PATH":           "",
				},
				indexSpawnDetached: func(h, r string) error {
					spawnedRoot = h + "|" + r
					return nil
				},
			})
			defer cliTestHomes.Delete(key)

			if cliStderr(home) != &errBuf {
				errCh <- fmt.Sprintf("worker %d: cliStderr mismatch", id)
			}
			if cliStdin(home) != inReader {
				errCh <- fmt.Sprintf("worker %d: cliStdin mismatch", id)
			}
			if got := cliVersion(home); got != wantVer {
				errCh <- fmt.Sprintf("worker %d: cliVersion=%q want %q", id, got, wantVer)
			}
			if got := cliEnv(home, "FYR_TEST_KEY"); got != wantVal {
				errCh <- fmt.Sprintf("worker %d: cliEnv=%q want %q", id, got, wantVal)
			}
			if got := cliEnv(home, "PATH"); got != "" {
				errCh <- fmt.Sprintf("worker %d: cliEnv(PATH)=%q want empty override", id, got)
			}
			if err := cliIndexSpawnDetached(home, nonGit); err != nil || spawnedRoot != home+"|"+nonGit {
				errCh <- fmt.Sprintf("worker %d: cliIndexSpawnDetached got %q err=%v", id, spawnedRoot, err)
			}
			var verOut bytes.Buffer
			if err := run([]string{"version", "--home", home}, &verOut); err != nil || verOut.String() != "fyr "+wantVer+"\n" {
				errCh <- fmt.Sprintf("worker %d: run(version) got %q err=%v", id, verOut.String(), err)
			}
			_, checkErr, code := runCLIWithErr("check", "-C", nonGit, "--home", home)
			if code != 1 || !strings.Contains(checkErr, "is not a git checkout") {
				errCh <- fmt.Sprintf("worker %d: runCLIWithErr(check) code=%d err=%q", id, code, checkErr)
			}
			if cliStderr(home) != &errBuf {
				errCh <- fmt.Sprintf("worker %d: runCLIWithErr clobbered prior cliStderr", id)
			}
		}(i, home, nonGit)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Error(msg)
	}
}
