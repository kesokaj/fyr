package search

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRefuseOutsideCheckout(t *testing.T) {
	t.Parallel()
	_, err := runSearch(t, Options{Dir: t.TempDir(), Words: []string{"x"}})
	if err == nil || err.Error() != "search: not inside a git checkout; use grep" {
		t.Errorf("got %v", err)
	}
}

func TestRefuseNotIgnored(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	writeFile(t, root, ".gitignore", "")
	commitAll(t, root, "unignore")
	_, err := runSearch(t, Options{Dir: root, Words: []string{"demo"}})
	if err == nil || !strings.Contains(err.Error(), "is not gitignored") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agents")); !os.IsNotExist(err) {
		t.Errorf("a refused run created .agents: %v", err)
	}
}

func TestRefuseSymlinkedScratch(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	elsewhere := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".agents"), 0o755)
	if err := os.Symlink(elsewhere, filepath.Join(root, ".agents", "scratch")); err != nil {
		t.Fatal(err)
	}
	_, err := runSearch(t, Options{Dir: root, Words: []string{"demo"}})
	if err == nil || !strings.Contains(err.Error(), ".agents/scratch is a symlink") {
		t.Errorf("got %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("wrote through the symlink: %v", entries)
	}
}

func TestBusyRefusesNotStale(t *testing.T) {
	root := newRepo(t)
	home := t.TempDir()
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	old := busyTimeoutMS
	busyTimeoutMS = 200
	t.Cleanup(func() { busyTimeoutMS = old })
	holder := openDB(t, root)
	holder.SetMaxOpenConns(1)
	if _, err := holder.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	// The condition must hold: a change the next search has to write.
	writeFile(t, root, "README.md", "# demo\n\nfresh pangolin\n")
	out, err := runSearch(t, Options{Dir: root, Home: home, Words: []string{"pangolin"}})
	if err == nil || err.Error() != errBusy.Error() {
		t.Fatalf("want errBusy, got %v\n%s", err, out)
	}
	if strings.Contains(out, "README.md") {
		t.Errorf("a busy search printed an answer:\n%s", out)
	}
	holder.Exec(`ROLLBACK`)
}

// A search of an unchanged tree takes no write lock, so it answers while
// another connection holds one (SPEC-fyr-search § Freshness 6; SD20 of the
// 2026-10-27 audit: a per-query insert into the project database's
// projects table, which nothing reads, took the lock).
func TestUnchangedSearchTakesNoWriteLock(t *testing.T) {
	root := newRepo(t)
	home := t.TempDir()
	mustSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	old := busyTimeoutMS
	busyTimeoutMS = 200
	t.Cleanup(func() { busyTimeoutMS = old })
	holder := openDB(t, root)
	holder.SetMaxOpenConns(1)
	if _, err := holder.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer holder.Exec(`ROLLBACK`)
	out, err := runSearch(t, Options{Dir: root, Home: home, Words: []string{"demo"}})
	if err != nil {
		t.Fatalf("an unchanged search under a held write lock: %v\n%s", err, out)
	}
	if !strings.Contains(out, "README.md") {
		t.Errorf("no answer:\n%s", out)
	}
}

// TestHelperIndex is not a test: TestConcurrentReconcile runs this binary as
// a subprocess with SEARCH_HELPER_DIR set.
func TestHelperIndex(t *testing.T) {
	dir := os.Getenv("SEARCH_HELPER_DIR")
	if dir == "" {
		t.Skip("helper process")
	}
	var out bytes.Buffer
	if err := Index(Options{Dir: dir, Home: os.Getenv("SEARCH_HELPER_HOME")}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}

func TestConcurrentReconcile(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()
	for i := 0; i < 200; i++ {
		writeFile(t, root, filepath.Join("docs", "n", "f"+strconv.Itoa(i)+".md"), "# note\n\nbody "+strconv.Itoa(i)+"\n")
	}
	commitAll(t, root, "many")
	var cmds []*exec.Cmd
	var outs []*bytes.Buffer
	for i := 0; i < 2; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestHelperIndex$", "-test.v")
		c.Env = append(os.Environ(), "SEARCH_HELPER_DIR="+root, "SEARCH_HELPER_HOME="+home)
		b := &bytes.Buffer{}
		c.Stdout, c.Stderr = b, b
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds, outs = append(cmds, c), append(outs, b)
	}
	for i, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Errorf("process %d: %v\n%s", i, err, outs[i])
		}
	}
	db := openDB(t, root)
	if n := count(t, db, `SELECT count(*) FROM files`); n != 202 {
		t.Errorf("one index with 202 files wanted, got %d", n)
	}
}

func TestArgumentErrors(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	for _, o := range []Options{
		{Dir: root, Words: []string{"x"}, Limit: 51},
		{Dir: root, Words: []string{"x"}, Limit: -1},
		{Dir: root, Words: []string{"x"}, Kind: "nope"},
		{Dir: root, Words: []string{"x"}, Refs: "BUG-001"},
		{Dir: root, Refs: "BUG-001", Open: true},
		{Dir: root},
	} {
		if _, err := runSearch(t, o); err == nil || !strings.Contains(err.Error(), "see fyr help") {
			t.Errorf("%+v: got %v", o, err)
		}
	}
}

