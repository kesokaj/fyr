package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/state"
)

// The help pages (plan ledger Phase 4b, D19-D21): the short page, one page
// per verb, and the usage errors that print a verb's synopsis.

// helpRun runs fyr and returns what it wrote on the writer and its exit
// status.
func helpRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	err := run(args, &out)
	return out.String(), exitOf(err)
}

// verbKeys is every key of the command table, sorted.
func verbKeys() []string {
	var k []string
	for v := range allVerbs() {
		k = append(k, v)
	}
	sort.Strings(k)
	return k
}

// (a) Every line of every page fits an 80-column terminal.
func TestHelpLinesFit(t *testing.T) {
	t.Parallel()
	texts := map[string]string{"the short page": shortPage}
	for _, v := range verbKeys() {
		texts[v] = verbHelp(v)
	}
	for name, text := range texts {
		for i, line := range strings.Split(text, "\n") {
			if n := utf8.RuneCountInString(line); n > 79 {
				t.Errorf("%s, line %d: %d runes, over 79: %q", name, i+1, n, line)
			}
		}
	}
}

// (b) The short page names every verb, and nothing else; every verb has a page.
func TestHelpShortPageListsEveryVerb(t *testing.T) {
	t.Parallel()
	var listed []string
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z][a-z-]*) `).FindAllStringSubmatch(shortPage, -1) {
		listed = append(listed, m[1])
	}
	sort.Strings(listed)
	want := verbKeys()
	if strings.Join(listed, " ") != strings.Join(want, " ") {
		t.Errorf("the short page lists %v, the command table has %v", listed, want)
	}
	for _, v := range verbKeys() {
		if _, ok := pageOf(v); !ok {
			t.Errorf("%s has no page", v)
		}
	}
	if _, ok := pageOf("sync"); ok {
		t.Error("retired sync still has a help page")
	}
	// The metrics and auto lines name every subcommand runMetrics/runAuto serve
	// (P7's review; F-10 check-drafts ratchet).
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []struct {
		verb, prefix string
		subs         []string
	}{
		{"metrics", "session shapes: ", metricsSubverbs},
		{"auto", "idle-time runs: ", autoSubverbs},
	} {
		re := regexp.MustCompile(`(?m)^  ` + sub.verb + ` +` + regexp.QuoteMeta(sub.prefix) + `([^\n]+(?:\n               [^\n]+)*)`)
		m := re.FindStringSubmatch(shortPage)
		got := ""
		if m != nil {
			got = regexp.MustCompile(`\s*\n\s+`).ReplaceAllString(m[1], " ")
		}
		wantSubs := strings.Join(sub.subs, ", ")
		if m == nil || got != wantSubs {
			t.Errorf("the short page's %s line %q, want %q", sub.verb, got, wantSubs)
		}
		docRe := regexp.MustCompile(`(?m)^//\tfyr ` + sub.verb + ` +` + regexp.QuoteMeta(sub.prefix) + regexp.QuoteMeta(wantSubs) + `$`)
		if !docRe.Match(src) {
			t.Errorf("main.go's doc comment does not list %s subverbs %v", sub.verb, sub.subs)
		}
	}
}

// (c) A page's Flags: are exactly the verb's FlagSet minus --home and
// --repo; a verb with none prints no Flags: heading.
func TestHelpFlagsAreTheFlagSet(t *testing.T) {
	t.Parallel()
	for _, v := range verbKeys() {
		var want []string
		newCtx(v, allVerbs()[v], io.Discard).fs.VisitAll(func(f *flag.Flag) {
			if !isGlobalFlag(f.Name) {
				want = append(want, f.Name)
			}
		})
		page := verbHelp(v)
		_, list, has := strings.Cut(page, "\nFlags:\n")
		if len(want) == 0 {
			if has {
				t.Errorf("%s takes no flag of its own but its page has Flags:", v)
			}
			continue
		}
		var got []string
		for _, m := range regexp.MustCompile(`(?m)^  --([a-z-]+)`).FindAllStringSubmatch(list, -1) {
			got = append(got, m[1])
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s's page lists flags %v, its FlagSet has %v", v, got, want)
		}
	}
}

