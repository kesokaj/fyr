package conversations

import (
	"fmt"
	"time"
)

// ReadinessStore supplies read-only watermarks and incremental ingest hooks
// without importing SQLite or orchestrator packages into internal/conversations.
type ReadinessStore interface {
	AutoEnabled(home string) (bool, error)
	WorkspaceRoot(home, convID string) (root string, exists, ephemeral bool, err error)
	IngestedThrough(home, convID string) (time.Time, error)
	DreamWatermark(home, root string) (time.Time, error)
	AutoRetroWatermark(home, root string) (retro time.Time, pendingMem bool, mem time.Time, err error)
	OrphanChildren(home string, olderThan time.Time) ([]string, error)
	RunIngest(home string) error
}

type retReadinessState struct {
	autoOn            bool
	abortedCorrupt    bool
	autoConfigCorrupt bool
	ingestAttempted   bool
	ingestErr         error
}

func retPrepareReadiness(
	o PruneOptions,
	top []Conversation,
	now time.Time,
	currentRootID string,
	archiveAfter, deleteAfter time.Duration,
	sum *PruneSummary,
) retReadinessState {
	var rs retReadinessState
	if o.Force && !o.FromHook {
		return rs
	}
	if o.Store == nil {
		sum.addError("readiness store is required without --force")
		rs.abortedCorrupt = true
		return rs
	}
	autoOn, err := o.Store.AutoEnabled(o.Home)
	if err != nil {
		rs.abortedCorrupt = true
		rs.autoConfigCorrupt = true
		sum.addError(fmt.Sprintf("auto config: %v", err))
		return rs
	}
	rs.autoOn = autoOn
	if !o.DryRun && retNeedsPrePartitionIngest(o, top, now, currentRootID, archiveAfter, deleteAfter) {
		retEnsureIngestOnce(o.Home, o.Store, &rs, sum)
	}
	return rs
}

func retFilterReady(
	o PruneOptions,
	stage1, stage2 []retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) ([]retCandidate, []retCandidate) {
	if o.Force && !o.FromHook {
		return stage1, stage2
	}
	if rs.abortedCorrupt {
		if rs.autoConfigCorrupt {
			for range len(stage1) + len(stage2) {
				sum.addDeferred("auto-config-corrupt")
			}
		}
		return nil, nil
	}
	if rs.autoOn {
		r1 := retFilterAutoOn(o, stage1, rs, sum)
		r2 := retFilterAutoOn(o, stage2, rs, sum)
		return r1, r2
	}
	r1 := retFilterAutoOffStage1(o, stage1, rs, sum)
	r2 := retFilterAutoOffStage2(o, stage2, rs, sum)
	return r1, r2
}

func retAnyEmptyUpdateTime(cands []retCandidate) bool {
	for _, c := range cands {
		if retHasEmptyUpdateTime(c.conv) {
			return true
		}
	}
	return false
}

func retRefreshEmptyUpdateTime(
	o PruneOptions,
	c retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) (retCandidate, bool) {
	if o.DryRun || !retHasEmptyUpdateTime(c.conv) {
		return c, true
	}
	if rs.ingestErr != nil {
		sum.addDeferred("awaiting-ingest")
		return c, false
	}
	refreshed, ok := retEffectiveUpdateTime(o.Home, c.conv, c.now, o.Store)
	if !ok || (c.minAge > 0 && c.now.Sub(refreshed) < c.minAge) {
		return c, false
	}
	c.updateTime = refreshed
	return c, true
}

func retFilterAutoOn(
	o PruneOptions,
	cands []retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) []retCandidate {
	if !o.DryRun && retAnyEmptyUpdateTime(cands) {
		retEnsureIngestOnce(o.Home, o.Store, rs, sum)
	}
	var ready []retCandidate
	for _, c := range cands {
		refreshed, keep := retRefreshEmptyUpdateTime(o, c, rs, sum)
		if !keep {
			continue
		}
		if reason := retAutoOnDeferReason(o.Home, o.Store, refreshed); reason != "" {
			sum.addDeferred(reason)
			continue
		}
		ready = append(ready, refreshed)
	}
	return ready
}

