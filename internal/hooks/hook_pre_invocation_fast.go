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
	if st == nil {
		return
	}
	if ref.releaseIfOwned(st) {
		return
	}
	st.Close()
}

func releaseHookScope(ref *hookTimeoutStoreRef, sc *Scope) {
	if sc == nil {
		return
	}
	releaseHookStore(ref, sc.St)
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
	state := readledger.SessionState{
		ConversationID: readledger.NormalizeConvID(in.ConversationID),
		TurnCount:      max(1, in.InvocationNum+1),
	}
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
	state := readledger.SessionState{
		ConversationID: readledger.NormalizeConvID(in.ConversationID),
		TurnCount:      max(1, in.InvocationNum+1),
	}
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

func resolveRehydrateRoot(root, dir string) string {
	if strings.TrimSpace(root) != "" {
		return root
	}
	return dir
}

func resolveScopeRehydrateRoot(sc *Scope, dir string) string {
	if sc != nil && len(sc.Projects) > 0 && strings.TrimSpace(sc.Projects[0]) != "" {
		return sc.Projects[0]
	}
	return dir
}

func buildMidTurnRehydrateCtx(ctx context.Context, o Options, st *Store, dir, root string, in HookInput, state readledger.SessionState) string {
	rehydrateRoot := resolveRehydrateRoot(root, dir)
	convID := resolveHookConvID(state, in.ConversationID)
	brainRep := ""
	if o.BrainReprime != nil {
		brainRep = o.BrainReprime(dir, o.Home)
	}
	rep := BuildCompactRehydrateSection(rehydrateRoot, convID, max(1, state.GenerationID), brainRep)
	if rep == "" {
		return ""
	}
	if markReprimedGenerationCtx(ctx, st.DB(), convID, state.GenerationID) {
		removeConsumedCompactLedger(rehydrateRoot, convID)
	}
	return rep
}

// HookSliceDeadline returns the bounded AST slice budget for a PreInvocation hook.
func HookSliceDeadline(ctx context.Context, o Options) time.Duration {
	limit := defaultHookSliceDeadline
	if o.HookDeadline > 0 {
		if scaled := o.HookDeadline * 60 / 100; scaled > 0 {
			limit = scaled
		}
	}
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			reserve := min(40*time.Millisecond, rem/4)
			if capDur := rem - reserve; capDur < limit {
				limit = capDur
			}
		}
	}
	if limit < 5*time.Millisecond {
		return 5 * time.Millisecond
	}
	return limit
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
	}
	if o.HookDeadline > 0 {
		if scaled := o.HookDeadline / 4; scaled > 0 && scaled < limit {
			limit = scaled
		}
	}
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			reserve := min(40*time.Millisecond, rem/4)
			if capDur := rem - reserve; capDur < limit {
				limit = capDur
			}
		}
	}
	if limit < 5*time.Millisecond {
		return 5 * time.Millisecond
	}
	return limit
}

type parallelSliceOutcome struct {
	dirtySummary string
	fastPath     bool
	leftOut      []string
}

type parallelTurnHandles struct {
	sliceCh     chan parallelSliceOutcome
	sliceCtx    context.Context
	sliceCancel context.CancelFunc
	brainCh     chan vet.TurnBrainContext
	brainCtx    context.Context
	brainCancel context.CancelFunc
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
	handles := launchHookTurnHandles(ctx, d, o, sc, dir, convID, state, rawPrompt, cleanPrompt)
	defer handles.cancel()
	cat, hasCat := telemetry.LoadModelsCatalog(o.Home)
	modelInfo := telemetry.ResolvePreInvocationModelInfo(ctx, o.Home, cat, hasCat, toTelemetryConvInput(in), d.telemetryConvDeps(sc))
	prev, recSk, recPiv := loadTurnHistoryCtx(ctx, sc, convID, state)
	sliceOut, brainCtx, ok := collectParallelTurnWork(ctx, handles)
	if !ok || ctx.Err() != nil {
		return "", ""
	}
	sections, meta := finalizeParallelSections(ctx, o, sc, dir, in, state, modelInfo.ID, sliceOut)
	if ctx.Err() != nil {
		return "", ""
	}
	var slice vet.SliceResult
	if rawPrompt == "" && len(sections) == 0 && !meta.HasSignals() {
		return "", ""
	}
	vetRes := vet.VetPromptCoreWithHistory(rawPrompt, vet.ClassifyIntent(cleanPrompt, slice.SymbolHits), slice, brainCtx, nil, prev, recSk, recPiv)
	vetRes.SessionModel, vetRes.SessionModelDisplay, vetRes.SessionThinking = modelInfo.ID, modelInfo.Display, modelInfo.Thinking
	finalizeParallelMeta(o.Home, sc, convID, state.GenerationID, state.TurnCount, modelInfo.ID, &vetRes, &slice, &brainCtx, &meta, sections)
	sysMsg, banner := telemetry.FinalizeHookEnvelope(ctx, o.Home, cat, hasCat, d.telemetryArtifactDeps(sc), dir, convID, state.TurnCount, rawPrompt, cleanPrompt, toTelemetryConvInput(in), state, vetRes, slice, brainCtx, meta, sections, start)
	completeTurnCompactionReprime(ctx, sc, dir, in, state, meta, sysMsg)
	return sysMsg, banner
}

