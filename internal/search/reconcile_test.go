package search

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReconcileBranchSwitch(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	gitT(t, root, "switch", "-q", "-c", "feature")
	writeFile(t, root, "notes.md", "# Notes\n\nThe zebrafish decision lives here; see BUG-777.\n")
	commitAll(t, root, "feature")
	if out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"zebrafish"}}); !strings.Contains(out, "notes.md:3") {
		t.Fatalf("on feature, want notes.md:3:\n%s", out)
	}
	db := openDB(t, root)
	chunks := count(t, db, `SELECT count(*) FROM chunks`)

	gitT(t, root, "switch", "-q", "main")
	for _, o := range []Options{
		{Dir: root, Home: home, Words: []string{"zebrafish"}},
		{Dir: root, Home: home, Refs: "BUG-777"},
	} {
		out := mustSearch(t, o)
		if strings.Contains(out, "notes.md") {
			t.Errorf("on main, %+v answered from the other branch:\n%s", o, out)
		}
	}
	gitT(t, root, "switch", "-q", "feature")
	if out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"zebrafish"}}); !strings.Contains(out, "notes.md:3") {
		t.Fatalf("back on feature, want notes.md:3:\n%s", out)
	}
	if got := count(t, db, `SELECT count(*) FROM chunks`); got != chunks {
		t.Errorf("switching back re-chunked: %d chunks, want %d", got, chunks)
	}
}

func TestReconcileDirtyAndUntracked(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	writeFile(t, root, "README.md", "# demo\n\nNow mentions a quokka.\n")
	writeFile(t, root, "new/idea.go", "package idea\n\n// capybara lives here\n")
	out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"quokka"}})
	if !strings.Contains(out, "README.md:3") {
		t.Errorf("uncommitted edit not found:\n%s", out)
	}
	out = mustSearch(t, Options{Dir: root, Home: home, Words: []string{"capybara"}})
	if !strings.Contains(out, "new/idea.go:3  code") {
		t.Errorf("untracked file not found:\n%s", out)
	}
	out = mustSearch(t, Options{Dir: root, Home: home, Refs: "new/idea.go"})
	if !strings.HasPrefix(out, "new/idea.go  untracked") {
		t.Errorf("want untracked state first:\n%s", out)
	}
}

func TestReconcileDeletedFileLeaves(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "gone.md", "a narwhal was here\n")
	commitAll(t, root, "add")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"narwhal"}})
	os.Remove(filepath.Join(root, "gone.md"))
	if out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"narwhal"}}); strings.Contains(out, "gone.md") {
		t.Errorf("deleted file still answered:\n%s", out)
	}
}

func TestReconcileStagedRename(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "old.md", "the axolotl note\n")
	commitAll(t, root, "add")
	gitT(t, root, "mv", "old.md", "new.md")
	// Renamed and then edited: status reports "RM", and only the new path's
	// working copy holds the new word.
	writeFile(t, root, "new.md", "the axolotl note, now with a salamander\n")
	if st := gitT(t, root, "status", "--porcelain=v1"); !strings.HasPrefix(st, "RM ") {
		t.Fatalf("fixture: want an RM status line, got %q", st)
	}
	out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"salamander"}})
	if !strings.Contains(out, "new.md:1") || strings.Contains(out, "old.md") {
		t.Errorf("after a staged rename and an edit want new.md only:\n%s", out)
	}
}

