package brain

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

func parseTrail(data []byte) ([]Record, error) {
	return readRecords(bytes.NewReader(data))
}

// The export is byte-stable for the same rows whatever order they were
// written in, sorted by ID, ends in a newline, keeps the key order, and
// leaves memory out.
func TestExportByteStable(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	type rec struct{ kind, id, title, body string }
	rows := []rec{
		{"bug", "BUG-002", "two", "b2"},
		{"bug", "BUG-010", "ten", "b10 <html> & \"quotes\"\nline two"},
		{"adr", "ADR-001", "one", "a1"},
		{"spec", "SPEC-fyr-record", "the spec", "s"},
		{"learning", "LEARNING-2026-10-25-1430-x", "x", "l"},
	}
	write := func(order []int) string {
		dir := repo(t)
		o := opts(dir, home)
		for _, i := range order {
			r := rows[i]
			add(t, o, r.kind, r.title, r.body, "id", r.id)
		}
		add(t, o, "memory", "local only", "never exported")
		if _, err := os.Stat(trailFile(dir)); !os.IsNotExist(err) {
			t.Fatalf("add wrote trail.jsonl without Export")
		}
		if n, err := Export(o); err != nil || n != len(rows) {
			t.Fatalf("Export: n=%d, err=%v, want %d", n, err, len(rows))
		}
		return trailText(t, dir)
	}
	a := write([]int{0, 1, 2, 3, 4})
	b := write([]int{4, 3, 2, 1, 0})
	if a != b {
		t.Fatalf("the same rows exported differently:\n%s\n---\n%s", a, b)
	}
	if !strings.HasSuffix(a, "}\n") {
		t.Errorf("no final newline")
	}
	if strings.Contains(a, "never exported") || strings.Contains(a, `"memory"`) {
		t.Errorf("memory reached the export:\n%s", a)
	}
	lines := strings.Split(strings.TrimSuffix(a, "\n"), "\n")
	var ids []string
	for _, l := range lines {
		if !strings.HasPrefix(l, `{"date":"2026-10-25","id":"`) {
			t.Errorf("key order: %s", l)
		}
		for _, k := range []string{`"date"`, `"id"`, `"kind"`, `"status"`, `"title"`, `"updated"`, `"body"`} {
			if !strings.Contains(l, k+":") {
				t.Errorf("line lacks %s: %s", k, l)
			}
		}
		if strings.Index(l, `"updated"`) > strings.Index(l, `"body"`) || strings.Index(l, `"kind"`) > strings.Index(l, `"status"`) {
			t.Errorf("key order: %s", l)
		}
		i := strings.Index(l, `"id":"`) + 6
		ids = append(ids, l[i:i+strings.Index(l[i:], `"`)])
	}
	if !sort.SliceIsSorted(ids, func(i, j int) bool { return idLess(ids[i], ids[j]) }) {
		t.Errorf("not sorted: %v", ids)
	}
	if !strings.Contains(a, `<html> & \"quotes\"\nline two`) {
		t.Errorf("the body is not written as plain JSON (no HTML escaping): %s", a)
	}
}

