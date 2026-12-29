package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/trail"
)

// TurnIntentLookup holds Turn-0 or plan intent data resolved outside gate.
type TurnIntentLookup struct {
	RawPrompt, ImprovedPrompt string
	PivotFiles                []string
	ConversationID            string
	TurnNum                   int
}

// IntentJudgeRequest carries redacted, bounded inputs to an intent judge.
type IntentJudgeRequest struct {
	Home, RealHome, RepoDir, Target, Branch, MergeBase, Head string
	Intent, IntentSource, Model, Tier                        string
	WorkerModel, WorkerSessionID, ConversationID             string
	Lease, PivotFiles                                        []string
	TurnNum                                                  int
	Diff, UntrackedPreview, ContractsContext                 string
	DiffTruncated                                            bool
}

// IntentJudgeResult holds the parsed intent verdict and model attribution.
type IntentJudgeResult struct {
	Model, WorkerModel, WorkerSessionID, FallbackReason string
	Verdict, Confidence, Summary, CourseCorrection      string
	Drifts                                              []string
	DiffTruncated                                       bool
}

// CheckIntentOptions configures CheckIntent in working-tree or branch mode.
type CheckIntentOptions struct {
	Dir, Home, RealHome, AgyPath, Intent, IntentFile, PlanID, ConvID string
	Base, Target, LeaseFile, Model, Tier                             string
	WorkerModel, WorkerSessionID                                     string
	Lease                                                            []string
	Force                                                            bool
	Env                                                              func(string) string
	ReadTurnIntent                                                   func(root, convID, planID string) (TurnIntentLookup, error)
	JudgeRunner                                                      func(context.Context, IntentJudgeRequest) (IntentJudgeResult, error)
	RecordVerdict                                                    func(JudgeVerdictRecord) error
	Now                                                              func() time.Time
}

// CheckIntentReport summarizes an intent drift evaluation.
type CheckIntentReport struct {
	OK               bool     `json:"ok"`
	Verdict          string   `json:"verdict"`
	Confidence       string   `json:"confidence"`
	Summary          string   `json:"summary"`
	Drifts           []string `json:"drifts,omitempty"`
	CourseCorrection string   `json:"courseCorrection,omitempty"`
	Cached           bool     `json:"cached"`
	StampPath        string   `json:"stampPath,omitempty"`
	TreeSHA256       string   `json:"treeSha256"`
	IntentSHA256     string   `json:"intentSha256"`
	Model            string   `json:"model,omitempty"`
	FallbackReason   string   `json:"fallbackReason,omitempty"`
	DiffTruncated    bool     `json:"diffTruncated,omitempty"`
}

type intentRunTarget struct {
	mainRoot, repoDir, target, label, branch, mergeBase, head, treeSHA string
	lease                                                              []string
}

// CheckIntent evaluates whether working-tree or branch changes align with an
// explicit, plan, or Turn-0 intent anchor via a cross-family isolated judge.
func CheckIntent(ctx context.Context, opts CheckIntentOptions) (CheckIntentReport, error) {
	tier := strings.ToLower(strings.TrimSpace(opts.Tier))
	if tier != "" && tier != "pro" && tier != "flash" {
		return CheckIntentReport{}, refusef("invalid tier %q (want pro or flash)", opts.Tier)
	}
	if strings.TrimSpace(opts.Model) != "" || spawnHasControlChar(opts.Model) {
		if _, err := evalGateHeadlessModel(opts.Home, opts.Model); err != nil {
			return CheckIntentReport{}, refusef("judge model unavailable: %v", err)
		}
	}
	lease, err := loadLeasePatterns(GateOptions{Lease: opts.Lease, LeaseFile: intentResolveRelPath(strings.TrimSpace(opts.LeaseFile), opts.Dir)})
	if err != nil {
		return CheckIntentReport{}, err
	}
	if strings.TrimSpace(opts.Target) != "" {
		return intentCheckBranch(ctx, opts, lease)
	}
	return intentCheckDirty(ctx, opts, lease)
}

