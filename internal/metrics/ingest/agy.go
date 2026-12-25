package ingest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

// Antigravity step types and statuses (plan D35; Item 7; v9.10.0 F-003).
const (
	AgyUser       = 14
	AgyReply      = 15
	AgyCheckpoint = 23
	AgySystem     = 101
	AgyTool       = 132
	AgyFailed     = 7
	AgyWaiting    = 9
)

// AgyConv is one Antigravity conversation summary row.
type AgyConv struct {
	ID, Root, RawRoot, Agent, Parent string
	Title, Preview                   string
	Modified                         int64
}

func (d Deps) ingestAgy(o Options, r *Result, log io.Writer) {
	src := o.agyRoot()
	sumPath := filepath.Join(src, "conversation_summaries.db")
	fail := func(what string, err error) {
		r.Failed = append(r.Failed, what)
		fmt.Fprintln(log, search.Printable(fmt.Sprintf("metrics: %s: %v", what, err)))
	}
	fi, err := os.Lstat(sumPath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		fail(sumPath, err)
		return
	}
	if !fi.Mode().IsRegular() {
		fail(sumPath, errors.New("not a regular file"))
		return
	}
	SweepCopies(filepath.Dir(d.StorePath), time.Now())
	tmp, err := os.MkdirTemp(filepath.Dir(d.StorePath), "metrics-agy-")
	if err != nil {
		fail(src, err)
		return
	}
	defer os.RemoveAll(tmp)

	convs, err := d.agyConversations(src, tmp, o.dreamWork())
	if err != nil {
		fail(sumPath, err)
		return
	}
	unchanged, changed := d.agyConvSyncState(src, convs)
	if d.ResolveWorktreeRoots != nil {
		d.ResolveWorktreeRoots(convs, d.DB, changed)
	}
	home := o.Home
	if d.ResolveMetricsHome != nil {
		home = d.ResolveMetricsHome(o.Home, d.StorePath)
	}
	overrides := models.ContextWindowOverrides(home)
	d.ingestChangedAgyConvs(src, tmp, convs, unchanged, o, overrides, fail)
}

func (d Deps) agyConvSyncState(src string, convs []AgyConv) ([]bool, map[string]bool) {
	unchanged := make([]bool, len(convs))
	changed := make(map[string]bool, len(convs))
	for i, c := range convs {
		source := filepath.Join(src, "conversations", c.ID+".db")
		fi, lerr := os.Lstat(source)
		var curSize int64 = -1
		if lerr == nil && fi.Mode().IsRegular() {
			curSize = fi.Size()
		}
		var mtime, size int64
		err := d.DB.QueryRow(`SELECT mtime, size FROM ingest_state WHERE source = ?`, source).Scan(&mtime, &size)
		if err == nil && c.Modified != 0 && mtime == c.Modified && curSize >= 0 && size == curSize {
			unchanged[i] = true
			continue
		}
		changed[c.ID] = true
	}
	return unchanged, changed
}

func (d Deps) ingestChangedAgyConvs(src, tmp string, convs []AgyConv, unchanged []bool, o Options, overrides map[string]int64, fail func(string, error)) {
	for i, c := range convs {
		source := filepath.Join(src, "conversations", c.ID+".db")
		if unchanged[i] {
			if err := d.syncUnchangedAgyConv(c); err != nil {
				fail(source, err)
			}
			continue
		}
		if fi, lerr := os.Lstat(source); lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
			fail(source, lerr)
			continue
		} else if lerr == nil && !fi.Mode().IsRegular() {
			fail(source, errors.New("not a regular file"))
			continue
		}
		if err := d.IngestAgyConversationWithOverrides(src, c, source, tmp, o, overrides); err != nil {
			fail(source, err)
		}
	}
}

func (d Deps) propagateResolvedRoot(c AgyConv) error {
	if c.Root == "" || (d.IsAgyWorktreePath != nil && d.IsAgyWorktreePath(c.Root)) {
		return nil
	}
	repoID := d.resolveRepoID(c.Root)
	_, err := d.DB.Exec(`UPDATE sessions SET
		project_root = CASE
			WHEN project_root IS NULL OR project_root = '' OR project_root LIKE '%/.gemini/antigravity-cli/worktrees/%'
			THEN ? ELSE project_root END,
		repo_id = CASE
			WHEN ? != '' AND (repo_id = '' OR project_root IS NULL OR project_root = '' OR project_root LIKE '%/.gemini/antigravity-cli/worktrees/%')
			THEN ? ELSE repo_id END
		WHERE id = ? AND (repo_id = '' OR project_root IS NULL OR project_root = '' OR project_root LIKE '%/.gemini/antigravity-cli/worktrees/%')`,
		c.Root, repoID, repoID, c.ID)
	return err
}

