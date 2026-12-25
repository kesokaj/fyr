package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

const searchRetPbtxtLimit = 4 << 10

// LocalRetentionRow is one top-level Antigravity conversation summary read
// from a local snapshot of conversation_summaries.db for retention fallback.
type LocalRetentionRow struct {
	ID            string
	ProjectID     string
	WorkspaceRoot string
	UpdatedAt     time.Time
	Archived      bool
	Pinned        bool
	Starred       bool
	KeepTag       bool
}

// WorkspaceRootInfo holds a conversation's normalized workspace root and
// whether that root directory currently exists on disk.
type WorkspaceRootInfo struct {
	Root   string
	Exists bool
}

type searchRetResolvedWS struct {
	root   string
	exists bool
}

// ConversationWorkspaceRoot resolves the normalized workspace root for convID
// from a read-only snapshot of Antigravity's conversation_summaries.db.
func ConversationWorkspaceRoot(home, convID string) (string, bool, error) {
	if !searchRetValidConvID(convID) {
		return "", false, nil
	}
	m, err := LoadWorkspaceRootsMap(home)
	if err != nil {
		return "", false, err
	}
	info := m[convID]
	return info.Root, info.Exists, nil
}

// LoadWorkspaceRootsMap copies conversation_summaries.db once and resolves the
// normalized workspace root for every conversation row in a single pass.
func LoadWorkspaceRootsMap(home string) (map[string]WorkspaceRootInfo, error) {
	out := map[string]WorkspaceRootInfo{}
	err := withAgyTemp(home, "ret-wsmap-", func(src, tmp string) error {
		return searchRetReadWorkspaceMap(src, tmp, out)
	})
	return out, err
}

// ListOrphanChildConversations returns sorted unique IDs of child conversations
// whose parent is absent from conversation_summaries and modified before olderThan.
func ListOrphanChildConversations(home string, olderThan time.Time) ([]string, error) {
	var out []string
	err := withAgyTemp(home, "ret-orphans-", func(src, tmp string) error {
		var rerr error
		out, rerr = searchRetReadOrphans(src, tmp, olderThan)
		return rerr
	})
	return out, err
}

// ListLocalRetentionRows reads top-level conversation summaries from a local
// snapshot of conversation_summaries.db for SessionStart Path B fallback.
func ListLocalRetentionRows(home string) ([]LocalRetentionRow, error) {
	return ListLocalRetentionRowsCtx(context.Background(), home)
}

// ListLocalRetentionRowsCtx reads top-level conversation summaries honoring ctx
// cancellation (fail-open returning nil, nil on deadline) and enriching each
// row from optional bounded annotations/<id>.pbtxt files.
func ListLocalRetentionRowsCtx(ctx context.Context, home string) ([]LocalRetentionRow, error) {
	return listLocalRetentionRowsWithDeps(ctx, home, copyFile, nil)
}

func listLocalRetentionRowsWithDeps(ctx context.Context, home string, copyFn func(string, string) error, afterCancel func()) ([]LocalRetentionRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, nil
	}
	if copyFn == nil {
		copyFn = copyFile
	}
	var out []LocalRetentionRow
	err := withAgyTempCtxHook(ctx, home, "ret-rows-", afterCancel, func(src, tmp string) error {
		if ctx.Err() != nil {
			return nil
		}
		var rerr error
		out, rerr = searchRetReadLocalRows(ctx, home, src, tmp, copyFn)
		return rerr
	})
	if ctx.Err() != nil {
		return nil, nil
	}
	return out, err
}

func searchRetValidConvID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}

