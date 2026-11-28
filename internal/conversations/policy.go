package conversations

import (
	"slices"
	"strings"
	"time"
)

const (
	retRunStateIdle  = "RUN_STATE_IDLE"
	retGlobalGroup   = "__global__"
	retFutureSkewMax = 5 * time.Minute
)

type retCandidate struct {
	conv       Conversation
	updateTime time.Time
	stage      int // 1 = archive, 2 = delete
}

func retParseUpdateTime(raw string, now time.Time) (time.Time, bool) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return time.Time{}, false
		}
	}
	if t.Unix() < 0 || t.After(now.Add(retFutureSkewMax)) {
		return time.Time{}, false
	}
	return t, true
}

func retParseCreateTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err == nil {
		return t
	}
	t, _ = time.Parse(time.RFC3339, raw)
	return t
}

func retHasKeepTag(c Conversation) bool {
	for _, list := range [][]string{c.Annotations.Tags, c.Metadata.Tags} {
		for _, tag := range list {
			low := strings.ToLower(strings.TrimSpace(tag))
			if low == "keep" || low == "no-prune" {
				return true
			}
		}
	}
	return false
}

func retIsCurrentSession(c Conversation, currentID, currentRootID string) bool {
	if currentID != "" && c.ID == currentID {
		return true
	}
	if currentRootID == "" {
		return false
	}
	return c.ID == currentRootID || c.Metadata.RootConversationID == currentRootID
}

func retSafetyReason(c Conversation, now time.Time, currentID, currentRootID string) (time.Time, string) {
	if err := ValidateConvID(c.ID); err != nil {
		return time.Time{}, "invalid-id"
	}
	ut, ok := retParseUpdateTime(c.State.UpdateTime, now)
	if !ok {
		return time.Time{}, "invalid-timestamp"
	}
	if c.State.RunState != retRunStateIdle {
		return ut, "running"
	}
	if retIsCurrentSession(c, currentID, currentRootID) {
		return ut, "current-session"
	}
	if c.Annotations.Pinned {
		return ut, "pinned"
	}
	if c.Annotations.Starred {
		return ut, "starred"
	}
	if retHasKeepTag(c) {
		return ut, "keep-tag"
	}
	return ut, ""
}

func retProjectGroup(home string, c Conversation, store ReadinessStore) string {
	if id := strings.TrimSpace(c.Metadata.ProjectID); id != "" {
		return id
	}
	if store != nil {
		if root, _, _, err := store.WorkspaceRoot(home, c.ID); err == nil && strings.TrimSpace(root) != "" {
			return root
		}
	}
	return retGlobalGroup
}

func retPickLatestPerGroup(home string, top []Conversation, now time.Time, store ReadinessStore) map[string]string {
	type best struct {
		id     string
		update time.Time
		create time.Time
	}
	winners := map[string]best{}
	for _, c := range top {
		if ValidateConvID(c.ID) != nil {
			continue
		}
		ut, ok := retParseUpdateTime(c.State.UpdateTime, now)
		if !ok {
			continue
		}
		grp := retProjectGroup(home, c, store)
		ct := retParseCreateTime(c.Metadata.CreateTime)
		cur, exists := winners[grp]
		if !exists || retIsNewer(ut, ct, c.ID, cur.update, cur.create, cur.id) {
			winners[grp] = best{id: c.ID, update: ut, create: ct}
		}
	}
	out := make(map[string]string, len(winners))
	for _, w := range winners {
		out[w.id] = "latest-in-project"
	}
	return out
}

func retIsNewer(u1, c1 time.Time, id1 string, u2, c2 time.Time, id2 string) bool {
	if !u1.Equal(u2) {
		return u1.After(u2)
	}
	if !c1.Equal(c2) {
		return c1.After(c2)
	}
	return id1 > id2
}

func retPartitionCandidates(
	o PruneOptions,
	top []Conversation,
	now time.Time,
	currentRootID string,
	archiveAfter, deleteAfter time.Duration,
	sum *PruneSummary,
) (stage1, stage2 []retCandidate) {
	latestIDs := retPickLatestPerGroup(o.Home, top, now, o.Store)
	for _, c := range top {
		ut, reason := retSafetyReason(c, now, o.CurrentConvID, currentRootID)
		if reason != "" {
			sum.addProtected(reason)
			continue
		}
		if latestIDs[c.ID] != "" {
			sum.addProtected("latest-in-project")
			continue
		}
		age := now.Sub(ut)
		if deleteAfter > 0 && c.Annotations.Archived && age >= deleteAfter {
			stage2 = append(stage2, retCandidate{conv: c, updateTime: ut, stage: 2})
		} else if !c.Annotations.Archived && age >= archiveAfter {
			stage1 = append(stage1, retCandidate{conv: c, updateTime: ut, stage: 1})
		}
	}
	retSortCandidates(stage1)
	retSortCandidates(stage2)
	return stage1, stage2
}

func retSortCandidates(list []retCandidate) {
	slices.SortFunc(list, func(a, b retCandidate) int {
		if !a.updateTime.Equal(b.updateTime) {
			if a.updateTime.Before(b.updateTime) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.conv.ID, b.conv.ID)
	})
}
