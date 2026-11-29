package guard

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

// LeaseDriftInput carries session identity, git checkout context, and target
// write details needed to enforce worker Files: lease boundaries.
type LeaseDriftInput struct {
	Role           string
	Root           string
	CommonDir      string
	IsGit          bool
	Dir            string
	ToolDir        string
	Target         string
	ConversationID string
	LastUserInput  string
	DB             *sql.DB
	WDStoreRoot    string
	OpenLedgerDB   func(root string) (*sql.DB, func(), error)
}

// ResolveWriteGuardGitRoot resolves the enclosing git root and common directory for a write target.
func ResolveWriteGuardGitRoot(toolDir, dir, target string) (string, string, bool) {
	return resolveWriteGuardGitRoot(toolDir, dir, target)
}

// CheckWorkerLeaseDriftCtx enforces worker Files: lease boundaries strictly on
// isolated worker sessions (linked git worktree or non-main role) whose active
// prompt is a worker brief yielding a non-empty ParseWorkerFilesHeader.
func CheckWorkerLeaseDriftCtx(ctx context.Context, in LeaseDriftInput) string {
	if ctx.Err() != nil || strings.TrimSpace(in.Target) == "" {
		return ""
	}
	in = leaseDriftWithSessionRoot(in)
	if in.Root == "" || !leaseDriftIsIsolatedWorker(in) {
		return ""
	}
	patterns, invalidHeader := leaseDriftResolvePatterns(ctx, in)
	if invalidHeader {
		return "[LEASE_DRIFT] worker Files: lease contains no valid allowed paths; fix lease or escalate."
	}
	if len(patterns) == 0 {
		return ""
	}
	relBase := leaseDriftRelBase(in)
	resolved := ResolveTargetWithAncestors(relBase, in.Target)
	canonRoot := readledger.CanonicalizePath("", in.Root)
	relSlash := leaseDriftTargetRelPath(canonRoot, resolved, in.Target)
	if relSlash == "" || relSlash == "." || relSlash == ".." || strings.HasPrefix(relSlash, "../") || filepath.IsAbs(relSlash) || strings.HasPrefix(relSlash, "/") {
		return leaseDriftFormatDeny(relSlash, patterns)
	}
	if leaseDriftIsExemptAgentsScratch(in.Root, relBase, in.Target, canonRoot, resolved, relSlash) {
		return ""
	}
	if trail.MatchesAnyLease(patterns, relSlash) {
		return ""
	}
	return leaseDriftFormatDeny(relSlash, patterns)
}

func leaseDriftWithSessionRoot(in LeaseDriftInput) LeaseDriftInput {
	if dir := strings.TrimSpace(in.Dir); dir != "" {
		if root, commonDir, ok := FindGitRootFast(dir); ok {
			in.Root, in.CommonDir, in.IsGit = root, commonDir, true
		}
	}
	return in
}

func leaseDriftIsIsolatedWorker(in LeaseDriftInput) bool {
	if in.IsGit && in.CommonDir != "" {
		dotGit := filepath.Join(in.Root, ".git")
		if filepath.Clean(in.CommonDir) != filepath.Clean(dotGit) && !SameAutoInitPath(in.CommonDir, dotGit) {
			return true
		}
	}
	r := strings.TrimSpace(in.Role)
	return r != "" && !strings.EqualFold(r, "main")
}

func leaseDriftResolvePatterns(ctx context.Context, in LeaseDriftInput) ([]string, bool) {
	if strings.TrimSpace(in.LastUserInput) != "" {
		if pats, inv, hasHdr := leaseDriftExtractPatterns(in.LastUserInput); hasHdr {
			return pats, inv
		}
	}
	db, cleanup := leaseDriftOpenHistoryDB(in)
	if db == nil {
		return nil, false
	}
	if cleanup != nil {
		defer cleanup()
	}
	return leaseDriftQueryHistoryPatterns(ctx, db, in.ConversationID)
}

func leaseDriftOpenHistoryDB(in LeaseDriftInput) (*sql.DB, func()) {
	if in.Root == "" {
		return nil, nil
	}
	if in.DB != nil && (in.WDStoreRoot == "" || SameAutoInitPath(in.WDStoreRoot, in.Root)) {
		return in.DB, nil
	}
	if in.OpenLedgerDB == nil || trail.CheckScratchNoSymlinks(in.Root) != nil || !IsRegularFileFast(ProjectDB(in.Root)) {
		return nil, nil
	}
	db, cleanup, err := in.OpenLedgerDB(in.Root)
	if err != nil || db == nil {
		return nil, nil
	}
	return db, cleanup
}

func leaseDriftQueryHistoryPatterns(ctx context.Context, db *sql.DB, convID string) ([]string, bool) {
	rows, err := db.QueryContext(ctx, `SELECT raw_prompt FROM vet_history WHERE conversation_id = ? ORDER BY turn_num ASC`, readledger.NormalizeConvID(convID))
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		if pats, inv, hasHdr := leaseDriftExtractPatterns(raw); hasHdr {
			return pats, inv
		}
	}
	return nil, false
}

func leaseDriftExtractPatterns(prompt string) ([]string, bool, bool) {
	stripped := vet.StripAnySandboxPreamble(prompt)
	if stripped == "" || !vet.IsWorkerBriefPrompt(stripped) {
		return nil, false, false
	}
	rawTokens, hasHeader := extractWorkerFilesHeaderTokens(stripped)
	if !hasHeader {
		return nil, false, false
	}
	if len(rawTokens) == 0 {
		return nil, false, true
	}
	valid := make([]string, 0, len(rawTokens))
	seen := make(map[string]bool, len(rawTokens))
	for _, tok := range rawTokens {
		if clean, err := trail.NormalizeLeasePattern(tok); err == nil && clean != "" && !seen[clean] {
			seen[clean] = true
			valid = append(valid, clean)
		}
	}
	if len(valid) > 0 {
		return valid, false, true
	}
	return nil, true, true
}

func leaseDriftRelBase(in LeaseDriftInput) string {
	if in.ToolDir != "" {
		return in.ToolDir
	}
	if in.Dir != "" {
		return in.Dir
	}
	return in.Root
}

func leaseDriftTargetRelPath(canonRoot, resolved, rawTarget string) string {
	if rel, err := filepath.Rel(filepath.FromSlash(canonRoot), filepath.FromSlash(resolved)); err == nil {
		return filepath.ToSlash(filepath.Clean(rel))
	}
	return filepath.ToSlash(filepath.Clean(rawTarget))
}

func leaseDriftIsExemptAgentsScratch(root, relBase, target, canonRoot, resolved, relSlash string) bool {
	if !strings.HasPrefix(relSlash, ".agents/scratch/agents/") {
		return false
	}
	if trail.CheckScratchNoSymlinks(root) != nil {
		return false
	}
	return !HasSymlinkSegmentUnder(root, relBase, target) && !HasSymlinkSegmentUnder(canonRoot, canonRoot, filepath.FromSlash(resolved))
}

func leaseDriftFormatDeny(rel string, patterns []string) string {
	limit := min(len(patterns), 4)
	sample := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		sample = append(sample, leaseDriftSanitize(patterns[i]))
	}
	extra := ""
	if len(patterns) > limit {
		extra = fmt.Sprintf(" (+%d more)", len(patterns)-limit)
	}
	return fmt.Sprintf(
		"[LEASE_DRIFT] write to %s is outside worker Files: lease (%s%s); stay inside leased paths or escalate.",
		leaseDriftSanitize(rel), strings.Join(sample, ", "), extra,
	)
}

func leaseDriftSanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
