package hooks

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/vet"
)

func preparePreInvocationFast(ctx context.Context, d Deps, o Options, dir string, in HookInput, rawPrompt string) (*Scope, readledger.SessionState, preInvocationSubagentInfo, bool, string, error) {
	if err := guard.EnsureHookProjectReady(dir); err != nil {
		return nil, readledger.SessionState{}, preInvocationSubagentInfo{}, false, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, readledger.SessionState{}, preInvocationSubagentInfo{}, false, "", err
	}
	st, root, err := d.openLedgerStoreCtx(ctx, dir)
	if err != nil {
		return handlePreInvocationOpenErr(ctx, d, dir, in, err)
	}
	ref := hookTimeoutStoreRefFromCtx(ctx)
	ref.attach(st, root)
	ownSt := true
	defer func() {
		if ownSt {
			releaseHookStore(ref, st)
		}
	}()
	state, skip, err := CheckTurnOrMidTurnWithStore(ctx, d, st, in, rawPrompt)
	if err != nil {
		return handlePreInvocationTurnErr(root, in, err)
	}
	if skip {
		msg := buildMidTurnSkipMessageCtx(ctx, o, st, dir, root, in, state)
		return nil, state, preInvocationSubagentInfo{}, true, msg, nil
	}
	subInfo := resolvePreInvocationSubagentCtx(ctx, d, o.Home, st, state.ConversationID, rawPrompt)
	ownSt = false
	return &Scope{St: st, Projects: []string{root}}, state, subInfo, false, "", nil
}

func releaseHookStore(ref *hookTimeoutStoreRef, st *Store) {
	if st != nil && !ref.releaseIfOwned(st) {
		st.Close()
	}
}

func releaseHookScope(ref *hookTimeoutStoreRef, sc *Scope) {
	if sc != nil {
		releaseHookStore(ref, sc.St)
	}
}

func handlePreInvocationOpenErr(ctx context.Context, d Deps, dir string, in HookInput, err error) (*Scope, readledger.SessionState, preInvocationSubagentInfo, bool, string, error) {
	if sqliteutil.IsBusy(err) || strings.Contains(strings.ToLower(err.Error()), "index busy") {
		return degradedBusyPreInvocationScope(ctx, d, dir, in)
	}
	return nil, readledger.SessionState{}, preInvocationSubagentInfo{}, false, "", err
}

func handlePreInvocationTurnErr(root string, in HookInput, err error) (*Scope, readledger.SessionState, preInvocationSubagentInfo, bool, string, error) {
	if !sqliteutil.IsBusy(err) {
		return nil, readledger.SessionState{}, preInvocationSubagentInfo{}, false, "", err
	}
	// Release the RW store via caller defer so downstream non-essential writes
	// (vet_history, sentinels) are skipped cleanly instead of waiting again (ADR-030).
	state := readledger.SessionState{ConversationID: readledger.NormalizeConvID(in.ConversationID), TurnCount: max(1, in.InvocationNum+1)}
	return &Scope{St: nil, Projects: []string{root}}, state, preInvocationSubagentInfo{}, false, "", nil
}

func degradedBusyPreInvocationScope(ctx context.Context, d Deps, dir string, in HookInput) (*Scope, readledger.SessionState, preInvocationSubagentInfo, bool, string, error) {
	root := dir
	if r, _, ok := guard.FindGitRootFast(dir); ok {
		root = r
	}
	var st *Store
	if (ctx == nil || ctx.Err() == nil) && d.OpenSliceReadOnlyStore != nil && d.ProjectDB != nil {
		st = d.OpenSliceReadOnlyStore(d.ProjectDB(root))
	}
	state := readledger.SessionState{ConversationID: readledger.NormalizeConvID(in.ConversationID), TurnCount: max(1, in.InvocationNum+1)}
	return &Scope{St: st, Projects: []string{root}}, state, preInvocationSubagentInfo{}, false, "", nil
}

func buildMidTurnSkipMessageCtx(ctx context.Context, o Options, st *Store, dir, root string, in HookInput, state readledger.SessionState) string {
	var parts []string
	if state.Compacted {
		if rep := buildMidTurnRehydrateCtx(ctx, o, st, dir, root, in, state); rep != "" {
			parts = append(parts, rep)
		}
	}
	if compassMsg := compassEvaluateMidTurnCtx(ctx, o, st, root, in, state); compassMsg != "" {
		parts = append(parts, compassMsg)
	}
	return strings.Join(parts, "\n\n")
}

