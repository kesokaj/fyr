package guard

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/vet"
)

const minWatchdogCopyDeadline = 500 * time.Millisecond

// WatchdogRoleDeps supplies read-only SQLite access callbacks for conversation_summaries.db lookups.
type WatchdogRoleDeps struct {
	RODSN    func(path string) string
	OpenCopy func(dir, name, tmp string) (*sql.DB, error)
}

var watchdogPromptRoles = [][2]string{
	{"you are a senior code reviewer", "reviewer"}, {"you are the security reviewer", "security"},
	{"you run runtime e2e", "verifier"}, {"you are a verifier", "verifier"}, {"you are the verifier", "verifier"},
	{"you are the recon unit", "explorer"}, {"you are an explorer", "explorer"}, {"you are the explorer", "explorer"},
	{"you read what the project has learned", "dreamer"}, {"you are a dreamer", "dreamer"}, {"you are the dreamer", "dreamer"},
	{"you maintain explanatory documentation", "documentation"}, {"you are the documentation", "documentation"}, {"you are a documentation", "documentation"},
}

// ResolveWatchdogRoleCtx resolves the agent role and display name from conversation summaries or prompt preamble.
func ResolveWatchdogRoleCtx(ctx context.Context, home, convID, lastInput string, deps WatchdogRoleDeps) (string, string) {
	role, name, found := LookupWatchdogSummaryRoleCtx(ctx, home, convID, deps)
	if found {
		if role != "main" && role != "self" {
			return role, name
		}
		if role == "main" {
			return "main", ""
		}
		if r := MatchWatchdogPromptPreamble(lastInput); r != "" {
			return r, r
		}
		return "self", "self"
	}
	if r := MatchWatchdogPromptPreamble(lastInput); r != "" {
		return r, r
	}
	return "main", ""
}

// MatchWatchdogPromptPreamble matches a known subagent role preamble in the first two non-empty lines.
func MatchWatchdogPromptPreamble(lastInput string) string {
	stripped := strings.TrimSpace(vet.StripSandboxPreamble(lastInput))
	if stripped == "" {
		return ""
	}
	lines := strings.Split(strings.ToLower(strings.ReplaceAll(stripped, "\r\n", "\n")), "\n")
	checked := 0
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		for _, p := range watchdogPromptRoles {
			if strings.HasPrefix(t, p[0]) {
				return p[1]
			}
		}
		checked++
		if checked >= 2 {
			break
		}
	}
	return ""
}

// LookupWatchdogSummaryRoleCtx queries conversation_summaries.db (RO or copied) for convID's role.
func LookupWatchdogSummaryRoleCtx(ctx context.Context, home, convID string, deps WatchdogRoleDeps) (string, string, bool) {
	role, name, found, confirmedMain := LookupWatchdogSummaryRoleStatusCtx(ctx, home, convID, deps)
	return role, name, found || confirmedMain
}

// LookupWatchdogSummaryRoleStatusCtx queries conversation_summaries.db for convID's
// role and distinguishes a confirmed main row (empty agent_name and
// parent_conversation_id) from sql.ErrNoRows, SQLITE_BUSY, ctx cancellation,
// missing DB, or I/O errors (D4).
func LookupWatchdogSummaryRoleStatusCtx(ctx context.Context, home, convID string, deps WatchdogRoleDeps) (role, name string, found, confirmedMain bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	h := strings.TrimSpace(home)
	agyDir, summaryPath, ok := checkWatchdogSummaryFiles(h)
	if !ok || ctx.Err() != nil {
		return "main", "", false, false
	}
	if r, n, f, cm, handled := queryWatchdogSummaryRO(ctx, summaryPath, convID, deps.RODSN); handled {
		return r, n, f, cm
	}
	if shouldSkipWatchdogCopy(ctx, deps.OpenCopy) {
		return "main", "", false, false
	}
	return lookupWatchdogSummaryRoleCopy(ctx, h, agyDir, convID, deps.OpenCopy)
}