func launchHookTurnHandles(ctx context.Context, d Deps, o Options, sc *Scope, dir, convID string, state readledger.SessionState, rawPrompt, cleanPrompt string) parallelTurnHandles {
	bp := strings.HasPrefix(strings.TrimSpace(rawPrompt), "!")
	initIntent := vet.ClassifyIntent(cleanPrompt, 1)
	skipHeavy := !state.Compacted && !bp && (initIntent == vet.IntentApproval || initIntent == vet.IntentTrivial)
	promptFiles := vet.ExtractPromptAndSliceFiles(cleanPrompt, nil)
	if !skipHeavy {
		return startParallelTurnWork(ctx, d, o, sc, dir, convID, cleanPrompt, state, promptFiles)
	}
	if sc != nil && sc.St != nil {
		return startParallelScopeOnly(ctx, d, o, sc, dir, convID, state)
	}
	return parallelTurnHandles{}
}

func finalizeParallelSections(ctx context.Context, o Options, sc *Scope, dir string, in HookInput, state readledger.SessionState, modelID string, sliceOut parallelSliceOutcome) ([]string, telemetry.TurnBannerMeta) {
	if sc != nil && len(sliceOut.leftOut) > 0 {
		sc.LeftOut = sliceOut.leftOut
	}
	if ctx.Err() != nil {
		return nil, telemetry.TurnBannerMeta{}
	}
	return buildParallelTurnSections(ctx, o, sc, dir, in, state, modelID, sliceOut.dirtySummary, sliceOut.fastPath)
}

func completeTurnCompactionReprime(ctx context.Context, sc *Scope, dir string, in HookInput, state readledger.SessionState, meta telemetry.TurnBannerMeta, sysMsg string) {
	if !state.Compacted || meta.CompactedGeneration <= 0 || sysMsg == "" || sc == nil || sc.St == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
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
	autoContinue := allowAutoContinue && hookAutoContinuePreCompact(home, root)
	return telemetry.DedupContextKneeWarningWithAutoContinue(home, convID, modelID, state, func(cID string, genID, turnNum int, sent string) bool {
		return MarkSessionSentinelOnce(db, cID, genID, turnNum, sent)
	}, autoContinue)
}

func buildTurnCompactRehydrate(o Options, sc *Scope, dir string, in HookInput, state readledger.SessionState) string {
	brainRep := ""
	if o.BrainReprime != nil {
		brainRep = o.BrainReprime(dir, o.Home)
	}
	rehydrateRoot := resolveScopeRehydrateRoot(sc, dir)
	convID := resolveHookConvID(state, in.ConversationID)
	return BuildCompactRehydrateSection(rehydrateRoot, convID, max(1, state.GenerationID), brainRep)
}

func buildParallelTurnSections(ctx context.Context, o Options, sc *Scope, dir string, in HookInput, state readledger.SessionState, modelID, dirtySummary string, fastPath bool) ([]string, telemetry.TurnBannerMeta) {
	var sections []string
	var meta telemetry.TurnBannerMeta
	if state.Compacted {
		if rep := buildTurnCompactRehydrate(o, sc, dir, in, state); rep != "" {
			sections = append(sections, rep)
			meta.CompactedGeneration = max(1, state.GenerationID)
		}
	}
	if fastPath && dirtySummary != "" {
		sections = append(sections, dirtySummary)
		meta.DirtyFastPath = true
	}
	convID := resolveHookConvID(state, in.ConversationID)
	var db *sql.DB
	if sc != nil {
		db = sc.St.DB()
	}
	allowAutoContinue := !compassIsSubagentCtx(ctx, db, convID)
	if warnFull, warnShort := dedupContextKnee(o.Home, sc, convID, modelID, state, allowAutoContinue); warnFull != "" {
		sections = append(sections, warnFull)
		meta.ContextKneeWarning = warnShort
	}
	if polWarn := evaluatePreInvocationModelPolicy(o.Home, modelID); polWarn != "" {
		sections = append(sections, polWarn)
		meta.Notices = append(meta.Notices, polWarn)
	}
	return sections, meta
}

