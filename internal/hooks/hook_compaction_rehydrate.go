package hooks

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

// CompactRehydrateMaxBytes bounds the post-compaction rehydration capsule.
const CompactRehydrateMaxBytes = 2500

// BuildCompactRehydrateSection renders a bounded (<= 2500 B), redacted, printable,
// cryptographically fenced [FYR_COMPACT_REHYDRATE gen=N] section combining compact-ledger,
// pure-Go live dirty tree state, and brainReprime.
func BuildCompactRehydrateSection(root, convID string, genID int, brainReprime string) string {
	header := fmt.Sprintf("[FYR_COMPACT_REHYDRATE gen=%d]", max(1, genID))
	branch, dirty := rehydrateLiveTreeSummary(root)
	ledger := rehydrateReadLedger(root, convID)
	brain := sanitizeRehydrateMultiline(brainReprime)
	return fitCompactRehydrateSection(header, branch, dirty, ledger, brain)
}

func rehydrateLiveTreeSummary(root string) (string, []string) {
	if strings.TrimSpace(root) == "" {
		return "", nil
	}
	st, err := guard.ComputeGoTreeState(root, ReadGitBranchReftable)
	if err != nil {
		return "", nil
	}
	branch := collapseRehydrateToken(st.Branch)
	dirty := make([]string, 0, len(st.DirtyGo))
	for _, p := range st.DirtyGo {
		if clean := collapseRehydrateToken(p); clean != "" {
			dirty = append(dirty, clean)
		}
	}
	return branch, dirty
}

func rehydrateReadLedger(root, convID string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	data, ok, err := trail.ReadCompactLedger(root, convID)
	if err != nil || !ok || len(data) == 0 {
		return ""
	}
	return sanitizeRehydrateMultiline(string(data))
}

func removeConsumedCompactLedger(root, convID string) {
	if strings.TrimSpace(root) == "" {
		return
	}
	if absRoot, err := filepath.Abs(root); err == nil {
		root = absRoot
	}
	if err := trail.CheckScratchNoSymlinks(root); err != nil {
		return
	}
	ledgerPath := trail.CompactLedgerPath(root, convID)
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if _, err := gc.RemoveFileSafe(scratchDir, filepath.Base(ledgerPath)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	_ = gc.RemoveManifestEntry(root, ledgerPath) // fail-open: manifest cleanup is best-effort after ledger deletion
}

func collapseRehydrateToken(s string) string {
	return strings.TrimSpace(telemetry.Printable(redact.Redact(strings.Join(strings.Fields(s), " "))))
}

func sanitizeRehydrateMultiline(raw string) string {
	s := redact.Redact(raw)
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\t", "  ")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = telemetry.Printable(redact.Redact(strings.TrimRight(line, "\r")))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func fitCompactRehydrateSection(header, branch string, dirty []string, ledger, brain string) string {
	dirtyCap := min(len(dirty), 15)
	for {
		body := formatCompactRehydrateBody(branch, dirty, dirtyCap, ledger, brain)
		out := header + "\n" + vet.New(body).Data("compact_rehydrate", "trail", body)
		if len(out) <= CompactRehydrateMaxBytes {
			return out
		}
		excess := len(out) - CompactRehydrateMaxBytes
		if !trimCompactRehydrateStep(&branch, &dirtyCap, &ledger, &brain, excess) {
			trimmed := truncateUTF8Bytes(body, max(0, len(body)-excess-16))
			return header + "\n" + vet.New(trimmed).Data("compact_rehydrate", "trail", trimmed)
		}
	}
}

func trimCompactRehydrateStep(branch *string, dirtyCap *int, ledger, brain *string, excess int) bool {
	step := max(excess, 64)
	switch {
	case *dirtyCap > 4:
		*dirtyCap = max(4, *dirtyCap-4)
	case len(*brain) > 0:
		*brain = shrinkRehydrateText(*brain, step)
	case *dirtyCap > 0:
		*dirtyCap = 0
	case len(*ledger) > 0:
		*ledger = shrinkRehydrateText(*ledger, step)
	case len(*branch) > 24:
		*branch = truncateUTF8Bytes(*branch, 24)
	default:
		return false
	}
	return true
}

func shrinkRehydrateText(s string, step int) string {
	if len(s) <= step+32 {
		return ""
	}
	cut := truncateUTF8Bytes(s, len(s)-step)
	if nl := strings.LastIndexByte(cut, '\n'); nl > len(cut)/2 {
		cut = cut[:nl]
	}
	return strings.TrimSpace(cut)
}

func formatCompactRehydrateBody(branch string, dirty []string, dirtyCap int, ledger, brain string) string {
	parts := []string{formatRehydrateTreeLine(branch, dirty, dirtyCap)}
	if ledger != "" {
		parts = append(parts, ledger)
	}
	if brain != "" {
		parts = append(parts, brain)
	}
	return strings.Join(parts, "\n\n")
}

func formatRehydrateTreeLine(branch string, dirty []string, dirtyCap int) string {
	b := branch
	if b == "" {
		b = "unknown"
	}
	if len(dirty) == 0 {
		return fmt.Sprintf("LiveTree: branch=%s | dirty_go=none", b)
	}
	if dirtyCap <= 0 {
		return fmt.Sprintf("LiveTree: branch=%s | dirty_go=%d files", b, len(dirty))
	}
	shown := dirty
	extra := ""
	if len(dirty) > dirtyCap {
		shown = dirty[:dirtyCap]
		extra = fmt.Sprintf(" (+%d more)", len(dirty)-dirtyCap)
	}
	return fmt.Sprintf("LiveTree: branch=%s | dirty_go=%d (%s%s)", b, len(dirty), strings.Join(shown, ", "), extra)
}