// (d) Every way to ask for a verb's page prints the same bytes, exit 0, with
// nothing of the flag package's own usage.
func TestHelpFormsAgree(t *testing.T) {
	t.Parallel()
	placeholder := regexp.MustCompile(`(?m)^  --\S+ (string|int|int64|uint|float64|value|duration)$`)
	for _, v := range verbKeys() {
		want := verbHelp(v)
		for _, args := range [][]string{{"help", v}, {v, "-h"}, {v, "--help"}, {"-h", v}, {"--help", v}} {
			got, code := helpRun(t, append(args, "--home", t.TempDir())...)
			if code != 0 || got != want {
				t.Errorf("fyr %v: exit %d, output differs from fyr help %s:\n%s", args, code, v, got)
			}
		}
		if strings.Contains(want, "Usage of") || placeholder.MatchString(want) || strings.Contains(want, "`") {
			t.Errorf("%s's page carries the flag package's usage, a type placeholder or a backquote:\n%s", v, want)
		}
	}
}

// (e) help's own arguments: one known verb, or none.
func TestHelpArguments(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for name, tc := range map[string]struct {
		args []string
		code int
		want string
	}{
		"bare":            {[]string{}, 0, shortPage},
		"help":            {[]string{"help"}, 0, shortPage},
		"-h":              {[]string{"-h"}, 0, shortPage},
		"--help":          {[]string{"--help"}, 0, shortPage},
		"-help record":    {[]string{"-help", "record"}, 0, verbHelp("record")},
		"help help":       {[]string{"help", "help"}, 0, shortPage},
		"help --home":     {[]string{"help", "--home", home, "record"}, 0, verbHelp("record")},
		"help record -h":  {[]string{"help", "record", "-h"}, 0, verbHelp("record")},
		"help nosuch":     {[]string{"help", "nosuch"}, 2, "fyr help: unknown command \"nosuch\"\n" + helpSynopsis + "\n"},
		"help two":        {[]string{"help", "record", "list"}, 2, "fyr help takes one command: [\"record\" \"list\"]\n" + helpSynopsis + "\n"},
		"-h two":          {[]string{"-h", "record", "list"}, 2, "fyr help takes one command: [\"record\" \"list\"]\n" + helpSynopsis + "\n"},
		"help a bad flag": {[]string{"help", "--nosuch"}, 2, "flag provided but not defined: -nosuch\n" + helpSynopsis + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, code := helpRun(t, tc.args...)
			if code != tc.code || got != tc.want {
				t.Errorf("fyr %v: exit %d, want %d\ngot:\n%s\nwant:\n%s", tc.args, code, tc.code, got, tc.want)
			}
		})
	}
}

// (f) sync is retired (ADR-537 D4): not on the short page, not on install's,
// and `fyr help sync` exits 2 as an unknown command.
func TestHelpSyncRetired(t *testing.T) {
	t.Parallel()
	if strings.Contains(shortPage, "\n  sync ") {
		t.Error("the short page lists retired sync")
	}
	if strings.Contains(verbHelp("install"), "sync is an alias") {
		t.Error("install's page still mentions retired sync alias")
	}
	if got, code := helpRun(t, "help", "sync"); code != 2 || !strings.Contains(got, `unknown command "sync"`) {
		t.Errorf("fyr help sync: exit %d\n%s", code, got)
	}
}

// (g) Each page's shape: the synopsis names its verb first, the description
// is one to ten lines, and the page ends with the global flags line.
func TestHelpPageShape(t *testing.T) {
	t.Parallel()
	if !strings.HasSuffix(shortPage, "\n"+helpLast+"\n") {
		t.Error("the short page does not end with the global flags line")
	}
	for v, p := range pages {
		head := "usage: fyr " + v
		if s := p.synopsis[0]; s != head && !strings.HasPrefix(s, head+" ") {
			t.Errorf("%s's synopsis begins %q", v, s)
		}
		if n := len(p.about); n == 0 || n > 10 {
			t.Errorf("%s's description is %d lines, want 1 to 10", v, n)
		}
		if !strings.HasSuffix(verbHelp(v), "\n\n"+helpLast+"\n") {
			t.Errorf("%s's page does not end with the global flags line", v)
		}
	}
}

