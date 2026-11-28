package conversations

import (
	"strings"
	"time"
)

// ShouldRunFromHook is the fail-open < 15 ms fast-path check for SessionStart.
// Returns (cfg, true) only when retention is enabled and hook_interval has
// elapsed since LastAttempt.
func ShouldRunFromHook(home string, now time.Time) (Config, bool) {
	cfg, found, err := LoadConfig(home)
	if err != nil || !found || !cfg.Enabled {
		return Config{}, false
	}
	interval, err := ParseSpan(cfg.HookInterval)
	if err != nil {
		return Config{}, false
	}
	st, hasState, err := LoadState(home)
	if err != nil {
		return Config{}, false
	}
	if hasState && !st.LastAttempt.IsZero() && now.Sub(st.LastAttempt) < interval {
		return cfg, false
	}
	return cfg, true
}

// LocalConvSummary is a minimal row from local Antigravity metadata used for
// the Path B SessionStart notice estimate.
type LocalConvSummary struct {
	ID            string
	ProjectID     string
	WorkspaceRoot string
	UpdatedAt     time.Time
	Archived      bool
	Pinned        bool
	Starred       bool
	KeepTag       bool
}

// EvaluateLocalNotice estimates how many conversations are ready to archive or
// delete for the Path B hook fallback. It protects #1 latest per project group,
// pinned, starred, keep/no-prune tags, and invalid timestamps.
func EvaluateLocalNotice(now time.Time, cfg Config, rows []LocalConvSummary) (toArchive, toDelete int) {
	archAfter, err := ParseSpan(cfg.ArchiveAfter)
	if err != nil {
		return 0, 0
	}
	delAfter, err := ParseSpan(cfg.DeleteAfter)
	if err != nil {
		return 0, 0
	}
	latest := retLocalLatestByGroup(now, rows)
	for _, r := range rows {
		if !retValidLocalTime(r.UpdatedAt, now) || r.Pinned || r.Starred || r.KeepTag || latest[r.ID] {
			continue
		}
		age := now.Sub(r.UpdatedAt)
		if delAfter > 0 && r.Archived && age >= delAfter {
			toDelete++
		} else if !r.Archived && age >= archAfter {
			toArchive++
		}
	}
	return toArchive, toDelete
}

func retValidLocalTime(t, now time.Time) bool {
	return !t.IsZero() && t.Unix() >= 0 && !t.After(now.Add(retFutureSkewMax))
}

func retLocalGroup(r LocalConvSummary) string {
	if p := strings.TrimSpace(r.ProjectID); p != "" {
		return p
	}
	if w := strings.TrimSpace(r.WorkspaceRoot); w != "" {
		return w
	}
	return retGlobalGroup
}

func retLocalLatestByGroup(now time.Time, rows []LocalConvSummary) map[string]bool {
	type best struct {
		id string
		t  time.Time
	}
	winners := map[string]best{}
	for _, r := range rows {
		if !retValidLocalTime(r.UpdatedAt, now) {
			continue
		}
		grp := retLocalGroup(r)
		cur, ok := winners[grp]
		if !ok || r.UpdatedAt.After(cur.t) || (r.UpdatedAt.Equal(cur.t) && r.ID > cur.id) {
			winners[grp] = best{id: r.ID, t: r.UpdatedAt}
		}
	}
	out := make(map[string]bool, len(winners))
	for _, w := range winners {
		out[w.id] = true
	}
	return out
}