// The first open of a new index waits for a lock another connection holds,
// as every later open does. Switching a new file to WAL upgrades a read
// transaction to a write, and SQLite answers that upgrade SQLITE_BUSY at
// once, without its busy handler: two first runs on one checkout failed
// "index busy" after 0.01 s (TestConcurrentReconcile, about 1 run in 9).
func TestFirstOpenWaitsForALock(t *testing.T) {
	old := busyTimeoutMS
	busyTimeoutMS = 5000
	t.Cleanup(func() { busyTimeoutMS = old })
	path := filepath.Join(t.TempDir(), "search.db")
	holder, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	// The condition must hold: a file not yet in WAL mode, and a write lock
	// held on it.
	var mode string
	if err := holder.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal mode %q, %v", mode, err)
	}
	if _, err := holder.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() { holder.Exec(`ROLLBACK`) })
	began := time.Now()
	s, err := openStore(path, io.Discard)
	if err != nil {
		t.Fatalf("after %v: %v", time.Since(began), err)
	}
	s.close()
}

func seedHealthySearchDB(t *testing.T, path string) {
	t.Helper()
	s, err := openStore(path, io.Discard)
	if err != nil {
		t.Fatalf("seed openStore: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO read_ledger VALUES ('conv-busy', 0, 'keep.go', 1, 20, 'sha', 1, 2, 100)`); err != nil {
		s.close()
		t.Fatalf("seed read_ledger: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES ('conv-busy', 2, 512, 4, 128)`); err != nil {
		s.close()
		t.Fatalf("seed session_meta: %v", err)
	}
	if err := s.close(); err != nil {
		t.Fatalf("seed close: %v", err)
	}
}

func lockSearchDBExclusive(t *testing.T, path string) (*sql.DB, func()) {
	t.Helper()
	holder, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	holder.SetMaxOpenConns(1)
	if _, err := holder.Exec(`PRAGMA locking_mode = EXCLUSIVE`); err != nil {
		holder.Close()
		t.Fatalf("locking_mode=EXCLUSIVE: %v", err)
	}
	if _, err := holder.Exec(`BEGIN EXCLUSIVE`); err != nil {
		holder.Close()
		t.Fatalf("BEGIN EXCLUSIVE: %v", err)
	}
	if _, err := holder.Exec(`UPDATE meta SET value = value WHERE key = 'schema'`); err != nil {
		holder.Close()
		t.Fatalf("exclusive write: %v", err)
	}
	unlock := func() {
		_, _ = holder.Exec(`ROLLBACK`)
		_, _ = holder.Exec(`PRAGMA locking_mode = NORMAL`)
		_, _ = holder.Exec(`SELECT 1`)
		_ = holder.Close()
	}
	return holder, unlock
}

func assertHealthySearchDBIntact(t *testing.T, path string) {
	t.Helper()
	s, err := openStore(path, io.Discard)
	if err != nil {
		t.Fatalf("reopen after unlock: %v", err)
	}
	defer s.close()
	var ledgerHits, metaTurns int
	if err := s.db.QueryRow(`SELECT hit_count FROM read_ledger WHERE conversation_id = 'conv-busy'`).Scan(&ledgerHits); err != nil || ledgerHits != 2 {
		t.Fatalf("read_ledger lost or altered after SQLITE_BUSY: hits=%d err=%v", ledgerHits, err)
	}
	if err := s.db.QueryRow(`SELECT turn_count FROM session_meta WHERE conversation_id = 'conv-busy'`).Scan(&metaTurns); err != nil || metaTurns != 4 {
		t.Fatalf("session_meta lost or altered after SQLITE_BUSY: turns=%d err=%v", metaTurns, err)
	}
}

// Transient or sustained SQLITE_BUSY during openStore must NEVER delete a
// healthy search.db or wipe behavioral tables (read_ledger, session_meta).
func TestOpenStoreBusyPreservesHealthyDB(t *testing.T) {
	old := busyTimeoutMS
	busyTimeoutMS = 100
	t.Cleanup(func() { busyTimeoutMS = old })

	// 1. Transient busy releasing between meta probe (~100ms) and sqlite_master fallback (~200ms).
	path := filepath.Join(t.TempDir(), "search.db")
	seedHealthySearchDB(t, path)
	holder, unlock := lockSearchDBExclusive(t, path)
	done := make(chan struct{})
	time.AfterFunc(140*time.Millisecond, func() {
		unlock()
		close(done)
	})
	var out bytes.Buffer
	s, err := openStore(path, &out)
	<-done
	holder.Close()
	if s != nil {
		s.close()
	}
	if err != nil && !errors.Is(err, errBusy) {
		t.Fatalf("transient busy openStore err = %v, want nil or errBusy", err)
	}
	if strings.Contains(out.String(), "rebuilt") {
		t.Fatalf("transient SQLITE_BUSY triggered destructive rebuild:\n%s", out.String())
	}
	assertHealthySearchDBIntact(t, path)

	// 2. Sustained busy returns errBusy and never deletes the DB; canceled ctx propagates directly.
	path2 := filepath.Join(t.TempDir(), "search2.db")
	seedHealthySearchDB(t, path2)
	holder2, unlock2 := lockSearchDBExclusive(t, path2)
	var out2 bytes.Buffer
	s2, err2 := openStore(path2, &out2)
	if s2 != nil {
		s2.close()
	}
	if !errors.Is(err2, errBusy) {
		unlock2()
		holder2.Close()
		t.Fatalf("sustained busy openStore err = %v, want errBusy", err2)
	}
	if out2.Len() != 0 {
		unlock2()
		holder2.Close()
		t.Fatalf("sustained busy wrote unexpected rebuild note: %q", out2.String())
	}
	unlock2()
	holder2.Close()
	assertHealthySearchDBIntact(t, path2)

	// Canceled context propagates ctx.Err() directly from ensureSchemaCtx.
	s3, err := openStore(path2, io.Discard)
	if err != nil {
		t.Fatalf("open for ctx check: %v", err)
	}
	defer s3.close()
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s3.ensureSchemaCtx(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ensureSchemaCtx(canceled) = %v, want context.Canceled", err)
	}
}