func resolveHookConvID(state readledger.SessionState, rawConvID string) string {
	if id := strings.TrimSpace(state.ConversationID); id != "" {
		return id
	}
	return readledger.NormalizeConvID(rawConvID)
}

func resolveScopeRehydrateRoot(sc *Scope, dir string) string {
	if sc != nil && len(sc.Projects) > 0 && strings.TrimSpace(sc.Projects[0]) != "" {
		return sc.Projects[0]
	}
	return dir
}

func buildMidTurnRehydrateCtx(ctx context.Context, o Options, st *Store, dir, root string, in HookInput, state readledger.SessionState) string {
	if strings.TrimSpace(root) == "" {
		root = dir
	}
	convID := resolveHookConvID(state, in.ConversationID)
	brainRep := ""
	if o.BrainReprime != nil {
		brainRep = o.BrainReprime(dir, o.Home)
	}
	rep := BuildCompactRehydrateSection(root, convID, max(1, state.GenerationID), brainRep)
	if rep != "" && markReprimedGenerationCtx(ctx, st.DB(), convID, state.GenerationID) {
		removeConsumedCompactLedger(root, convID)
	}
	return rep
}

func clampHookDeadline(ctx context.Context, limit time.Duration) time.Duration {
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			if capDur := rem - min(40*time.Millisecond, rem/4); capDur < limit {
				limit = capDur
			}
		}
	}
	return max(5*time.Millisecond, limit)
}

// HookSliceDeadline returns the bounded AST slice budget for a PreInvocation hook.
func HookSliceDeadline(ctx context.Context, o Options) time.Duration {
	limit := defaultHookSliceDeadline
	if scaled := o.HookDeadline * 60 / 100; o.HookDeadline > 0 && scaled > 0 {
		limit = scaled
	}
	return clampHookDeadline(ctx, limit)
}

// DefaultHookBrainBudget returns the bounded brain context budget (50ms under
// the static 200ms production hook deadline; proportionally scaled under -race).
func DefaultHookBrainBudget() time.Duration {
	if DefaultHookDeadline > 200*time.Millisecond {
		return min(500*time.Millisecond, DefaultHookDeadline/4)
	}
	return 50 * time.Millisecond
}

// HookBrainDeadline returns the bounded brain-query deadline for a PreInvocation hook.
func HookBrainDeadline(ctx context.Context, o Options) time.Duration {
	limit := 50 * time.Millisecond
	if o.HookDeadline == 0 {
		limit = DefaultHookBrainBudget()
	} else if scaled := o.HookDeadline / 4; scaled > 0 && scaled < limit {
		limit = scaled
	}
	return clampHookDeadline(ctx, limit)
}

const postParallelTelemetryMinBudget = 25 * time.Millisecond

type preInvocationCatalog struct {
	modelsCat  models.Catalog
	modelsErr  error
	telemetry  telemetry.ModelsCatalogFile
	ctxWindows map[string]int64
	hasModels  bool
}

func loadPreInvocationCatalog(home string) preInvocationCatalog {
	mCat, hasCat, err := models.LoadCatalog(home)
	if err != nil || !hasCat {
		return preInvocationCatalog{modelsErr: err}
	}
	tCat := telemetry.ModelsCatalogFile{UpdatedAt: mCat.UpdatedAt, Entries: make([]telemetry.CatalogModelEntry, len(mCat.Entries))}
	windows := map[string]int64{}
	for i, e := range mCat.Entries {
		tCat.Entries[i] = telemetry.CatalogModelEntry{ID: e.ID, DisplayName: e.DisplayName, Effort: e.Effort}
		if id := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(e.ID)), "models/"); e.ContextWindow > 0 && id != "" {
			windows[id] = e.ContextWindow
		}
	}
	if len(mCat.Picks) > 0 {
		tCat.Picks = make(map[string]telemetry.ModelRoutingPick, len(mCat.Picks))
		for k, v := range mCat.Picks {
			tCat.Picks[k] = telemetry.ModelRoutingPick{Model: v.Model, FallbackReason: v.FallbackReason}
		}
	}
	return preInvocationCatalog{modelsCat: mCat, telemetry: tCat, ctxWindows: windows, hasModels: true}
}