func shouldSkipWatchdogCopy(ctx context.Context, openCopy func(dir, name, tmp string) (*sql.DB, error)) bool {
	if openCopy == nil {
		return true
	}
	if ctx.Err() != nil {
		return true
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= minWatchdogCopyDeadline {
		return true
	}
	return false
}

func checkWatchdogSummaryFiles(home string) (string, string, bool) {
	if home == "" {
		return "", "", false
	}
	gemDir := filepath.Join(home, ".gemini")
	agyDir := filepath.Join(gemDir, "antigravity-cli")
	if !isRegularDirNoSymlink(gemDir) || !isRegularDirNoSymlink(agyDir) {
		return "", "", false
	}
	summaryPath := filepath.Join(agyDir, "conversation_summaries.db")
	fi, err := os.Lstat(summaryPath)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", "", false
	}
	for _, suf := range []string{"-wal", "-shm", "-journal"} {
		sfi, sErr := os.Lstat(summaryPath + suf)
		if errors.Is(sErr, os.ErrNotExist) {
			continue
		}
		if sErr != nil || sfi.Mode()&os.ModeSymlink != 0 || !sfi.Mode().IsRegular() {
			return "", "", false
		}
	}
	return agyDir, summaryPath, true
}

func queryWatchdogSummaryRO(ctx context.Context, summaryPath, convID string, roDSN func(string) string) (string, string, bool, bool, bool) {
	if roDSN == nil {
		return "", "", false, false, false
	}
	db, err := sql.Open("sqlite", roDSN(summaryPath))
	if err != nil {
		return "", "", false, false, false
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	role, name, found, confirmedMain, qErr := queryWatchdogSummaryRow(ctx, db, convID)
	if qErr == nil {
		return role, name, found, confirmedMain, true
	}
	if errors.Is(qErr, sql.ErrNoRows) {
		return "main", "", false, false, true
	}
	return "", "", false, false, false
}

func lookupWatchdogSummaryRoleCopy(ctx context.Context, home, agyDir, convID string, openCopy func(dir, name, tmp string) (*sql.DB, error)) (string, string, bool, bool) {
	if openCopy == nil {
		return "main", "", false, false
	}
	conf := filepath.Join(home, harness.StateDir)
	_, stErr := os.Stat(conf)
	created := errors.Is(stErr, os.ErrNotExist)
	if os.MkdirAll(conf, 0o700) != nil {
		return "main", "", false, false
	}
	tmp, err := os.MkdirTemp(conf, "watchdog-agy-")
	if err != nil {
		if created {
			_ = os.Remove(conf)
		}
		return "main", "", false, false
	}
	defer func() {
		_ = os.RemoveAll(tmp)
		if created {
			_ = os.Remove(conf)
		}
	}()
	return queryWatchdogSummaryRoleCtx(ctx, agyDir, tmp, convID, openCopy)
}

func queryWatchdogSummaryRoleCtx(ctx context.Context, agyDir, tmp, convID string, openCopy func(dir, name, tmp string) (*sql.DB, error)) (string, string, bool, bool) {
	db, err := openCopy(agyDir, "conversation_summaries.db", tmp)
	if err != nil {
		return "main", "", false, false
	}
	defer db.Close()
	role, name, found, confirmedMain, qErr := queryWatchdogSummaryRow(ctx, db, convID)
	if qErr != nil {
		return "main", "", false, false
	}
	return role, name, found, confirmedMain
}

func queryWatchdogSummaryRow(ctx context.Context, db *sql.DB, convID string) (string, string, bool, bool, error) {
	var agentName, parentID string
	err := db.QueryRowContext(ctx, `SELECT COALESCE(agent_name, ''), COALESCE(parent_conversation_id, '') FROM conversation_summaries WHERE conversation_id = ? LIMIT 1`, convID).Scan(&agentName, &parentID)
	if err != nil {
		return "main", "", false, false, err
	}
	if a := strings.TrimSpace(agentName); a != "" {
		return a, a, true, false, nil
	}
	if strings.TrimSpace(parentID) != "" {
		return "self", "self", true, false, nil
	}
	return "main", "", false, true, nil
}
