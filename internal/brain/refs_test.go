package brain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D30: `fyr search --refs` and `--open` answer from records too, since the
// trail is records: the skills ask `--refs <path> --kind bug` before
// touching an area.
func TestRefsFindsRecordsNamingAPathOrID(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	o := opts(dir, home)
	b1 := add(t, o, "bug", "export race", "The bug was in `internal/brain/export.go:120`; see ADR-063.")
	add(t, o, "bug", "unrelated", "Nothing about it: internal/brain/exports.go is another file.")
	c := add(t, o, "change", "a change", "Touched internal/brain/export.go and fixed "+b1+".")

	hits, err := Refs(o, "internal/brain/export.go", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(hits); got != b1+" "+c && got != c+" "+b1 {
		t.Errorf("records naming the path: %q", got)
	}
	hits, _ = Refs(o, "internal/brain/export.go", "bug", 10)
	if got := ids(hits); got != b1 {
		t.Errorf("--kind bug: %q", got)
	}
	// An ID: its own record first, then the records naming it.
	hits, _ = Refs(o, b1, "", 10)
	if got := ids(hits); got != b1+" "+c {
		t.Errorf("refs of %s: %q", b1, got)
	}
	// Whole names only: a longer neighbour is not the ref, a "./" prefix and
	// a line number are.
	d := add(t, o, "bug", "neighbours", "See internal/brain/export.go.bak and cmd/internal/brain/export.go, and "+b1+"0 too.")
	e := add(t, o, "bug", "dot slash", "Broke in ./internal/brain/export.go:12 again.")
	hits, _ = Refs(o, "internal/brain/export.go", "bug", 10)
	if got := ids(hits); strings.Contains(got, d) || !strings.Contains(got, e) {
		t.Errorf("whole-name matching: %q (neighbours %s must not match, ./ %s must)", got, d, e)
	}
	hits, _ = Refs(o, b1, "", 10)
	if strings.Contains(ids(hits), d) {
		t.Errorf("%s matched %s0: %q", b1, b1, ids(hits))
	}
	// A directory with a trailing slash matches every path under it.
	hits, _ = Refs(o, "internal/brain/", "", 10)
	if len(hits) != 5 {
		t.Errorf("refs of a directory: %q", ids(hits))
	}
}

func TestOpenRecords(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	o := opts(dir, home)
	open := add(t, o, "bug", "still broken", "x")
	fixed := add(t, o, "bug", "done", "x", "status", "fixed")
	plan := add(t, o, "plan", "a plan", "- [ ] left")
	hits, err := OpenRecords(o, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	got := ids(hits)
	if !strings.Contains(got, open) || !strings.Contains(got, plan) || strings.Contains(got, fixed) {
		t.Errorf("open records: %q", got)
	}
	hits, _ = OpenRecords(o, "plan", 10)
	if ids(hits) != plan {
		t.Errorf("--kind plan: %q", ids(hits))
	}
}

func ids(hits []Hit) string {
	var out []string
	for _, h := range hits {
		out = append(out, h.ID)
	}
	return strings.Join(out, " ")
}

// D31: among near-equal matches the newer record ranks first; a clearly
// better older match still wins.
func TestSearchPrefersTheNewerOfNearEqualRecords(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	old := opts(dir, home)
	old.Now = func() time.Time { return time.Now().AddDate(0, -2, 0) }
	o := opts(dir, home)
	o.Now = time.Now
	a := add(t, old, "bug", "zebra crossing broke", "the zebra crossing broke again")
	b := add(t, o, "bug", "zebra crossing broke", "the zebra crossing broke again")
	hits, err := Search(o, []string{"zebra", "crossing"}, "", 10)
	if err != nil || len(hits) != 2 || hits[0].ID != b {
		t.Fatalf("the newer of two equal records first: %q %v (old %s, new %s)", ids(hits), err, a, b)
	}
	c := add(t, old, "bug", "okapi okapi okapi", "okapi okapi okapi okapi okapi")
	add(t, o, "bug", "something else", "a long body that mentions an okapi once among many other words of no interest at all here")
	hits, _ = Search(o, []string{"okapi"}, "", 10)
	if len(hits) == 0 || hits[0].ID != c {
		t.Errorf("a clearly better older match still ranks first: %q", ids(hits))
	}
}

// D32: `fyr status` dates the last retro from the global retro records too;
// with no store it creates none.
func TestLastRetro(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if _, ok := LastRetro(home); ok {
		t.Fatal("no store, no retro")
	}
	if _, err := os.Lstat(Path(home)); !os.IsNotExist(err) {
		t.Fatalf("LastRetro created a store: %v", err)
	}
	g := Options{Home: home, Dir: t.TempDir(), Global: true, Now: func() time.Time { return fixed }}
	if _, err := Add(g, AddInput{Kind: "retro", Title: "Retro index — x (2026-10-25)", Project: "/p/x", Body: strings.NewReader("{}")}); err != nil {
		t.Fatal(err)
	}
	got, ok := LastRetro(home)
	if !ok || got.Format("2006-01-02") != "2026-10-25" {
		t.Errorf("LastRetro = %v, %v", got, ok)
	}
}

// D31's weight is at most 10%: a record dated after now gets no more.
func TestRecencyWeightIsCapped(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	future := opts(dir, home)
	future.Now = func() time.Time { return time.Now().AddDate(5, 0, 0) }
	o := opts(dir, home)
	o.Now = time.Now
	f := add(t, future, "bug", "gnu gnu gnu", "a long body that names the gnu once among many other words of no interest")
	g := add(t, o, "bug", "gnu gnu gnu gnu", "gnu gnu gnu gnu gnu gnu")
	hits, _ := Search(o, []string{"gnu"}, "", 10)
	if len(hits) != 2 || hits[0].ID != g {
		t.Errorf("a future-dated weaker match outranked the better one: %q (future %s)", ids(hits), f)
	}
}

// Regression: brain.Refs uses a SetMaxOpenConns(1) SQLite pool and must close
// its FTS cursor before decorateMemoryHits issues st.db.QueryRow. When matches
// exceed limit and a memory hit is in the returned slice (or ownHits already
// fills limit for a memory ID), leaving defer rows.Close() pending deadlocks.
func TestRefsDoesNotDeadlockWithMemoryHitAtLimit(t *testing.T) {
	t.Parallel()
	dir, home := repo(t), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "target.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	day := func(d int) Options {
		o := opts(dir, home)
		o.Now = func() time.Time { return fixed.AddDate(0, 0, d) }
		return o
	}

	// Three records name TestInitProjectRootDocs; the newest two include a
	// stale memory record so limit=2 exits the FTS loop before EOF while
	// decorateMemoryHits queries st.db for the memory record's body/updated.
	memID, err := MemoryAdd(day(3), MemoryEntry{
		Type:        "procedural",
		Name:        "init-project-root-docs",
		Description: "Covers TestInitProjectRootDocs",
	}, strings.NewReader("See TestInitProjectRootDocs in target.go sha256:0000000"))
	if err != nil {
		t.Fatal(err)
	}
	add(t, day(2), "plan", "plan referencing target", "Covers TestInitProjectRootDocs and "+memID+".")
	add(t, day(1), "bug", "older bug referencing target", "Also mentions TestInitProjectRootDocs.")

	runWithTimeout := func(t *testing.T, ref string, limit int) []Hit {
		t.Helper()
		type res struct {
			hits []Hit
			err  error
		}
		ch := make(chan res, 1)
		go func() {
			hits, err := Refs(day(3), ref, "", limit)
			ch <- res{hits, err}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("Refs(%q, %d) error: %v", ref, limit, r.err)
			}
			return r.hits
		case <-time.After(3 * time.Second):
			t.Fatalf("brain.Refs(%q, %d) deadlocked on SetMaxOpenConns(1) with open rows during decorateMemoryHits", ref, limit)
			return nil
		}
	}

	t.Run("fts_hits_at_limit_with_memory", func(t *testing.T) {
		hits := runWithTimeout(t, "TestInitProjectRootDocs", 2)
		if len(hits) != 2 {
			t.Fatalf("len(hits) = %d (%q), want 2", len(hits), ids(hits))
		}
		var gotMem *Hit
		for i := range hits {
			if hits[i].ID == memID {
				gotMem = &hits[i]
			}
		}
		if gotMem == nil {
			t.Fatalf("memory hit %s missing from %q", memID, ids(hits))
		}
		if !strings.Contains(gotMem.Title, "[STALE: target.go") {
			t.Errorf("memory hit Title = %q, want [STALE: target.go ...] decoration", gotMem.Title)
		}
	})

	t.Run("own_memory_hit_fills_limit", func(t *testing.T) {
		hits := runWithTimeout(t, memID, 1)
		if len(hits) != 1 || hits[0].ID != memID {
			t.Fatalf("Refs(%q, 1) = %q, want [%s]", memID, ids(hits), memID)
		}
		if !strings.Contains(hits[0].Title, "[STALE: target.go") {
			t.Errorf("own memory hit Title = %q, want [STALE: target.go ...] decoration", hits[0].Title)
		}
	})
}