type parallelSliceOutcome struct {
	dirtySummary string
	fastPath     bool
	leftOut      []string
}

type parallelTurnHandles struct {
	sliceCh                  chan parallelSliceOutcome
	sliceCtx, brainCtx       context.Context
	sliceCancel, brainCancel context.CancelFunc
	brainCh                  chan vet.TurnBrainContext
}

func (h parallelTurnHandles) cancel() {
	if h.sliceCancel != nil {
		h.sliceCancel()
	}
	if h.brainCancel != nil {
		h.brainCancel()
	}
}

// HandleParallelHookTurn orchestrates lean PreInvocation scope reconciliation and
// progressive brain memory recall (skipping heavy AST slice & skill-digest dumps per ADR-546).
func HandleParallelHookTurn(ctx context.Context, d Deps, o Options, sc *Scope, dir string, in HookInput, state readledger.SessionState, rawPrompt, cleanPrompt string, start time.Time) (string, string) {
	convID := resolveHookConvID(state, in.ConversationID)
	handles := launchHookBrainHandle(ctx, o, dir, state, rawPrompt, cleanPrompt)
	defer handles.cancel()
	pCat := loadPreInvocationCatalog(o.Home)
	modelInfo := telemetry.ResolvePreInvocationModelInfo(ctx, o.Home, pCat.telemetry, pCat.hasModels, toTelemetryConvInput(in), d.telemetryConvDeps(sc))
	prev, recSk, recPiv := loadTurnHistoryCtx(ctx, sc, convID, state)
	if ctx.Err() != nil {
		return "", ""
	}
	if sc != nil && sc.St != nil {
		handles.sliceCtx, handles.sliceCancel = context.WithTimeout(ctx, HookSliceDeadline(ctx, o))
		handles.sliceCh = launchParallelScopeReconcile(handles.sliceCtx, d, sc)
	}
	sliceOut, brainCtx, sliceTimedOut, ok := collectParallelTurnWork(ctx, handles)
	if !ok || ctx.Err() != nil {
		return "", ""
	}
	if sc != nil && len(sliceOut.leftOut) > 0 {
		sc.LeftOut = sliceOut.leftOut
	}
	postSc := sc
	if sliceTimedOut && sc != nil {
		postSc = &Scope{Projects: sc.Projects, LeftOut: sc.LeftOut}
	}
	sections, meta := buildParallelTurnSectionsWithCatalog(ctx, o, pCat, postSc, dir, in, state, modelInfo.ID, sliceOut.dirtySummary, sliceOut.fastPath)
	if ctx.Err() != nil || (rawPrompt == "" && len(sections) == 0 && !meta.HasSignals()) {
		return "", ""
	}
	var slice vet.SliceResult
	vetRes := vet.VetPromptCoreWithHistory(rawPrompt, vet.ClassifyIntent(cleanPrompt, slice.SymbolHits), slice, brainCtx, nil, prev, recSk, recPiv)
	vetRes.SessionModel, vetRes.SessionModelDisplay, vetRes.SessionThinking = modelInfo.ID, modelInfo.Display, modelInfo.Thinking
	finalizeParallelMetaWithCatalog(pCat, postSc, convID, state.GenerationID, state.TurnCount, modelInfo.ID, &vetRes, &slice, &brainCtx, &meta, sections)
	sysMsg, banner := finalizeParallelEnvelope(ctx, d, o, pCat, postSc, dir, convID, in, state, rawPrompt, cleanPrompt, vetRes, slice, brainCtx, meta, sections, start, sliceTimedOut)
	completeTurnCompactionReprime(ctx, postSc, dir, in, state, meta, sysMsg)
	return sysMsg, banner
}