func retFilterAutoOffStage1(
	o PruneOptions,
	cands []retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) []retCandidate {
	if o.DryRun || !retAnyEmptyUpdateTime(cands) {
		return cands
	}
	retEnsureIngestOnce(o.Home, o.Store, rs, sum)
	var ready []retCandidate
	for _, c := range cands {
		if refreshed, keep := retRefreshEmptyUpdateTime(o, c, rs, sum); keep {
			ready = append(ready, refreshed)
		}
	}
	return ready
}

func retAutoOnDeferReason(home string, store ReadinessStore, c retCandidate) string {
	if !retIsIngested(home, store, c.conv.ID, c.updateTime) {
		return "awaiting-ingest"
	}
	root, exists, ephemeral, err := store.WorkspaceRoot(home, c.conv.ID)
	if err != nil {
		return "awaiting-ingest"
	}
	if !exists || ephemeral || root == "" {
		return ""
	}
	dreamWM, err := store.DreamWatermark(home, root)
	if err != nil || dreamWM.Before(c.updateTime) {
		return "awaiting-dream"
	}
	if c.stage < 2 {
		return ""
	}
	retroWM, pendingMem, memWM, err := store.AutoRetroWatermark(home, root)
	if err != nil || retroWM.Before(c.updateTime) || (pendingMem && memWM.Before(c.updateTime)) {
		return "awaiting-retro-lite"
	}
	return ""
}

func retNeedsStage2Ingest(o PruneOptions, c retCandidate) bool {
	if !o.DryRun && retHasEmptyUpdateTime(c.conv) {
		return true
	}
	return !retIsIngested(o.Home, o.Store, c.conv.ID, c.updateTime)
}

func retFilterAutoOffStage2(
	o PruneOptions,
	cands []retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) []retCandidate {
	var ready, needIngest []retCandidate
	for _, c := range cands {
		if retNeedsStage2Ingest(o, c) {
			needIngest = append(needIngest, c)
		} else {
			ready = append(ready, c)
		}
	}
	if len(needIngest) == 0 {
		return ready
	}
	if o.DryRun {
		for range len(needIngest) {
			sum.addDeferred("awaiting-ingest")
		}
		return ready
	}
	retEnsureIngestOnce(o.Home, o.Store, rs, sum)
	return retCollectStage2AfterIngest(o, ready, needIngest, rs, sum)
}

func retCollectStage2AfterIngest(
	o PruneOptions,
	ready, needIngest []retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) []retCandidate {
	for _, c := range needIngest {
		if rs.ingestErr != nil {
			sum.addDeferred("awaiting-ingest")
			continue
		}
		if ok, awaiting := retReadyAfterIngest(o, c); ok {
			ready = append(ready, c)
		} else if awaiting {
			sum.addDeferred("awaiting-ingest")
		}
	}
	return ready
}

func retReadyAfterIngest(o PruneOptions, c retCandidate) (ready, awaiting bool) {
	ut := c.updateTime
	if retHasEmptyUpdateTime(c.conv) {
		refreshed, ok := retEffectiveUpdateTime(o.Home, c.conv, c.now, o.Store)
		if !ok || (c.minAge > 0 && c.now.Sub(refreshed) < c.minAge) {
			return false, false
		}
		ut = refreshed
	}
	if retIsIngested(o.Home, o.Store, c.conv.ID, ut) {
		return true, false
	}
	return false, true
}

func retEnsureIngestOnce(home string, store ReadinessStore, rs *retReadinessState, sum *PruneSummary) {
	if rs.ingestAttempted {
		return
	}
	rs.ingestAttempted = true
	if err := store.RunIngest(home); err != nil {
		rs.ingestErr = err
		sum.addError(fmt.Sprintf("metrics ingest: %v", err))
	}
}

func retIsIngested(home string, store ReadinessStore, id string, ut time.Time) bool {
	ing, err := store.IngestedThrough(home, id)
	return err == nil && !ing.Before(ut.Truncate(time.Millisecond))
}
