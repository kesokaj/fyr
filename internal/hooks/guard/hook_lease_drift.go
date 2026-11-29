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
	prompt := leaseDriftResolvePrompt(ctx, in)
	patterns, invalidHeader := leaseDriftExtractPatterns(prompt)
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

func leaseDriftResolvePrompt(ctx context.Context, in LeaseDriftInput) string {
	if strings.TrimSpace(in.LastUserInput) != "" {
		return in.LastUserInput
	}
	if in.DB != nil && (in.WDStoreRoot == "" || SameAutoInitPath(in.WDStoreRoot, in.Root)) {
		if row, err := vet.LastHistoryCtx(ctx, in.DB, in.ConversationID, 0); err == nil && row != nil && strings.TrimSpace(row.RawPrompt) != "" {
			return row.RawPrompt
		}
	}
	if row := readLatestVetHistoryFast(in.Root, in.ConversationID, in.OpenLedgerDB); row != nil {
		return row.RawPrompt
	}
	return ""
}

func leaseDriftExtractPatterns(prompt string) ([]string, bool) {
	stripped := vet.StripAnySandboxPreamble(prompt)
	if stripped == "" || !vet.IsWorkerBriefPrompt(stripped) {
		return nil, false
	}
	headerFiles, hasHeader := ParseWorkerFilesHeader(stripped)
	if !hasHeader || len(headerFiles) == 0 {
		return nil, false
	}
	if parsed, err := trail.ParseLease(stripped); err == nil {
		if cleaned := leaseDriftCleanPatterns(parsed); len(cleaned) > 0 {
			return cleaned, false
		}
	}
	if fallback := leaseDriftNormalizeFallback(headerFiles); len(fallback) > 0 {
		return fallback, false
	}
	return nil, true
}

func leaseDriftCleanPatterns(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		low := strings.ToLower(strings.TrimSpace(p))
		if low == "" || low == "none" || low == "<none>" || low == "(none)" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func leaseDriftNormalizeFallback(files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if clean, err := trail.NormalizeLeasePattern(f); err == nil && clean != "" {
			out = append(out, clean)
		}
	}
	return out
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