func launchHookBrainHandle(ctx context.Context, o Options, dir string, state readledger.SessionState, rawPrompt, cleanPrompt string) parallelTurnHandles {
	bp := strings.HasPrefix(strings.TrimSpace(rawPrompt), "!")
	initIntent := vet.ClassifyIntent(cleanPrompt, 1)
	if (!state.Compacted && !bp && (initIntent == vet.IntentApproval || initIntent == vet.IntentTrivial)) || !hasBrainTurnContext(o) {
		return parallelTurnHandles{}
	}
	promptFiles := vet.ExtractPromptAndSliceFiles(cleanPrompt, nil)
	brainCtx, brainCancel := context.WithTimeout(ctx, HookBrainDeadline(ctx, o))
	ch := make(chan vet.TurnBrainContext, 1)
	go func() { ch <- invokeBrainTurnContext(brainCtx, o, dir, cleanPrompt, promptFiles) }()
	return parallelTurnHandles{brainCh: ch, brainCtx: brainCtx, brainCancel: brainCancel}
}

func finalizeParallelEnvelope(ctx context.Context, d Deps, o Options, pCat preInvocationCatalog, sc *Scope, dir, convID string, in HookInput, state readledger.SessionState, rawPrompt, cleanPrompt string, vetRes vet.Result, slice vet.SliceResult, brainCtx vet.TurnBrainContext, meta telemetry.TurnBannerMeta, sections []string, start time.Time, skipWrites bool) (string, string) {
	if ctx != nil && ctx.Err() != nil {
		return "", ""
	}
	if skipWrites || !hasRemainingBudget(ctx, postParallelTelemetryMinBudget) {
		sysMsg, banner := telemetry.BuildTurnEnvelopeWithMeta(&vetRes, slice, brainCtx, meta)
		if vetRes.Gate == vet.GatePassThrough && !vetRes.Bypassed && !state.Compacted && len(sections) == 0 && len(vetRes.Conflicts) == 0 {
			return "", ""
		}
		return sysMsg, banner
	}
	return telemetry.FinalizeHookEnvelope(ctx, o.Home, pCat.telemetry, pCat.hasModels, d.telemetryArtifactDeps(sc), dir, convID, state.TurnCount, rawPrompt, cleanPrompt, toTelemetryConvInput(in), state, vetRes, slice, brainCtx, meta, sections, start)
}

func completeTurnCompactionReprime(ctx context.Context, sc *Scope, dir string, in HookInput, state readledger.SessionState, meta telemetry.TurnBannerMeta, sysMsg string) {
	if !state.Compacted || meta.CompactedGeneration <= 0 || sysMsg == "" || sc == nil || sc.St == nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	convID := resolveHookConvID(state, in.ConversationID)
	if markReprimedGenerationCtx(ctx, sc.St.SQLDB, convID, state.GenerationID) {
		removeConsumedCompactLedger(resolveScopeRehydrateRoot(sc, dir), convID)
	}
}

func hasBrainTurnContext(o Options) bool {
	return o.BrainTurnContextCtx != nil || o.BrainTurnContext != nil
}

func invokeBrainTurnContext(ctx context.Context, o Options, dir, prompt string, files []string) vet.TurnBrainContext {
	if o.BrainTurnContextCtx != nil {
		return o.BrainTurnContextCtx(ctx, dir, o.Home, prompt, files)
	}
	return o.BrainTurnContext(dir, o.Home, prompt, files)
}

func dedupContextKnee(home string, sc *Scope, convID, modelID string, state readledger.SessionState, allowAutoContinue bool) (string, string) {
	return dedupContextKneeWithOverrides(home, sc, convID, modelID, state, allowAutoContinue, models.ContextWindowOverrides(home))
}

func dedupContextKneeWithOverrides(home string, sc *Scope, convID, modelID string, state readledger.SessionState, allowAutoContinue bool, overrides map[string]int64) (string, string) {
	if strings.TrimSpace(convID) == "" {
		convID = resolveHookConvID(state, convID)
	} else {
		convID = readledger.NormalizeConvID(convID)
	}
	var db *sql.DB
	var root string
	if sc != nil {
		db = sc.St.DB()
		if len(sc.Projects) > 0 {
			root = sc.Projects[0]
		}
	}
	knee := models.ContextKneeWithOverrides(modelID, overrides)
	if knee <= 0 || int64(state.EstTokens) < knee || !MarkSessionSentinelOnce(db, convID, state.GenerationID, state.TurnCount, telemetry.ContextKneeSentinelKey(int64(state.EstTokens), knee)) {
		return "", ""
	}
	kneeLabel := fmt.Sprintf("%d tokens", knee)
	if knee >= 1000 {
		kneeLabel = fmt.Sprintf("%dK", (knee+500)/1000)
	}
	cue := telemetry.ContextKneeCue(allowAutoContinue && hookAutoContinuePreCompact(home, root))
	return fmt.Sprintf("[CONTEXT_KNEE_WARNING] Session context is ~%dk tokens (>= %s 60%% model knee) — %s.", state.EstTokens/1000, kneeLabel, cue),
		fmt.Sprintf("%dk tokens (>= %s 60%% model knee) — %s", state.EstTokens/1000, kneeLabel, cue)
}