func TestReconcileSkipsBinaryLargeSymlinkSubmodule(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "bin.dat", "okapi\x00binary")
	writeFile(t, root, "big.txt", "okapi "+strings.Repeat("x", maxFileBytes))
	writeFile(t, root, "target.md", "okapi in the target\n")
	if err := os.Symlink("target.md", filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "add")
	gitT(t, root, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,sub")
	out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"okapi"}})
	for _, bad := range []string{"bin.dat", "big.txt", "link.md", "sub"} {
		if strings.Contains(out, bad+":") {
			t.Errorf("%s was indexed:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "target.md:1") {
		t.Errorf("the regular file is missing:\n%s", out)
	}
}

func TestReconcileGC(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "a.md", "old gazelle calling `openStore`\n")
	writeFile(t, root, "b.md", "old ibex\n")
	commitAll(t, root, "add")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"gazelle"}})
	db := openDB(t, root)
	oidA := strings.TrimSpace(gitT(t, root, "rev-parse", "HEAD:a.md"))
	oidB := strings.TrimSpace(gitT(t, root, "rev-parse", "HEAD:b.md"))
	if n := count(t, db, `SELECT count(*) FROM sym_refs WHERE oid = ?`, oidA); n == 0 {
		t.Fatalf("precondition: want sym_refs row on oidA before GC")
	}
	writeFile(t, root, "a.md", "new gazelle\n")
	writeFile(t, root, "b.md", "new ibex\n")
	commitAll(t, root, "change")
	now := time.Now()
	if _, err := db.Exec(`UPDATE blobs SET last_seen = ? WHERE oid = ?`, now.Unix()-2*24*60*60, oidA); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE blobs SET last_seen = ? WHERE oid = ?`, now.Unix()-12*60*60, oidB); err != nil {
		t.Fatal(err)
	}
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"gazelle"}})
	if n := count(t, db, `SELECT count(*) FROM blobs WHERE oid = ?`, oidA); n != 0 {
		t.Errorf("blob unseen 2 days survived 24h GC")
	}
	if n := count(t, db, `SELECT count(*) FROM chunks WHERE oid = ?`, oidA); n != 0 {
		t.Errorf("chunks of a collected blob survived")
	}
	if n := count(t, db, `SELECT count(*) FROM symbols WHERE oid = ?`, oidA); n != 0 {
		t.Errorf("symbols of a collected blob survived")
	}
	if n := count(t, db, `SELECT count(*) FROM sym_refs WHERE oid = ?`, oidA); n != 0 {
		t.Errorf("sym_refs of a collected blob survived")
	}
	if n := count(t, db, `SELECT count(*) FROM blobs WHERE oid = ?`, oidB); n != 1 {
		t.Errorf("blob seen 12h ago was collected")
	}
}

func TestFTSFollowsGC(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "a.md", "unique wombatword\n")
	commitAll(t, root, "add")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"wombatword"}})
	db := openDB(t, root)
	oid := strings.TrimSpace(gitT(t, root, "rev-parse", "HEAD:a.md"))
	os.Remove(filepath.Join(root, "a.md"))
	commitAll(t, root, "rm")
	db.Exec(`UPDATE blobs SET last_seen = 0 WHERE oid = ?`, oid)
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	if n := count(t, db, `SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH 'wombatword'`); n != 0 {
		t.Errorf("full-text index kept %d rows of a collected blob", n)
	}
	if _, err := db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Errorf("integrity-check after GC: %v", err)
	}
}

func TestSameContentTwoPaths(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "one/x.md", "shared tapir text\n")
	writeFile(t, root, "two/x.md", "shared tapir text\n")
	commitAll(t, root, "add")
	out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"tapir"}})
	if !strings.Contains(out, "one/x.md:1") || !strings.Contains(out, "two/x.md:1") {
		t.Errorf("want hits at both paths:\n%s", out)
	}
	db := openDB(t, root)
	oid := strings.TrimSpace(gitT(t, root, "rev-parse", "HEAD:one/x.md"))
	if n := count(t, db, `SELECT count(*) FROM chunks WHERE oid = ?`, oid); n != 1 {
		t.Errorf("one blob at two paths chunked %d times", n)
	}
}

func TestOpenRebuildsCorruptAndOldSchema(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, ".agents/scratch/search.db", "this is not a database, just text that is long enough to be read as a header")
	out := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	if !strings.Contains(out, "was unreadable (or an older schema); rebuilt") || !strings.Contains(out, "README.md") {
		t.Errorf("corrupt file not rebuilt:\n%s", out)
	}
	db := openDB(t, root)
	if _, err := db.Exec(`UPDATE meta SET value = '1' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	out = mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	if !strings.Contains(out, "rebuilt") || !strings.Contains(out, "README.md") {
		t.Errorf("schema 1 not rebuilt:\n%s", out)
	}
}

