package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/kesokaj/fyr/internal/metrics"
)

func TestDecodeOneMetricsLineRejectsNullAndInvalidRows(t *testing.T) {
	t.Parallel()

	badCases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "missing row field", raw: `{"table":"sessions"}`, want: "missing row"},
		{name: "null row", raw: `{"table":"sessions","row":null}`, want: "missing row"},
		{name: "padded null row", raw: `{"table":"sessions","row":  null  }`, want: "missing row"},
		{name: "null row on background_runs", raw: `{"table":"background_runs","row":null}`, want: "missing row"},
		{name: "non-object row string", raw: `{"table":"sessions","row":"bad"}`, want: "cannot unmarshal"},
		{name: "unknown table", raw: `{"table":"nope","row":{"id":"1"}}`, want: "unknown metrics table"},
		{name: "malformed json", raw: `{not-json`, want: "invalid character"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out metrics.SanitizedMetricsExport
			err := decodeOneMetricsLine([]byte(tc.raw), &out)
			if err == nil {
				t.Fatalf("decodeOneMetricsLine(%s) = nil, want error containing %q (out=%+v)", tc.raw, tc.want, out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("decodeOneMetricsLine(%s) error = %q, want substring %q", tc.raw, err.Error(), tc.want)
			}
		})
	}

	t.Run("valid session row decodes cleanly", func(t *testing.T) {
		t.Parallel()
		var out metrics.SanitizedMetricsExport
		raw := `{"table":"sessions","row":{"id":"s1","repo_id":"git:github.com/org/alpha","vendor":"agy"}}`
		if err := decodeOneMetricsLine([]byte(raw), &out); err != nil {
			t.Fatalf("decodeOneMetricsLine(valid) unexpected error: %v", err)
		}
		if len(out.Sessions) != 1 || out.Sessions[0].ID != "s1" || out.Sessions[0].RepoID != "git:github.com/org/alpha" {
			t.Fatalf("decoded sessions = %+v, want 1 row with id=s1", out.Sessions)
		}
	})
}

func TestCopyMetricsSnapshotHandlesWALErrors(t *testing.T) {
	t.Parallel()

	t.Run("copies db without wal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		src := filepath.Join(dir, "metrics.db")
		dst := filepath.Join(dir, "snap.db")
		if err := os.WriteFile(src, []byte("db-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := copyMetricsSnapshot(src, dst); err != nil {
			t.Fatalf("copyMetricsSnapshot(no wal) = %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || string(got) != "db-bytes" {
			t.Fatalf("copied db = %q, err=%v; want db-bytes", got, err)
		}
		if _, err := os.Lstat(dst + "-wal"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected dst -wal file: err=%v", err)
		}
	})

	t.Run("copies db and regular wal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		src := filepath.Join(dir, "metrics.db")
		dst := filepath.Join(dir, "snap.db")
		if err := os.WriteFile(src, []byte("db-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src+"-wal", []byte("wal-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := copyMetricsSnapshot(src, dst); err != nil {
			t.Fatalf("copyMetricsSnapshot(with wal) = %v", err)
		}
		gotWal, err := os.ReadFile(dst + "-wal")
		if err != nil || string(gotWal) != "wal-bytes" {
			t.Fatalf("copied wal = %q, err=%v; want wal-bytes", gotWal, err)
		}
	})

	t.Run("refuses symlink wal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		src := filepath.Join(dir, "metrics.db")
		dst := filepath.Join(dir, "snap.db")
		target := filepath.Join(dir, "outside.wal")
		if err := os.WriteFile(src, []byte("db-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, src+"-wal"); err != nil {
			t.Fatal(err)
		}
		if err := copyMetricsSnapshot(src, dst); err == nil {
			t.Fatal("copyMetricsSnapshot accepted symlink -wal, want error")
		}
	})

	t.Run("returns non-ErrNotExist Lstat error on wal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		// A 253-byte filename is valid (<= NAME_MAX=255), while appending "-wal"
		// produces 257 bytes so os.Lstat(src+"-wal") deterministically returns
		// ENAMETOOLONG (a non-ErrNotExist error) without relying on permissions.
		longBase := strings.Repeat("m", 253)
		src := filepath.Join(dir, longBase)
		dst := filepath.Join(dir, "snap.db")
		if err := os.WriteFile(src, []byte("db-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := copyMetricsSnapshot(src, dst)
		if err == nil {
			t.Fatal("copyMetricsSnapshot swallowed ENAMETOOLONG from -wal Lstat, want error")
		}
		if !errors.Is(err, syscall.ENAMETOOLONG) {
			t.Fatalf("copyMetricsSnapshot error = %v, want ENAMETOOLONG", err)
		}
	})
}