func buildTurnCompactRehydrate(o Options, sc *Scope, dir string, in HookInput, state readledger.SessionState) string {
	brainRep := ""
	if o.BrainReprime != nil {
		brainRep = o.BrainReprime(dir, o.Home)
	}
	return BuildCompactRehydrateSection(resolveScopeRehydrateRoot(sc, dir), resolveHookConvID(state, in.ConversationID), max(1, state.GenerationID), brainRep)
}

func buildParallelTurnSections(ctx context.Context, o Options, sc *Scope, dir string, in HookInput, state readledger.SessionState, modelID, dirtySummary string, fastPath bool) ([]string, telemetry.TurnBannerMeta) {
	return buildParallelTurnSectionsWithCatalog(ctx, o, loadPreInvocationCatalog(o.Home), sc, dir, in, state, modelID, dirtySummary, fastPath)
}

func buildParallelTurnSectionsWithCatalog(ctx context.Context, o Options, pCat preInvocationCatalog, sc *Scope, dir string, in HookInput, state readledger.SessionState, modelID, dirtySummary string, fastPath bool) ([]string, telemetry.TurnBannerMeta) {
	var sections []string
	var meta telemetry.TurnBannerMeta
	if state.Compacted {
		if rep := buildTurnCompactRehydrate(o, sc, dir, in, state); rep != "" {
			sections, meta.CompactedGeneration = append(sections, rep), max(1, state.GenerationID)
		}
	}
	if fastPath && dirtySummary != "" {
		sections, meta.DirtyFastPath = append(sections, dirtySummary), true
	}
	convID := resolveHookConvID(state, in.ConversationID)
	var db *sql.DB
	if sc != nil {
		db = sc.St.DB()
	}
	if warnFull, warnShort := dedupContextKneeWithOverrides(o.Home, sc, convID, modelID, state, !compassIsSubagentCtx(ctx, db, convID), pCat.ctxWindows); warnFull != "" {
		sections, meta.ContextKneeWarning = append(sections, warnFull), warnShort
	}
	if polWarn := evaluatePreInvocationModelPolicyWithCatalog(o.Home, modelID, pCat); polWarn != "" {
		sections, meta.Notices = append(sections, polWarn), append(meta.Notices, polWarn)
	}
	return sections, meta
}

func evaluatePreInvocationModelPolicy(home, modelID string) string {
	return evaluatePreInvocationModelPolicyWithCatalog(home, modelID, loadPreInvocationCatalog(home))
}

func evaluatePreInvocationModelPolicyWithCatalog(home, modelID string, pCat preInvocationCatalog) string {
	if strings.TrimSpace(home) == "" || strings.TrimSpace(modelID) == "" {
		return ""
	}
	pol, hasPol, err := models.LoadPolicy(home)
	if err != nil {
		return fmt.Sprintf("[MODEL_POLICY_VIOLATION] models-policy.json unreadable (%s)", oneLineErr(err))
	}
	if !hasPol {
		return ""
	}
	if pCat.modelsErr != nil {
		return fmt.Sprintf("[MODEL_POLICY_VIOLATION] models.json unreadable (%s)", oneLineErr(pCat.modelsErr))
	}
	resolved := modelID
	if pCat.hasModels {
		resolved = models.ResolveCatalogModelID(pCat.modelsCat, modelID)
	}
	dec := pol.EvaluateModel(resolved, models.ModeInteractive)
	if dec.Allowed {
		return ""
	}
	msg := fmt.Sprintf("[MODEL_POLICY_VIOLATION] session model %q blocked by policy (%s)", dec.Model, dec.Rule)
	if len(pol.AllowedModels) > 0 {
		msg += "; allowed: " + strings.Join(pol.AllowedModels, ", ")
	}
	return msg + " — switch model in Antigravity UI"
}

