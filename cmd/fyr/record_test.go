package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// recordRepoDir is a git checkout with the scratch directory ignored, as
// /init-project leaves it, without changing the process working directory.
func recordRepoDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "t@example.invalid"},
		{"config", "user.name", "t"},
		{"config", "commit.gpgsign", "false"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".agents/scratch/*\n"), 0o644)
	return root
}

// recordRepo is a git checkout with the scratch directory ignored, as
// /init-project leaves it, and the working directory moved into it.
func recordRepo(t *testing.T) string {
	t.Helper()
	root := recordRepoDir(t)
	t.Chdir(root)
	return root
}

func recordCmd(t *testing.T, body string, args ...string) (string, error) {
	t.Helper()
	if home := cliHomeArg(args); home != "" {
		restore := withCLITestOverride(home, func(ov *cliTestOverride) {
			ov.stdin = strings.NewReader(body)
		})
		defer restore()
	} else if body != "" {
		prev := stdin
		stdin = strings.NewReader(body)
		defer func() { stdin = prev }()
	}
	var out bytes.Buffer
	err := run(args, &out)
	return out.String(), err
}

func exitOf(err error) int {
	if err == nil {
		return 0
	}
	var code exitCode
	if errors.As(err, &code) {
		return int(code)
	}
	return 1
}