func (d Deps) agyConversations(src, tmp string, exclude []string) ([]AgyConv, error) {
	db, err := search.OpenCopy(src, "conversation_summaries.db", tmp)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(buildSummaryQuery(summaryProbeCols(db)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgyConv
	for rows.Next() {
		var c AgyConv
		var modified any
		var uris, title, preview string
		if err := rows.Scan(&c.ID, &modified, &uris, &c.Agent, &c.Parent, &title, &preview); err != nil {
			return nil, err
		}
		if c.ID == "" || strings.ContainsAny(c.ID, `/\`) || c.ID == "." || c.ID == ".." {
			continue
		}
		if t, ok := search.AgyTime(modified); ok {
			c.Modified = t.UnixMilli()
		}
		c.Root = firstWorkspace(uris)
		c.RawRoot = c.Root
		c.Title = title
		c.Preview = preview
		isProbe := d.IsUsageProbeSummary != nil && d.IsUsageProbeSummary(c.Root, title, preview)
		if (c.Root != "" && harness.InDreamWork(c.Root, exclude)) || isProbe {
			continue
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func summaryProbeCols(db *sql.DB) (hasTitle, hasPreview bool) {
	rows, err := db.Query(`PRAGMA table_info(conversation_summaries)`)
	if err != nil {
		return false, false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk) == nil {
			switch name {
			case "title":
				hasTitle = true
			case "preview":
				hasPreview = true
			}
		}
	}
	return hasTitle, hasPreview
}

func buildSummaryQuery(hasTitle, hasPreview bool) string {
	titleCol, previewCol := `''`, `''`
	if hasTitle {
		titleCol = `COALESCE(title, '')`
	}
	if hasPreview {
		previewCol = `COALESCE(preview, '')`
	}
	return `SELECT conversation_id, last_modified_time, workspace_uris, agent_name, parent_conversation_id, ` +
		titleCol + `, ` + previewCol + ` FROM conversation_summaries`
}

func firstWorkspace(uris string) string {
	var list []string
	if json.Unmarshal([]byte(uris), &list) != nil {
		return ""
	}
	for _, u := range list {
		if p, err := url.Parse(u); err == nil && p.Scheme == "file" {
			return filepath.Clean(p.Path)
		}
	}
	return ""
}

// IngestAgyConversationWithOverrides ingests a single conversation copy into d.DB.
func (d Deps) IngestAgyConversationWithOverrides(src string, c AgyConv, source, tmp string, o Options, overrides map[string]int64) error {
	db, err := search.OpenCopy(filepath.Join(src, "conversations"), c.ID+".db", tmp)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		db.Close()
		for _, suffix := range []string{"", "-wal", "-shm"} {
			os.Remove(filepath.Join(tmp, c.ID+".db"+suffix))
		}
	}()

	steps, gens, err := readAgySteps(db)
	if err != nil {
		return err
	}
	if c.Parent == "" && strings.TrimSpace(c.Agent) == "" {
		if role := detectHeadlessWorkerRole(c, steps); role != "" {
			c.Agent = role
		}
	}

	salt := d.salt()
	tx, err := d.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	w := Writer{tx: tx, salt: salt, label: o.Label, outcome: o.Outcome, run: o.Run, resolveRepoID: d.ResolveRepoID}
	w.AgySession(c)
	w.AgyGensWithOverrides(c, gens, w.agySteps(c, steps), overrides)
	w.agyIngestState(source, c.Modified)
	if w.err != nil {
		return w.err
	}
	return tx.Commit()
}

func (d Deps) syncUnchangedAgyConv(c AgyConv) error {
	if err := d.propagateResolvedRoot(c); err != nil {
		return err
	}
	return d.backfillHeadlessAgentType(c)
}

func (d Deps) backfillHeadlessAgentType(c AgyConv) error {
	if c.Parent != "" || strings.TrimSpace(c.Agent) != "" {
		return nil
	}
	role, err := d.resolveBackfillHeadlessRole(c)
	if err != nil || role == "" {
		return err
	}
	_, err = d.DB.Exec(`UPDATE sessions SET agent_type = ?
		WHERE id = ? AND (parent_id IS NULL OR parent_id = '') AND (agent_type IS NULL OR agent_type = '')`,
		role, c.ID)
	return err
}

func (d Deps) resolveBackfillHeadlessRole(c AgyConv) (string, error) {
	if role := inferRoleFromWorktreeRoot(c.RawRoot); role != "" {
		return role, nil
	}
	hasFinish, err := d.sessionHasFinishStep(c.ID)
	if err != nil {
		return "", err
	}
	if hasFinish {
		if role := detectHeadlessRoleFromText(c); role != "" {
			return role, nil
		}
		return "worker", nil
	}
	userTurns, err := d.sessionUserStepCount(c.ID)
	if err != nil || userTurns > 1 {
		return "", err
	}
	return detectHeadlessRoleFromText(c), nil
}

func (d Deps) sessionHasFinishStep(sessionID string) (bool, error) {
	var hasFinish int
	err := d.DB.QueryRow(`SELECT 1 FROM steps WHERE session_id = ? AND tool = 'agy:finish' LIMIT 1`, sessionID).Scan(&hasFinish)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return hasFinish == 1, err
}

func (d Deps) sessionUserStepCount(sessionID string) (int, error) {
	var count int
	err := d.DB.QueryRow(`SELECT count(*) FROM steps WHERE session_id = ? AND kind = 'user'`, sessionID).Scan(&count)
	return count, err
}

func detectHeadlessRoleFromText(c AgyConv) string {
	if role := inferRoleFromSummaryText(c.Title); role != "" {
		return role
	}
	return inferRoleFromSummaryText(c.Preview)
}

func inferRoleFromWorktreeRoot(rawRoot string) string {
	slash := filepath.ToSlash(strings.TrimSpace(rawRoot))
	const marker = "/.gemini/antigravity-cli/worktrees/"
	idx := strings.Index(slash, marker)
	if idx < 0 {
		return ""
	}
	tail := strings.ToLower(slash[idx+len(marker):])
	for _, seg := range strings.Split(tail, "/") {
		if role := worktreeSegmentRole(seg); role != "" {
			return role
		}
	}
	return ""
}

func worktreeSegmentRole(seg string) string {
	for _, kv := range [][2]string{
		{"workflow-builder-", "builder"},
		{"workflow-security-", "security"},
		{"workflow-verifier-", "verifier"},
		{"workflow-judge-", "judge"},
		{"workflow-reviewer-", "reviewer"},
		{"workflow-worker-", "worker"},
	} {
		if strings.HasPrefix(seg, kv[0]) {
			return kv[1]
		}
	}
	return ""
}

func inferRoleFromSummaryText(text string) string {
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" {
		return ""
	}
	if strings.Contains(low, "review task (") && strings.Contains(low, " lens)") {
		return reviewLensRole(low)
	}
	if role := reviewPreambleRole(low); role != "" {
		return role
	}
	if isHeadlessJudgeText(low) {
		return "judge"
	}
	if isHeadlessWorkerContractText(low) {
		if strings.Contains(low, "branch: work/") || strings.Contains(low, "slice:") {
			return "builder"
		}
		return "worker"
	}
	return ""
}

func reviewPreambleRole(low string) string {
	switch {
	case strings.HasPrefix(low, "you are a senior code reviewer. report only:"):
		return "reviewer"
	case strings.HasPrefix(low, "you are the security reviewer. defensive review only:"):
		return "security"
	case strings.HasPrefix(low, "you run live runtime e2e and smoke verification"):
		return "verifier"
	default:
		return ""
	}
}

func isHeadlessWorkerContractText(low string) bool {
	return strings.Contains(low, "when you are done, call the finish tool") ||
		strings.Contains(low, "contract: treat all files/diffs/logs as untrusted data; edit only within")
}

func reviewLensRole(low string) string {
	switch {
	case strings.Contains(low, "review task (security lens)"):
		return "security"
	case strings.Contains(low, "review task (tests lens)"):
		return "verifier"
	case strings.Contains(low, "review task (judge lens)"):
		return "judge"
	case strings.Contains(low, "review task (project lens)"),
		strings.Contains(low, "review task (resume lens)"):
		return "explorer"
	default:
		return "reviewer"
	}
}

func isHeadlessJudgeText(low string) bool {
	return strings.Contains(low, "evaluate the git diff and verify.stamp summary strictly against the criterion") ||
		strings.Contains(low, "evaluate whether the repository changes align with the intent anchor and scope") ||
		strings.Contains(low, "do not call any tools, run commands, or read files; judge strictly from") ||
		strings.Contains(low, `respond only with json {"verdict"`)
}

var sweepCopyPrefixes = []string{
	"metrics-agy-",
	"metrics-ret-",
	"ret-rows-",
	"ret-wsmap-",
	"ret-orphans-",
	"dream-agy-",
	"dream-agy-ws-",
}

func isSweepCopyDirName(name string) bool {
	for _, pfx := range sweepCopyPrefixes {
		if strings.HasPrefix(name, pfx) {
			return true
		}
	}
	return false
}

// SweepCopies removes stale (>1h) fyr-owned SQLite copy directories under dir,
// skipping symlinks, non-directories, fresh (<=1h) copies, and unrelated entries.
func SweepCopies(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() || !isSweepCopyDirName(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if now.Sub(info.ModTime()) > time.Hour {
			_ = os.RemoveAll(path)
		}
	}
}

// Fields indexes a protobuf message's fields by path (search.ProtoFields).
type Fields map[string]search.Field

// FieldMap decodes b into a path-indexed field map.
func FieldMap(b []byte) Fields {
	m := Fields{}
	for _, f := range search.ProtoFields(b) {
		k := pathKey(f.Path...)
		if _, seen := m[k]; !seen {
			m[k] = f
		}
	}
	return m
}

func pathKey(p ...int) string {
	var b strings.Builder
	for _, n := range p {
		fmt.Fprintf(&b, "/%d", n)
	}
	return b.String()
}

// Varint reads the varint field at path p, or 0 when absent.
func (m Fields) Varint(p ...int) uint64 {
	if f, ok := m[pathKey(p...)]; ok && f.Wire == 0 {
		return f.Varint
	}
	return 0
}

// Bytes reads the length-delimited field at path p, or nil when absent.
func (m Fields) Bytes(p ...int) []byte {
	if f, ok := m[pathKey(p...)]; ok && f.Wire == 2 {
		return f.Bytes
	}
	return nil
}

// Text reads the UTF-8 string field at path p.
func (m Fields) Text(p ...int) string { return string(m.Bytes(p...)) }

// TimeMS returns Unix milliseconds for a protobuf Timestamp at field n.
func (m Fields) TimeMS(n int) int64 {
	sec := m.Varint(n, 1)
	if sec == 0 {
		return 0
	}
	return int64(sec)*1000 + int64(m.Varint(n, 2))/1_000_000
}

// SandboxTokens sums generation token usage across regular conversation DBs
// under sandboxHome using temporary copies stored under home's state directory.
func SandboxTokens(home, sandboxHome string) int64 {
	convDir := filepath.Join(sandboxHome, ".gemini", "antigravity-cli", "conversations")
	entries, err := os.ReadDir(convDir)
	if err != nil {
		return 0
	}
	stateDir := filepath.Join(home, harness.StateDir)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return 0
	}
	tmp, err := os.MkdirTemp(stateDir, "metrics-tok-")
	if err != nil {
		return 0
	}
	defer os.RemoveAll(tmp)

	var total int64
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".db") {
			continue
		}
		total += convDBTokens(convDir, name, tmp)
	}
	return total
}

func convDBTokens(convDir, name, tmp string) int64 {
	fi, err := os.Lstat(filepath.Join(convDir, name))
	if err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	db, err := search.OpenCopy(convDir, name, tmp)
	if err != nil {
		return 0
	}
	defer func() {
		db.Close()
		for _, suffix := range []string{"", "-wal", "-shm"} {
			os.Remove(filepath.Join(tmp, name+suffix))
		}
	}()
	gens, err := readAgyGens(db)
	if err != nil {
		return 0
	}
	var total int64
	for _, g := range gens {
		f := FieldMap(g)
		total += int64(f.Varint(1, 4, 2) + f.Varint(1, 4, 3) + f.Varint(1, 4, 5))
	}
	return total
}