func intentCheckBranch(ctx context.Context, opts CheckIntentOptions, lease []string) (CheckIntentReport, error) {
	tgt, err := resolveGateTarget(ctx, GateOptions{Dir: opts.Dir, Target: opts.Target, Base: opts.Base})
	if err != nil {
		return CheckIntentReport{}, err
	}
	repoDir := firstNonEmptyStr(tgt.wtRoot, tgt.mainRoot)
	anchor, err := intentResolveAnchor(opts, repoDir)
	if err != nil {
		return CheckIntentReport{}, err
	}
	specs, err := intentBranchDiffPathspecs(ctx, tgt.mainRoot, tgt.mergeBase, tgt.head)
	if err != nil {
		return CheckIntentReport{}, err
	}
	rawDiff, rawStat, err := intentGitDiffAndStat(ctx, tgt.mainRoot, []string{tgt.mergeBase + ".." + tgt.head}, specs)
	if err != nil {
		return CheckIntentReport{}, err
	}
	treeSHA := intentSHA256Hex("branch\x00" + tgt.mergeBase + "\x00" + tgt.head + "\x00" + rawDiff)
	if strings.TrimSpace(rawDiff) == "" {
		return CheckIntentReport{OK: true, Verdict: "ALIGNED", Confidence: "high", Summary: "no changes to evaluate", TreeSHA256: treeSHA, IntentSHA256: intentSHA256Hex(anchor.text)}, nil
	}
	rt := intentRunTarget{
		mainRoot: tgt.mainRoot, repoDir: repoDir, target: opts.Target, label: firstNonEmptyStr(tgt.branch, opts.Target),
		branch: tgt.branch, mergeBase: tgt.mergeBase, head: tgt.head, treeSHA: treeSHA, lease: lease,
	}
	rep, _, err := intentRunAndEmit(ctx, opts, rt, anchor, rawDiff, rawStat, "")
	return rep, err
}

func intentCheckDirty(ctx context.Context, opts CheckIntentOptions, lease []string) (CheckIntentReport, error) {
	mainRoot, top, err := trail.Roots(firstNonEmptyStr(opts.Dir, "."))
	if err != nil {
		return CheckIntentReport{}, refusef("resolve checkout root: %v", err)
	}
	if err := intentCheckScratchSafe(top); err != nil {
		return CheckIntentReport{}, err
	}
	anchor, err := intentResolveAnchor(opts, top)
	if err != nil {
		return CheckIntentReport{}, err
	}
	intentSHA := intentSHA256Hex(anchor.text)
	snap, err := intentSnapshotDirtyTree(ctx, top)
	if err != nil {
		return CheckIntentReport{}, err
	}
	if len(snap.entries) == 0 {
		return CheckIntentReport{OK: true, Verdict: "ALIGNED", Confidence: "high", Summary: "no changes to evaluate", TreeSHA256: snap.treeSHA, IntentSHA256: intentSHA}, nil
	}
	scopeSHA := intentScopeSHA256(lease, anchor.pivotFiles)
	if !opts.Force {
		if rep, hit, err := intentCheckCachedStamp(top, snap.treeSHA, intentSHA, snap.gitIndexSHA, scopeSHA); err != nil || hit {
			return rep, err
		}
	}
	rawDiff, rawStat, rawUntracked, err := intentReadDirtyContent(ctx, top, snap)
	if err != nil {
		return CheckIntentReport{}, err
	}
	rt := intentRunTarget{
		mainRoot: firstNonEmptyStr(mainRoot, top), repoDir: top, target: "working-tree",
		label: firstNonEmptyStr(snap.branch, "working-tree"), branch: snap.branch, head: snap.head,
		treeSHA: snap.treeSHA, lease: lease,
	}
	rep, now, err := intentRunAndEmit(ctx, opts, rt, anchor, rawDiff, rawStat, rawUntracked)
	if err != nil {
		return CheckIntentReport{}, err
	}
	rep.StampPath, err = intentWriteDirtyStamp(top, snap, anchor, intentSHA, scopeSHA, opts, rep, now)
	return rep, err
}