// A usage error at each site D21 (2) names: its reason, when the site has
// one, then the verb's synopsis (the first lines of its page, from the same
// data), then the hint; exit 2.
func TestUsageErrSites(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for name, tc := range map[string]struct {
		args   []string
		verb   string
		reason string
	}{
		"a flag error":           {[]string{"list", "--nosuch"}, "list", "flag provided but not defined: -nosuch"},
		"a stray argument":       {[]string{"version", "extra"}, "version", `version takes no arguments: ["extra"]`},
		"bare record":            {[]string{"record"}, "record", ""},
		"record drop":            {[]string{"record", "drop"}, "record", `fyr record: unknown subcommand "drop"`},
		"record list x":          {[]string{"record", "list", "x"}, "record", ""},
		"record get --title":     {[]string{"record", "get", "x", "--title", "T"}, "record", "fyr record get does not take --title"},
		"adopt without a name":   {[]string{"adopt", "--repo", "../.."}, "adopt", ""},
		"eval without a row":     {[]string{"eval"}, "eval", ""},
		"memory frob":            {[]string{"memory", "frob"}, "memory", ""},
		"bare metrics":           {[]string{"metrics"}, "metrics", ""},
		"metrics frob":           {[]string{"metrics", "frob"}, "metrics", `fyr metrics: unknown subcommand "frob" (ingest, show, evals, trajectory, export, record-run)`},
		"metrics report retired": {[]string{"metrics", "report"}, "metrics", `fyr metrics: unknown subcommand "report" (ingest, show, evals, trajectory, export, record-run)`},
		"dream scope conflict":   {[]string{"dream", "--all", "--project", "x"}, "dream", "fyr dream: --all or --project <dir>, not both"},
		"dream all and project":  {[]string{"dream", "--all", "--project", "x"}, "dream", "fyr dream: --all or --project <dir>, not both"},
		"bare dream":             {[]string{"dream"}, "dream", ""},
		"bare checkpoint":        {[]string{"checkpoint"}, "checkpoint", ""},
		"checkpoint frob":        {[]string{"checkpoint", "frob"}, "checkpoint", `fyr checkpoint: unknown subcommand "frob"`},
		"checkpoint show --next": {[]string{"checkpoint", "show", "--next", "x"}, "checkpoint", "fyr checkpoint show takes no --next"},
		"gc frob":                {[]string{"gc", "frob"}, "gc", `fyr gc: unknown subcommand "frob"`},
		"gc status --force":      {[]string{"gc", "status", "--force"}, "gc", "fyr gc status takes no --force"},
		"gc mark without path":   {[]string{"gc", "mark"}, "gc", "fyr gc mark requires at least one path"},
		"gc log --lines --all":   {[]string{"gc", "log", "--lines", "10", "--all"}, "gc", "fyr gc log: --lines and --all exclude each other"},
	} {
		t.Run(name, func(t *testing.T) {
			got, code := helpRun(t, append(tc.args, "--home", home)...)
			p, _ := pageOf(tc.verb)
			synopsis := strings.Join(p.synopsis, "\n") + "\n"
			want := synopsis + "run 'fyr help " + tc.verb + "' for its flags\n"
			if tc.reason != "" {
				want = tc.reason + "\n" + want
			}
			if code != 2 || got != want {
				t.Errorf("fyr %v: exit %d, want 2\ngot:\n%s\nwant:\n%s", tc.args, code, got, want)
			}
			if !strings.HasPrefix(verbHelp(tc.verb), synopsis) {
				t.Errorf("%s's page does not begin with the synopsis its usage error prints", tc.verb)
			}
			if strings.Contains(got, "Usage of") {
				t.Errorf("fyr %v printed the flag package's usage:\n%s", tc.args, got)
			}
		})
	}
}