func searchRetReadWorkspaceMap(src, tmp string, out map[string]WorkspaceRootInfo) error {
	db, err := openCopy(src, "conversation_summaries.db", tmp)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT COALESCE(conversation_id, ''), COALESCE(workspace_uris, '') FROM conversation_summaries`)
	if err != nil {
		return fmt.Errorf("reading conversation workspaces: %w", err)
	}
	defer rows.Close()
	cache := map[string]searchRetResolvedWS{}
	for rows.Next() {
		var id, uris string
		if err := rows.Scan(&id, &uris); err != nil {
			return err
		}
		if !searchRetValidConvID(id) {
			continue
		}
		root, exists := searchRetResolveWorkspace(uris, cache)
		out[id] = WorkspaceRootInfo{Root: root, Exists: exists}
	}
	return rows.Err()
}

func searchRetResolveWorkspace(uris string, cache map[string]searchRetResolvedWS) (string, bool) {
	if strings.TrimSpace(uris) == "" {
		return GlobalWorkspace, true
	}
	var list []string
	if json.Unmarshal([]byte(uris), &list) != nil {
		return "", false
	}
	if len(list) == 0 {
		return GlobalWorkspace, true
	}
	for _, u := range list {
		if ws, ok := parseFileWorkspace(u); ok {
			return searchRetNormalizeDir(ws, cache)
		}
	}
	return "", false
}

func searchRetNormalizeDir(ws string, cache map[string]searchRetResolvedWS) (string, bool) {
	clean := filepath.Clean(ws)
	if cache != nil {
		if cached, ok := cache[clean]; ok {
			return cached.root, cached.exists
		}
	}
	fi, err := os.Stat(clean)
	res := searchRetResolvedWS{root: clean, exists: err == nil && fi.IsDir()}
	if res.exists {
		if m, _, rerr := trail.Roots(clean); rerr == nil && m != "" {
			res.root = m
		}
	}
	if cache != nil {
		cache[clean] = res
	}
	return res.root, res.exists
}

func searchRetSummaryColumns(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(conversation_summaries)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}

func searchRetReadOrphans(src, tmp string, olderThan time.Time) ([]string, error) {
	db, err := openCopy(src, "conversation_summaries.db", tmp)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	cols, err := searchRetSummaryColumns(context.Background(), db)
	if err != nil || !cols["parent_conversation_id"] {
		return nil, err
	}
	const q = `SELECT COALESCE(conversation_id, ''), last_modified_time FROM conversation_summaries
		WHERE COALESCE(parent_conversation_id, '') != ''
		  AND parent_conversation_id NOT IN (SELECT conversation_id FROM conversation_summaries WHERE conversation_id IS NOT NULL)`
	rows, err := db.Query(q)
	if err != nil {
		return nil, fmt.Errorf("reading orphan child conversations: %w", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		var modified any
		if err := rows.Scan(&id, &modified); err != nil {
			return nil, err
		}
		if t, ok := agyTime(modified); ok && searchRetValidConvID(id) && t.Before(olderThan) {
			seen[id] = true
		}
	}
	if err := rows.Err(); err != nil || len(seen) == 0 {
		return nil, err
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

func searchRetLocalRowsQuery(cols map[string]bool) string {
	projectExpr, archivedExpr, where := "''", "0", ""
	if cols["project_id"] {
		projectExpr = "COALESCE(project_id, '')"
	}
	if cols["archived"] {
		archivedExpr = "COALESCE(archived, 0)"
	}
	if cols["parent_conversation_id"] {
		where = " WHERE COALESCE(parent_conversation_id, '') = ''"
	}
	return "SELECT COALESCE(conversation_id, ''), " + projectExpr +
		", COALESCE(workspace_uris, ''), last_modified_time, " + archivedExpr +
		" FROM conversation_summaries" + where
}

func searchRetCopyDBCtx(ctx context.Context, dir, name, tmp string, copyFn func(string, string) error) (string, error) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		err := copyFn(filepath.Join(dir, name+suffix), filepath.Join(tmp, name+suffix))
		if err != nil && (suffix == "" || !errors.Is(err, os.ErrNotExist)) {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return filepath.Join(tmp, name), nil
}

func searchRetPrepareRetryCtx(ctx context.Context, tmp, name string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(tmp, name+suffix))
	}
	timer := time.NewTimer(copyRetryWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func searchRetTryOpenCopyCtx(ctx context.Context, dir, name, tmp string, copyFn func(string, string) error) (*sql.DB, bool, error) {
	cp, err := searchRetCopyDBCtx(ctx, dir, name, tmp, copyFn)
	if err != nil {
		return nil, false, err
	}
	db, err := sql.Open("sqlite", roDSN(cp))
	if err != nil {
		return nil, false, err
	}
	var n int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&n); err == nil {
		return db, false, nil
	}
	db.Close()
	return nil, ctx.Err() == nil && isUnreadable(err), err
}

func searchRetOpenCopyCtx(ctx context.Context, dir, name, tmp string, copyFn func(string, string) error) (*sql.DB, error) {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if attempt == 1 {
			if err = searchRetPrepareRetryCtx(ctx, tmp, name); err != nil {
				return nil, err
			}
		}
		var db *sql.DB
		var retry bool
		if db, retry, err = searchRetTryOpenCopyCtx(ctx, dir, name, tmp, copyFn); !retry {
			return db, err
		}
	}
	return nil, err
}

func searchRetCancelOpenErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func searchRetReadLocalRows(ctx context.Context, home, src, tmp string, copyFn func(string, string) error) ([]LocalRetentionRow, error) {
	if ctx.Err() != nil {
		return nil, nil
	}
	db, err := searchRetOpenCopyCtx(ctx, src, "conversation_summaries.db", tmp, copyFn)
	if err != nil {
		return nil, searchRetCancelOpenErr(ctx, err)
	}
	defer db.Close()
	cols, err := searchRetSummaryColumns(ctx, db)
	if err != nil || ctx.Err() != nil {
		return nil, searchRetCancelOpenErr(ctx, err)
	}
	rows, err := db.QueryContext(ctx, searchRetLocalRowsQuery(cols))
	if err != nil {
		return nil, searchRetCancelOpenErr(ctx, fmt.Errorf("reading local retention summaries: %w", err))
	}
	defer rows.Close()
	return searchRetScanLocalRows(ctx, home, rows)
}

func searchRetScanLocalRows(ctx context.Context, home string, rows *sql.Rows) ([]LocalRetentionRow, error) {
	cache := map[string]searchRetResolvedWS{}
	var out []LocalRetentionRow
	for rows.Next() {
		if ctx.Err() != nil {
			return nil, nil
		}
		var id, projectID, uris string
		var modified, archivedVal any
		if err := rows.Scan(&id, &projectID, &uris, &modified, &archivedVal); err != nil {
			return nil, err
		}
		if t, ok := agyTime(modified); ok && searchRetValidConvID(id) {
			wsRoot, _ := searchRetResolveWorkspace(uris, cache)
			row := LocalRetentionRow{ID: id, ProjectID: projectID, WorkspaceRoot: wsRoot, UpdatedAt: t, Archived: searchRetBool(archivedVal)}
			searchRetApplyPbtxt(home, id, &row)
			out = append(out, row)
		}
	}
	if ctx.Err() != nil {
		return nil, nil
	}
	return out, rows.Err()
}

func searchRetApplyPbtxt(home, id string, row *LocalRetentionRow) {
	p := filepath.Join(home, ".gemini", "antigravity-cli", "annotations", id+".pbtxt")
	f, err := trail.OpenRegular(p)
	if err != nil {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, searchRetPbtxtLimit+1))
	if err != nil || len(data) > searchRetPbtxtLimit {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		searchRetParsePbtxtLine(line, row)
	}
}

func searchRetParsePbtxtLine(line string, row *LocalRetentionRow) {
	k, v, ok := strings.Cut(line, ":")
	if !ok {
		return
	}
	k, v = strings.ToLower(strings.TrimSpace(k)), strings.ToLower(strings.TrimSpace(v))
	switch k {
	case "pinned":
		row.Pinned = row.Pinned || v == "true"
	case "starred":
		row.Starred = row.Starred || v == "true"
	case "archived":
		row.Archived = row.Archived || v == "true"
	case "tags", "tag":
		if searchRetHasKeepTagValue(v) {
			row.KeepTag = true
		}
	}
}

func searchRetHasKeepTagValue(v string) bool {
	for _, part := range strings.Split(strings.Trim(v, "[]"), ",") {
		if t := strings.Trim(strings.TrimSpace(part), `"'`); t == "keep" || t == "no-prune" {
			return true
		}
	}
	return false
}

func searchRetBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "1" || s == "true"
	case []byte:
		return searchRetBool(string(x))
	}
	return false
}