func TestReconcilePopulatesSymbolsAndSymRefs(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "pkg/svc.go", "package pkg\n\ntype Runner interface {\n\tRun(name string) error\n}\n\ntype Worker struct{}\n\nfunc (w *Worker) Run(name string) error {\n\treturn helper(name)\n}\n\nfunc helper(s string) error {\n\treturn nil\n}\n")
	writeFile(t, root, "docs/arch.md", "# Arch\n\nCalls `Worker.Run` and `helper`.\n")
	commitAll(t, root, "add code and docs")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})

	db := openDB(t, root)
	var schema string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schema); err != nil || schema != "16" {
		t.Fatalf("schema = %q, err = %v; want 16", schema, err)
	}
	for _, tbl := range []string{"symbols", "sym_refs", "read_ledger", "session_meta", "co_activity", "vet_history", "watchdog_ring"} {
		if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl); n != 1 {
			t.Fatalf("missing table %s in search.db", tbl)
		}
	}
	oidGo := strings.TrimSpace(gitT(t, root, "rev-parse", "HEAD:pkg/svc.go"))
	symCount := count(t, db, `SELECT count(*) FROM symbols WHERE oid = ? AND body_hash != ''`, oidGo)
	if symCount < 4 {
		t.Fatalf("symbols count for pkg/svc.go = %d, want >= 4", symCount)
	}
	refCount := count(t, db, `SELECT count(*) FROM sym_refs WHERE oid = ? AND from_sym = 'Worker.Run' AND to_name = 'helper' AND confidence = 'EXTRACTED' AND weight = 1.0`, oidGo)
	if refCount != 1 {
		t.Fatalf("want 1 EXTRACTED call edge Worker.Run -> helper, got %d", refCount)
	}

	// Warm apply on unchanged blobs performs zero writes and leaves symbol counts intact.
	st, err := openStore(projectDB(root), os.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	view, _, err := gitView(root)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		changed, err := st.apply(source{project: root, dir: root, view: view})
		if err != nil || changed != 0 {
			t.Fatalf("warm apply: changed=%d, err=%v", changed, err)
		}
	}
	if got := count(t, db, `SELECT count(*) FROM symbols WHERE oid = ?`, oidGo); got != symCount {
		t.Errorf("symbols count changed after warm apply: got %d, want %d", got, symCount)
	}
}

func BenchmarkWarmApply(b *testing.B) {
	root := benchInitRepo(b)
	home := b.TempDir()
	benchWriteFile(b, root, "pkg/svc.go", "package pkg\n\ntype Runner interface {\n\tRun(name string) error\n}\n\ntype Worker struct{}\n\nfunc (w *Worker) Run(name string) error {\n\treturn helper(name)\n}\n\nfunc helper(s string) error {\n\treturn nil\n}\n")
	benchWriteFile(b, root, "docs/arch.md", "# Arch\n\nCalls `Worker.Run` and `helper`.\n")
	benchGit(b, root, "add", "-A")
	benchGit(b, root, "commit", "-q", "-m", "add code and docs")
	if err := Index(Options{Dir: root, Home: home}, io.Discard); err != nil {
		b.Fatalf("Index: %v", err)
	}
	st, err := openStore(projectDB(root), io.Discard)
	if err != nil {
		b.Fatal(err)
	}
	defer st.close()
	view, _, err := gitView(root)
	if err != nil {
		b.Fatal(err)
	}
	src := source{project: root, dir: root, view: view}
	b.ResetTimer()
	for range b.N {
		changed, err := st.apply(src)
		if err != nil || changed != 0 {
			b.Fatalf("warm apply: changed=%d, err=%v", changed, err)
		}
	}
}

func TestRefsOIDIndexAndBatchedLinkedRecords(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	writeFile(t, root, "a.go", "package main\n// see BUG-101\nfunc A() {}\n")
	writeFile(t, root, "b.go", "package main\n// see ADR-202\nfunc B() {}\n")
	commitAll(t, root, "add refs")
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"main"}})

	db := openDB(t, root)
	if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'refs_oid'`); n != 1 {
		t.Fatalf("missing refs_oid index on fresh v9 DB, count=%d", n)
	}
	if _, err := db.Exec(`DROP INDEX refs_oid`); err != nil {
		t.Fatalf("drop refs_oid: %v", err)
	}
	db.Close()

	st, err := openStore(projectDB(root), os.Stdout)
	if err != nil {
		t.Fatalf("reopen v9 store: %v", err)
	}
	defer st.close()
	var idxN int
	if err := st.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'refs_oid'`).Scan(&idxN); err != nil || idxN != 1 {
		t.Fatalf("ensureSchema did not idempotently recreate refs_oid: idxN=%d err=%v", idxN, err)
	}
	sc := &scope{st: st, projects: []string{root}}
	recs := sc.linkedRecordsForPaths(map[string]bool{"a.go": true, "b.go": true}, nil)
	if len(recs) != 2 || recs[0].ID != "ADR-202" || recs[1].ID != "BUG-101" {
		t.Fatalf("batched linkedRecordsForPaths = %+v, want [ADR-202, BUG-101]", recs)
	}
}