// An unknown verb (including retired verbs such as relay, ADR-537 D2, and
// sync, ADR-537 D4) names itself and points at fyr help; it never prints the
// short page.
func TestUsageErrUnknownVerb(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"nosuch", "relay", "sync"} {
		got, code := helpRun(t, verb)
		want := "fyr: unknown command \"" + verb + "\"\nrun 'fyr help' for the commands\n"
		if code != 2 || got != want {
			t.Errorf("fyr %s: exit %d\ngot:\n%s\nwant:\n%s", verb, code, got, want)
		}
		if strings.Contains(got, "Harness") {
			t.Errorf("fyr %s printed the short page:\n%s", verb, got)
		}
	}
	// Positive case: active verb help still succeeds.
	if got, code := helpRun(t, "help", "version"); code != 0 || !strings.Contains(got, "usage: fyr version") {
		t.Errorf("fyr help version: exit %d\n%s", code, got)
	}
}

// The exit-2 sites D21 (2) leaves out already say what is wrong, or are not
// usage errors: none prints the hint.
func TestUsageErrLeftOutSites(t *testing.T) {
	hint := "run 'fyr help"
	got, code := helpRun(t, "search", "--limit", "51", "--home", t.TempDir(), "x")
	if code != 2 || strings.Contains(got, hint) {
		t.Errorf("search --limit 51: exit %d\n%s", code, got)
	}
	t.Run("eval's refusal", func(t *testing.T) {
		t.Chdir(t.TempDir())
		got, code := helpRun(t, "eval", "row", "--home", t.TempDir())
		if code != 2 || !strings.Contains(got, "not a git checkout") || strings.Contains(got, hint) {
			t.Errorf("eval outside a checkout: exit %d\n%s", code, got)
		}
	})
	t.Run("update --check behind", func(t *testing.T) {
		repo, _ := gitFixture(t)
		advanceOrigin(t, repo)
		var out bytes.Buffer
		err := update(repo, t.TempDir(), true, "", &out)
		if exitOf(err) != 2 || strings.Contains(out.String(), hint) {
			t.Errorf("update --check behind: %v\n%s", err, out.String())
		}
	})
}

// search's page lists the --kind values in the order search itself refuses
// an unknown one with: the usage string is a copy, so it is pinned.
func TestHelpSearchKindsMatchSearch(t *testing.T) {
	t.Parallel()
	got, code := helpRun(t, "search", "--kind", "nosuch", "--home", t.TempDir(), "x")
	_, list, ok := strings.Cut(strings.TrimSpace(got), "--kind must be one of: ")
	list, _, _ = strings.Cut(list, ";")
	if code != 2 || !ok {
		t.Fatalf("search --kind nosuch: exit %d\n%s", code, got)
	}
	_, use := flag.UnquoteUsage(newCtx("search", allVerbs()["search"], io.Discard).fs.Lookup("kind"))
	if !strings.HasSuffix(use, ": "+list) {
		t.Errorf("search's --kind usage %q does not end with search's list %q", use, list)
	}
	searchHelp := verbHelp("search")
	for _, retired := range []string{
		"--slice", "--contracts", "--hops", "--budget", "--session",
		"--skeleton", "--path", "--to", "--affected", "--map",
		"--include-docs", "--vet", "--hook",
	} {
		if strings.Contains(searchHelp, retired) {
			t.Errorf("search's help page still lists retired v9.x flag %q:\n%s", retired, searchHelp)
		}
	}
	for _, want := range []string{"--slice QUERY", "--contracts TARGET", "--skeleton FILE", "--path SYM", "--affected TARGET", "--map"} {
		if !strings.Contains(verbHelp("ast"), want) {
			t.Errorf("ast's help page missing %q:\n%s", want, verbHelp("ast"))
		}
	}
}

// helpLast's guard line is a copy of guardFree (ADR-505), so it is pinned:
// a verb freed in one and not named in the other fails here.
func TestHelpLastNamesGuardFree(t *testing.T) {
	t.Parallel()
	_, list, ok := strings.Cut(helpLast, "runs only ")
	if !ok {
		t.Fatalf("helpLast names no verb the guard frees:\n%s", helpLast)
	}
	named := map[string]bool{}
	for _, v := range strings.Split(strings.TrimSuffix(list, "."), ", ") {
		named[v] = true
	}
	if !maps.Equal(named, guardFree) {
		t.Errorf("helpLast frees %v; guardFree is %v", named, guardFree)
	}
}

