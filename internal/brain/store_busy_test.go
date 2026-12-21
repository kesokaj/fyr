package brain

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestOpenReadOnlyBounded(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// Missing DB returns os.ErrNotExist.
	if st, _, err := openStoreReadOnlyBounded(home, 20); !errors.Is(err, os.ErrNotExist) {
		if st != nil {
			_ = st.close()
		}
		t.Fatalf("missing brain.db err = %v, want os.ErrNotExist", err)
	}

	// Empty home is refused.
	if _, _, err := openStoreReadOnlyBounded("", 20); !IsRefusal(err) {
		t.Fatalf("empty home err = %v, want refusal", err)
	}

	// Create a valid brain.db with one memory card.
	repoDir := repo(t)
	if _, err := Add(Options{Home: home, Dir: repoDir}, AddInput{
		Kind:  "adr",
		Title: "Bounded RO test",
		ID:    "ADR-901",
		Body:  strings.NewReader("body text"),
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	// Happy path read-only open; writes must fail.
	st, ver, err := openStoreReadOnlyBounded(home, 25)
	if err != nil {
		t.Fatalf("openStoreReadOnlyBounded: %v", err)
	}
	defer st.close()
	if ver != len(migrations) {
		t.Fatalf("ver = %d, want %d", ver, len(migrations))
	}
	var count int
	if err := st.db.QueryRow(`SELECT count(*) FROM records WHERE id = 'ADR-901'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count = %d (%v), want 1", count, err)
	}
	if _, err := st.db.Exec(`DELETE FROM records`); err == nil {
		t.Fatal("openStoreReadOnlyBounded unexpectedly allowed DELETE")
	}

	// Symlinked brain.db is refused.
	symHome := t.TempDir()
	symPath := Path(symHome)
	if err := os.MkdirAll(filepath.Dir(symPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(Path(home), symPath); err != nil {
		t.Fatal(err)
	}
	if sst, _, err := openStoreReadOnlyBounded(symHome, 25); !IsRefusal(err) {
		if sst != nil {
			_ = sst.close()
		}
		t.Fatalf("symlink brain.db err = %v, want refusal", err)
	}

	// Close prior RO handle and switch to DELETE journal mode so BEGIN EXCLUSIVE
	// blocks readers with SQLITE_BUSY, proving openStoreReadOnlyBounded and
	// ReprimeHookBounded return fast without entering the 10s openWait retry loop.
	if err := st.close(); err != nil {
		t.Fatal(err)
	}
	lockDB, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(Path(home), 50))
	if err != nil {
		t.Fatal(err)
	}
	defer lockDB.Close()
	if _, err := lockDB.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatalf("PRAGMA journal_mode=DELETE: %v", err)
	}
	if _, err := lockDB.Exec(`BEGIN EXCLUSIVE`); err != nil {
		t.Fatalf("BEGIN EXCLUSIVE: %v", err)
	}
	defer func() { _, _ = lockDB.Exec(`ROLLBACK`) }()

	start := time.Now()
	if bst, _, err := openStoreReadOnlyBounded(home, 20); err == nil {
		_ = bst.close()
		t.Fatal("openStoreReadOnlyBounded succeeded under BEGIN EXCLUSIVE, want SQLITE_BUSY")
	} else if !sqliteutil.IsBusy(err) {
		t.Fatalf("openStoreReadOnlyBounded under BEGIN EXCLUSIVE err = %v, want SQLITE_BUSY", err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("openStoreReadOnlyBounded busy return took %v, want <= 250ms (no 10s openWait)", elapsed)
	}

	startReprime := time.Now()
	_, _, rerr := ReprimeHookBounded(context.Background(), Options{Home: home, Dir: repoDir}, 20)
	if !sqliteutil.IsBusy(rerr) {
		t.Fatalf("ReprimeHookBounded under BEGIN EXCLUSIVE err = %v, want SQLITE_BUSY", rerr)
	}
	if elapsed := time.Since(startReprime); elapsed > 250*time.Millisecond {
		t.Fatalf("ReprimeHookBounded busy return took %v, want <= 250ms", elapsed)
	}
}