func classifyHookModelWithCatalog(pCat preInvocationCatalog, s string) (fam, class, eff string, isOrch bool) {
	if pCat.hasModels {
		norm := strings.TrimPrefix(strings.ToLower(s), "models/")
		for _, e := range pCat.modelsCat.Entries {
			if matchesCatalogHookEntry(e, s, norm) {
				orch := e.InteractiveOnly || e.Mode == "orchestrator" || e.Effort == "orchestrator" || models.IsInteractiveOnlyID(e.ID)
				return strings.ToLower(e.Family), models.NormalizeModelClass(e.Class, e.Tier), strings.ToLower(e.Effort), orch
			}
		}
	}
	fam, tier, eff := models.ClassifyModel(s, "")
	return fam, models.NormalizeModelClass("", tier), eff, models.IsInteractiveOnlyID(s) || eff == "orchestrator"
}

func isFastHookClass(fam, class, eff string) bool {
	return class == "light" || (class == "fast" && ((fam == "anthropic" && eff == "low") || (fam != "anthropic" && !isHighEffort(eff))))
}

func classifyModelNudgeWithCatalog(fam, class, eff string, res vet.Result) (string, string) {
	if isFastHookClass(fam, class, eff) && isDeepWorkIntent(res) {
		return "__model_nudge__:pro", "model tip: architecture/deep-debug turn on fast model — consider a pro builder/planner model or orchestrator"
	}
	if models.NormalizeModelClass(class, "") == "frontier" && (isHighEffort(eff) || fam == "anthropic") && res.Intent == vet.IntentTrivial {
		return "__model_nudge__:fast", "model tip: trivial turn on heavy pro reasoning model — consider a flash-tier model or orchestrator"
	}
	if (eff == "xhigh" || eff == "max") && res.Intent == vet.IntentRelease {
		return "__model_nudge__:release_effort", "model tip: release/preflight turn on max/xhigh reasoning effort — consider high or medium effort (or orchestrator) for routine release orchestration"
	}
	return "", ""
}

func suggestSessionModelNudgeWithCatalog(pCat preInvocationCatalog, sc *Scope, convID string, genID, turnNum int, modelName string, res vet.Result) string {
	s := strings.TrimSpace(modelName)
	if s == "" || strings.EqualFold(s, "auto") {
		return ""
	}
	fam, class, eff, isOrch := classifyHookModelWithCatalog(pCat, s)
	if isOrch {
		return ""
	}
	sent, tip := classifyModelNudgeWithCatalog(fam, class, eff, res)
	if sent == "" {
		return ""
	}
	var db *sql.DB
	if sc != nil {
		db = sc.St.DB()
	}
	if MarkSessionSentinelOnce(db, convID, genID, turnNum, sent) {
		return tip
	}
	return ""
}

func loadTurnHistoryCtx(ctx context.Context, sc *Scope, convID string, state readledger.SessionState) (*vet.HistoryRow, map[string]bool, []string) {
	if sc == nil || sc.St == nil || sc.St.SQLDB == nil || (ctx != nil && ctx.Err() != nil) {
		return nil, nil, nil
	}
	prev, _ := vet.LastHistoryCtx(ctx, sc.St.SQLDB, convID, state.TurnCount)
	if state.Compacted || (ctx != nil && ctx.Err() != nil) {
		return prev, nil, nil
	}
	recSk, recPiv, _ := vet.RecentSuggestedSkills(sc.St.SQLDB, convID, state.TurnCount)
	return prev, recSk, recPiv
}

func collectParallelTurnWork(ctx context.Context, h parallelTurnHandles) (parallelSliceOutcome, vet.TurnBrainContext, bool, bool) {
	brainCtx, _, ok := awaitParallelBrain(ctx, h)
	if !ok {
		return parallelSliceOutcome{}, vet.TurnBrainContext{}, false, false
	}
	sliceOut, sliceTimedOut := awaitParallelSlice(h)
	return sliceOut, brainCtx, sliceTimedOut, true
}

func awaitParallelBrain(ctx context.Context, h parallelTurnHandles) (vet.TurnBrainContext, bool, bool) {
	if h.brainCh == nil {
		return vet.TurnBrainContext{}, false, true
	}
	select {
	case res := <-h.brainCh:
		return res, false, true
	default:
	}
	select {
	case res := <-h.brainCh:
		return res, false, true
	case <-h.brainCtx.Done():
		return vet.TurnBrainContext{}, true, ctx.Err() == nil
	case <-ctx.Done():
		return vet.TurnBrainContext{}, true, false
	}
}

