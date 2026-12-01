package conversations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (p *retPruner) deleteParentAndChildren(ctx context.Context, parent Conversation) {
	pid := parent.ID
	children, err := ListAllPages(ctx, p.o.Client, ListRequest{
		PageSize:             100,
		ParentConversationID: &pid,
		IncludeArchived:      true,
	})
	if err != nil {
		p.recordIDErr("list children", pid, err)
		return
	}
	if p.hasActiveChild(children) {
		p.sum.addProtected("active-child")
		return
	}
	if p.o.DryRun {
		p.planDeleteCascade(pid, children)
		return
	}
	if err := p.o.Client.Delete(ctx, pid); err != nil {
		p.recordIDErr("delete", pid, err)
		return
	}
	p.sum.Deleted++
	p.mutations++
	p.deletedIDs[pid] = true
	p.deleteChildren(ctx, children)
}

func (p *retPruner) hasActiveChild(children []Conversation) bool {
	for _, ch := range children {
		if ch.State.RunState != retRunStateIdle || (p.o.CurrentConvID != "" && ch.ID == p.o.CurrentConvID) {
			return true
		}
	}
	return false
}

func (p *retPruner) planDeleteCascade(pid string, children []Conversation) {
	p.sum.Deleted++
	p.mutations++
	p.deletedIDs[pid] = true
	for _, ch := range children {
		p.sum.ChildrenDeleted++
		p.deletedIDs[ch.ID] = true
	}
}

func (p *retPruner) deleteChildren(ctx context.Context, children []Conversation) {
	for _, ch := range children {
		if err := ValidateConvID(ch.ID); err != nil {
			p.recordIDErr("delete child", ch.ID, err)
			continue
		}
		if err := p.o.Client.Delete(ctx, ch.ID); err != nil {
			p.recordIDErr("delete child", ch.ID, err)
			continue
		}
		p.sum.ChildrenDeleted++
		p.deletedIDs[ch.ID] = true
	}
}

func (p *retPruner) runOrphans(ctx context.Context, delAfter time.Duration) {
	ids, err := p.o.Store.OrphanChildren(p.o.Home, p.now.Add(-delAfter))
	if err != nil {
		p.sum.addError("list orphan children: " + err.Error())
		return
	}
	for _, id := range ids {
		if p.deletedIDs[id] {
			continue
		}
		p.processOrphan(ctx, id, delAfter)
	}
}

func (p *retPruner) processOrphan(ctx context.Context, id string, delAfter time.Duration) {
	if err := ValidateConvID(id); err != nil {
		p.recordIDErr("orphan", id, err)
		return
	}
	c, err := p.o.Client.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return
	}
	if err != nil {
		p.recordIDErr("get orphan", id, err)
		return
	}
	ut, reason := retSafetyReason(p.o.Home, c, p.now, p.o.CurrentConvID, p.currentRootID, p.o.Store)
	if reason != "" || p.now.Sub(ut) < delAfter {
		return
	}
	if !p.orphanReady(c, ut, delAfter) {
		return
	}
	if p.deleteCapReached() {
		p.sum.addDeferred("cap-reached")
		return
	}
	if !p.o.DryRun {
		if err := p.o.Client.Delete(ctx, c.ID); err != nil {
			p.recordIDErr("delete orphan", c.ID, err)
			return
		}
	}
	p.sum.OrphansDeleted++
	p.mutations++
	p.deletedIDs[c.ID] = true
}

func (p *retPruner) orphanReady(c Conversation, ut time.Time, delAfter time.Duration) bool {
	if retHasEmptyUpdateTime(c) && !(p.o.Force && !p.o.FromHook) && !p.o.DryRun {
		retEnsureIngestOnce(p.o.Home, p.o.Store, &p.rs, &p.sum)
		if p.rs.ingestErr != nil {
			p.sum.addDeferred("awaiting-ingest")
			return false
		}
		refreshed, ok := retEffectiveUpdateTime(p.o.Home, c, p.now, p.o.Store)
		if !ok || p.now.Sub(refreshed) < delAfter {
			return false
		}
		ut = refreshed
	}
	if !p.orphanIngested(c.ID, ut) {
		p.sum.addDeferred("awaiting-ingest")
		return false
	}
	return true
}

func (p *retPruner) orphanIngested(id string, ut time.Time) bool {
	if p.o.Force && !p.o.FromHook {
		return true
	}
	if retIsIngested(p.o.Home, p.o.Store, id, ut) {
		return true
	}
	if p.rs.autoOn || p.o.DryRun || p.rs.ingestAttempted {
		return false
	}
	retEnsureIngestOnce(p.o.Home, p.o.Store, &p.rs, &p.sum)
	return p.rs.ingestErr == nil && retIsIngested(p.o.Home, p.o.Store, id, ut)
}

func (p *retPruner) recordIDErr(action, id string, err error) {
	msg := fmt.Sprintf("%s %s: %v", action, retOneLine(id), err)
	p.sum.addError(msg)
	if !p.o.DryRun {
		_ = AppendLog(p.o.Home, p.now, "retention: error: "+msg)
	}
}

func (p *retPruner) finalize() (PruneSummary, error) {
	if !p.o.DryRun {
		st := p.buildFinalState()
		if err := SaveState(p.o.Home, st); err != nil {
			p.sum.addError("save state: " + err.Error())
		}
		_ = AppendLog(p.o.Home, p.now, retFormatSummaryLine(p.sum))
		_ = PruneLog(p.o.Home, p.now)
	}
	if len(p.sum.Errors) > 0 {
		return p.sum, errors.New(p.sum.Errors[0])
	}
	return p.sum, nil
}

func (p *retPruner) buildFinalState() State {
	st := State{
		LastAttempt: p.now.UTC(),
		LastError:   retShort(strings.Join(p.sum.Errors, "; ")),
	}
	if p.listFailed || p.rs.abortedCorrupt {
		if prev, found, err := LoadState(p.o.Home); err == nil && found {
			st.LastPrune = prev.LastPrune
			st.LastSummary = prev.LastSummary
		}
		return st
	}
	st.LastPrune = p.now.UTC()
	st.LastSummary = p.sum
	return st
}

func retFormatSummaryLine(s PruneSummary) string {
	line := fmt.Sprintf("retention: scanned=%d archived=%d deleted=%d children=%d orphans=%d",
		s.Scanned, s.Archived, s.Deleted, s.ChildrenDeleted, s.OrphansDeleted)
	if n := retSumMap(s.Deferred); n > 0 {
		line += fmt.Sprintf(" deferred=%d", n)
	}
	if len(s.Errors) > 0 {
		line += fmt.Sprintf(" errors=%d", len(s.Errors))
	}
	return line
}

func retSumMap(m map[string]int) int {
	total := 0
	for _, v := range m {
		total += v
	}
	return total
}