// eval's page names the sandbox layout ProjectSandboxRoot makes, its
// <project> level included: the path is a copy, so it is pinned.
func TestHelpEvalNamesSandboxLayout(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	rel, err := filepath.Rel(home, eval.ProjectSandboxRoot(home, filepath.Join(home, "proj")))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.ToSlash(filepath.Dir(rel)) + "/<project>/<stamp>/<row>/<i>/"
	if !strings.Contains(verbHelp("eval"), want) {
		t.Errorf("eval's page does not name %q:\n%s", want, verbHelp("eval"))
	}
}

// TestHelpEvalGolden pins `fyr eval -h` (Items 23 and 32 of
// PLAN-2026-11-02-1806-fyr-speed): the tracked suite path (eval.SuitePath, D2),
// the fallback GUIDE-eval record, --suite-file, --runs N, --parallel N, and
// trial-order output.
func TestHelpEvalGolden(t *testing.T) {
	t.Parallel()
	got, code := helpRun(t, "eval", "-h")
	if code != 0 {
		t.Fatalf("fyr eval -h: exit %d\n%s", code, got)
	}
	if !strings.Contains(got, eval.SuitePath) {
		t.Errorf("fyr eval -h does not name %q:\n%s", eval.SuitePath, got)
	}
	const want = `usage: fyr eval --home DIR [--fixture DIR] [--suite-file PATH] [--runs N]
                [--parallel N] [--model ID] [--bare] [--arm NAME]
                [--stage-models-policy] [--expect-skill SLUGS] [--acp]
                [--keep-sandboxes] [--runner R] [--json] <row>...
       fyr eval [--suite-file PATH] --list [--json]

Runs the named rows of HEAD's .agents/eval/GUIDE-eval.md (else GUIDE-eval or
--suite-file PATH outside every checkout) against the Antigravity CLI, --runs
N times (1-25, default 1), up to --parallel N at once, in per-trial sandboxes
under --home's .config/fyr/eval/<project>/<stamp>/<row>/<i>/: a fixture clone,
throwaway HOME with harness (or --bare for zero harness/fyr) and login linked.
--arm tags trials.arm; --stage-models-policy stages --home's policy (0400);
--expect-skill checks skill reads; reads go to the model (R8). Prints PASS,
FAIL or ERROR per trial, writes a testing record, ingests eval=<row> (or
eval=holdout/<row>), deletes PASS/strips FAIL unless --keep-sandboxes.
--home is required (no real/checkout homes). Exit 0 pass, 1 fail, 2 refusal.

Flags:
  --acp
      drive trials via agy acp --stdio --process-per-session
  --arm NAME
      tag each trial's trials.arm column with NAME (lowercase
      [a-z0-9][a-z0-9._-]{0,31}; default bare when --bare)
  --bare
      run without installing the fyr harness (no rules, skills, agents, hooks,
      or sandbox fyr binary)
  --expect-skill SLUGS
      verify each trial loaded skills in SLUGS (comma-separated skill slugs)
  --fixture DIR
      the git repository DIR each row clones (default: this checkout)
  --json
      print the result as JSON
  --keep-sandboxes
      keep trial sandboxes untouched after ingest and recording (default
      deletes PASS and strips FAIL/ERROR)
  --list
      print the suite's rows (id, agent or -, named or wide, version, kind) and
      run nothing
  --model ID
      pass --model ID to agy for each trial (default: agy default; required
      under restrictive models-policy.json)
  --parallel N
      run up to N trials at once, 1 to 25 (default 1; benchmark trials stay at
      1)
  --runner R
      where each trial's session runs: R is isolate (default isolate)
  --runs N
      run each named row N times, 1 to 25, each trial in its own sandbox
  --stage-models-policy
      stage models-policy.json from --home into each sandbox (0400, never real
      $HOME)
  --suite-file PATH
      read the suite from PATH outside every checkout; labels rows
      eval=holdout/<id>

` + helpLast + "\n"
	if got != want {
		t.Errorf("fyr eval -h:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// bareStatus is a non-zero exit status with no meaning after it, as work's
// page once read "Exit 0 PASS, 1, 2 err.".
var bareStatus = regexp.MustCompile(`[ ,][1-9](?:[,.]|$)`)

// Every exit line gives each non-zero status its meaning.
func TestHelpExitStatusesSayWhat(t *testing.T) {
	t.Parallel()
	for v, p := range pages {
		for _, line := range p.about {
			if _, exit, ok := strings.Cut(line, "Exit "); ok && bareStatus.MatchString(" "+exit) {
				t.Errorf("%s's exit line leaves a status without its meaning: %q", v, line)
			}
		}
	}
}

// TestD4ShimsRetiredInHelp pins ADR-537 D4 and D1 retirement in help pages:
// retired v9.x shims (sync alias, metrics report, 24 auto sim record flags,
// and search AST/vet/hook flags) no longer appear in help output.
func TestD4ShimsRetiredInHelp(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		text   string
		forbid []string
	}{
		{
			name:   "install help",
			text:   verbHelp("install"),
			forbid: []string{"sync is an alias", "runs only install, sync"},
		},
		{
			name:   "metrics help",
			text:   verbHelp("metrics"),
			forbid: []string{"fyr metrics report", "report is deprecated", "--daily-digest", "--no-ingest", "--web", "--md", "--out FILE", "--global", "--listen"},
		},
		{
			name:   "auto sim help",
			text:   autoSIMHelp(),
			forbid: []string{"--root-cause", "--what", "--mechanism", "24 individual CLI flags", "deprecated"},
		},
		{
			name:   "search help",
			text:   verbHelp("search"),
			forbid: []string{"Deprecated v9.x shims", "--slice", "--hook", "--vet"},
		},
	}
	for _, tc := range cases {
		flat := strings.Join(strings.Fields(tc.text), " ")
		for _, sub := range tc.forbid {
			if strings.Contains(flat, sub) {
				t.Errorf("%s still contains retired shim text %q:\n%s", tc.name, sub, tc.text)
			}
		}
	}
	if !strings.Contains(autoSIMHelp(), "fyr auto sim record --json-in [--json]") {
		t.Errorf("autoSIMHelp missing canonical record synopsis:\n%s", autoSIMHelp())
	}
	for i, line := range strings.Split(autoSIMHelp(), "\n") {
		if n := utf8.RuneCountInString(line); n > 79 {
			t.Errorf("autoSIMHelp line %d: %d runes, over 79: %q", i+1, n, line)
		}
	}
}

func TestHelpAutoDocumentsCheckDraftsAndSIMStatus(t *testing.T) {
	t.Parallel()
	autoHelp := verbHelp("auto")
	for _, want := range []string{"check-drafts", "--file PATH", "--class CLASS", "sim status"} {
		if !strings.Contains(autoHelp, want) {
			t.Errorf("auto help missing %q:\n%s", want, autoHelp)
		}
	}
	for i, line := range strings.Split(autoHelp, "\n") {
		if n := utf8.RuneCountInString(line); n > 79 {
			t.Errorf("auto help line %d: %d runes (>79): %q", i+1, n, line)
		}
	}
}

func TestHelpUninstallNamesGCPreserved(t *testing.T) {
	t.Parallel()
	uninst := verbHelp("uninstall")
	for _, want := range []string{"continuation.json", "continuation/", "gc.json", "gc/", "models-overrides.json"} {
		if !strings.Contains(uninst, want) {
			t.Errorf("uninstall help missing %q:\n%s", want, uninst)
		}
	}
	for i, line := range strings.Split(uninst, "\n") {
		if n := utf8.RuneCountInString(line); n > 79 {
			t.Errorf("uninstall help line %d: %d runes (>79): %q", i+1, n, line)
		}
	}
}

func TestHelpModelsDocumentsOfflineAndRankFeed(t *testing.T) {
	t.Parallel()
	modelsHelp := verbHelp("models")
	for _, want := range []string{"--offline", "--rank-feed", "models-overrides.json"} {
		if !strings.Contains(modelsHelp, want) {
			t.Errorf("models help missing %q:\n%s", want, modelsHelp)
		}
	}
	for i, line := range strings.Split(modelsHelp, "\n") {
		if n := utf8.RuneCountInString(line); n > 79 {
			t.Errorf("models help line %d: %d runes (>79): %q", i+1, n, line)
		}
	}
}

func TestHelpStateSchemaCapsAndGateLandSynopses(t *testing.T) {
	t.Parallel()
	wantCaps := fmt.Sprintf("<= %d / <= %d", state.MaxBrainSchema, state.MaxMetricsSchema)
	if stateHelp := verbHelp("state"); !strings.Contains(stateHelp, wantCaps) {
		t.Errorf("state help missing schema caps %q:\n%s", wantCaps, stateHelp)
	}
	for _, verb := range []string{"gate", "land"} {
		p, ok := pageOf(verb)
		if !ok {
			t.Fatalf("missing help page for %s", verb)
		}
		syn := strings.Join(p.synopsis, " ")
		for _, flagName := range []string{"--max-files", "--max-lines", "--judge-panel", "--panel-consensus", "--judge-models", "--json"} {
			if !strings.Contains(syn, flagName) {
				t.Errorf("%s synopsis missing %q:\n%s", verb, flagName, syn)
			}
		}
	}
	landSyn := strings.Join(pages["land"].synopsis, " ")
	for _, flagName := range []string{"--timeout", "--wave-file", "--test"} {
		if !strings.Contains(landSyn, flagName) {
			t.Errorf("land synopsis missing %q:\n%s", flagName, landSyn)
		}
	}
	if !strings.Contains(verbHelp("land"), "--wave-file") {
		t.Errorf("land help missing --wave-file")
	}
}

func TestAutoSIMFlagsHaveUsageStrings(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "verb_auto_sim.go", nil, 0)
	if err != nil {
		t.Fatalf("parse verb_auto_sim.go: %v", err)
	}
	flagValueConstructors := map[string]bool{
		"Bool": true, "Duration": true, "Float64": true,
		"Int": true, "Int64": true, "String": true,
		"Uint": true, "Uint64": true,
	}
	checked := 0
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		usageIdx := -1
		switch {
		case sel.Sel.Name == "Func" && len(call.Args) == 3:
			usageIdx = 1
		case sel.Sel.Name == "Var" && len(call.Args) == 3:
			usageIdx = 2
		case strings.HasSuffix(sel.Sel.Name, "Var") && len(call.Args) == 4:
			usageIdx = 3
		case flagValueConstructors[sel.Sel.Name] && len(call.Args) == 3:
			usageIdx = 2
		default:
			return true
		}
		checked++
		usageLit, ok := call.Args[usageIdx].(*ast.BasicLit)
		if !ok || usageLit.Kind != token.STRING {
			t.Errorf("%s: flag usage is not a string literal", fset.Position(call.Pos()))
			return true
		}
		u, err := strconv.Unquote(usageLit.Value)
		if err != nil || strings.TrimSpace(u) == "" {
			t.Errorf("%s: empty flag usage string for %s", fset.Position(call.Pos()), sel.Sel.Name)
		}
		return true
	})
	if checked < 11 {
		t.Errorf("checked %d FlagSet *Var calls in verb_auto_sim.go, want >= 11", checked)
	}
}

func TestHelpASTDocumentsMutualExclusion(t *testing.T) {
	t.Parallel()
	astHelp := verbHelp("ast")
	for _, want := range []string{"mutually exclusive", "--slice", "--symbol", "--path"} {
		if !strings.Contains(astHelp, want) {
			t.Errorf("ast help missing %q:\n%s", want, astHelp)
		}
	}
	for i, line := range strings.Split(astHelp, "\n") {
		if n := utf8.RuneCountInString(line); n > 79 {
			t.Errorf("ast help line %d: %d runes (>79): %q", i+1, n, line)
		}
	}
	home := t.TempDir()
	for _, bad := range [][]string{
		{"ast", "--slice", "Run", "--symbol", "cmd/fyr/main.go", "--home", home},
		{"ast", "--slice", "Run", "--path", "Run", "--home", home},
	} {
		got, code := helpRun(t, bad...)
		if code != 2 || !strings.Contains(got, "exclude each other") {
			t.Errorf("fyr %v: exit %d, want 2 with exclusion error\n%s", bad, code, got)
		}
	}
}
