package conversations

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// StatusReport is the structured status payload for `fyr conversations status`.
type StatusReport struct {
	Enabled    bool   `json:"enabled"`
	ConfigPath string `json:"config_path"`
	Config     Config `json:"config"`
	ConfigErr  string `json:"config_err,omitempty"`
	HasState   bool   `json:"has_state"`
	State      State  `json:"state,omitempty"`
}

// Status inspects retention.json and retention/state.json and formats a human report.
func Status(home string) (StatusReport, string, error) {
	rep := StatusReport{ConfigPath: ConfigPath(home)}
	cfg, found, err := LoadConfig(home)
	if err != nil {
		rep.ConfigErr = retOneLine(err.Error())
		msg := "retention: config: " + rep.ConfigErr + "; run fyr conversations off or on"
		return rep, msg, err
	}
	if !found {
		cfg = DefaultConfig()
	}
	rep.Config = cfg
	rep.Enabled = cfg.Enabled
	if st, ok, serr := LoadState(home); serr == nil && ok {
		rep.HasState = true
		rep.State = st
	}
	return rep, retFormatStatus(rep), nil
}

func retFormatStatus(rep StatusReport) string {
	stateWord := "off"
	if rep.Enabled {
		stateWord = "on"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "conversations: %s\n", stateWord)
	fmt.Fprintf(&b, "  config:      %s\n", rep.ConfigPath)
	fmt.Fprintf(&b, "  thresholds:  archive_after=%s delete_after=%s hook_interval=%s caps=%d/%d\n",
		rep.Config.ArchiveAfter, rep.Config.DeleteAfter, rep.Config.HookInterval,
		rep.Config.AutoMaxArchive, rep.Config.AutoMaxDelete)
	retAppendStateStatus(&b, rep)
	return strings.TrimRight(b.String(), "\n")
}

func retAppendStateStatus(b *strings.Builder, rep StatusReport) {
	if !rep.HasState || rep.State.LastPrune.IsZero() {
		b.WriteString("  last prune:  never\n")
		return
	}
	s := rep.State.LastSummary
	fmt.Fprintf(b, "  last prune:  %s (scanned=%d archived=%d deleted=%d children=%d orphans=%d)\n",
		rep.State.LastPrune.UTC().Format(time.RFC3339),
		s.Scanned, s.Archived, s.Deleted, s.ChildrenDeleted, s.OrphansDeleted)
	if len(s.Deferred) > 0 {
		fmt.Fprintf(b, "  deferred:    %s\n", retFormatCounts(s.Deferred))
	}
	if rep.State.LastError != "" {
		fmt.Fprintf(b, "  last error:  %s\n", retShort(rep.State.LastError))
	}
}

func retFormatCounts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

// StatusLine returns a compact single-line summary for `fyr status`.
func StatusLine(home string) string {
	cfg, found, err := LoadConfig(home)
	if err != nil {
		return "config error (run fyr conversations off or on)"
	}
	if !found || !cfg.Enabled {
		return "off"
	}
	base := fmt.Sprintf("on (archive %s, delete %s", cfg.ArchiveAfter, cfg.DeleteAfter)
	st, ok, serr := LoadState(home)
	if serr != nil || !ok || st.LastPrune.IsZero() {
		return base + "; last prune never)"
	}
	s := st.LastSummary
	tail := fmt.Sprintf("; last prune %s: archived %d, deleted %d",
		st.LastPrune.UTC().Format(time.RFC3339), s.Archived, s.Deleted+s.OrphansDeleted)
	if def := retSumMap(s.Deferred); def > 0 {
		tail += fmt.Sprintf(", deferred %d", def)
	}
	if st.LastError != "" {
		tail += ", error"
	}
	return base + tail + ")"
}
