package conversations

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Prune sentinel errors.
var (
	ErrLockHeld = errors.New("lock held by another run")
	ErrUsage    = errors.New("usage error")
)

// PruneOptions configures one retention prune pass.
type PruneOptions struct {
	Home          string
	Client        Client
	Store         ReadinessStore
	Now           func() time.Time
	CurrentConvID string
	CurrentRootID string
	DryRun        bool
	Force         bool
	FromHook      bool
	Limit         int
}

// PruneSummary summarizes one retention pass.
type PruneSummary struct {
	Scanned         int            `json:"scanned"`
	Archived        int            `json:"archived"`
	Deleted         int            `json:"deleted"`
	ChildrenDeleted int            `json:"children_deleted"`
	OrphansDeleted  int            `json:"orphans_deleted"`
	Protected       map[string]int `json:"protected,omitempty"`
	Deferred        map[string]int `json:"deferred,omitempty"`
	Errors          []string       `json:"errors,omitempty"`
}

func (s *PruneSummary) addProtected(reason string) {
	if s.Protected == nil {
		s.Protected = map[string]int{}
	}
	s.Protected[reason]++
}

func (s *PruneSummary) addDeferred(reason string) {
	if s.Deferred == nil {
		s.Deferred = map[string]int{}
	}
	s.Deferred[reason]++
}

func (s *PruneSummary) addError(msg string) {
	s.Errors = append(s.Errors, retShort(msg))
}

func (o PruneOptions) clockNow() time.Time {
	if o.Now != nil {
		return o.Now().UTC()
	}
	return time.Now().UTC()
}

// Prune executes one two-stage retention pass matching SPEC-fyr-conversations.
func Prune(ctx context.Context, o PruneOptions) (PruneSummary, error) {
	if err := retValidatePruneOpts(o); err != nil {
		return PruneSummary{}, err
	}
	now := o.clockNow()
	cfg, skip, err := retLoadPruneConfig(o, now)
	if err != nil || skip {
		return PruneSummary{}, err
	}
	unlock, skip, err := retLockAndThrottle(o, cfg, now)
	if err != nil || skip {
		return PruneSummary{}, err
	}
	if unlock != nil {
		defer unlock()
	}
	if o.Client == nil {
		return PruneSummary{}, errors.New("conversation client is required")
	}
	p := &retPruner{
		o:          o,
		cfg:        cfg,
		now:        now,
		deletedIDs: map[string]bool{},
	}
	return p.run(ctx)
}

func retValidatePruneOpts(o PruneOptions) error {
	if o.FromHook && o.Force {
		return fmt.Errorf("%w: --force cannot be combined with --from-hook", ErrUsage)
	}
	if o.Limit < 0 {
		return fmt.Errorf("%w: --limit must be >= 1", ErrUsage)
	}
	return nil
}

func retLoadPruneConfig(o PruneOptions, now time.Time) (Config, bool, error) {
	cfg, found, err := LoadConfig(o.Home)
	if err != nil {
		if !o.DryRun {
			_ = AppendLog(o.Home, now, "retention: config: "+err.Error())
		}
		return Config{}, false, err
	}
	if !found {
		if o.FromHook {
			return Config{}, true, nil
		}
		return DefaultConfig(), false, nil
	}
	if !cfg.Enabled && o.FromHook {
		return Config{}, true, nil
	}
	return cfg, false, nil
}

func retLockAndThrottle(o PruneOptions, cfg Config, now time.Time) (func(), bool, error) {
	if o.DryRun {
		return nil, false, nil
	}
	unlock, held, err := AcquireLock(o.Home)
	if err != nil {
		return nil, false, err
	}
	if held {
		_ = AppendLog(o.Home, now, "retention: lock held by another run")
		return nil, false, ErrLockHeld
	}
	if o.FromHook && retHookThrottled(o.Home, cfg, now) {
		unlock()
		return nil, true, nil
	}
	return unlock, false, nil
}