// Sync (ADR-091): a file synced on demand replaces the project's exported rows
// and updates records_fts; memory stays.
func TestLoadReplacesRowsFromAChangedFile(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	o := opts(dir, home)
	add(t, o, "bug", "kept", "b")
	add(t, o, "bug", "dropped", "b")
	add(t, o, "memory", "local", "m")
	if _, err := Export(o); err != nil {
		t.Fatal(err)
	}
	s := trailText(t, dir)
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	edited := strings.Replace(lines[0], `"title":"kept"`, `"title":"kept, retitled by a pull"`, 1)
	extra := `{"date":"2026-10-24","id":"ADR-063","kind":"adr","status":"accepted","title":"the brain","updated":"2026-10-24T10:00:00Z","body":"decided"}`
	if err := os.WriteFile(trailFile(dir), []byte(edited+"\n"+extra+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(o); err != nil {
		t.Fatal(err)
	}
	list, err := List(o, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range list {
		got[r.ID] = r.Title
	}
	if got["BUG-001"] != "kept, retitled by a pull" || got["ADR-063"] != "the brain" {
		t.Errorf("the file did not win: %v", got)
	}
	if _, ok := got["BUG-002"]; ok {
		t.Errorf("a row the file no longer holds survived: %v", got)
	}
	if len(got) != 3 {
		t.Errorf("rows %v, want BUG-001, ADR-063 and the memory", got)
	}
	if hits, err := Search(o, []string{"decided"}, "", 10); err != nil || len(hits) != 1 || hits[0].ID != "ADR-063" {
		t.Errorf("FTS after Sync: %+v %v, want ADR-063", hits, err)
	}
	// The next write numbers from the synced rows; Export writes them out.
	if id := add(t, o, "bug", "after", "b"); id != "BUG-002" {
		t.Errorf("after sync: %s", id)
	}
	if _, err := Export(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(trailText(t, dir), "ADR-063") {
		t.Error("the export after a sync dropped a synced record")
	}
}

// A brain.db lost or moved to another machine: the project's records come back
// from trail.jsonl via Sync (R7, ADR-091).
func TestLostStoreRestoredFromTrail(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	o := opts(dir, home)
	add(t, o, "plan", "open plan", "- [ ] x")
	add(t, o, "bug", "a bug", "b")
	if _, err := Export(o); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{Path(home), Path(home) + "-wal", Path(home) + "-shm"} {
		os.Remove(p)
	}
	if _, err := Sync(o); err != nil {
		t.Fatal(err)
	}
	list, err := List(o, ListFilter{Open: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("restored %d open records, want 2: %+v", len(list), list)
	}
}

// A bad file is refused by Sync with its line number — a duplicate ID whose
// lines differ with both (a byte-identical pair is one record: BUG-197), a git
// conflict marker, a line that is not JSON — leaving existing records intact.
func TestLoadRefusals(t *testing.T) {
	t.Parallel()
	good := `{"date":"2026-10-24","id":"BUG-001","kind":"bug","status":"open","title":"t","updated":"2026-10-24T10:00:00Z","body":"b"}`
	other := `{"date":"2026-10-24","id":"BUG-002","kind":"bug","status":"open","title":"u","updated":"2026-10-24T10:00:00Z","body":"b"}`
	for name, tc := range map[string]struct {
		file string
		want []string
	}{
		"duplicate id":    {good + "\n" + other + "\n" + strings.Replace(good, `"title":"t"`, `"title":"v"`, 1) + "\n", []string{"line 3", "line 1", "BUG-001"}},
		"conflict marker": {good + "\n<<<<<<< HEAD\n" + other + "\n=======\n>>>>>>> theirs\n", []string{"line 2", "conflict"}},
		"bad json":        {good + "\n{\"id\": \n", []string{"line 2"}},
		"unknown key":     {strings.Replace(good, `"body"`, `"extra":1,"body"`, 1) + "\n", []string{"line 1"}},
		"missing key":     {strings.Replace(good, `,"updated":"2026-10-24T10:00:00Z"`, "", 1) + "\n", []string{"line 1", "updated"}},
		"memory exported": {strings.Replace(strings.Replace(good, `"bug"`, `"memory"`, 1), `BUG-001`, `MEMORY-2026-10-24-1000-x`, 1) + "\n", []string{"line 1"}},
		"bad status":      {strings.Replace(good, `"open"`, `"maybe"`, 1) + "\n", []string{"line 1", "maybe"}},
		"bad id":          {strings.Replace(good, `BUG-001`, `ADR-001`, 1) + "\n", []string{"line 1"}},
		// An impossible day sorts first in every search (SD39 of the 2026-10-27 audit).
		"impossible date": {strings.Replace(good, `"2026-10-24","id"`, `"9999-99-99","id"`, 1) + "\n", []string{"line 1", "9999-99-99"}},
		"no such day":     {strings.Replace(good, `"2026-10-24","id"`, `"2026-02-30","id"`, 1) + "\n", []string{"line 1", "2026-02-30"}},
		// The spec's RFC 3339 rule had no row (SD45 of the 2026-10-27 audit).
		"bad updated": {strings.Replace(good, `"2026-10-24T10:00:00Z"`, `"yesterday"`, 1) + "\n", []string{"line 1", "yesterday"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, home := repo(t), t.TempDir()
			o := opts(dir, home)
			os.MkdirAll(filepath.Join(dir, ".agents"), 0o755)
			if err := os.WriteFile(trailFile(dir), []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Sync(o)
			if !IsRefusal(err) {
				t.Fatalf("sync on a bad file: %v, want a refusal", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal %q lacks %q", err, w)
				}
			}
			if got, _ := os.ReadFile(trailFile(dir)); string(got) != tc.file {
				t.Errorf("a refused sync rewrote the file")
			}
			// Fixed by hand, it syncs.
			os.WriteFile(trailFile(dir), []byte(good+"\n"), 0o644)
			if _, err := Sync(o); err != nil {
				t.Fatalf("sync after fix: %v", err)
			}
			if list, err := List(o, ListFilter{}); err != nil || len(list) != 1 {
				t.Errorf("after the fix: %v %v", list, err)
			}
		})
	}
}

// A symlinked .agents or trail.jsonl is refused: the export never writes
// through a link a commit could carry. Each link is proven to exist first.
func TestSymlinkedExportPathRefused(t *testing.T) {
	t.Parallel()
	t.Run(".agents", func(t *testing.T) {
		dir, home := repo(t), t.TempDir()
		elsewhere := t.TempDir()
		if err := os.Symlink(elsewhere, filepath.Join(dir, ".agents")); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(filepath.Join(dir, ".agents")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the fixture's symlink is not there: %v", err)
		}
		_, err := Add(opts(dir, home), AddInput{Kind: "learning", Title: "t", Body: strings.NewReader("b")})
		if !IsRefusal(err) || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("add with a symlinked .agents: %v, want a refusal", err)
		}
		if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
			t.Errorf("wrote through the link: %v", entries)
		}
	})
	t.Run("trail.jsonl", func(t *testing.T) {
		dir, home := repo(t), t.TempDir()
		os.MkdirAll(filepath.Join(dir, ".agents"), 0o755)
		target := filepath.Join(t.TempDir(), "outside.jsonl")
		os.WriteFile(target, nil, 0o644)
		if err := os.Symlink(target, trailFile(dir)); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(trailFile(dir)); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the fixture's symlink is not there: %v", err)
		}
		_, err := Add(opts(dir, home), AddInput{Kind: "learning", Title: "t", Body: strings.NewReader("b")})
		if !IsRefusal(err) || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("add with a symlinked trail.jsonl: %v, want a refusal", err)
		}
		if b, _ := os.ReadFile(target); len(b) != 0 {
			t.Errorf("wrote through the link: %q", b)
		}
	})
}

// get's output goes through printable: a record cannot drive the terminal
// or forge a line, while its newlines and tabs stay.
func TestGetOutputPrintable(t *testing.T) {
	t.Parallel()
	r := Record{ID: "BUG-001", Kind: "bug", Status: "open", Date: "2026-10-25",
		Title: "evil\x1b[31m title\u202e", Body: "line one\x1b]0;x\x07\n\tindented\u2028forged"}
	got := FormatGet(r)
	if strings.ContainsAny(got, "\x1b\x07\u202e\u2028") {
		t.Errorf("control characters survived: %q", got)
	}
	want := "BUG-001  bug  open  2026-10-25  evil?[31m title?\nline one?]0;x?\n\tindented?forged\n"
	if got != want {
		t.Errorf("FormatGet = %q, want %q", got, want)
	}
}

func TestExportSyncRefusalsAndReadScope(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	o := opts(dir, home)

	// Sync without .agents/trail.jsonl is refused.
	if _, err := Sync(o); !IsRefusal(err) || !strings.Contains(err.Error(), "no .agents/trail.jsonl") {
		t.Fatalf("Sync without trail.jsonl: %v, want refusal", err)
	}
	// Export and Sync with --global are usage errors.
	g := o
	g.Global = true
	if _, err := Export(g); !IsUsage(err) {
		t.Errorf("Export --global: %v, want usage error", err)
	}
	if _, err := Sync(g); !IsUsage(err) {
		t.Errorf("Sync --global: %v, want usage error", err)
	}

	// HasRecords, ReadScope, LastUpdated on an empty project create no store.
	if ok, err := HasRecords(home, dir); err != nil || ok {
		t.Errorf("HasRecords empty: %v %v", ok, err)
	}
	if recs, ok, err := ReadScope(home, dir); err != nil || ok || len(recs) != 0 {
		t.Errorf("ReadScope empty: %v %v %v", recs, ok, err)
	}
	if _, ok, err := LastUpdated(home, dir); err != nil || ok {
		t.Errorf("LastUpdated empty: %v %v", ok, err)
	}
	if _, err := os.Lstat(Path(home)); !os.IsNotExist(err) {
		t.Errorf("read-only helpers created brain.db: %v", err)
	}

	// Memory-only scope does not count as HasRecords.
	add(t, o, "memory", "local", "m")
	if ok, err := HasRecords(home, dir); err != nil || ok {
		t.Errorf("HasRecords memory-only: %v %v, want false", ok, err)
	}

	// Adding an exported-kind record makes HasRecords, ReadScope, and LastUpdated succeed from brain.db without trail.jsonl.
	add(t, o, "bug", "db only bug", "body")
	if ok, err := HasRecords(home, dir); err != nil || !ok {
		t.Errorf("HasRecords with DB bug: %v %v, want true", ok, err)
	}
	recs, ok, err := ReadScope(home, dir)
	if err != nil || !ok || len(recs) != 1 || recs[0].ID != "BUG-001" {
		t.Errorf("ReadScope from DB: %+v %v %v", recs, ok, err)
	}
	if ts, ok, err := LastUpdated(home, dir); err != nil || !ok || !ts.Equal(fixed) {
		t.Errorf("LastUpdated from DB: %v %v %v, want %v", ts, ok, err, fixed)
	}
}

func TestReadScopeDoesNotMigrateSchema2Store(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	p := Path(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(migrations[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	ts := fixed.UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO records(scope, id, kind, status, date, title, body, project, provenance, updated)
		VALUES(?, 'BUG-001', 'bug', 'open', '2026-10-25', 'bug in v2', 'symptom', '', '', ?)`, dir, ts); err != nil {
		t.Fatal(err)
	}
	db.Close()

	ok, err := HasRecords(home, dir)
	if err != nil || !ok {
		t.Fatalf("HasRecords schema-2: ok=%v err=%v", ok, err)
	}
	recs, ok, err := ReadScope(home, dir)
	if err != nil || !ok || len(recs) != 1 || recs[0].ID != "BUG-001" {
		t.Fatalf("ReadScope schema-2: recs=%+v ok=%v err=%v", recs, ok, err)
	}
	gotTS, ok, err := LastUpdated(home, dir)
	if err != nil || !ok || !gotTS.Equal(fixed) {
		t.Fatalf("LastUpdated schema-2: ts=%v ok=%v err=%v", gotTS, ok, err)
	}

	ro, err := sql.Open("sqlite", "file:"+p+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var ver int
	if err := ro.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != 2 {
		t.Fatalf("user_version after read-only helpers = %d (%v), want 2", ver, err)
	}
}

func TestScopeAndTop(t *testing.T) {
	t.Parallel()
	mainRepo := repo(t)
	realMain, err := filepath.EvalSymlinks(mainRepo)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(mainRepo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sc, top := scopeAndTop(sub)
	if sc != realMain || top != realMain {
		t.Fatalf("scopeAndTop(%q) = (%q, %q), want (%q, %q)", sub, sc, top, realMain, realMain)
	}

	git(t, mainRepo, "commit", "--allow-empty", "-qm", "init")
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, mainRepo, "worktree", "add", "-b", "wt-scope", wt, "HEAD")
	realWT, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	sc, top = scopeAndTop(wt)
	if sc != realMain || top != realWT || sc == top {
		t.Fatalf("scopeAndTop(worktree) = (%q, %q), want (%q, %q)", sc, top, realMain, realWT)
	}

	plain := t.TempDir()
	sc, top = scopeAndTop(plain)
	if sc != plain || top != plain {
		t.Fatalf("scopeAndTop(non-git) = (%q, %q), want (%q, %q)", sc, top, plain, plain)
	}
}

func TestExportFromScope(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	src, dest := repo(t), repo(t)
	add(t, opts(src, home), "bug", "scoped bug", "body from src")

	n, err := Export(Options{Home: home, Dir: dest, Repo: src})
	if err != nil || n != 1 {
		t.Fatalf("Export(Repo) = (%d, %v), want (1, nil)", n, err)
	}
	if text := trailText(t, dest); !strings.Contains(text, "scoped bug") {
		t.Fatalf("exported trail missing src record:\n%s", text)
	}

	if _, err := Export(Options{Home: home, Dir: dest, Repo: t.TempDir()}); err == nil {
		t.Error("Export(Repo=non-git) succeeded, want error")
	}
	if _, err := Export(Options{Home: home, Dir: t.TempDir(), Repo: src}); err == nil {
		t.Error("Export(Dir=non-git) succeeded, want error")
	}

	symDest := repo(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(symDest, ".agents")); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(Options{Home: home, Dir: symDest, Repo: src}); !IsRefusal(err) {
		t.Errorf("Export(symlink .agents) err = %v, want refusal", err)
	}
}

func TestSyncRepoTodoAndLog(t *testing.T) {
	t.Parallel()

	t.Run("OpenRepoProposals never creates brain.db", func(t *testing.T) {
		dir, home := repo(t), t.TempDir()
		recs, err := OpenRepoProposals(home, dir)
		if err != nil || len(recs) != 0 {
			t.Fatalf("OpenRepoProposals empty home = (%+v, %v)", recs, err)
		}
		if _, err := os.Lstat(Path(home)); !os.IsNotExist(err) {
			t.Fatalf("OpenRepoProposals created brain.db: %v", err)
		}
		if recs, err := OpenRepoProposals("", dir); err != nil || len(recs) != 0 {
			t.Fatalf("OpenRepoProposals empty string home = (%+v, %v)", recs, err)
		}
	})

	t.Run("missing TODO.md, non-git dir, --global, and symlink/dir refusals", func(t *testing.T) {
		dir, home := repo(t), t.TempDir()
		if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir, Global: true}, nil); !IsUsage(err) {
			t.Errorf("--global err = %v, want usage error", err)
		}
		res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, nil)
		if err != nil || res.Skipped != "no TODO.md" {
			t.Errorf("missing TODO.md = (%+v, %v), want Skipped='no TODO.md'", res, err)
		}
		plain := t.TempDir()
		res, err = SyncRepoTodoAndLog(Options{Home: home, Dir: plain}, nil)
		if err != nil || res.Skipped != "not a git checkout" {
			t.Errorf("non-git dir = (%+v, %v), want Skipped='not a git checkout'", res, err)
		}

		symDir := repo(t)
		target := filepath.Join(t.TempDir(), "outside.md")
		if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(symDir, "TODO.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: symDir}, nil); !IsRefusal(err) || !errors.Is(err, trail.ErrStampSymlink) {
			t.Errorf("symlink TODO.md err = %v, want refusal wrapping ErrStampSymlink", err)
		}
		if b, _ := os.ReadFile(target); string(b) != "keep" {
			t.Errorf("symlink target modified: %q", string(b))
		}

		nonRegDir := repo(t)
		if err := os.Mkdir(filepath.Join(nonRegDir, "TODO.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: nonRegDir}, nil); !IsRefusal(err) || !errors.Is(err, trail.ErrStampNotRegular) {
			t.Errorf("dir TODO.md err = %v, want refusal wrapping ErrStampNotRegular", err)
		}
	})

	t.Run("filtering by project, repoID, harness tree, and secret redaction", func(t *testing.T) {
		home := t.TempDir()
		cloneA := repo(t)
		cloneB := repo(t)
		other := repo(t)
		git(t, cloneA, "remote", "add", "origin", "https://github.com/example/shared-repo.git")
		git(t, cloneB, "remote", "add", "origin", "git@github.com:example/shared-repo.git")
		git(t, other, "remote", "add", "origin", "https://github.com/example/other-repo.git")

		token := "dckr_" + "pat_FAKEVALUEFAKEVALUE"
		g := Options{Home: home, Dir: cloneA, Global: true, Now: func() time.Time { return fixed }}

		// 1. Project proposal for cloneA with secret in title.
		idProjA := add(t, g, "proposal", "Dream, project — use token "+token, "Target: project   Kind: rule   File: AGENTS.md\n\n    Indented\n    Target: harness\n", "project", cloneA)
		// 2. Project proposal for cloneB (same repoID as cloneA), no Kind header -> fallback "proposal".
		idProjB := add(t, g, "proposal", "Auto, project — sync shared check", "Target: project\n\n    Body\n", "project", cloneB)
		// 3. Project proposal for unrelated repo -> excluded.
		_ = add(t, g, "proposal", "Dream, project — unrelated", "Target: project   Kind: rule   File: AGENTS.md\n\n    Body\n", "project", other)
		// 4. Project proposal with empty Project -> excluded.
		_ = add(t, g, "proposal", "Dream, project — orphan", "Target: project   Kind: rule   File: AGENTS.md\n\n    Body\n")
		// 5. Harness proposal -> excluded on non-harness cloneA, included on harness repo.
		idHarness := add(t, g, "proposal", "Dream, harness — tighten golang skill", "Target: harness   Kind: skill   File: skills/golang/SKILL.md\n\n    Body\n", "project", other)
		// 6. Rejected proposal for cloneA -> excluded.
		_ = add(t, g, "proposal", "Dream, project — rejected item", "Target: project   Kind: rule\n\n    Body\n", "project", cloneA, "status", "rejected")

		if err := os.WriteFile(filepath.Join(cloneA, "TODO.md"), []byte("## Now\n\n- [ ] Task\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		logEntry := &trail.LogEntry{
			Date:    "2026-11-30",
			Time:    "15:00",
			Tag:     "session",
			Summary: "closed with secret " + token,
			ID:      "HANDOFF-2026-11-30-1500-x",
		}
		res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: cloneA}, logEntry)
		if err != nil {
			t.Fatalf("SyncRepoTodoAndLog cloneA: %v", err)
		}
		if !res.DreamChanged || res.TodoChanged || !res.LogChanged || res.ProposalCount != 2 {
			t.Fatalf("cloneA res = %+v, want DreamChanged=true TodoChanged=false LogChanged=true ProposalCount=2", res)
		}
		dreamBytes, _ := os.ReadFile(filepath.Join(cloneA, "DREAM.md"))
		dreamText := string(dreamBytes)
		if strings.Contains(dreamText, token) {
			t.Fatalf("secret leaked into DREAM.md:\n%s", dreamText)
		}
		if !strings.Contains(dreamText, "[redacted by fyr]") || !strings.Contains(dreamText, "[project/rule]") || !strings.Contains(dreamText, "[project/proposal]") {
			t.Fatalf("unexpected DREAM.md content:\n%s", dreamText)
		}
		if !strings.Contains(dreamText, "(`"+idProjA+"`)") || !strings.Contains(dreamText, "(`"+idProjB+"`)") || strings.Contains(dreamText, "(`"+idHarness+"`)") {
			t.Fatalf("DREAM.md proposal filtering mismatch:\n%s", dreamText)
		}
		if strings.Contains(dreamText, "Dream, project —") || strings.Contains(dreamText, "Auto, project —") {
			t.Fatalf("DREAM.md retained proposal prefix:\n%s", dreamText)
		}
		todoBytes, _ := os.ReadFile(filepath.Join(cloneA, "TODO.md"))
		if string(todoBytes) != "## Now\n\n- [ ] Task\n" {
			t.Fatalf("TODO.md unexpectedly modified:\n%s", string(todoBytes))
		}

		if _, err := os.Lstat(filepath.Join(cloneA, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("LOG.md unexpectedly created on disk: err=%v", err)
		}
		logRows, err := ListActivityLog(Options{Home: home, Dir: cloneA}, ActivityLogQuery{})
		if err != nil {
			t.Fatalf("ListActivityLog cloneA: %v", err)
		}
		if len(logRows) != 1 {
			t.Fatalf("ListActivityLog cloneA len = %d, want 1 (%+v)", len(logRows), logRows)
		}
		if logRows[0].Tag != "session" || logRows[0].RefID != "HANDOFF-2026-11-30-1500-x" || logRows[0].Date != "2026-11-30" || logRows[0].Time != "15:00" {
			t.Fatalf("unexpected activity_log row: %+v", logRows[0])
		}
		if strings.Contains(logRows[0].Summary, token) || !strings.Contains(logRows[0].Summary, "[redacted by fyr]") {
			t.Fatalf("activity_log secret redaction failed: %+v", logRows[0])
		}

		// Repeat call is idempotent.
		res2, err := SyncRepoTodoAndLog(Options{Home: home, Dir: cloneA}, logEntry)
		if err != nil {
			t.Fatalf("repeat SyncRepoTodoAndLog: %v", err)
		}
		if res2.DreamChanged || res2.TodoChanged || res2.LogChanged || res2.ProposalCount != 2 {
			t.Fatalf("repeat res = %+v, want DreamChanged=false TodoChanged=false LogChanged=false ProposalCount=2", res2)
		}
		if rows2, err := ListActivityLog(Options{Home: home, Dir: cloneA}, ActivityLogQuery{}); err != nil || len(rows2) != 1 {
			t.Fatalf("repeat ListActivityLog = (%+v, %v), want 1 row", rows2, err)
		}

		// Harness checkout receives harness proposals too.
		if err := os.MkdirAll(filepath.Join(cloneA, "context"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cloneA, "context", "AGENTS.md"), []byte("# AGENTS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(cloneA, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		resH, err := SyncRepoTodoAndLog(Options{Home: home, Dir: cloneA}, nil)
		if err != nil {
			t.Fatalf("harness SyncRepoTodoAndLog: %v", err)
		}
		if !resH.DreamChanged || resH.TodoChanged || resH.LogChanged || resH.ProposalCount != 3 {
			t.Fatalf("harness res = %+v, want DreamChanged=true TodoChanged=false LogChanged=false ProposalCount=3", resH)
		}
		dreamH, _ := os.ReadFile(filepath.Join(cloneA, "DREAM.md"))
		if !strings.Contains(string(dreamH), "[harness/skill] tighten golang skill (`"+idHarness+"`)") {
			t.Fatalf("harness proposal missing from DREAM.md:\n%s", string(dreamH))
		}
	})

	t.Run("redacts secret tokens in Kind, Tag, and ID fields", func(t *testing.T) {
		home, dir := t.TempDir(), repo(t)
		if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		tokKind := "gh" + "p_FAKEKINDSECRET1234"
		tokUpperKind := "AK" + "IAIOSFODNN7EXAMPLE"
		tokID := "gh" + "p_fakeidsecret12345"
		tokTag := "dckr_" + "pat_FAKETAGSECRET123"
		badPropID := "PROPOSAL-2026-11-30-" + tokID
		g := Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return fixed }}
		if _, err := Add(g, AddInput{
			Kind:    "proposal",
			ID:      badPropID,
			Title:   "Auto, project — safe summary",
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: " + tokKind + "\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add badPropID: %v", err)
		}
		if _, err := Add(g, AddInput{
			Kind:    "proposal",
			ID:      "PROPOSAL-2026-11-30-upper-kind",
			Title:   "Auto, project — upper kind secret",
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: " + tokUpperKind + "\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add upper-kind proposal: %v", err)
		}
		// Invalid/secret tag must be rejected before mutating DREAM.md or activity_log.
		badEntry := &trail.LogEntry{
			Date:    "2026-11-30",
			Time:    "15:05",
			Tag:     tokTag,
			Summary: "safe summary",
			ID:      "HANDOFF-" + tokID,
		}
		if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, badEntry); !IsUsage(err) {
			t.Fatalf("SyncRepoTodoAndLog secret tag err = %v, want usage error", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "DREAM.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("DREAM.md unexpectedly created after invalid tag error: err=%v", err)
		}

		entry := &trail.LogEntry{
			Date:    "2026-11-30",
			Time:    "15:05",
			Tag:     "session",
			Summary: "safe summary",
			ID:      "HANDOFF-" + tokID,
		}
		res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, entry)
		if err != nil {
			t.Fatalf("SyncRepoTodoAndLog: %v", err)
		}
		if !res.DreamChanged || res.TodoChanged || !res.LogChanged {
			t.Fatalf("expected DreamChanged and LogChanged, got %+v", res)
		}
		dreamText, _ := os.ReadFile(filepath.Join(dir, "DREAM.md"))
		for _, leak := range []string{tokKind, tokUpperKind, strings.ToLower(tokUpperKind), tokID} {
			if strings.Contains(string(dreamText), leak) {
				t.Fatalf("DREAM.md leaked %q:\n%s", leak, string(dreamText))
			}
		}
		if !strings.Contains(string(dreamText), "[project/[redacted by fyr]]") || !strings.Contains(string(dreamText), "(`[redacted by fyr]`)") {
			t.Fatalf("DREAM.md missing redacted placeholders:\n%s", string(dreamText))
		}
		if _, err := os.Lstat(filepath.Join(dir, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("LOG.md unexpectedly created on disk: err=%v", err)
		}
		rows, err := ListActivityLog(Options{Home: home, Dir: dir}, ActivityLogQuery{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListActivityLog = (%+v, %v), want 1 row", rows, err)
		}
		if strings.Contains(rows[0].RefID, tokID) || !strings.Contains(rows[0].RefID, "[redacted by fyr]") {
			t.Fatalf("activity_log ref_id redaction failed: %+v", rows[0])
		}
	})

	t.Run("attributes activity_log to o.Dir even when o.Repo is set", func(t *testing.T) {
		home, dirA, dirB := t.TempDir(), repo(t), repo(t)
		if err := os.WriteFile(filepath.Join(dirA, "TODO.md"), []byte("# TODO\n\n## Now\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		entry := &trail.LogEntry{Date: "2026-11-30", Time: "15:10", Tag: "session", Summary: "scoped to dirA", ID: "SCOPE-1"}
		res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dirA, Repo: dirB, Now: func() time.Time { return fixed }}, entry)
		if err != nil || !res.LogChanged {
			t.Fatalf("SyncRepoTodoAndLog = (%+v, %v), want LogChanged=true", res, err)
		}
		if rowsA, err := ListActivityLog(Options{Home: home, Dir: dirA}, ActivityLogQuery{}); err != nil || len(rowsA) != 1 || rowsA[0].RefID != "SCOPE-1" {
			t.Fatalf("dirA activity_log = (%+v, %v), want SCOPE-1", rowsA, err)
		}
		if rowsB, err := ListActivityLog(Options{Home: home, Dir: dirB}, ActivityLogQuery{}); err != nil || len(rowsB) != 0 {
			t.Fatalf("dirB activity_log = (%+v, %v), want empty", rowsB, err)
		}
	})

	t.Run("validates DREAM.md before mutating TODO.md, ignores LOG.md, and elides 36-char UUIDs", func(t *testing.T) {
		home, dir := t.TempDir(), repo(t)
		origTodo := "# TODO\n\n## Now\n\n- [ ] Keep exact\n"
		if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte(origTodo), 0o644); err != nil {
			t.Fatal(err)
		}
		uuidStr := "55a48056-fcfd-474d-bcef-e288e4fe3b5a"
		g := Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return fixed }}
		propID := add(t, g, "proposal", "Dream, project — skills/conversations/SKILL.md ("+uuidStr+")",
			"Target: project   Kind: skill\n\n    Body\n", "project", dir)

		// Symlinked DREAM.md must refuse BEFORE mutating TODO.md or writing activity_log.
		dreamTarget := filepath.Join(t.TempDir(), "dream-target.md")
		if err := os.WriteFile(dreamTarget, []byte("untouched\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dreamTarget, filepath.Join(dir, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		if err := PreflightSyncRepoTodoAndLog(dir); !IsRefusal(err) || !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("PreflightSyncRepoTodoAndLog with symlink DREAM.md err = %v, want refusal wrapping ErrStampSymlink", err)
		}
		if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, &trail.LogEntry{
			Date: "2026-11-30", Time: "15:10", Tag: "proposal", Summary: "closed (" + uuidStr + ")", ID: propID,
		}); !IsRefusal(err) || !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("SyncRepoTodoAndLog with symlink DREAM.md err = %v, want refusal wrapping ErrStampSymlink", err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "TODO.md")); string(got) != origTodo {
			t.Fatalf("TODO.md mutated despite DREAM.md symlink refusal:\n%s", string(got))
		}
		if got, _ := os.ReadFile(dreamTarget); string(got) != "untouched\n" {
			t.Fatalf("symlink DREAM target modified: %q", string(got))
		}
		if rows, err := ListActivityLog(Options{Home: home, Dir: dir}, ActivityLogQuery{}); err != nil || len(rows) != 0 {
			t.Fatalf("activity_log mutated despite DREAM.md symlink refusal: rows=%+v err=%v", rows, err)
		}

		// Symlinked LOG.md on disk is completely ignored by preflight and sync.
		if err := os.Remove(filepath.Join(dir, "DREAM.md")); err != nil {
			t.Fatal(err)
		}
		logTarget := filepath.Join(t.TempDir(), "log-target.md")
		if err := os.WriteFile(logTarget, []byte("untouched-log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(logTarget, filepath.Join(dir, "LOG.md")); err != nil {
			t.Fatal(err)
		}
		if err := PreflightSyncRepoTodoAndLog(dir); err != nil {
			t.Fatalf("PreflightSyncRepoTodoAndLog failed on symlinked LOG.md (should ignore LOG.md): %v", err)
		}
		res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, &trail.LogEntry{
			Date: "2026-11-30", Time: "15:10", Tag: "proposal", Summary: "closed (" + uuidStr + ")", ID: propID,
		})
		if err != nil || !res.DreamChanged || res.TodoChanged || !res.LogChanged {
			t.Fatalf("SyncRepoTodoAndLog valid: res=%+v err=%v", res, err)
		}
		if got, _ := os.ReadFile(logTarget); string(got) != "untouched-log\n" {
			t.Fatalf("symlink LOG.md target modified: %q", string(got))
		}
		dreamAfter, _ := os.ReadFile(filepath.Join(dir, "DREAM.md"))
		if strings.Contains(string(dreamAfter), uuidStr) || !strings.Contains(string(dreamAfter), "(55a48056…)") || !strings.Contains(string(dreamAfter), "(`"+propID+"`)") {
			t.Fatalf("DREAM.md UUID elision mismatch:\n%s", string(dreamAfter))
		}
		rows, err := ListActivityLog(Options{Home: home, Dir: dir}, ActivityLogQuery{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListActivityLog after sync = (%+v, %v), want 1 row", rows, err)
		}
		if strings.Contains(rows[0].Summary, uuidStr) || !strings.Contains(rows[0].Summary, "(55a48056…)") || rows[0].RefID != propID {
			t.Fatalf("activity_log UUID elision mismatch: %+v", rows[0])
		}
	})
}

func TestSyncRepoTodoAndLogCap(t *testing.T) {
	t.Parallel()
	home, dir := t.TempDir(), repo(t)
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Empty home returns nil without creating brain.db.
	emptyHome := t.TempDir()
	if got, err := DisplayedRepoProposals(emptyHome, dir); err != nil || len(got) != 0 {
		t.Fatalf("DisplayedRepoProposals empty home = (%+v, %v), want (nil, nil)", got, err)
	}
	if _, err := os.Lstat(Path(emptyHome)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DisplayedRepoProposals created brain.db on empty home: err=%v", err)
	}

	// Seed 25 open proposals: 20 on 2026-10-25 (with newest Updated on lowest ID to verify Date DESC, ID DESC order) and 5 on 2026-10-20.
	for i := 1; i <= 20; i++ {
		ts := fixed.Add(time.Duration(21-i) * time.Minute)
		g := Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return ts }}
		id := fmt.Sprintf("PROPOSAL-2026-10-25-0001-p%02d", i)
		if _, err := Add(g, AddInput{
			Kind:    "proposal",
			ID:      id,
			Title:   fmt.Sprintf("Auto, project — top proposal %02d", i),
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add %s: %v", id, err)
		}
	}
	olderDate := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 5; i++ {
		ts := olderDate.Add(time.Duration(i) * time.Minute)
		g := Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return ts }}
		id := fmt.Sprintf("PROPOSAL-2026-10-20-0001-old%02d", i)
		if _, err := Add(g, AddInput{
			Kind:    "proposal",
			ID:      id,
			Title:   fmt.Sprintf("Auto, project — older proposal %02d", i),
			Project: dir,
			Body:    strings.NewReader("Target: project   Kind: rule\n\n    Body\n"),
		}); err != nil {
			t.Fatalf("Add %s: %v", id, err)
		}
	}

	displayed, err := DisplayedRepoProposals(home, dir)
	if err != nil {
		t.Fatalf("DisplayedRepoProposals: %v", err)
	}
	if len(displayed) != trail.MaxTodoProposals {
		t.Fatalf("len(DisplayedRepoProposals) = %d, want %d", len(displayed), trail.MaxTodoProposals)
	}
	if displayed[0].ID != "PROPOSAL-2026-10-25-0001-p20" || displayed[19].ID != "PROPOSAL-2026-10-25-0001-p01" {
		t.Fatalf("display order mismatch: first=%s last=%s", displayed[0].ID, displayed[19].ID)
	}

	res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, nil)
	if err != nil {
		t.Fatalf("SyncRepoTodoAndLog: %v", err)
	}
	if !res.DreamChanged || res.TodoChanged || res.ProposalCount != trail.MaxTodoProposals {
		t.Fatalf("SyncRepoTodoAndLog res = %+v, want DreamChanged=true TodoChanged=false ProposalCount=%d", res, trail.MaxTodoProposals)
	}

	rawJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(TodoSyncResult): %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if _, hasOmitted := decoded["omittedCount"]; hasOmitted || decoded["dreamChanged"] != true || len(decoded) != 5 {
		t.Fatalf("TodoSyncResult JSON keys mutated: %v", decoded)
	}

	dreamBytes, err := os.ReadFile(filepath.Join(dir, "DREAM.md"))
	if err != nil {
		t.Fatal(err)
	}
	dreamText := string(dreamBytes)
	_, afterStart, ok := strings.Cut(dreamText, trail.TodoProposalsStart+"\n")
	if !ok {
		t.Fatalf("missing start marker in:\n%s", dreamText)
	}
	inside, _, ok := strings.Cut(afterStart, "\n"+trail.TodoProposalsEnd)
	if !ok {
		t.Fatalf("missing end marker in:\n%s", dreamText)
	}
	lines := strings.Split(inside, "\n")
	if len(lines) != trail.MaxTodoProposals+1 {
		t.Fatalf("rendered block lines = %d, want %d:\n%s", len(lines), trail.MaxTodoProposals+1, inside)
	}
	for i, r := range displayed {
		if !strings.Contains(lines[i], "(`"+r.ID+"`)") {
			t.Errorf("line %d = %q, want %s", i, lines[i], r.ID)
		}
	}
	wantFooter := "- … +5 older queued proposals omitted (run `fyr record list --global --kind proposal --open`)"
	if lines[trail.MaxTodoProposals] != wantFooter {
		t.Fatalf("footer = %q, want %q", lines[trail.MaxTodoProposals], wantFooter)
	}
	if strings.Contains(dreamText, "PROPOSAL-2026-10-20-0001-old") {
		t.Fatalf("omitted proposal leaked into DREAM.md:\n%s", dreamText)
	}

	// Composite lookup key matches SortAndCapTodoProposalEntries when two IDs redact identically at the cap boundary.
	tieHome, tieDir := t.TempDir(), repo(t)
	if err := os.WriteFile(filepath.Join(tieDir, "TODO.md"), []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 19; i++ {
		g := Options{Home: tieHome, Dir: tieDir, Global: true, Now: func() time.Time { return fixed.Add(time.Duration(i) * time.Minute) }}
		if _, err := Add(g, AddInput{
			Kind: "proposal", ID: fmt.Sprintf("PROPOSAL-2026-10-25-0001-keep%02d", i),
			Title: fmt.Sprintf("Auto, project — keep %02d", i), Project: tieDir,
			Body: strings.NewReader("Target: project\n\n    Keep.\n"),
		}); err != nil {
			t.Fatal(err)
		}
	}
	tokA := strings.Join([]string{"gh", "p_", strings.Repeat("a", 36)}, "")
	tokB := strings.Join([]string{"gh", "p_", strings.Repeat("b", 36)}, "")
	// zebra is newer (Updated later) so SQLite returns it before alpha, while Summary ASC sorts alpha into slot 20.
	gAlpha := Options{Home: tieHome, Dir: tieDir, Global: true, Now: func() time.Time { return olderDate }}
	alphaID, err := Add(gAlpha, AddInput{
		Kind: "proposal", ID: "PROPOSAL-2026-10-20-0001-" + tokA,
		Title: "Auto, project — alpha summary", Project: tieDir,
		Body: strings.NewReader("Target: project\n\n    Alpha.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	gZebra := Options{Home: tieHome, Dir: tieDir, Global: true, Now: func() time.Time { return olderDate.Add(time.Minute) }}
	if _, err := Add(gZebra, AddInput{
		Kind: "proposal", ID: "PROPOSAL-2026-10-20-0001-" + tokB,
		Title: "Auto, project — zebra summary", Project: tieDir,
		Body: strings.NewReader("Target: project\n\n    Zebra.\n"),
	}); err != nil {
		t.Fatal(err)
	}
	tieShown, err := DisplayedRepoProposals(tieHome, tieDir)
	if err != nil || len(tieShown) != trail.MaxTodoProposals {
		t.Fatalf("DisplayedRepoProposals tie = (%d, %v), want 20", len(tieShown), err)
	}
	if tieShown[trail.MaxTodoProposals-1].ID != alphaID {
		t.Fatalf("slot 20 = %q, want alphaID %q", tieShown[trail.MaxTodoProposals-1].ID, alphaID)
	}

	// Long summaries (>80 runes) preserve DisplayedRepoProposals key matching and keep redacted titles redacted.
	longHome, longDir := t.TempDir(), repo(t)
	if err := os.WriteFile(filepath.Join(longDir, "TODO.md"), []byte("# TODO\n\n## Now\n\nNone.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	longSecretParts := []string{"dckr", "pat", "EXAMPLE" + strings.Repeat("0", 16)}
	longSecret := strings.Join(longSecretParts, "_")
	gLong := Options{Home: longHome, Dir: longDir, Global: true, Now: func() time.Time { return fixed }}
	longPlainTitle := "Dream, project — Standardize unified queue projection summaries across every repository so rows never wrap excessively in DREAM"
	longSecretTitle := "Dream, project — Rotate " + longSecret + " inside repository bootstrap checks before publishing long proposal summaries across repos"
	boundarySecretTitle := "Dream, project — " + strings.Repeat("a", 72) + " " + longSecret + " trailing words"
	longPlainID, err := Add(gLong, AddInput{
		Kind: "proposal", ID: "PROPOSAL-2026-10-25-0001-long-plain",
		Title: longPlainTitle, Project: longDir,
		Body: strings.NewReader("Target: project   Kind: rule\n\n    Long plain body.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	longSecretID, err := Add(gLong, AddInput{
		Kind: "proposal", ID: "PROPOSAL-2026-10-25-0002-long-secret",
		Title: longSecretTitle, Project: longDir,
		Body: strings.NewReader("Target: project   Kind: rule\n\n    Long secret body.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	boundarySecretID, err := Add(gLong, AddInput{
		Kind: "proposal", ID: "PROPOSAL-2026-10-25-0003-boundary-secret",
		Title: boundarySecretTitle, Project: longDir,
		Body: strings.NewReader("Target: project   Kind: rule\n\n    Boundary secret body.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	longShown, err := DisplayedRepoProposals(longHome, longDir)
	if err != nil || len(longShown) != 3 {
		t.Fatalf("DisplayedRepoProposals long = (%d, %v), want 3", len(longShown), err)
	}
	if longShown[0].ID != boundarySecretID || longShown[1].ID != longSecretID || longShown[2].ID != longPlainID {
		t.Fatalf("DisplayedRepoProposals long order = [%s, %s, %s], want [%s, %s, %s]",
			longShown[0].ID, longShown[1].ID, longShown[2].ID, boundarySecretID, longSecretID, longPlainID)
	}
	if longShown[2].Title != longPlainTitle {
		t.Fatalf("DisplayedRepoProposals mutated plain title = %q", longShown[2].Title)
	}
	if _, err := SyncRepoTodoAndLog(Options{Home: longHome, Dir: longDir}, nil); err != nil {
		t.Fatalf("SyncRepoTodoAndLog long: %v", err)
	}
	longDreamBytes, err := os.ReadFile(filepath.Join(longDir, "DREAM.md"))
	if err != nil {
		t.Fatal(err)
	}
	longDream := string(longDreamBytes)
	if strings.Contains(longDream, longSecret) || strings.Contains(longDream, "dckr_pat_") {
		t.Fatalf("long redacted title leaked secret into DREAM.md:\n%s", longDream)
	}
	if !strings.Contains(longDream, "[project/rule] [redacted by fyr] (`"+longSecretID+"`)") {
		t.Fatalf("long redacted title lost [redacted by fyr] placeholder or backticked ID:\n%s", longDream)
	}
	if !strings.Contains(longDream, "[project/rule] [redacted by fyr] (`"+boundarySecretID+"`)") {
		t.Fatalf("boundary-straddling secret was not redacted before clamping in DREAM.md:\n%s", longDream)
	}
	if !strings.Contains(longDream, "… (`"+longPlainID+"`)") {
		t.Fatalf("long plain summary was not clamped with backticked ID in DREAM.md:\n%s", longDream)
	}
}

func TestSyncRepoDreamAndLegacyTodoMigration(t *testing.T) {
	t.Parallel()
	home, dir := t.TempDir(), repo(t)
	keepTodo := "# TODO\n\n## Now\n\n- [ ] Keep active task\n"
	legacyTodo := keepTodo + "\n" + trail.TodoProposalsHeading + "\n\n" +
		trail.TodoProposalsStart + "\n- 2026-10-20 · [project/rule] stale (PROPOSAL-OLD)\n" + trail.TodoProposalsEnd + "\n"
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte(legacyTodo), 0o644); err != nil {
		t.Fatal(err)
	}
	g := Options{Home: home, Dir: dir, Global: true, Now: func() time.Time { return fixed }}
	propID := add(t, g, "proposal", "Dream, project — migrate to DREAM.md", "Target: project   Kind: rule\n\n    Body\n", "project", dir)

	res, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, nil)
	if err != nil {
		t.Fatalf("SyncRepoTodoAndLog migration: %v", err)
	}
	if !res.DreamChanged || !res.TodoChanged || res.LogChanged || res.ProposalCount != 1 {
		t.Fatalf("migration res = %+v, want DreamChanged=true TodoChanged=true ProposalCount=1", res)
	}
	gotTodo, _ := os.ReadFile(filepath.Join(dir, "TODO.md"))
	if string(gotTodo) != keepTodo {
		t.Fatalf("migrated TODO.md =\n%q\nwant:\n%q", string(gotTodo), keepTodo)
	}
	gotDream, _ := os.ReadFile(filepath.Join(dir, "DREAM.md"))
	if !strings.Contains(string(gotDream), "(`"+propID+"`)") || strings.Contains(string(gotDream), "PROPOSAL-OLD") {
		t.Fatalf("unexpected migrated DREAM.md:\n%s", string(gotDream))
	}

	// Repeat is idempotent.
	res2, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dir}, nil)
	if err != nil || res2.DreamChanged || res2.TodoChanged || res2.ProposalCount != 1 {
		t.Fatalf("repeat res = (%+v, %v)", res2, err)
	}

	// Symlink DREAM.md refuses fail-closed on preflight and sync (with or without logEntry).
	symDir := repo(t)
	outside := filepath.Join(t.TempDir(), "outside-dream.md")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(symDir, "DREAM.md")); err != nil {
		t.Fatal(err)
	}
	if err := PreflightSyncRepoTodoAndLog(symDir); !IsRefusal(err) || !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("preflight symlink DREAM.md err = %v, want refusal wrapping ErrStampSymlink", err)
	}
	if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: symDir}, nil); !IsRefusal(err) || !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("symlink DREAM.md err = %v, want refusal wrapping ErrStampSymlink", err)
	}
	if _, err := SyncRepoTodoAndLog(Options{Home: home, Dir: symDir}, &trail.LogEntry{
		Date: "2026-11-30", Time: "15:20", Tag: "dream", Summary: "should not persist", ID: "PROPOSAL-SYM",
	}); !IsRefusal(err) || !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("symlink DREAM.md with logEntry err = %v, want refusal wrapping ErrStampSymlink", err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "keep\n" {
		t.Fatalf("symlink DREAM.md target modified: %q", string(b))
	}
	if rows, err := ListActivityLog(Options{Home: home, Dir: symDir}, ActivityLogQuery{}); err != nil || len(rows) != 0 {
		t.Fatalf("symlink DREAM.md unexpectedly wrote activity_log: rows=%+v err=%v", rows, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "LOG.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("migration unexpectedly created LOG.md: err=%v", err)
	}

	// Repo with DREAM.md only (no TODO.md) syncs DREAM.md cleanly.
	dreamOnlyDir := repo(t)
	if err := os.WriteFile(filepath.Join(dreamOnlyDir, "DREAM.md"), []byte(trail.DreamProposalsHeader), 0o644); err != nil {
		t.Fatal(err)
	}
	propOnly := add(t, g, "proposal", "Dream, project — dream-only repo", "Target: project   Kind: rule\n\n    Body\n", "project", dreamOnlyDir)
	resOnly, err := SyncRepoTodoAndLog(Options{Home: home, Dir: dreamOnlyDir}, nil)
	if err != nil || !resOnly.DreamChanged || resOnly.TodoChanged || resOnly.Skipped != "" || resOnly.ProposalCount != 1 {
		t.Fatalf("dream-only res = (%+v, %v)", resOnly, err)
	}
	gotOnly, _ := os.ReadFile(filepath.Join(dreamOnlyDir, "DREAM.md"))
	if !strings.Contains(string(gotOnly), "(`"+propOnly+"`)") {
		t.Fatalf("dream-only DREAM.md missing %s:\n%s", propOnly, string(gotOnly))
	}
}
