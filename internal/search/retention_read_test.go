package search

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

func retentionWriteSummariesDB(t *testing.T, home, ddl string, inserts []string) string {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dsn(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		db.Close()
		t.Fatalf("create table: %v", err)
	}
	for _, q := range inserts {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			t.Fatalf("insert %q: %v", q, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	return dir
}

func retentionRunGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestConversationWorkspaceRootMissingAndInvalid(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root, exists, err := ConversationWorkspaceRoot(home, "conv-1")
	if err != nil || exists || root != "" {
		t.Fatalf("missing DB = (%q, %v, %v), want (\"\", false, nil)", root, exists, err)
	}
	if _, err := os.Stat(filepath.Join(home, harness.StateDir)); !os.IsNotExist(err) {
		t.Fatalf("ConversationWorkspaceRoot created state dir: %v", err)
	}
	for _, id := range []string{"", ".", "..", "a/b", `a\b`} {
		r, ex, err := ConversationWorkspaceRoot(home, id)
		if err != nil || ex || r != "" {
			t.Errorf("invalid id %q = (%q, %v, %v), want (\"\", false, nil)", id, r, ex, err)
		}
	}
}

func TestConversationWorkspaceRootResolution(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	base := t.TempDir()
	mainRepo := filepath.Join(base, "repo")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	retentionRunGit(t, mainRepo, "init", "-q")
	if err := os.WriteFile(filepath.Join(mainRepo, "a.txt"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	retentionRunGit(t, mainRepo, "add", "a.txt")
	retentionRunGit(t, mainRepo, "commit", "-q", "-m", "init")
	wtDir := filepath.Join(base, "wt-1")
	retentionRunGit(t, mainRepo, "worktree", "add", "-q", "-b", "feat", wtDir)

	plainDir := filepath.Join(base, "plain")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goneDir := filepath.Join(base, "gone-project")

	ddl := `CREATE TABLE conversation_summaries (
		conversation_id TEXT,
		last_modified_time TEXT,
		workspace_uris TEXT
	)`
	ts := "2026-11-20 12:00:00+00:00"
	dbDir := retentionWriteSummariesDB(t, home, ddl, []string{
		`INSERT INTO conversation_summaries VALUES('conv-wt', '` + ts + `', '["file://` + filepath.ToSlash(wtDir) + `"]')`,
		`INSERT INTO conversation_summaries VALUES('conv-plain', '` + ts + `', '["file://` + filepath.ToSlash(plainDir) + `"]')`,
		`INSERT INTO conversation_summaries VALUES('conv-gone', '` + ts + `', '["file://` + filepath.ToSlash(goneDir) + `"]')`,
		`INSERT INTO conversation_summaries VALUES('conv-global-empty', '` + ts + `', '[]')`,
		`INSERT INTO conversation_summaries VALUES('conv-global-blank', '` + ts + `', '')`,
		`INSERT INTO conversation_summaries VALUES('conv-nonfile', '` + ts + `', '["https://example.com/ws"]')`,
	})
	before := listDir(t, dbDir)

	wantMain, err := filepath.EvalSymlinks(mainRepo)
	if err != nil {
		wantMain = mainRepo
	}

	r, ex, err := ConversationWorkspaceRoot(home, "conv-wt")
	if err != nil || !ex {
		t.Fatalf("conv-wt = (%q, %v, %v)", r, ex, err)
	}
	gotReal, _ := filepath.EvalSymlinks(r)
	if gotReal != wantMain && filepath.Clean(r) != filepath.Clean(mainRepo) {
		t.Errorf("conv-wt root = %q (real %q), want main repo %q", r, gotReal, wantMain)
	}

	r, ex, err = ConversationWorkspaceRoot(home, "conv-plain")
	if err != nil || !ex || r != filepath.Clean(plainDir) {
		t.Errorf("conv-plain = (%q, %v, %v), want (%q, true, nil)", r, ex, err, filepath.Clean(plainDir))
	}

	r, ex, err = ConversationWorkspaceRoot(home, "conv-gone")
	if err != nil || ex || r != filepath.Clean(goneDir) {
		t.Errorf("conv-gone = (%q, %v, %v), want (%q, false, nil)", r, ex, err, filepath.Clean(goneDir))
	}

	for _, id := range []string{"conv-global-empty", "conv-global-blank"} {
		r, ex, err = ConversationWorkspaceRoot(home, id)
		if err != nil || !ex || r != GlobalWorkspace {
			t.Errorf("%s = (%q, %v, %v), want (%q, true, nil)", id, r, ex, err, GlobalWorkspace)
		}
	}

	r, ex, err = ConversationWorkspaceRoot(home, "conv-missing")
	if err != nil || ex || r != "" {
		t.Errorf("conv-missing = (%q, %v, %v), want (\"\", false, nil)", r, ex, err)
	}

	r, ex, err = ConversationWorkspaceRoot(home, "conv-nonfile")
	if err != nil || ex || r != "" {
		t.Errorf("conv-nonfile = (%q, %v, %v), want (\"\", false, nil)", r, ex, err)
	}

	if after := listDir(t, dbDir); after != before {
		t.Errorf("live db dir modified: before=%q after=%q", before, after)
	}
}

func TestListOrphanChildConversations(t *testing.T) {
	t.Parallel()
	cutoff := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	t.Run("missing DB", func(t *testing.T) {
		t.Parallel()
		got, err := ListOrphanChildConversations(t.TempDir(), cutoff)
		if err != nil || len(got) != 0 {
			t.Fatalf("got (%v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("legacy schema without parent column", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		ddl := `CREATE TABLE conversation_summaries (
			conversation_id TEXT,
			last_modified_time TEXT,
			workspace_uris TEXT
		)`
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('c1', '2026-11-10 00:00:00+00:00', '[]')`,
		})
		got, err := ListOrphanChildConversations(home, cutoff)
		if err != nil || len(got) != 0 {
			t.Fatalf("legacy schema got (%v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("filters orphans by cutoff and live parent", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		ddl := `CREATE TABLE conversation_summaries (
			conversation_id TEXT,
			parent_conversation_id TEXT,
			last_modified_time TEXT,
			workspace_uris TEXT
		)`
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('live-parent', '', '2026-11-01 00:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('child-live', 'live-parent', '2026-11-10 00:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('orphan-b', 'gone-parent', '2026-11-10 00:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('orphan-a', 'gone-parent', '2026-11-19 23:59:59+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('orphan-a', 'gone-parent', '2026-11-19 23:59:59+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('orphan-new', 'gone-parent', '2026-11-20 12:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('orphan-future', 'gone-parent', '2026-11-25 00:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('top-old', NULL, '2026-11-01 00:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('../bad', 'gone-parent', '2026-11-01 00:00:00+00:00', '[]')`,
		})
		got, err := ListOrphanChildConversations(home, cutoff)
		if err != nil {
			t.Fatalf("ListOrphanChildConversations: %v", err)
		}
		want := []string{"orphan-a", "orphan-b"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}

func TestListLocalRetentionRows(t *testing.T) {
	t.Parallel()

	t.Run("missing DB", func(t *testing.T) {
		t.Parallel()
		got, err := ListLocalRetentionRows(t.TempDir())
		if err != nil || len(got) != 0 {
			t.Fatalf("got (%v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("full schema filters children and resolves fields", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		proj := filepath.Join(t.TempDir(), "proj")
		if err := os.MkdirAll(proj, 0o755); err != nil {
			t.Fatal(err)
		}
		ddl := `CREATE TABLE conversation_summaries (
			conversation_id TEXT,
			project_id TEXT,
			parent_conversation_id TEXT,
			archived INTEGER,
			last_modified_time TEXT,
			workspace_uris TEXT
		)`
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('top-1', 'proj-id-1', '', 1, '2026-11-20 10:00:00+00:00', '["file://` + filepath.ToSlash(proj) + `"]')`,
			`INSERT INTO conversation_summaries VALUES('top-global', 'proj-id-2', NULL, 0, '2026-11-21 11:00:00+00:00', '[]')`,
			`INSERT INTO conversation_summaries VALUES('child-1', 'proj-id-1', 'top-1', 0, '2026-11-20 10:05:00+00:00', '["file://` + filepath.ToSlash(proj) + `"]')`,
			`INSERT INTO conversation_summaries VALUES('bad-ts', 'proj-id-1', '', 0, 'not-a-timestamp', '[]')`,
			`INSERT INTO conversation_summaries VALUES('../bad-id', 'proj-id-1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		})
		got, err := ListLocalRetentionRows(home)
		if err != nil {
			t.Fatalf("ListLocalRetentionRows: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("len(got) = %d (%+v), want 2", len(got), got)
		}
		byID := map[string]LocalRetentionRow{}
		for _, r := range got {
			byID[r.ID] = r
		}
		r1, ok := byID["top-1"]
		if !ok || r1.ProjectID != "proj-id-1" || r1.WorkspaceRoot != filepath.Clean(proj) || !r1.Archived || !r1.UpdatedAt.Equal(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)) {
			t.Errorf("top-1 = %+v", r1)
		}
		r2, ok := byID["top-global"]
		if !ok || r2.ProjectID != "proj-id-2" || r2.WorkspaceRoot != GlobalWorkspace || r2.Archived {
			t.Errorf("top-global = %+v", r2)
		}
	})

	t.Run("minimal legacy schema", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		ddl := `CREATE TABLE conversation_summaries (
			conversation_id TEXT,
			last_modified_time TEXT,
			workspace_uris TEXT
		)`
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('legacy-1', '2026-11-20 08:00:00+00:00', '')`,
		})
		got, err := ListLocalRetentionRows(home)
		if err != nil || len(got) != 1 {
			t.Fatalf("got (%+v, %v), want 1 row", got, err)
		}
		if got[0].ID != "legacy-1" || got[0].ProjectID != "" || got[0].WorkspaceRoot != GlobalWorkspace || got[0].Archived {
			t.Errorf("legacy-1 = %+v", got[0])
		}
	})
}

func TestLoadWorkspaceRootsMap(t *testing.T) {
	t.Parallel()
	if m, err := LoadWorkspaceRootsMap(t.TempDir()); err != nil || len(m) != 0 {
		t.Fatalf("missing DB = (%v, %v), want empty map", m, err)
	}
	home := t.TempDir()
	plainDir := filepath.Join(t.TempDir(), "plain")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goneDir := filepath.Join(t.TempDir(), "gone")
	ddl := `CREATE TABLE conversation_summaries (conversation_id TEXT, last_modified_time TEXT, workspace_uris TEXT)`
	ts := "2026-11-20 12:00:00+00:00"
	retentionWriteSummariesDB(t, home, ddl, []string{
		`INSERT INTO conversation_summaries VALUES('c-plain', '` + ts + `', '["file://` + filepath.ToSlash(plainDir) + `"]')`,
		`INSERT INTO conversation_summaries VALUES('c-gone', '` + ts + `', '["file://` + filepath.ToSlash(goneDir) + `"]')`,
		`INSERT INTO conversation_summaries VALUES('c-global', '` + ts + `', '[]')`,
		`INSERT INTO conversation_summaries VALUES('../bad', '` + ts + `', '[]')`,
	})
	m, err := LoadWorkspaceRootsMap(home)
	if err != nil {
		t.Fatalf("LoadWorkspaceRootsMap: %v", err)
	}
	if len(m) != 3 {
		t.Fatalf("len(m) = %d (%+v), want 3", len(m), m)
	}
	if got := m["c-plain"]; !got.Exists || got.Root != filepath.Clean(plainDir) {
		t.Errorf("c-plain = %+v", got)
	}
	if got := m["c-gone"]; got.Exists || got.Root != filepath.Clean(goneDir) {
		t.Errorf("c-gone = %+v", got)
	}
	if got := m["c-global"]; !got.Exists || got.Root != GlobalWorkspace {
		t.Errorf("c-global = %+v", got)
	}
}

func TestListLocalRetentionRowsCtxAndPbtxt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	ddl := `CREATE TABLE conversation_summaries (
		conversation_id TEXT,
		project_id TEXT,
		parent_conversation_id TEXT,
		archived INTEGER,
		last_modified_time TEXT,
		workspace_uris TEXT
	)`
	retentionWriteSummariesDB(t, home, ddl, []string{
		`INSERT INTO conversation_summaries VALUES('c-pin', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		`INSERT INTO conversation_summaries VALUES('c-keep', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		`INSERT INTO conversation_summaries VALUES('c-sym', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		`INSERT INTO conversation_summaries VALUES('c-big', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
	})
	annDir := filepath.Join(home, ".gemini", "antigravity-cli", "annotations")
	if err := os.MkdirAll(annDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(annDir, "c-pin.pbtxt"), []byte("pinned: true\nstarred: true\narchived: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(annDir, "c-keep.pbtxt"), []byte("tags: \"no-prune\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "target.pbtxt")
	if err := os.WriteFile(target, []byte("pinned: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(annDir, "c-sym.pbtxt")); err != nil {
		t.Fatal(err)
	}
	big := "pinned: true\n" + strings.Repeat("x", searchRetPbtxtLimit+10)
	if err := os.WriteFile(filepath.Join(annDir, "c-big.pbtxt"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}

	ctxCancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := ListLocalRetentionRowsCtx(ctxCancelled, home); err != nil || got != nil {
		t.Fatalf("cancelled ctx = (%+v, %v), want (nil, nil)", got, err)
	}

	got, err := ListLocalRetentionRowsCtx(context.Background(), home)
	if err != nil {
		t.Fatalf("ListLocalRetentionRowsCtx: %v", err)
	}
	byID := map[string]LocalRetentionRow{}
	for _, r := range got {
		byID[r.ID] = r
	}
	if r := byID["c-pin"]; !r.Pinned || !r.Starred || !r.Archived || r.KeepTag {
		t.Errorf("c-pin = %+v, want pinned+starred+archived", r)
	}
	if r := byID["c-keep"]; !r.KeepTag || r.Pinned {
		t.Errorf("c-keep = %+v, want KeepTag", r)
	}
	if r := byID["c-sym"]; r.Pinned {
		t.Errorf("c-sym symlink pbtxt should be ignored: %+v", r)
	}
	if r := byID["c-big"]; r.Pinned {
		t.Errorf("c-big oversized pbtxt should be ignored: %+v", r)
	}
}

func retentionCountTempDirs(t *testing.T, conf, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(conf)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", conf, err)
	}
	var found []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			found = append(found, e.Name())
		}
	}
	return found
}

func TestListLocalRetentionRowsCtxCancelCleansTempDir(t *testing.T) {
	ddl := `CREATE TABLE conversation_summaries (
		conversation_id TEXT,
		project_id TEXT,
		parent_conversation_id TEXT,
		archived INTEGER,
		last_modified_time TEXT,
		workspace_uris TEXT
	)`

	t.Run("already_canceled_leaves_zero_ret_rows_dirs", func(t *testing.T) {
		home := t.TempDir()
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('c1', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		got, err := ListLocalRetentionRowsCtx(ctx, home)
		if err != nil || got != nil {
			t.Fatalf("ListLocalRetentionRowsCtx(canceled) = (%+v, %v), want (nil, nil)", got, err)
		}
		conf := filepath.Join(home, harness.StateDir)
		if dirs := retentionCountTempDirs(t, conf, "ret-rows-"); len(dirs) != 0 {
			t.Fatalf("canceled ctx leaked ret-rows-* dirs: %v", dirs)
		}
		if _, err := os.Stat(conf); !os.IsNotExist(err) {
			t.Fatalf("canceled ctx created state dir %s: err=%v", conf, err)
		}
	})

	t.Run("cancel_mid_copy_reaps_ret_rows_before_return", func(t *testing.T) {
		home := t.TempDir()
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('c1', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		})
		conf := filepath.Join(home, harness.StateDir)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		origCopy := copyFile
		var walCopied bool
		var reapedWhileBlocked bool
		copyFile = func(from, to string) error {
			if strings.HasSuffix(from, "-wal") {
				walCopied = true
				return origCopy(from, to)
			}
			tmpDir := filepath.Dir(to)
			if _, err := os.Stat(tmpDir); err != nil {
				t.Errorf("expected temp dir %s to exist during copy: %v", tmpDir, err)
			}
			// Simulate hook deadline canceling ctx while copy is still in flight.
			cancel()
			deadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(tmpDir); os.IsNotExist(err) {
					reapedWhileBlocked = true
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			return nil
		}
		t.Cleanup(func() { copyFile = origCopy })

		got, err := ListLocalRetentionRowsCtx(ctx, home)
		if err != nil || got != nil {
			t.Fatalf("ListLocalRetentionRowsCtx = (%+v, %v), want (nil, nil)", got, err)
		}
		if !reapedWhileBlocked {
			t.Errorf("ret-rows-* dir was not cleaned up on ctx cancellation while copy was blocked")
		}
		if walCopied {
			t.Errorf("copyFile proceeded to -wal after ctx was canceled")
		}
		if dirs := retentionCountTempDirs(t, conf, "ret-rows-"); len(dirs) != 0 {
			t.Fatalf("leaked ret-rows-* dirs after return: %v", dirs)
		}
		if _, err := os.Stat(conf); !os.IsNotExist(err) {
			t.Fatalf("newly created empty state dir %s was not cleaned up: err=%v", conf, err)
		}
	})

	t.Run("withAgyTempCtx_preserves_preexisting_state_dir_and_sweeps_late_files", func(t *testing.T) {
		home := t.TempDir()
		retentionWriteSummariesDB(t, home, ddl, []string{
			`INSERT INTO conversation_summaries VALUES('c1', 'p1', '', 0, '2026-11-20 10:00:00+00:00', '[]')`,
		})
		conf := filepath.Join(home, harness.StateDir)
		if err := os.MkdirAll(conf, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(conf, "keep.txt")
		if err := os.WriteFile(sentinel, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		err := withAgyTempCtx(ctx, home, "ret-rows-", func(_, tmp string) error {
			cancel()
			deadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(tmp); os.IsNotExist(err) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			// Recreate tmp after cancel cleanup to verify defer performs a final sweep.
			if err := os.MkdirAll(tmp, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(tmp, "late.db"), []byte("x"), 0o600)
		})
		if err != nil {
			t.Fatalf("withAgyTempCtx: %v", err)
		}
		if dirs := retentionCountTempDirs(t, conf, "ret-rows-"); len(dirs) != 0 {
			t.Fatalf("final sweep left ret-rows-* dirs: %v", dirs)
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("preexisting state dir sentinel removed: %v", err)
		}
	})
}