func retHookThrottled(home string, cfg Config, now time.Time) bool {
	st, found, err := LoadState(home)
	if err != nil || !found || st.LastPrune.IsZero() {
		return false
	}
	hookInt, err := ParseSpan(cfg.HookInterval)
	return err == nil && now.Sub(st.LastPrune) < hookInt
}

type retPruner struct {
	o             PruneOptions
	cfg           Config
	now           time.Time
	currentRootID string
	sum           PruneSummary
	rs            retReadinessState
	listFailed    bool
	mutations     int
	deletedIDs    map[string]bool
}

func (p *retPruner) run(ctx context.Context) (PruneSummary, error) {
	p.resolveCurrentRoot(ctx)
	all, err := ListAllPages(ctx, p.o.Client, ListRequest{PageSize: 100, IncludeArchived: true})
	if err != nil {
		p.listFailed = true
		p.sum.addError("list conversations: " + err.Error())
		return p.finalize()
	}
	top := retFilterTopLevel(all)
	p.sum.Scanned = len(top)

	archAfter, _ := ParseSpan(p.cfg.ArchiveAfter)
	delAfter, _ := ParseSpan(p.cfg.DeleteAfter)
	p.rs = retPrepareReadiness(p.o, top, p.now, p.currentRootID, archAfter, delAfter, &p.sum)
	s1, s2 := retPartitionCandidates(p.o, top, p.now, p.currentRootID, archAfter, delAfter, &p.sum)
	r1, r2 := retFilterReady(p.o, s1, s2, &p.rs, &p.sum)

	if !p.rs.abortedCorrupt {
		p.runStage1(ctx, r1)
		p.runStage2(ctx, r2)
		if delAfter > 0 && p.o.Store != nil {
			p.runOrphans(ctx, delAfter)
		}
	}
	return p.finalize()
}

func (p *retPruner) resolveCurrentRoot(ctx context.Context) {
	p.currentRootID = p.o.CurrentRootID
	if p.o.CurrentConvID == "" || p.currentRootID != "" {
		return
	}
	if cur, err := p.o.Client.Get(ctx, p.o.CurrentConvID); err == nil && cur.Metadata.RootConversationID != "" {
		p.currentRootID = cur.Metadata.RootConversationID
	}
}

func retFilterTopLevel(all []Conversation) []Conversation {
	out := make([]Conversation, 0, len(all))
	for _, c := range all {
		if c.Metadata.ParentConversationID == "" {
			out = append(out, c)
		}
	}
	return out
}

func (p *retPruner) archiveCapReached() bool {
	if p.o.FromHook && p.sum.Archived >= p.cfg.AutoMaxArchive {
		return true
	}
	return !p.o.FromHook && p.o.Limit > 0 && p.mutations >= p.o.Limit
}

func (p *retPruner) deleteCapReached() bool {
	if p.o.FromHook && (p.sum.Deleted+p.sum.OrphansDeleted) >= p.cfg.AutoMaxDelete {
		return true
	}
	return !p.o.FromHook && p.o.Limit > 0 && p.mutations >= p.o.Limit
}

func (p *retPruner) runStage1(ctx context.Context, ready []retCandidate) {
	for _, c := range ready {
		if p.archiveCapReached() {
			p.sum.addDeferred("cap-reached")
			continue
		}
		if p.o.DryRun {
			p.sum.Archived++
			p.mutations++
			continue
		}
		if err := p.o.Client.Archive(ctx, c.conv.ID); err != nil {
			p.recordIDErr("archive", c.conv.ID, err)
			continue
		}
		p.sum.Archived++
		p.mutations++
	}
}

func (p *retPruner) runStage2(ctx context.Context, ready []retCandidate) {
	for _, c := range ready {
		if p.deleteCapReached() {
			p.sum.addDeferred("cap-reached")
			continue
		}
		p.deleteParentAndChildren(ctx, c.conv)
	}
}