func intentNormalizeScopeItems(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	var out []string
	for _, raw := range items {
		norm := filepath.ToSlash(strings.TrimSpace(raw))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	slices.Sort(out)
	return out
}

func intentScopeSHA256(lease, pivotFiles []string) string {
	normLease := intentNormalizeScopeItems(lease)
	normPivots := intentNormalizeScopeItems(pivotFiles)
	if len(normLease) == 0 && len(normPivots) == 0 {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "lease:%d\n", len(normLease))
	for _, p := range normLease {
		fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	fmt.Fprintf(h, "pivots:%d\n", len(normPivots))
	for _, p := range normPivots {
		fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func intentCheckScratchSafe(top string) error {
	if err := checkScratchNoSymlinks(top); err != nil {
		return err
	}
	f, err := trail.OpenRegular(filepath.Join(top, filepath.FromSlash(trail.IntentStampRelPath)))
	if err == nil {
		_ = f.Close()
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return refusef("%v", err)
}

func intentCheckCachedStamp(top, treeSHA, intentSHA, gitIdxSHA, scopeSHA string) (CheckIntentReport, bool, error) {
	st, err := trail.ReadIntentStamp(top)
	if errors.Is(err, os.ErrNotExist) {
		return CheckIntentReport{}, false, nil
	}
	if err != nil {
		return CheckIntentReport{}, false, refusef("read %s: %v", trail.IntentStampRelPath, err)
	}
	validVerdict := st.Verdict == "ALIGNED" || st.Verdict == "DRIFT" || st.Verdict == "BLOCKED"
	if st.TreeSHA256 != treeSHA || st.IntentSHA256 != intentSHA || st.GitIndexSHA256 != gitIdxSHA || st.ScopeSHA256 != scopeSHA || !validVerdict {
		return CheckIntentReport{}, false, nil
	}
	return CheckIntentReport{
		OK: st.Verdict == "ALIGNED", Verdict: st.Verdict, Confidence: st.Confidence, Summary: st.Summary,
		Drifts: st.Drifts, CourseCorrection: st.CourseCorrection, Cached: true,
		StampPath:  filepath.Join(top, filepath.FromSlash(trail.IntentStampRelPath)),
		TreeSHA256: treeSHA, IntentSHA256: intentSHA, Model: st.Model, FallbackReason: st.FallbackReason,
	}, true, nil
}

func intentRunAndEmit(ctx context.Context, opts CheckIntentOptions, rt intentRunTarget, anchor intentAnchor, rawDiff, rawStat, rawUntracked string) (CheckIntentReport, time.Time, error) {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		return CheckIntentReport{}, time.Time{}, refusef("judge home directory required")
	}
	agyPath, model, fb, err := intentResolveJudgeModel(ctx, home, opts)
	if err != nil {
		return CheckIntentReport{}, time.Time{}, err
	}
	req := IntentJudgeRequest{
		Home: home, RealHome: resolveRealHomeWithEnv(opts.RealHome, opts.Env), RepoDir: rt.repoDir, Target: rt.target,
		Branch: rt.branch, MergeBase: rt.mergeBase, Head: rt.head, Intent: anchor.text, IntentSource: anchor.source,
		Lease: rt.lease, PivotFiles: anchor.pivotFiles, ConversationID: anchor.conversationID, TurnNum: anchor.turnNum,
		Model:            model,
		WorkerModel:      firstNonEmptyStr(opts.WorkerModel, resolveGateEnv(opts.Env, "FYR_WORKER_MODEL")),
		WorkerSessionID:  firstNonEmptyStr(opts.WorkerSessionID, resolveGateEnv(opts.Env, "FYR_WORKER_SESSION")),
		ContractsContext: buildGateContractsContext(ctx, home, rt.repoDir, rt.mainRoot, rawDiff, rawUntracked, nil),
	}
	mat, err := intentPrepareMaterials(req, rawDiff, rawStat, rawUntracked)
	if err != nil {
		return CheckIntentReport{}, time.Time{}, err
	}
	req.Diff, req.UntrackedPreview, req.DiffTruncated = mat.diff, mat.untracked, mat.diffTruncated
	res, err := intentRunJudge(ctx, opts, agyPath, model, fb, req)
	if err != nil {
		return CheckIntentReport{}, time.Time{}, err
	}
	now, intentSHA := time.Now().UTC(), intentSHA256Hex(anchor.text)
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	if err := intentEmitVerdict(ctx, opts, rt.mainRoot, rt.label, intentSHA, res, now); err != nil {
		return CheckIntentReport{}, time.Time{}, err
	}
	return CheckIntentReport{
		OK: res.Verdict == "ALIGNED", Verdict: res.Verdict, Confidence: res.Confidence, Summary: res.Summary,
		Drifts: res.Drifts, CourseCorrection: res.CourseCorrection, TreeSHA256: rt.treeSHA, IntentSHA256: intentSHA,
		Model: res.Model, FallbackReason: res.FallbackReason, DiffTruncated: res.DiffTruncated,
	}, now, nil
}

func intentResolveJudgeModel(ctx context.Context, home string, opts CheckIntentOptions) (agyPath, model, fallback string, err error) {
	agyPath, lookErr := resolveGateAgyPath(opts.AgyPath)
	if (strings.TrimSpace(opts.Model) == "" || opts.JudgeRunner == nil) && lookErr != nil {
		return "", "", "", refusef("judge unavailable: %v", lookErr)
	}
	callerModel := firstNonEmptyStr(opts.WorkerModel, resolveGateEnv(opts.Env, "FYR_WORKER_MODEL"))
	model, reason, err := models.ResolveRoleModelWithOptions(ctx, models.ResolveRoleOptions{
		Home:          home,
		AgyPath:       agyPath,
		Role:          "judge",
		ExplicitModel: opts.Model,
		CallerModel:   callerModel,
		PersistPools:  true,
	})
	if err != nil {
		return "", "", "", refusef("judge model unavailable: %v", err)
	}
	if strings.TrimSpace(opts.Model) == "" && strings.Contains(reason, "fallback") {
		fallback = reason
	}
	return agyPath, model, fallback, nil
}

func intentEmitVerdict(ctx context.Context, opts CheckIntentOptions, mainRoot, label, intentSHA string, res IntentJudgeResult, now time.Time) error {
	if opts.RecordVerdict == nil {
		return nil
	}
	verdict := "FAIL"
	if res.Verdict == "ALIGNED" {
		verdict = "PASS"
	}
	return opts.RecordVerdict(JudgeVerdictRecord{
		TS: now.UnixMilli(), ProjectRoot: mainRoot, RepoID: resolveGateRepoID(ctx, mainRoot),
		Target: "intent:" + label, Model: res.Model, WorkerModel: res.WorkerModel,
		WorkerSessionID: res.WorkerSessionID, FallbackReason: res.FallbackReason, CriterionHash: intentSHA, Verdict: verdict,
	})
}

func intentWriteDirtyStamp(top string, snap intentDirtySnapshot, anchor intentAnchor, intentSHA, scopeSHA string, opts CheckIntentOptions, rep CheckIntentReport, now time.Time) (string, error) {
	st := trail.IntentStamp{
		TreeSHA256: snap.treeSHA, IntentSHA256: intentSHA, ScopeSHA256: scopeSHA, Head: snap.head, GitIndexSHA256: snap.gitIndexSHA,
		Branch: snap.branch, ConversationID: firstNonEmptyStr(anchor.conversationID, opts.ConvID), TurnNum: anchor.turnNum,
		Verdict: rep.Verdict, Confidence: rep.Confidence, Summary: rep.Summary, Drifts: rep.Drifts,
		CourseCorrection: rep.CourseCorrection, Model: rep.Model,
		WorkerModel:     firstNonEmptyStr(opts.WorkerModel, resolveGateEnv(opts.Env, "FYR_WORKER_MODEL")),
		WorkerSessionID: firstNonEmptyStr(opts.WorkerSessionID, resolveGateEnv(opts.Env, "FYR_WORKER_SESSION")),
		FallbackReason:  rep.FallbackReason, TouchedFiles: snap.touchedFiles, TouchedTruncated: snap.touchedTruncated,
		UpdatedAt: now.UTC().Format(time.RFC3339Nano), UpdatedAtMS: now.UnixMilli(),
	}
	p, err := trail.WriteIntentStamp(top, st)
	if errors.Is(err, trail.ErrStampSymlink) || errors.Is(err, trail.ErrStampNotRegular) {
		return "", refusef("%v", err)
	}
	return p, err
}
