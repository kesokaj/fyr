package metrics

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestIngestedThroughMissingDB(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	got, err := IngestedThrough(home, "conv-123")
	if err != nil {
		t.Fatalf("IngestedThrough missing DB: err = %v, want nil", err)
	}
	if !got.IsZero() {
		t.Fatalf("IngestedThrough missing DB: got %v, want zero", got)
	}
	if m, err := LoadIngestedMap(home); err != nil || len(m) != 0 {
		t.Fatalf("LoadIngestedMap missing DB = (%v, %v), want empty", m, err)
	}
	if _, err := os.Stat(Path(home)); !os.IsNotExist(err) {
		t.Fatalf("IngestedThrough created metrics.db: stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, harness.StateDir)); !os.IsNotExist(err) {
		t.Fatalf("IngestedThrough created state dir: stat err = %v", err)
	}
}

func TestIngestedThroughInvalidConvID(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, id := range []string{"", ".", "..", "a/b", `a\b`, "../escape"} {
		got, err := IngestedThrough(home, id)
		if err != nil || !got.IsZero() {
			t.Errorf("IngestedThrough(%q) = (%v, %v), want (zero, nil)", id, got, err)
		}
	}
}

func TestIngestedThroughLookupAndReadOnly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dbPath := Path(home)
	s := openT(t, dbPath)
	const wantMilli int64 = 1730000123456
	srcOK := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "conv-ok.db")
	srcZero := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "conv-zero.db")
	srcOther := filepath.Join(home, harness.StateDir, "other.jsonl")
	for _, row := range []struct {
		src   string
		mtime int64
	}{
		{srcOK, wantMilli},
		{srcZero, 0},
		{srcOther, wantMilli},
	} {
		if _, err := s.db.Exec(
			`INSERT INTO ingest_state(source, size, mtime, offset) VALUES(?, ?, ?, ?)`,
			row.src, 100, row.mtime, 0,
		); err != nil {
			t.Fatalf("insert ingest_state: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	beforeEntries, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}

	got, err := IngestedThrough(home, "conv-ok")
	if err != nil {
		t.Fatalf("IngestedThrough(conv-ok): %v", err)
	}
	want := time.UnixMilli(wantMilli).UTC()
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("IngestedThrough(conv-ok) = %v (%s), want %v (UTC)", got, got.Location(), want)
	}

	if gotZero, err := IngestedThrough(home, "conv-zero"); err != nil || !gotZero.IsZero() {
		t.Fatalf("IngestedThrough(conv-zero) = (%v, %v), want (zero, nil)", gotZero, err)
	}
	if gotAbsent, err := IngestedThrough(home, "conv-absent"); err != nil || !gotAbsent.IsZero() {
		t.Fatalf("IngestedThrough(conv-absent) = (%v, %v), want (zero, nil)", gotAbsent, err)
	}

	ingMap, err := LoadIngestedMap(home)
	if err != nil {
		t.Fatalf("LoadIngestedMap: %v", err)
	}
	if len(ingMap) != 1 || !ingMap["conv-ok"].Equal(want) {
		t.Fatalf("LoadIngestedMap = %v, want {conv-ok: %v}", ingMap, want)
	}

	afterEntries, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEntries) != len(beforeEntries) {
		t.Fatalf("state dir entries changed: before=%d after=%d", len(beforeEntries), len(afterEntries))
	}
}

func TestIngestedThroughSymlinkedHome(t *testing.T) {
	t.Parallel()
	realHome := t.TempDir()
	linkParent := t.TempDir()
	linkHome := filepath.Join(linkParent, "home-link")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	s := openT(t, Path(realHome))
	const tsReal int64 = 1731000000123
	const tsLink int64 = 1732000000456
	realSrc := filepath.Join(realHome, ".gemini", "antigravity-cli", "conversations", "conv-real.db")
	linkSrc := filepath.Join(linkHome, ".gemini", "antigravity-cli", "conversations", "conv-link.db")
	dupReal := filepath.Join(realHome, ".gemini", "antigravity-cli", "conversations", "conv-both.db")
	dupLink := filepath.Join(linkHome, ".gemini", "antigravity-cli", "conversations", "conv-both.db")
	for _, row := range []struct {
		src   string
		mtime int64
	}{
		{realSrc, tsReal},
		{linkSrc, tsLink},
		{dupReal, tsReal},
		{dupLink, tsLink},
	} {
		if _, err := s.db.Exec(
			`INSERT INTO ingest_state(source, size, mtime, offset) VALUES(?, ?, ?, ?)`,
			row.src, 50, row.mtime, 0,
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	gotReal, err := IngestedThrough(linkHome, "conv-real")
	if err != nil || !gotReal.Equal(time.UnixMilli(tsReal).UTC()) {
		t.Fatalf("IngestedThrough(linkHome, conv-real) = (%v, %v), want %v", gotReal, err, time.UnixMilli(tsReal).UTC())
	}
	gotLink, err := IngestedThrough(linkHome, "conv-link")
	if err != nil || !gotLink.Equal(time.UnixMilli(tsLink).UTC()) {
		t.Fatalf("IngestedThrough(linkHome, conv-link) = (%v, %v), want %v", gotLink, err, time.UnixMilli(tsLink).UTC())
	}
	ingMap, err := LoadIngestedMap(linkHome)
	if err != nil {
		t.Fatalf("LoadIngestedMap: %v", err)
	}
	if !ingMap["conv-both"].Equal(time.UnixMilli(tsLink).UTC()) {
		t.Fatalf("LoadIngestedMap conv-both = %v, want max %v", ingMap["conv-both"], time.UnixMilli(tsLink).UTC())
	}
}

func TestIngestedThroughMissingTable(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dbPath := Path(home)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE other(id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := IngestedThrough(home, "conv-1")
	if err != nil || !got.IsZero() {
		t.Fatalf("IngestedThrough without ingest_state table = (%v, %v), want (zero, nil)", got, err)
	}
	if m, err := LoadIngestedMap(home); err != nil || len(m) != 0 {
		t.Fatalf("LoadIngestedMap without ingest_state table = (%v, %v), want empty", m, err)
	}
}

func TestIngestedThroughRealIngestRoundTrip(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	s := openT(t, Path(home))
	r := ingestT(t, s, Options{Home: home})
	if r.Sessions != 2 || len(r.Failed) != 0 {
		t.Fatalf("Ingest = %+v, want 2 sessions, 0 failed", r)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	wantC1 := time.Date(2026, 10, 8, 10, 5, 0, 0, time.UTC)
	wantC2 := time.Date(2026, 10, 8, 10, 4, 0, 0, time.UTC)

	gotC1, err := IngestedThrough(home, "C1")
	if err != nil || !gotC1.Equal(wantC1) {
		t.Fatalf("IngestedThrough(C1) = (%v, %v), want %v", gotC1, err, wantC1)
	}
	gotC2, err := IngestedThrough(home, "C2")
	if err != nil || !gotC2.Equal(wantC2) {
		t.Fatalf("IngestedThrough(C2) = (%v, %v), want %v", gotC2, err, wantC2)
	}
	m, err := LoadIngestedMap(home)
	if err != nil {
		t.Fatalf("LoadIngestedMap: %v", err)
	}
	if !m["C1"].Equal(wantC1) || !m["C2"].Equal(wantC2) {
		t.Fatalf("LoadIngestedMap = %v, want C1=%v C2=%v", m, wantC1, wantC2)
	}
}