// The verbs end to end through run(): add prints the ID, get prints the
// header and body, edit without --body keeps the body, list prints one line
// per record; and nothing touches the real home (R6): $HOME is a decoy that
// must stay empty.
func TestRecordVerb(t *testing.T) {
	root := recordRepo(t)
	home := t.TempDir()
	decoy := t.TempDir()
	t.Setenv("HOME", decoy)

	out, err := recordCmd(t, "Symptom: x.\nRule: y.\n", "record", "add", "bug", "--title", "a trailer slipped in", "--home", home)
	if err != nil || out != "BUG-001\n" {
		t.Fatalf("add: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(home, harness.StateDir, "brain.db")); err != nil {
		t.Fatalf("brain.db not under --home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "trail.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("add wrote trail.jsonl without export: %v", err)
	}
	out, err = recordCmd(t, "", "record", "edit", "BUG-001", "--status", "fixed", "--home", home)
	if err != nil {
		t.Fatalf("edit: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "record", "get", "BUG-001", "--home", home)
	if err != nil || !strings.HasPrefix(out, "BUG-001  bug  fixed  ") || !strings.HasSuffix(out, "a trailer slipped in\nSymptom: x.\nRule: y.\n") {
		t.Fatalf("get: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "record", "list", "--home", home)
	if err != nil || !strings.HasPrefix(out, "BUG-001  bug  fixed  ") || strings.Count(out, "\n") != 1 {
		t.Fatalf("list: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "record", "list", "--open", "--home", home)
	if err != nil || out != "" {
		t.Errorf("list --open with nothing open: %q %v, want no output and exit 0", out, err)
	}
	out, err = recordCmd(t, "feedback body", "record", "add", "feedback", "--global", "--project", root, "--title", "global fb", "--home", home)
	if err != nil || !strings.HasPrefix(out, "FEEDBACK-") {
		t.Fatalf("add --global feedback: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "record", "export", "--home", home)
	if err != nil || out != "export: 1 records written to .agents/trail.jsonl\n" {
		t.Fatalf("export: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents", "trail.jsonl")); err != nil {
		t.Fatalf("export did not write trail.jsonl: %v", err)
	}
	home2 := t.TempDir()
	out, err = recordCmd(t, "", "record", "sync", "--home", home2)
	if err != nil || out != "sync: 1 records loaded from .agents/trail.jsonl\n" {
		t.Fatalf("sync: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "record", "get", "BUG-001", "--home", home2)
	if err != nil || !strings.HasPrefix(out, "BUG-001  bug  fixed  ") {
		t.Fatalf("get after sync: %q %v", out, err)
	}
	if entries, _ := os.ReadDir(decoy); len(entries) != 0 {
		t.Errorf("the real home was touched: %v", entries)
	}
}

// get prints through printable: a record cannot drive the terminal. A C0
// control is refused on the way in (security review 2026-10-25, finding
// 5); what text may hold and a terminal still acts on (a C1 CSI, a line
// separator, a bidi override) is filtered on the way out.
func TestRecordGetIsPrintable(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	if out, err := recordCmd(t, "evil \x1b[2J\x1b]0;pwned\x07 body\n", "record", "add", "learning", "--title", "t", "-C", root, "--home", home); exitOf(err) != 1 {
		t.Fatalf("a body with ESC must be refused: %q %v", out, err)
	}
	if out, err := recordCmd(t, "evil \u009b2J \u2028 body\n", "record", "add", "learning", "--title", "t\u202eitle", "-C", root, "--home", home); err != nil {
		t.Fatalf("add: %q %v", out, err)
	}
	list, _ := recordCmd(t, "", "record", "list", "-C", root, "--home", home)
	id := strings.Fields(list)[0]
	out, err := recordCmd(t, "", "record", "get", id, "-C", root, "--home", home)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out, "\x1b\x07\u202e\u009b\u2028") {
		t.Errorf("get printed control characters: %q", out)
	}
}

// Exit codes: 0 with or without output, 1 a refusal (its reason on the
// writer), 2 a usage error.
func TestRecordExitCodes(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	for name, tc := range map[string]struct {
		body string
		args []string
		code int
		want string
	}{
		"no subverb":                  {"", []string{"record"}, 2, "usage: fyr record"},
		"unknown subverb":             {"", []string{"record", "drop"}, 2, "usage: fyr record"},
		"add without a kind":          {"b", []string{"record", "add", "--title", "t"}, 2, "usage"},
		"add without a title":         {"b", []string{"record", "add", "bug"}, 2, "--title"},
		"add of an unknown kind":      {"b", []string{"record", "add", "note", "--title", "t"}, 2, "kind"},
		"a bad status":                {"b", []string{"record", "add", "bug", "--title", "t", "--status", "done"}, 2, "status"},
		"a flag add does not take":    {"b", []string{"record", "add", "bug", "--title", "t", "--open"}, 2, "--open"},
		"edit with nothing to change": {"", []string{"record", "edit", "BUG-001"}, 2, "usage"},
		"get without an id":           {"", []string{"record", "get"}, 2, "usage"},
		"--project without --global":  {"b", []string{"record", "add", "learning", "--title", "t", "--project", "/x"}, 2, "--global"},
		"an empty body":               {"", []string{"record", "add", "bug", "--title", "t"}, 1, "empty"},
		"feedback in a project":       {"b", []string{"record", "add", "feedback", "--title", "t"}, 1, "global"},
		"get of a missing id":         {"", []string{"record", "get", "BUG-404"}, 1, "BUG-404"},
		"list on an empty store":      {"", []string{"record", "list"}, 0, ""},
		"export with extra arg":       {"", []string{"record", "export", "extra"}, 2, "usage"},
		"export --global":             {"", []string{"record", "export", "--global"}, 2, "--global"},
		"sync with extra arg":         {"", []string{"record", "sync", "extra"}, 2, "usage"},
		"sync --global":               {"", []string{"record", "sync", "--global"}, 2, "--global"},
		"sync without trail.jsonl":    {"", []string{"record", "sync"}, 1, "no .agents/trail.jsonl"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			out, err := recordCmd(t, tc.body, append(append([]string(nil), tc.args...), "-C", root, "--home", home)...)
			if got := exitOf(err); got != tc.code {
				t.Fatalf("%v: exit %d (%v), want %d\n%s", tc.args, got, err, tc.code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("%v: %q lacks %q", tc.args, out, tc.want)
			}
		})
	}
}

// get prints every record it finds, then refuses the missing ones with exit
// 1, as it did before --out; get --out with a missing ID writes no file
// (TestRecordBodyFileAndOut).
func TestRecordGetPrintsFoundBeforeMissing(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	if out, err := recordCmd(t, "Symptom: x.\n", "record", "add", "bug", "--title", "found", "-C", root, "--home", home); err != nil || out != "BUG-001\n" {
		t.Fatalf("add: %q %v", out, err)
	}
	out, err := recordCmd(t, "", "record", "get", "BUG-001", "BUG-404", "-C", root, "--home", home)
	if exitOf(err) != 1 {
		t.Fatalf("get of a found and a missing id: exit %d (%v), want 1\n%s", exitOf(err), err, out)
	}
	found, refusal := strings.Index(out, "Symptom: x.\n"), strings.Index(out, "no record BUG-404")
	if !strings.HasPrefix(out, "BUG-001  bug  ") || found < 0 || refusal < found {
		t.Errorf("get of a found and a missing id printed %q; want BUG-001's record, then the refusal naming BUG-404", out)
	}
}

// D16 through the verb: an unmigrated project refuses with exit 1 and names
// the import command.
func TestRecordUnmigratedRefusal(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	os.MkdirAll(filepath.Join(root, ".agents", "docs", "plans"), 0o755)
	if err := os.WriteFile(filepath.Join(root, ".agents", "docs", "plans", "PLAN-2026-01-01-open.md"), []byte("# Legacy plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := recordCmd(t, "", "record", "list", "-C", root, "--home", t.TempDir())
	if exitOf(err) != 1 || !strings.Contains(out, "fyr record import") {
		t.Fatalf("list in an unmigrated project: %q exit %d", out, exitOf(err))
	}
}

// fyr search prints record hits first, then file hits: a record outranks a
// file however well the file matches.
func TestSearchRanksARecordAboveAFile(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	os.WriteFile(filepath.Join(root, "notes.md"), []byte("# Marmot trailer\n\nmarmot trailer marmot trailer marmot trailer\n"), 0o644)
	if out, err := recordCmd(t, "Rule: no marmot trailer.\n", "record", "add", "bug", "--title", "the marmot trailer", "-C", root, "--home", home); err != nil {
		t.Fatalf("add: %q %v", out, err)
	}
	out, err := recordCmd(t, "", "search", "marmot", "trailer", "-C", root, "--home", home)
	if err != nil {
		t.Fatalf("search: %v\n%s", err, out)
	}
	rec, file := strings.Index(out, "BUG-001  bug open  "), strings.Index(out, "notes.md:")
	if rec < 0 || file < 0 || rec > file {
		t.Fatalf("want the record hit before the file hit:\n%s", out)
	}
	if !strings.HasPrefix(out, "records: 1 hits") {
		t.Errorf("no records header:\n%s", out)
	}
	// A usage error is still exit 2 with no record printed first.
	out, err = recordCmd(t, "", "search", "--limit", "99", "marmot", "-C", root, "--home", home)
	if exitOf(err) != 2 || strings.Contains(out, "BUG-001") {
		t.Errorf("search --limit 99: exit %d\n%s", exitOf(err), out)
	}
	// No store and no trail: search prints only what it printed before.
	other := recordRepoDir(t)
	os.WriteFile(filepath.Join(other, "notes.md"), []byte("marmot\n"), 0o644)
	fresh := t.TempDir()
	out, err = recordCmd(t, "", "search", "marmot", "-C", other, "--home", fresh)
	if err != nil || strings.Contains(out, "records:") {
		t.Errorf("search with no records: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(fresh, harness.StateDir, "brain.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a search with no records created brain.db")
	}
}

// fyr help lists the verb, and its page its subverbs.
func TestHelpListsRecord(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := run([]string{"help"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\n  record ") {
		t.Error("help lacks record")
	}
	out.Reset()
	if err := run([]string{"help", "record"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"usage: fyr record add ", "\n       fyr record get ", "\n       fyr record edit ", "\n       fyr record list ", "\n       fyr record export", "\n       fyr record sync", "\n       fyr record sync-todo ", "\n       fyr record import "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q", want)
		}
	}
}

// Security review 2026-10-25, finding 8: an error that is not a refusal
// (an os error carrying a checkout path) is filtered like every other line
// fyr prints from the trail.
func TestRecordErrFiltersOtherErrors(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := recordErr(&runtimeCtx{out: &out}, errors.New("open /x/\x1b[31mevil/.agents: permission denied"))
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) {
		t.Fatalf("a non-refusal error reached main unfiltered: %q", err)
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("the filter dropped the reason: %q", err)
	}
}

// record import end to end: the dry run prints the records and the paths
// to remove and writes nothing; the real run stores them and prints the
// same list, which the caller removes by name (D13).
func TestRecordImport(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	for rel, text := range map[string]string{
		".agents/docs/plans/2026-01-01-open.md":     "# Open plan\n\n- [ ] left\n",
		".agents/docs/changes/2026-01-01-1000-c.md": "# Change\n\ndone\n",
	} {
		p := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-qm", "docs"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	out, err := recordCmd(t, "", "record", "import", "--dry-run", "-C", root, "--home", home)
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if strings.Contains(out, "already stored") {
		t.Errorf("a dry run reads no store, so it counts none stored:\n%s", out)
	}
	for _, want := range []string{"dry run", "plan 1", "PLAN-2026-01-01-open", "1 dropped", "git --literal-pathspecs rm --", ".agents/docs/plans/2026-01-01-open.md", ".agents/docs/changes/2026-01-01-1000-c.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, ".agents", "trail.jsonl")); !os.IsNotExist(err) {
		t.Fatal("the dry run wrote trail.jsonl")
	}
	out, err = recordCmd(t, "", "record", "import", "-C", root, "--home", home)
	if err != nil || strings.Contains(out, "dry run") {
		t.Fatalf("import: %v\n%s", err, out)
	}
	list, _ := recordCmd(t, "", "record", "list", "--open", "-C", root, "--home", home)
	if !strings.Contains(list, "PLAN-2026-01-01-open") {
		t.Errorf("after the import, list --open shows the plan: %q", list)
	}
	if out, err := recordCmd(t, "", "record", "import", "--open", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("import --open must be a usage error: %v %q", err, out)
	}
}

// D30: search --refs and --open print the records first, as a words search
// does.
func TestSearchRefsAndOpenPrintRecords(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()
	if out, err := recordCmd(t, "Broke in `cmd/fyr/zebra.go`.\n", "record", "add", "bug", "--title", "zebra broke", "-C", root, "--home", home); err != nil {
		t.Fatalf("add: %q %v", out, err)
	}
	out, err := recordCmd(t, "", "search", "--refs", "cmd/fyr/zebra.go", "--kind", "bug", "-C", root, "--home", home)
	if err != nil || !strings.Contains(out, "BUG-001") || !strings.Contains(out, "records: 1 naming") {
		t.Errorf("search --refs: %q %v", out, err)
	}
	out, err = recordCmd(t, "", "search", "--open", "-C", root, "--home", home)
	if err != nil || !strings.Contains(out, "BUG-001") || !strings.Contains(out, "records: 1 open") {
		t.Errorf("search --open: %q %v", out, err)
	}
}

func TestRecordStdinHeadersJSONAndLimit(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()

	// 1-call stdin headers on record add.
	out, err := recordCmd(t, "Title: Header bug one\nStatus: open\nID: BUG-010\n\nSymptom: a.\nRule: b.\n", "record", "add", "bug", "-C", root, "--home", home)
	if err != nil || out != "BUG-010\n" {
		t.Fatalf("record add via stdin headers: %q %v", out, err)
	}

	// --json-in on record edit (performed before adding BUG-011 so BUG-011 is
	// always monotonically >= BUG-010 in (date, updated, id) across second ticks).
	if out, err = recordCmd(t, `{"status":"fixed","title":"Header bug one fixed","body":"Symptom: a.\nRule: b2.\n"}`, "record", "edit", "BUG-010", "--json-in", "-C", root, "--home", home); err != nil {
		t.Fatalf("record edit --json-in: %q %v", out, err)
	}
	if out, err = recordCmd(t, `{"bogus":"x"}`, "record", "edit", "BUG-010", "--json-in", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("record edit --json-in unknown field: exit %d, want 2 (%q)", exitOf(err), out)
	}

	// --json-in on record add.
	out, err = recordCmd(t, `{"title":"JSON bug two","status":"fixed","id":"BUG-011","body":"Symptom: c.\nRule: d.\n"}`, "record", "add", "bug", "--json-in", "-C", root, "--home", home)
	if err != nil || out != "BUG-011\n" {
		t.Fatalf("record add --json-in: %q %v", out, err)
	}

	// Must-fail: --json-in unknown field exits 2.
	if out, err = recordCmd(t, `{"title":"bad","unknown":1}`, "record", "add", "bug", "--json-in", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("record add --json-in unknown field: exit %d, want 2 (%q)", exitOf(err), out)
	}

	// record list --limit N and --json.
	out, err = recordCmd(t, "", "record", "list", "--limit", "1", "--json", "-C", root, "--home", home)
	if err != nil || !strings.Contains(out, `"id": "BUG-011"`) || strings.Contains(out, `"id": "BUG-010"`) {
		t.Errorf("record list --limit 1 --json: %q %v", out, err)
	}
	if out, err = recordCmd(t, "", "record", "list", "--limit", "0", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("record list --limit 0: exit %d, want 2 (%q)", exitOf(err), out)
	}

	// record get --json and --out + --json refusal.
	out, err = recordCmd(t, "", "record", "get", "BUG-010", "--json", "-C", root, "--home", home)
	if err != nil || !strings.Contains(out, `"title": "Header bug one fixed"`) || !strings.Contains(out, `"body": "Symptom: a.\nRule: b2."`) {
		t.Errorf("record get --json: %q %v", out, err)
	}
	if out, err = recordCmd(t, "", "record", "get", "BUG-010", "--out", ".agents/scratch/x.md", "--json", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("record get --out --json: exit %d, want 2 (%q)", exitOf(err), out)
	}
}

func TestRecordGetJSONPartialToStderrAndListCurrentUpdated(t *testing.T) {
	t.Parallel()
	dir := recordRepoDir(t)
	home := t.TempDir()
	day1 := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	day3 := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)

	if _, err := brain.Add(brain.Options{Home: home, Dir: dir, Now: func() time.Time { return day1 }}, brain.AddInput{
		Kind: "guide", Status: "current", ID: "GUIDE-old", Title: "Old guide",
		Body: strings.NewReader("v1.\n"),
	}); err != nil {
		t.Fatal(err)
	}
	planID, err := brain.Add(brain.Options{Home: home, Dir: dir, Now: func() time.Time { return day2 }}, brain.AddInput{
		Kind: "plan", Title: "Mid plan",
		Body: strings.NewReader("## Phase 1\n- [ ] Task\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	newTitle := "Updated guide"
	if err := brain.Edit(brain.Options{Home: home, Dir: dir, Now: func() time.Time { return day3 }}, brain.EditInput{
		ID: "GUIDE-old", Title: &newTitle,
	}); err != nil {
		t.Fatal(err)
	}

	// TR27: edited current record sorts by updated ahead of mid-date open plan and prints updated alongside date.
	outStr, errStr, code := runCLIWithErr("record", "list", "--open", "-C", dir, "--home", home)
	if code != 0 || errStr != "" {
		t.Fatalf("record list --open: code=%d out=%q err=%q", code, outStr, errStr)
	}
	guideIdx := strings.Index(outStr, "GUIDE-old")
	planIdx := strings.Index(outStr, planID)
	if guideIdx < 0 || planIdx < 0 || guideIdx > planIdx {
		t.Fatalf("expected GUIDE-old sorted before %s:\n%s", planID, outStr)
	}
	if !strings.Contains(outStr, "2026-11-03 (updated 2026-11-19)") {
		t.Errorf("expected updated date alongside creation date:\n%s", outStr)
	}
	outStr, _, code = runCLIWithErr("record", "list", "--open", "--limit", "1", "-C", dir, "--home", home)
	if code != 0 || !strings.Contains(outStr, "GUIDE-old") || strings.Contains(outStr, planID) {
		t.Errorf("record list --open --limit 1: code=%d out=%q", code, outStr)
	}

	// IN74: record get --json with partial hits emits valid JSON on stdout and error on stderr.
	outStr, errStr, code = runCLIWithErr("record", "get", "GUIDE-old", "BUG-999", "--json", "-C", dir, "--home", home)
	if code != 1 || !strings.Contains(errStr, "BUG-999") {
		t.Fatalf("partial record get --json: code=%d out=%q err=%q", code, outStr, errStr)
	}
	var got []brain.RecordJSON
	if err := json.Unmarshal([]byte(outStr), &got); err != nil || len(got) != 1 || got[0].ID != "GUIDE-old" {
		t.Fatalf("stdout must be pure JSON for partial get: err=%v got=%+v out=%q", err, got, outStr)
	}
	outStr, errStr, code = runCLIWithErr("record", "get", "BUG-999", "--json", "-C", dir, "--home", home)
	if code != 1 || outStr != "" || !strings.Contains(errStr, "BUG-999") {
		t.Fatalf("missing record get --json: code=%d out=%q err=%q", code, outStr, errStr)
	}
}

func TestSortRecordListStrictWeakOrderAndUTC(t *testing.T) {
	t.Parallel()
	recs := []brain.Record{
		{ID: "CUR-early", Status: "current", Date: "2026-11-19", Updated: "2026-11-19T10:00:00Z"},
		{ID: "PLAN-mid", Status: "open", Date: "2026-11-19", Updated: "2026-11-19T11:00:00Z"},
		{ID: "CUR-late-sub", Status: "current", Date: "2026-11-19", Updated: "2026-11-19T12:00:00.5Z"},
		{ID: "CUR-late", Status: "current", Date: "2026-11-19", Updated: "2026-11-19T12:00:00Z"},
	}
	sortRecordList(recs)
	want := []string{"CUR-late-sub", "CUR-late", "CUR-early", "PLAN-mid"}
	for i, id := range want {
		if recs[i].ID != id {
			t.Fatalf("sorted[%d] = %s, want %s (full order=%v)", i, recs[i].ID, id, recs)
		}
	}
	if got := recordUpdatedDay(brain.Record{Updated: "2026-11-19T23:30:00-05:00"}); got != "2026-11-20" {
		t.Fatalf("recordUpdatedDay non-UTC = %q, want 2026-11-20", got)
	}
}

func TestRecordSyncTodo(t *testing.T) {
	root := recordRepo(t)
	home := t.TempDir()
	decoy := t.TempDir()
	t.Setenv("HOME", decoy)

	// 1. Missing TODO.md skips cleanly in text and --json modes.
	out, err := recordCmd(t, "", "record", "sync-todo", "--home", home)
	if err != nil || out != "sync-todo: skipped (no TODO.md)\n" {
		t.Fatalf("sync-todo missing TODO.md: out=%q err=%v", out, err)
	}
	out, err = recordCmd(t, "", "record", "sync-todo", "--json", "--home", home)
	if err != nil {
		t.Fatalf("sync-todo --json missing TODO.md: out=%q err=%v", out, err)
	}
	var skipRes brain.TodoSyncResult
	if jerr := json.Unmarshal([]byte(out), &skipRes); jerr != nil || skipRes.Skipped != "no TODO.md" {
		t.Fatalf("sync-todo --json skip decode: err=%v res=%+v out=%q", jerr, skipRes, out)
	}

	// 2. Add a queued proposal for this repo and project into DREAM.md.
	if err := os.WriteFile(filepath.Join(root, "TODO.md"), []byte("# TODO\n\n## Now\n\n- [ ] Active task\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	propID, err := recordCmd(t, "Target: project   Kind: rule   File: AGENTS.md\n\n    Verify before commit.\n",
		"record", "add", "proposal", "--global", "--project", root, "--title", "Dream, project — run go vet first", "--home", home)
	if err != nil {
		t.Fatalf("add proposal: %q %v", propID, err)
	}
	propID = strings.TrimSpace(propID)

	out, err = recordCmd(t, "", "record", "sync-todo", "--home", home)
	if err != nil || out != "sync-todo: 1 open proposals (DREAM.md updated)\n" {
		t.Fatalf("sync-todo add: out=%q err=%v", out, err)
	}
	dreamBytes, err := os.ReadFile(filepath.Join(root, "DREAM.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dreamBytes), "[project/rule] run go vet first (`"+propID+"`)") {
		t.Fatalf("unexpected DREAM.md:\n%s", string(dreamBytes))
	}
	todoBytes, err := os.ReadFile(filepath.Join(root, "TODO.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(todoBytes), "- [ ] Active task") || strings.Contains(string(todoBytes), propID) {
		t.Fatalf("unexpected TODO.md:\n%s", string(todoBytes))
	}

	// 3. Repeat sync-todo reports unchanged (text and --json).
	out, err = recordCmd(t, "", "record", "sync-todo", "--home", home)
	if err != nil || out != "sync-todo: 1 open proposals (DREAM.md unchanged)\n" {
		t.Fatalf("sync-todo repeat: out=%q err=%v", out, err)
	}
	out, err = recordCmd(t, "", "record", "sync-todo", "--json", "--home", home)
	if err != nil {
		t.Fatalf("sync-todo repeat --json: %q %v", out, err)
	}
	var jsonRes brain.TodoSyncResult
	if jerr := json.Unmarshal([]byte(out), &jsonRes); jerr != nil || jsonRes.DreamChanged || jsonRes.TodoChanged || jsonRes.ProposalCount != 1 {
		t.Fatalf("sync-todo --json repeat decode: err=%v res=%+v out=%q", jerr, jsonRes, out)
	}

	// 4. Reject proposal via CLI record edit: updates DREAM.md and writes [proposal] to brain.db activity_log without creating LOG.md or auto-committing.
	if out, err := recordCmd(t, "", "record", "edit", propID, "--status", "rejected", "--global", "--home", home); err != nil {
		t.Fatalf("reject proposal: %q %v", out, err)
	}
	dreamAfterEdit, _ := os.ReadFile(filepath.Join(root, "DREAM.md"))
	if strings.Contains(string(dreamAfterEdit), propID) {
		t.Fatalf("rejected proposal remained in DREAM.md after record edit:\n%s", string(dreamAfterEdit))
	}
	if _, err := os.Lstat(filepath.Join(root, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LOG.md unexpectedly created after proposal closure edit: %v", err)
	}
	logRows, err := brain.ListActivityLog(brain.Options{Home: home, Dir: root}, brain.ActivityLogQuery{})
	if err != nil {
		t.Fatalf("ListActivityLog after proposal closure edit: %v", err)
	}
	if len(logRows) != 1 || logRows[0].Tag != "proposal" || logRows[0].RefID != propID || !strings.Contains(logRows[0].Summary, "rejected: run go vet first") {
		t.Fatalf("unexpected activity_log after proposal closure edit: %+v", logRows)
	}
	if cntOut, cntErr := exec.Command("git", "-C", root, "rev-list", "--all", "--count").CombinedOutput(); cntErr != nil || strings.TrimSpace(string(cntOut)) != "0" {
		t.Fatalf("record edit unexpectedly committed: out=%q err=%v", string(cntOut), cntErr)
	}
	out, err = recordCmd(t, "", "record", "sync-todo", "--home", home)
	if err != nil || out != "sync-todo: 0 open proposals (DREAM.md unchanged)\n" {
		t.Fatalf("sync-todo after edit: out=%q err=%v", out, err)
	}

	// 4a. Reopen rejected proposal via record edit: restores DREAM.md without writing a new activity_log entry or LOG.md.
	if out, err := recordCmd(t, "", "record", "edit", propID, "--status", "queued", "--global", "--home", home); err != nil {
		t.Fatalf("reopen proposal: %q %v", out, err)
	}
	dreamReopened, _ := os.ReadFile(filepath.Join(root, "DREAM.md"))
	if !strings.Contains(string(dreamReopened), propID) {
		t.Fatalf("reopened proposal missing from DREAM.md:\n%s", string(dreamReopened))
	}
	if _, err := os.Lstat(filepath.Join(root, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LOG.md unexpectedly created on reopen: %v", err)
	}
	logReopened, err := brain.ListActivityLog(brain.Options{Home: home, Dir: root}, brain.ActivityLogQuery{})
	if err != nil || len(logReopened) != 1 {
		t.Fatalf("reopen wrote unexpected activity_log entry: rows=%+v err=%v", logReopened, err)
	}
	if out, err := recordCmd(t, "", "record", "edit", propID, "--status", "rejected", "--global", "--home", home); err != nil {
		t.Fatalf("re-reject proposal: %q %v", out, err)
	}

	// 4b. Direct brain.Edit closure clears DREAM.md on subsequent sync-todo (DREAM.md updated).
	prop2ID, err := recordCmd(t, "Target: project   Kind: rule   File: AGENTS.md\n\n    Second rule.\n",
		"record", "add", "proposal", "--global", "--project", root, "--title", "Dream, project — second rule", "--home", home)
	if err != nil {
		t.Fatalf("add prop2: %q %v", prop2ID, err)
	}
	prop2ID = strings.TrimSpace(prop2ID)
	if _, err := recordCmd(t, "", "record", "sync-todo", "--home", home); err != nil {
		t.Fatalf("sync-todo prop2: %v", err)
	}
	rejected := "rejected"
	if err := brain.Edit(brain.Options{Home: home, Global: true}, brain.EditInput{ID: prop2ID, Status: &rejected}); err != nil {
		t.Fatalf("direct brain.Edit: %v", err)
	}
	out, err = recordCmd(t, "", "record", "sync-todo", "--home", home)
	if err != nil || out != "sync-todo: 0 open proposals (DREAM.md updated)\n" {
		t.Fatalf("sync-todo after direct brain.Edit reject: out=%q err=%v", out, err)
	}
	dreamAfter, _ := os.ReadFile(filepath.Join(root, "DREAM.md"))
	if strings.Contains(string(dreamAfter), prop2ID) {
		t.Fatalf("rejected proposal remained in DREAM.md:\n%s", string(dreamAfter))
	}

	// 5. --global and extra args are usage errors (exit 2).
	if out, err := recordCmd(t, "", "record", "sync-todo", "--global", "--home", home); exitOf(err) != 2 || !strings.Contains(out, "--global") {
		t.Errorf("sync-todo --global: exit %d (%v) out=%q, want 2", exitOf(err), err, out)
	}
	if out, err := recordCmd(t, "", "record", "sync-todo", "extra", "--home", home); exitOf(err) != 2 {
		t.Errorf("sync-todo extra arg: exit %d (%v) out=%q, want 2", exitOf(err), err, out)
	}

	// 6. Real-home guard refuses dev build without --home (exit 2, BUG-507).
	guardHome(t, "")
	if out, err := guardFor(t, "record", "sync-todo"); !isGuardRefusal(err, out) {
		t.Errorf("sync-todo without --home: exit %d (%v) out=%q, want BUG-507 refusal", exitOf(err), err, out)
	}
	if out, err := recordCmd(t, "", "record", "sync-todo"); !isGuardRefusal(err, out) {
		t.Errorf("run(record sync-todo) without --home: exit %d (%v) out=%q, want BUG-507 refusal", exitOf(err), err, out)
	}
	if entries, _ := os.ReadDir(decoy); len(entries) != 0 {
		t.Errorf("real home decoy was touched: %v", entries)
	}
}

func TestRecordEditGlobalProposalSyncsTargetRepoFromOtherCheckout(t *testing.T) {
	home := t.TempDir()
	decoy := t.TempDir()
	t.Setenv("HOME", decoy)

	repoTarget := recordRepo(t)
	if err := os.WriteFile(filepath.Join(repoTarget, "TODO.md"), []byte("# TODO\n\n## Now\n\n- [ ] Active\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	propID, err := recordCmd(t, "Target: project   Kind: rule   File: AGENTS.md\n\n    Sync target repo from elsewhere.\n",
		"record", "add", "proposal", "--global", "--project", repoTarget, "--title", "Dream, project — sync target repo", "--home", home)
	if err != nil {
		t.Fatalf("add proposal: %q %v", propID, err)
	}
	propID = strings.TrimSpace(propID)
	if out, err := recordCmd(t, "", "record", "sync-todo", "--dir", repoTarget, "--home", home); err != nil || !strings.Contains(out, "DREAM.md updated") {
		t.Fatalf("initial sync-todo: out=%q err=%v", out, err)
	}

	// Switch working directory to an unrelated git checkout and close the global project proposal.
	repoOther := recordRepo(t)
	if out, err := recordCmd(t, "", "record", "edit", propID, "--status", "rejected", "--global", "--home", home); err != nil {
		t.Fatalf("edit --global from other repo: %q %v", out, err)
	}

	dreamBytes, err := os.ReadFile(filepath.Join(repoTarget, "DREAM.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dreamBytes), propID) {
		t.Fatalf("rejected proposal %s remained in target DREAM.md:\n%s", propID, string(dreamBytes))
	}
	if _, err := os.Lstat(filepath.Join(repoTarget, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target repo unexpectedly gained LOG.md: %v", err)
	}
	targetLogs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repoTarget}, brain.ActivityLogQuery{})
	if err != nil {
		t.Fatalf("ListActivityLog target repo: %v", err)
	}
	if len(targetLogs) != 1 || targetLogs[0].Tag != "proposal" || targetLogs[0].RefID != propID {
		t.Fatalf("target activity_log missing [proposal] entry for %s: %+v", propID, targetLogs)
	}
	if _, err := os.Lstat(filepath.Join(repoOther, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unrelated cwd repo gained LOG.md: %v", err)
	}
	if otherLogs, err := brain.ListActivityLog(brain.Options{Home: home, Dir: repoOther}, brain.ActivityLogQuery{}); err != nil || len(otherLogs) != 0 {
		t.Errorf("unrelated cwd repo gained activity_log rows: rows=%+v err=%v", otherLogs, err)
	}
}

func TestRecordEditProposalPreflightsBeforeBrainEditAndPropagatesSyncErrors(t *testing.T) {
	home := t.TempDir()
	decoy := t.TempDir()
	t.Setenv("HOME", decoy)

	repoTarget := recordRepo(t)
	if err := os.WriteFile(filepath.Join(repoTarget, "TODO.md"), []byte("# TODO\n\n## Now\n\n- [ ] Active\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	propID, err := recordCmd(t, "Target: project   Kind: rule   File: AGENTS.md\n\n    Preflight edit check.\n",
		"record", "add", "proposal", "--global", "--project", repoTarget, "--title", "Dream, project — preflight edit", "--home", home)
	if err != nil {
		t.Fatalf("add proposal: %q %v", propID, err)
	}
	propID = strings.TrimSpace(propID)

	// 1. Symlinked DREAM.md must refuse BEFORE brain.Edit mutates proposal status.
	outside := filepath.Join(t.TempDir(), "outside-dream.md")
	if err := os.WriteFile(outside, []byte("untouched\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repoTarget, "DREAM.md")); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "record", "edit", propID, "--status", "rejected", "--global", "--home", home); err == nil {
		t.Fatalf("expected symlink DREAM.md refusal, got out=%q", out)
	}
	recs, _, gerr := brain.Get(brain.Options{Home: home, Global: true}, []string{propID})
	if gerr != nil || len(recs) != 1 || recs[0].Status != "queued" {
		t.Fatalf("proposal status mutated despite preflight refusal: recs=%+v err=%v", recs, gerr)
	}
	if got, _ := os.ReadFile(outside); string(got) != "untouched\n" {
		t.Fatalf("symlink target modified: %q", string(got))
	}
	if logs, lerr := brain.ListActivityLog(brain.Options{Home: home, Dir: repoTarget}, brain.ActivityLogQuery{}); lerr != nil || len(logs) != 0 {
		t.Fatalf("activity_log mutated despite preflight refusal: logs=%+v err=%v", logs, lerr)
	}

	// 2. Unmatched TODO.md markers must also refuse BEFORE brain.Edit mutates proposal status.
	if err := os.Remove(filepath.Join(repoTarget, "DREAM.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoTarget, "TODO.md"), []byte("# TODO\n\n<!-- fyr:auto-proposals:start -->\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := recordCmd(t, "", "record", "edit", propID, "--status", "rejected", "--global", "--home", home); err == nil {
		t.Fatalf("expected unmatched markers refusal, got out=%q", out)
	}
	recs, _, gerr = brain.Get(brain.Options{Home: home, Global: true}, []string{propID})
	if gerr != nil || len(recs) != 1 || recs[0].Status != "queued" {
		t.Fatalf("proposal status mutated despite bad markers: recs=%+v err=%v", recs, gerr)
	}

	// 3. cliTodoSyncAfterProposalEdit must propagate brain.Get error rather than swallowing it.
	rejected := "rejected"
	if err := cliTodoSyncAfterProposalEdit(brain.Options{Home: home, Global: true}, "PROPOSAL-2026-11-30-9999-missing", &rejected); err == nil {
		t.Fatal("cliTodoSyncAfterProposalEdit swallowed missing-record error and returned nil")
	}
}

func TestRecordGetTocAndSection(t *testing.T) {
	t.Parallel()
	root := recordRepoDir(t)
	home := t.TempDir()

	specBody := strings.Join([]string{
		"# Delivery Spec",
		"",
		"Intro line.",
		"",
		"## Overview",
		"Overview body line.",
		"```bash",
		"# Fenced comment is not a heading",
		"## Also fenced",
		"```",
		"",
		"## The model",
		"Model paragraph.",
		"",
		"### Sub model",
		"Sub model detail.",
		"",
		"## Where things stand",
		"Current release notes.",
	}, "\n")
	if out, err := recordCmd(t, specBody+"\n", "record", "add", "spec", "--id", "SPEC-demo-delivery", "--title", "Delivery spec", "-C", root, "--home", home); err != nil || out != "SPEC-demo-delivery\n" {
		t.Fatalf("add spec: %q %v", out, err)
	}
	if out, err := recordCmd(t, "Plain text line 1.\nPlain text line 2.\n", "record", "add", "bug", "--title", "Plain bug", "-C", root, "--home", home); err != nil || out != "BUG-001\n" {
		t.Fatalf("add bug: %q %v", out, err)
	}

	// 1. --toc prints Markdown heading line ranges and byte sizes, ignoring fenced comments.
	tocOut, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--toc", "-C", root, "--home", home)
	if err != nil {
		t.Fatalf("record get --toc: %v\n%s", err, tocOut)
	}
	for _, want := range []string{"SPEC-demo-delivery", "# Delivery Spec", "## Overview", "## The model", "### Sub model", "## Where things stand", "L", " B)"} {
		if !strings.Contains(tocOut, want) {
			t.Errorf("--toc missing %q:\n%s", want, tocOut)
		}
	}
	if strings.Contains(tocOut, "Fenced comment") || strings.Contains(tocOut, "Also fenced") {
		t.Errorf("--toc included fenced code comment as heading:\n%s", tocOut)
	}

	// 2. --toc on plain body without headings succeeds cleanly.
	plainToc, err := recordCmd(t, "", "record", "get", "BUG-001", "--toc", "-C", root, "--home", home)
	if err != nil || !strings.Contains(plainToc, "BUG-001") || !strings.Contains(plainToc, "no markdown headings") {
		t.Fatalf("plain --toc: %v\n%s", err, plainToc)
	}

	// 3. --section matches case-insensitively and returns only matching section (with subsections).
	secOut, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "the model", "-C", root, "--home", home)
	if err != nil {
		t.Fatalf("record get --section: %v\n%s", err, secOut)
	}
	for _, want := range []string{"SPEC-demo-delivery", "## The model", "Model paragraph.", "### Sub model", "Sub model detail."} {
		if !strings.Contains(secOut, want) {
			t.Errorf("--section 'the model' missing %q:\n%s", want, secOut)
		}
	}
	for _, forbid := range []string{"Overview body line.", "Current release notes."} {
		if strings.Contains(secOut, forbid) {
			t.Errorf("--section 'the model' leaked unrelated section %q:\n%s", forbid, secOut)
		}
	}

	// 4. --section targeting a subsection returns only that subsection.
	subOut, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "SUB MODEL", "-C", root, "--home", home)
	if err != nil || !strings.Contains(subOut, "### Sub model") || strings.Contains(subOut, "Model paragraph.") {
		t.Fatalf("--section 'SUB MODEL': %v\n%s", err, subOut)
	}

	// 5. --toc --json and --section --json emit valid JSON.
	tocJSON, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--toc", "--json", "-C", root, "--home", home)
	if err != nil {
		t.Fatalf("--toc --json: %v\n%s", err, tocJSON)
	}
	var tocRows []map[string]any
	if err := json.Unmarshal([]byte(tocJSON), &tocRows); err != nil || len(tocRows) != 1 {
		t.Fatalf("--toc --json invalid: %v\n%s", err, tocJSON)
	}
	if secs, ok := tocRows[0]["sections"].([]any); !ok || len(secs) != 5 {
		t.Errorf("--toc --json sections = %v, want 5", tocRows[0]["sections"])
	}

	secJSON, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "Where things stand", "--json", "-C", root, "--home", home)
	if err != nil {
		t.Fatalf("--section --json: %v\n%s", err, secJSON)
	}
	var recRows []brain.RecordJSON
	if err := json.Unmarshal([]byte(secJSON), &recRows); err != nil || len(recRows) != 1 || !strings.Contains(recRows[0].Body, "Current release notes.") || strings.Contains(recRows[0].Body, "Model paragraph.") {
		t.Fatalf("--section --json unexpected: %v %+v", err, recRows)
	}

	// 6. --section --out writes only the extracted section to scratch.
	outRel := ".agents/scratch/section-model.md"
	if out, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "The model", "--out", outRel, "-C", root, "--home", home); err != nil || out != "" {
		t.Fatalf("--section --out: %v %q", err, out)
	}
	written, err := os.ReadFile(filepath.Join(root, outRel))
	if err != nil || !strings.Contains(string(written), "## The model") || strings.Contains(string(written), "Current release notes.") {
		t.Fatalf("--section --out file = %q (%v)", string(written), err)
	}

	// 7. Miss on --section exits 1 and prints the TOC.
	missOut, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "Nonexistent Heading", "-C", root, "--home", home)
	if exitOf(err) != 1 {
		t.Fatalf("--section miss: exit %d (%v), want 1\n%s", exitOf(err), err, missOut)
	}
	for _, want := range []string{"## Overview", "## The model", "## Where things stand", "not found"} {
		if !strings.Contains(missOut, want) {
			t.Errorf("--section miss output lacks %q:\n%s", want, missOut)
		}
	}

	// 8. Fenced heading must miss (exit 1) and never match.
	if fenceOut, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "Fenced comment is not a heading", "-C", root, "--home", home); exitOf(err) != 1 {
		t.Fatalf("--section fenced heading: exit %d (%v), want 1\n%s", exitOf(err), err, fenceOut)
	}

	// 9. --section miss with --out must NOT create the output file.
	missFile := ".agents/scratch/section-miss.md"
	if _, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "Missing", "--out", missFile, "-C", root, "--home", home); exitOf(err) != 1 {
		t.Fatalf("--section miss --out: exit %d, want 1", exitOf(err))
	}
	if _, err := os.Stat(filepath.Join(root, missFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--section miss --out created file %s", missFile)
	}

	// 10. Mutual exclusion (--toc + --section) and empty --section exit 2.
	if out, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--toc", "--section", "Overview", "-C", root, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "--toc") || !strings.Contains(out, "--section") {
		t.Errorf("--toc --section: exit %d (%v) out=%q, want 2", exitOf(err), err, out)
	}
	if out, err := recordCmd(t, "", "record", "get", "SPEC-demo-delivery", "--section", "   ", "-C", root, "--home", home); exitOf(err) != 2 {
		t.Errorf("--section blank: exit %d (%v) out=%q, want 2", exitOf(err), err, out)
	}
	if out, err := recordCmd(t, "", "record", "list", "--toc", "-C", root, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "--toc") {
		t.Errorf("record list --toc: exit %d (%v) out=%q, want 2", exitOf(err), err, out)
	}
	if out, err := recordCmd(t, "", "record", "list", "--section", "Overview", "-C", root, "--home", home); exitOf(err) != 2 || !strings.Contains(out, "--section") {
		t.Errorf("record list --section: exit %d (%v) out=%q, want 2", exitOf(err), err, out)
	}

	// 11. Printable sanitization applies to --toc and --section output.
	if out, err := recordCmd(t, "## Evil\u202eHead\nline \u009b2J body\n", "record", "add", "spec", "--id", "SPEC-ctrl-check", "--title", "ctrl", "-C", root, "--home", home); err != nil || out != "SPEC-ctrl-check\n" {
		t.Fatalf("add ctrl spec: %q %v", out, err)
	}
	ctrlToc, err := recordCmd(t, "", "record", "get", "SPEC-ctrl-check", "--toc", "-C", root, "--home", home)
	if err != nil || strings.ContainsAny(ctrlToc, "\u202e\u009b") {
		t.Errorf("--toc leaked control chars: err=%v out=%q", err, ctrlToc)
	}
	ctrlSec, err := recordCmd(t, "", "record", "get", "SPEC-ctrl-check", "--section", "Evil", "-C", root, "--home", home)
	if err != nil || strings.ContainsAny(ctrlSec, "\u202e\u009b") {
		t.Errorf("--section leaked control chars: err=%v out=%q", err, ctrlSec)
	}
}

func TestRecordLogCLI(t *testing.T) {
	root := recordRepo(t)
	home := t.TempDir()

	// 1. Empty read (text + JSON) exits 0 without creating brain.db.
	out, err := recordCmd(t, "", "record", "log", "--home", home)
	if err != nil || out != "" {
		t.Fatalf("empty log text: out=%q err=%v", out, err)
	}
	out, err = recordCmd(t, "", "record", "log", "--json", "--home", home)
	if err != nil || out != "[]\n" {
		t.Fatalf("empty log json: out=%q err=%v, want []\\n", out, err)
	}
	if _, err := os.Stat(brain.Path(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only record log created brain.db: %v", err)
	}

	// 2. Write (--add) text, trimmed ref_id, JSON inserted:true, duplicate idempotency inserted:false.
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "note", "--id", "  NOTE-1  ", "--summary", "Shipped phase 3A", "--home", home)
	if err != nil || out != "NOTE-1\n" {
		t.Fatalf("log --add text: out=%q err=%v", out, err)
	}
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "session", "--id", "HANDOFF-1", "--summary", "Closed wave 3", "--json", "--home", home)
	if err != nil {
		t.Fatalf("log --add json: out=%q err=%v", out, err)
	}
	var addRes struct {
		Inserted bool   `json:"inserted"`
		RefID    string `json:"ref_id"`
	}
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || !addRes.Inserted || addRes.RefID != "HANDOFF-1" {
		t.Fatalf("log --add json payload = %q (%+v, %v)", out, addRes, err)
	}
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "session", "--id", "HANDOFF-1", "--summary", "Duplicate ignored", "--json", "--home", home)
	if err != nil {
		t.Fatalf("log --add duplicate json: out=%q err=%v", out, err)
	}
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || addRes.Inserted || addRes.RefID != "HANDOFF-1" {
		t.Fatalf("log --add duplicate payload = %q (%+v, %v)", out, addRes, err)
	}

	// Redactable summary warns accurately on stderr without corrupting stdout JSON;
	// duplicate --add (inserted:false) emits no false storage warning.
	var errBuf bytes.Buffer
	origErr := stderr
	stderr = &errBuf
	ghTok := strings.Join([]string{"gh", "p_", strings.Repeat("A1b2C3d4E5", 4)[:36]}, "")
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "bug", "--id", "BUG-9", "--summary", "Saw "+ghTok, "--json", "--home", home)
	stderr = origErr
	if err != nil {
		t.Fatalf("log --add redactable: out=%q err=%v", out, err)
	}
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || !addRes.Inserted || addRes.RefID != "BUG-9" {
		t.Fatalf("log --add redactable stdout corrupted: %q (%v)", out, err)
	}
	warnText := errBuf.String()
	for _, want := range []string{"warning:", "--summary", "redacted before storage"} {
		if !strings.Contains(warnText, want) {
			t.Errorf("redactable --summary stderr missing %q: %q", want, warnText)
		}
	}
	for _, forbid := range []string{"the title", "stored as written"} {
		if strings.Contains(warnText, forbid) {
			t.Errorf("redactable --summary stderr had stale phrasing %q: %q", forbid, warnText)
		}
	}
	errBuf.Reset()
	stderr = &errBuf
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "bug", "--id", "BUG-9", "--summary", "Saw "+ghTok, "--json", "--home", home)
	stderr = origErr
	if err != nil {
		t.Fatalf("log --add duplicate redactable: out=%q err=%v", out, err)
	}
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || addRes.Inserted {
		t.Fatalf("log --add duplicate redactable payload = %q (%+v, %v)", out, addRes, err)
	}
	if errBuf.Len() != 0 {
		t.Errorf("duplicate --add (inserted:false) emitted unexpected warning: %q", errBuf.String())
	}

	// 3. Read text format and JSON array, plus --tag, --since, --limit filtering.
	if ok, err := brain.AppendActivityLog(brain.Options{Home: home, Dir: root}, trail.LogEntry{
		Date: "2026-01-10", Time: "09:15", Tag: "release", Summary: "Cut v1.0", ID: "REL-1",
	}); err != nil || !ok {
		t.Fatalf("seed older activity row: ok=%v err=%v", ok, err)
	}
	textOut, err := recordCmd(t, "", "record", "log", "--home", home)
	if err != nil {
		t.Fatalf("log read text: %v\n%s", err, textOut)
	}
	if !strings.Contains(textOut, "2026-01-10 09:15 · [release] Cut v1.0 (REL-1)") {
		t.Errorf("log read text format mismatch:\n%s", textOut)
	}
	if !strings.Contains(textOut, " · [note] Shipped phase 3A (NOTE-1)") || strings.Contains(textOut, ghTok) {
		t.Errorf("log read text unexpected or leaked token:\n%s", textOut)
	}
	jsonOut, err := recordCmd(t, "", "record", "log", "--json", "--home", home)
	if err != nil {
		t.Fatalf("log read json: %v\n%s", err, jsonOut)
	}
	var rows []brain.ActivityLogEntry
	if err := json.Unmarshal([]byte(jsonOut), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("log read json rows = %d (%v):\n%s", len(rows), err, jsonOut)
	}
	tagOut, err := recordCmd(t, "", "record", "log", "--tag", "release", "--json", "--home", home)
	if err != nil {
		t.Fatalf("log --tag: %v", err)
	}
	if err := json.Unmarshal([]byte(tagOut), &rows); err != nil || len(rows) != 1 || rows[0].RefID != "REL-1" {
		t.Fatalf("log --tag release = %+v (%v)", rows, err)
	}
	sinceOut, err := recordCmd(t, "", "record", "log", "--since", "2026-02-01", "--json", "--home", home)
	if err != nil {
		t.Fatalf("log --since: %v", err)
	}
	if err := json.Unmarshal([]byte(sinceOut), &rows); err != nil || len(rows) != 3 {
		t.Fatalf("log --since 2026-02-01 = %d (%+v, %v)", len(rows), rows, err)
	}
	limOut, err := recordCmd(t, "", "record", "log", "--limit", "2", "--json", "--home", home)
	if err != nil {
		t.Fatalf("log --limit 2: %v", err)
	}
	if err := json.Unmarshal([]byte(limOut), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("log --limit 2 = %d (%v)", len(rows), err)
	}
	for _, tc := range []struct {
		bound string
		want  int
	}{{"1", 1}, {"500", 4}} {
		bOut, bErr := recordCmd(t, "", "record", "log", "--limit", tc.bound, "--json", "--home", home)
		if bErr != nil {
			t.Fatalf("log --limit %s: %v (out=%q)", tc.bound, bErr, bOut)
		}
		if err := json.Unmarshal([]byte(bOut), &rows); err != nil || len(rows) != tc.want {
			t.Fatalf("log --limit %s rows = %d, want %d (%v)", tc.bound, len(rows), tc.want, err)
		}
	}

	// 3b. Output ref_id normalization parity (UUID elision, control chars, redactable --id).
	normHome := t.TempDir()
	uuid1 := "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	uuid2 := "11111111-2222-3333-4444-555555555555"
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "note", "--id", "REF-"+uuid1, "--summary", "uuid text", "--home", normHome)
	if err != nil || out != "REF-f47ac10b…\n" {
		t.Fatalf("log --add uuid text: out=%q err=%v, want %q", out, err, "REF-f47ac10b…\n")
	}
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "note", "--id", "REF-"+uuid2, "--summary", "uuid json", "--json", "--home", normHome)
	if err != nil {
		t.Fatalf("log --add uuid json: out=%q err=%v", out, err)
	}
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || !addRes.Inserted || addRes.RefID != "REF-11111111…" {
		t.Fatalf("log --add uuid json = %q (%+v, %v), want REF-11111111…", out, addRes, err)
	}
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "note", "--id", "A\x00B", "--summary", "hi\x1b[31mred\x07end", "--home", normHome)
	if err != nil || out != "A B\n" {
		t.Fatalf("log --add ctrl id: out=%q err=%v, want %q", out, err, "A B\n")
	}
	errBuf.Reset()
	stderr = &errBuf
	out, err = recordCmd(t, "", "record", "log", "--add", "--tag", "bug", "--id", "ID-"+ghTok, "--summary", "clean summary", "--json", "--home", normHome)
	stderr = origErr
	if err != nil {
		t.Fatalf("log --add redactable id: out=%q err=%v", out, err)
	}
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || !addRes.Inserted || addRes.RefID != "[redacted by fyr]" {
		t.Fatalf("log --add redactable id json = %q (%+v, %v)", out, addRes, err)
	}
	idWarn := errBuf.String()
	for _, want := range []string{"warning:", "--id", "redacted before storage"} {
		if !strings.Contains(idWarn, want) {
			t.Errorf("redactable --id stderr missing %q: %q", want, idWarn)
		}
	}
	for _, forbid := range []string{"the title", "stored as written"} {
		if strings.Contains(idWarn, forbid) {
			t.Errorf("redactable --id stderr had stale phrasing %q: %q", forbid, idWarn)
		}
	}
	normJSON, err := recordCmd(t, "", "record", "log", "--json", "--home", normHome)
	if err != nil {
		t.Fatalf("log read normHome: %v", err)
	}
	if err := json.Unmarshal([]byte(normJSON), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("normHome rows = %d (%v):\n%s", len(rows), err, normJSON)
	}
	byID := map[string]brain.ActivityLogEntry{}
	for _, r := range rows {
		byID[r.RefID] = r
	}
	for _, wantID := range []string{"REF-f47ac10b…", "REF-11111111…", "A B", "[redacted by fyr]"} {
		if _, ok := byID[wantID]; !ok {
			t.Errorf("stored activity_log missing normalized ref_id %q; got %+v", wantID, rows)
		}
	}
	if ctrlRow, ok := byID["A B"]; !ok || strings.ContainsAny(ctrlRow.Summary, "\x00\x07\x1b") {
		t.Errorf("ctrl summary not sanitized: %+v", ctrlRow)
	}

	// 4. Exit-2 usage errors.
	badCases := [][]string{
		{"record", "log", "--global", "--home", home},
		{"record", "log", "extra", "--home", home},
		{"record", "log", "--id", "X", "--home", home},
		{"record", "log", "--summary", "X", "--home", home},
		{"record", "log", "--add", "--tag", "note", "--id", "A", "--summary", "S", "--limit", "1", "--home", home},
		{"record", "log", "--add", "--tag", "note", "--id", "A", "--summary", "S", "--since", "2026-01-01", "--home", home},
		{"record", "log", "--add", "--id", "A", "--summary", "S", "--home", home},
		{"record", "log", "--add", "--tag", "note", "--summary", "S", "--home", home},
		{"record", "log", "--add", "--tag", "note", "--id", "A", "--home", home},
		{"record", "log", "--tag", "bogus", "--home", home},
		{"record", "log", "--add", "--tag", "bogus", "--id", "A", "--summary", "S", "--home", home},
		{"record", "log", "--since", "2026-99-99", "--home", home},
		{"record", "log", "--limit", "-1", "--home", home},
		{"record", "log", "--limit", "0", "--home", home},
		{"record", "log", "--limit", "501", "--home", home},
		{"record", "log", "--add", "--tag", "note", "--id", strings.Repeat("x", brain.MaxActivityRefIDRunes+1), "--summary", "S", "--home", home},
	}
	for _, args := range badCases {
		if out, err := recordCmd(t, "", args...); exitOf(err) != 2 {
			t.Errorf("%v: exit=%d (%v) out=%q, want 2", args, exitOf(err), err, out)
		}
	}
	if out, err := recordCmd(t, "", "record", "log", "--since", ghTok, "--home", home); exitOf(err) != 2 || strings.Contains(out, ghTok) {
		t.Errorf("record log --since <secret>: exit=%d out=%q, want exit 2 without echoing secret", exitOf(err), out)
	}

	// 5. writesState metadata predicate and ADR-505 real-home guard.
	checkWritesState := func(args []string, want bool) {
		t.Helper()
		var buf bytes.Buffer
		v := allVerbs()["record"]
		c := newCtx("record", v, &buf)
		if stop, err := c.parse(v, args); stop {
			t.Fatalf("parse %v stopped: %v %q", args, err, buf.String())
		}
		if got := c.writesState(); got != want {
			t.Errorf("record %v writesState() = %v, want %v", args, got, want)
		}
	}
	checkWritesState([]string{"log"}, false)
	checkWritesState([]string{"log", "--limit", "10", "--json"}, false)
	checkWritesState([]string{"log", "--add", "--tag", "note", "--id", "N1", "--summary", "ok"}, true)

	gh := guardHome(t, "")
	for _, args := range [][]string{
		{"record", "log"},
		{"record", "log", "--add", "--tag", "note", "--id", "N1", "--summary", "ok"},
	} {
		if out, err := guardFor(t, args...); !isGuardRefusal(err, out) {
			t.Errorf("dev guardFor %v: err=%v out=%q, want BUG-507 refusal", args, err, out)
		}
		withHome := append(append([]string{}, args...), "--home", gh)
		if out, err := guardFor(t, withHome...); err != nil {
			t.Errorf("explicit --home guardFor %v: err=%v out=%q", withHome, err, out)
		}
	}
	guardHome(t, "installed")
	for _, args := range [][]string{
		{"record", "log"},
		{"record", "log", "--add", "--tag", "note", "--id", "N1", "--summary", "ok"},
	} {
		if out, err := guardFor(t, args...); err != nil {
			t.Errorf("installed guardFor %v: err=%v out=%q", args, err, out)
		}
	}
}

func TestCliTodoSyncProposalBelongsToRepoRejectsGlobalSymlink(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"remote", "add", "origin", "https://example.invalid/org/repo.git"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	repoID := brain.ResolveRepoID(repoDir)
	if repoID == "" {
		t.Fatalf("ResolveRepoID(%q) empty", repoDir)
	}

	cwdDir := filepath.Join(tmp, "cwd")
	if err := os.MkdirAll(cwdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(repoDir, filepath.Join(cwdDir, search.GlobalWorkspace)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(repoDir, filepath.Join(cwdDir, "rel-repo")); err != nil {
		t.Fatal(err)
	}
	absLink := filepath.Join(tmp, "abs-link")
	if err := os.Symlink(repoDir, absLink); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwdDir)

	cases := []struct {
		name string
		rec  brain.Record
		want bool
	}{
		{name: "empty", rec: brain.Record{Project: "", RepoID: repoID}, want: false},
		{name: "whitespace", rec: brain.Record{Project: "   ", RepoID: repoID}, want: false},
		{name: "global-symlink-in-cwd", rec: brain.Record{Project: search.GlobalWorkspace, RepoID: repoID}, want: false},
		{name: "padded-global-symlink", rec: brain.Record{Project: "  " + search.GlobalWorkspace + "  ", RepoID: repoID}, want: false},
		{name: "relative-symlink", rec: brain.Record{Project: "rel-repo", RepoID: repoID}, want: false},
		{name: "dot-relative-symlink", rec: brain.Record{Project: "./rel-repo", RepoID: repoID}, want: false},
		{name: "root-slash", rec: brain.Record{Project: "/", RepoID: repoID}, want: false},
		{name: "multi-root-slash", rec: brain.Record{Project: "///", RepoID: repoID}, want: false},
		{name: "abs-exact", rec: brain.Record{Project: repoDir}, want: true},
		{name: "abs-padded", rec: brain.Record{Project: "  " + repoDir + "  "}, want: true},
		{name: "abs-symlink-to-repo", rec: brain.Record{Project: absLink}, want: true},
		{name: "harness-proposal-non-harness-repo", rec: brain.Record{Title: "Dream, harness — rule", Project: search.GlobalWorkspace}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cliTodoSyncProposalBelongsToRepo(tc.rec, repoDir); got != tc.want {
				t.Errorf("cliTodoSyncProposalBelongsToRepo(%+v, %q) = %v, want %v", tc.rec, repoDir, got, tc.want)
			}
		})
	}

	// Global target resolution must not resolve __global__ or relative symlinks in cwd either.
	nonGitDir := filepath.Join(tmp, "non-git")
	if err := os.MkdirAll(nonGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, proj := range []string{search.GlobalWorkspace, "rel-repo", "./rel-repo", "/"} {
		if got := cliTodoSyncResolveTarget(brain.Options{Dir: nonGitDir, Global: true}, brain.Record{Project: proj}); got != "" {
			t.Errorf("cliTodoSyncResolveTarget(proj=%q) = %q, want empty", proj, got)
		}
	}
}
