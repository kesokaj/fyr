package conversations

import (
	"fmt"
	"strings"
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
	autoOn          bool
	abortedCorrupt  bool
	ingestAttempted bool
	ingestErr       error
}

func retFilterReady(
	o PruneOptions,
	stage1, stage2 []retCandidate,
	sum *PruneSummary,
) ([]retCandidate, []retCandidate, retReadinessState) {
	var rs retReadinessState
	if o.Force && !o.FromHook {
		return stage1, stage2, rs
	}
	if o.Store == nil {
		sum.addError("readiness store is required without --force")
		rs.abortedCorrupt = true
		return nil, nil, rs
	}
	autoOn, err := o.Store.AutoEnabled(o.Home)
	if err != nil {
		rs.abortedCorrupt = true
		sum.addError(fmt.Sprintf("auto config: %v", err))
		for range len(stage1) + len(stage2) {
			sum.addDeferred("auto-config-corrupt")
		}
		return nil, nil, rs
	}
	rs.autoOn = autoOn
	if autoOn {
		r1 := retFilterAutoOn(o.Home, o.Store, stage1, sum)
		r2 := retFilterAutoOn(o.Home, o.Store, stage2, sum)
		return r1, r2, rs
	}
	r2 := retFilterAutoOffStage2(o, stage2, &rs, sum)
	return stage1, r2, rs
}

func retFilterAutoOn(home string, store ReadinessStore, cands []retCandidate, sum *PruneSummary) []retCandidate {
	var ready []retCandidate
	for _, c := range cands {
		if reason := retAutoOnDeferReason(home, store, c); reason != "" {
			sum.addDeferred(reason)
			continue
		}
		ready = append(ready, c)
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

func retFilterAutoOffStage2(
	o PruneOptions,
	cands []retCandidate,
	rs *retReadinessState,
	sum *PruneSummary,
) []retCandidate {
	var ready, needIngest []retCandidate
	for _, c := range cands {
		if retIsIngested(o.Home, o.Store, c.conv.ID, c.updateTime) {
			ready = append(ready, c)
		} else {
			needIngest = append(needIngest, c)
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
	if strings.TrimSpace(c.conv.State.UpdateTime) == "" {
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