func evaluatePreInvocationModelPolicy(home, modelID string) string {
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
	cat, ok, catErr := models.LoadCatalog(home)
	if catErr != nil {
		return fmt.Sprintf("[MODEL_POLICY_VIOLATION] models.json unreadable (%s)", oneLineErr(catErr))
	}
	resolved := modelID
	if ok {
		resolved = models.ResolveCatalogModelID(cat, modelID)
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

func startParallelScopeOnly(ctx context.Context, d Deps, o Options, sc *Scope, _ string, _ string, _ readledger.SessionState) parallelTurnHandles {
	sliceCtx, sliceCancel := context.WithTimeout(ctx, HookSliceDeadline(ctx, o))
	return parallelTurnHandles{
		sliceCh:     launchParallelScopeReconcile(sliceCtx, d, sc),
		sliceCtx:    sliceCtx,
		sliceCancel: sliceCancel,
	}
}

func startParallelTurnWork(ctx context.Context, d Deps, o Options, sc *Scope, dir, convID, cleanPrompt string, state readledger.SessionState, promptFiles []string) parallelTurnHandles {
	h := startParallelScopeOnly(ctx, d, o, sc, dir, convID, state)
	if hasBrainTurnContext(o) {
		brainCtx, brainCancel := context.WithTimeout(ctx, HookBrainDeadline(ctx, o))
		h.brainCtx, h.brainCancel = brainCtx, brainCancel
		h.brainCh = make(chan vet.TurnBrainContext, 1)
		go func() {
			h.brainCh <- invokeBrainTurnContext(brainCtx, o, dir, cleanPrompt, promptFiles)
		}()
	}
	return h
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

func collectParallelTurnWork(ctx context.Context, h parallelTurnHandles) (parallelSliceOutcome, vet.TurnBrainContext, bool) {
	brainCtx, _, ok := awaitParallelBrain(ctx, h)
	if !ok {
		return parallelSliceOutcome{}, vet.TurnBrainContext{}, false
	}
	return awaitParallelSlice(h), brainCtx, true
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

func awaitParallelSlice(h parallelTurnHandles) parallelSliceOutcome {
	if h.sliceCh == nil {
		return parallelSliceOutcome{}
	}
	select {
	case res := <-h.sliceCh:
		return res
	default:
	}
	select {
	case res := <-h.sliceCh:
		return res
	case <-h.sliceCtx.Done():
		if h.sliceCancel != nil {
			h.sliceCancel()
		}
		return parallelSliceOutcome{}
	}
}

func finalizeParallelMeta(home string, sc *Scope, convID string, genID, turnNum int, modelID string, vetRes *vet.Result, slice *vet.SliceResult, brainCtx *vet.TurnBrainContext, meta *telemetry.TurnBannerMeta, sections []string) {
	if sc != nil && sc.St != nil && sc.St.SQLDB != nil {
		filterSessionDedupTurn(sc.St.SQLDB, convID, genID, turnNum, vetRes, slice, brainCtx)
	}
	if nudge := suggestSessionModelNudgeForHome(home, sc, convID, genID, turnNum, modelID, *vetRes); nudge != "" {
		meta.ModelTip = strings.TrimSpace(strings.TrimPrefix(nudge, "model tip: "))
	}
	meta.ExtraSections = sections
	meta.SessionModelResolved = true
}

func launchParallelScopeReconcile(sliceCtx context.Context, d Deps, sc *Scope) chan parallelSliceOutcome {
	ch := make(chan parallelSliceOutcome, 1)
	if sc == nil || sc.St == nil || len(sc.Projects) == 0 {
		ch <- parallelSliceOutcome{}
		return ch
	}
	root := sc.Projects[0]
	dbPath := sc.St.Path
	go func() {
		if sliceCtx.Err() != nil {
			ch <- parallelSliceOutcome{}
			return
		}
		ch <- reconcileParallelScopeSnapshot(sliceCtx, d, root, dbPath)
	}()
	return ch
}

func reconcileParallelScopeSnapshot(sliceCtx context.Context, d Deps, root, dbPath string) parallelSliceOutcome {
	if d.OpenShortTimeoutStoreCtx == nil {
		return parallelSliceOutcome{}
	}
	prepSt := d.OpenShortTimeoutStoreCtx(sliceCtx, dbPath)
	if prepSt == nil {
		return parallelSliceOutcome{}
	}
	defer func() { _ = prepSt.CloseErr() }()
	prepSc, dirtySummary, fast, err := prepareHookScopeReady(sliceCtx, d, root, prepSt)
	if err != nil || prepSc == nil {
		return parallelSliceOutcome{}
	}
	return parallelSliceOutcome{
		dirtySummary: dirtySummary,
		fastPath:     fast,
		leftOut:      append([]string(nil), prepSc.LeftOut...),
	}
}

func hasRemainingBudget(ctx context.Context, minRem time.Duration) bool {
	if ctx == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	if dl, ok := ctx.Deadline(); ok {
		return time.Until(dl) >= minRem
	}
	return true
}