func awaitParallelSlice(h parallelTurnHandles) (parallelSliceOutcome, bool) {
	if h.sliceCh == nil {
		return parallelSliceOutcome{}, false
	}
	select {
	case res := <-h.sliceCh:
		return res, false
	default:
	}
	select {
	case res := <-h.sliceCh:
		return res, false
	case <-h.sliceCtx.Done():
		if h.sliceCancel != nil {
			h.sliceCancel()
		}
		return parallelSliceOutcome{}, true
	}
}

func finalizeParallelMeta(home string, sc *Scope, convID string, genID, turnNum int, modelID string, vetRes *vet.Result, slice *vet.SliceResult, brainCtx *vet.TurnBrainContext, meta *telemetry.TurnBannerMeta, sections []string) {
	finalizeParallelMetaWithCatalog(loadPreInvocationCatalog(home), sc, convID, genID, turnNum, modelID, vetRes, slice, brainCtx, meta, sections)
}

func finalizeParallelMetaWithCatalog(pCat preInvocationCatalog, sc *Scope, convID string, genID, turnNum int, modelID string, vetRes *vet.Result, slice *vet.SliceResult, brainCtx *vet.TurnBrainContext, meta *telemetry.TurnBannerMeta, sections []string) {
	if sc != nil && sc.St != nil && sc.St.SQLDB != nil {
		filterSessionDedupTurn(sc.St.SQLDB, convID, genID, turnNum, vetRes, slice, brainCtx)
	}
	if nudge := suggestSessionModelNudgeWithCatalog(pCat, sc, convID, genID, turnNum, modelID, *vetRes); nudge != "" {
		meta.ModelTip = strings.TrimSpace(strings.TrimPrefix(nudge, "model tip: "))
	}
	meta.ExtraSections, meta.SessionModelResolved = sections, true
}

func launchParallelScopeReconcile(sliceCtx context.Context, d Deps, sc *Scope) chan parallelSliceOutcome {
	ch := make(chan parallelSliceOutcome, 1)
	hasReconcile := (d.GitView != nil && d.DiffCount != nil && d.ApplyView != nil) || d.MatchesGitWarmSig != nil || (d.MatchesGitIdxHeadSig != nil && d.ApplyDirtyPaths != nil)
	if sc == nil || sc.St == nil || len(sc.Projects) == 0 || !hasReconcile || sliceCtx.Err() != nil {
		ch <- parallelSliceOutcome{}
		return ch
	}
	root, st := sc.Projects[0], &Store{Path: sc.St.Path}
	var release func()
	if ref := hookTimeoutStoreRefFromCtx(sliceCtx); ref != nil {
		if acquired, ok := ref.acquire(root); ok {
			st, release = acquired, ref.release
		}
	}
	go func() {
		if release != nil {
			defer release()
		}
		ch <- reconcileParallelScopeSnapshot(sliceCtx, d, root, st)
	}()
	return ch
}

func reconcileParallelScopeSnapshot(sliceCtx context.Context, d Deps, root string, st *Store) parallelSliceOutcome {
	prepSt := st
	if prepSt == nil || prepSt.SQLDB == nil {
		if d.OpenShortTimeoutStoreCtx == nil || prepSt == nil || prepSt.Path == "" {
			return parallelSliceOutcome{}
		}
		if prepSt = d.OpenShortTimeoutStoreCtx(sliceCtx, prepSt.Path); prepSt == nil {
			return parallelSliceOutcome{}
		}
		defer func() { _ = prepSt.CloseErr() }()
	}
	prepSc, dirtySummary, fast, err := prepareHookScopeReady(sliceCtx, d, root, prepSt)
	if err != nil || prepSc == nil {
		return parallelSliceOutcome{}
	}
	return parallelSliceOutcome{dirtySummary: dirtySummary, fastPath: fast, leftOut: append([]string(nil), prepSc.LeftOut...)}
}

func hasRemainingBudget(ctx context.Context, minRem time.Duration) bool {
	if ctx == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	dl, ok := ctx.Deadline()
	return !ok || time.Until(dl) >= minRem
}
