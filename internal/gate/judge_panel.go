package gate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

const (
	// JudgePanelSize is the number of independent confined judge sandboxes per round.
	JudgePanelSize = 3
	// MaxPanelTries is the hard non-overridable deliberation cap (ADR-002 / MEMORY-judge-panel-retry-cap).
	MaxPanelTries = 2
	// ConsensusTwoOfThree requires at least 2 matching verdicts (PASS or FAIL) for immediate quorum.
	ConsensusTwoOfThree = "2/3"
	// ConsensusThreeOfThree requires all 3 seats to agree (PASS or FAIL).
	ConsensusThreeOfThree = "3/3"

	maxPanelPeerReasonBytes = 4 << 10
)

// PanelSeatOutcome records one isolated judge sandbox invocation within a panel round.
type PanelSeatOutcome struct {
	Seat           int    `json:"seat"`
	Model          string `json:"model"`
	Family         string `json:"family,omitempty"`
	Subfamily      string `json:"subfamily,omitempty"`
	Verdict        string `json:"verdict"`
	FailureCause   string `json:"failure_cause,omitempty"`
	Reason         string `json:"reason,omitempty"`
	FallbackReason string `json:"fallbackReason,omitempty"`
	DeniedActions  bool   `json:"deniedActions,omitempty"`
	DiffTruncated  bool   `json:"diffTruncated,omitempty"`
}

// PanelRoundOutcome summarizes one deliberation round across all panel seats.
type PanelRoundOutcome struct {
	Round         int                `json:"round"`
	Seats         []PanelSeatOutcome `json:"seats"`
	PassCount     int                `json:"passCount"`
	FailCount     int                `json:"failCount"`
	ErrorCount    int                `json:"errorCount"`
	CanceledCount int                `json:"canceledCount,omitempty"`
	Reached       bool               `json:"reached"`
	Verdict       string             `json:"verdict,omitempty"`
}

// JudgePanelReport captures the full multi-round outcome of a 3-sandbox judge panel.
type JudgePanelReport struct {
	PanelID       string              `json:"panelId"`
	Consensus     string              `json:"consensus"`
	MaxTries      int                 `json:"maxTries"`
	Tries         int                 `json:"tries"`
	Verdict       string              `json:"verdict"`
	Summary       string              `json:"summary,omitempty"`
	ArtifactPath  string              `json:"artifactPath,omitempty"`
	DiffTruncated bool                `json:"diffTruncated,omitempty"`
	Rounds        []PanelRoundOutcome `json:"rounds"`
}

func validateLandJudgePanelOptions(opts LandOptions) error {
	return validateJudgePanelOptions(GateOptions{
		Judge:          opts.Judge,
		JudgeModel:     opts.JudgeModel,
		JudgePanel:     opts.JudgePanel,
		PanelConsensus: opts.PanelConsensus,
		JudgeModels:    opts.JudgeModels,
	})
}

func validateJudgePanelOptions(opts GateOptions) error {
	cons := strings.TrimSpace(opts.PanelConsensus)
	if !opts.JudgePanel {
		if cons != "" {
			return refusef("panel consensus requires judge panel")
		}
		if len(opts.JudgeModels) > 0 {
			return refusef("judge models require judge panel")
		}
		return nil
	}
	if strings.TrimSpace(opts.Judge) == "" {
		return refusef("judge panel requires judge criterion")
	}
	if strings.TrimSpace(opts.JudgeModel) != "" {
		return refusef("judge panel cannot be combined with single judge model")
	}
	if cons != "" && cons != ConsensusTwoOfThree && cons != ConsensusThreeOfThree {
		return refusef("invalid panel consensus %q (want %q or %q)", cons, ConsensusTwoOfThree, ConsensusThreeOfThree)
	}
	return validateJudgePanelModels(opts.JudgeModels)
}

func validateJudgePanelModels(explicit []string) error {
	if len(explicit) == 0 {
		return nil
	}
	if len(explicit) != JudgePanelSize {
		return refusef("judge models requires %d entries, got %d", JudgePanelSize, len(explicit))
	}
	seen := make(map[string]bool, len(explicit))
	for i, raw := range explicit {
		id := strings.TrimSpace(raw)
		if id == "" {
			return refusef("judge model entry %d is empty", i+1)
		}
		if models.IsTierAlias(id) {
			return refusef("judge model entry %d %q: bare tier alias is forbidden", i+1, id)
		}
		key := strings.ToLower(id)
		if seen[key] {
			return refusef("judge models must be distinct: duplicate %q", id)
		}
		seen[key] = true
	}
	return nil
}

// EvaluateJudgePanel validates options and explicit model policy, reads and
// size-checks the local diff, resolves 3 diverse judge seats, runs up to
// MaxPanelTries rounds of 3 parallel isolated sandboxes, shares fenced
// anonymized peer rationales on retry round 2, and writes a 0600 O_NOFOLLOW
// dissent artifact if disagreement persists through try 2.
func EvaluateJudgePanel(ctx context.Context, opts GateOptions, tgt gateTarget) (JudgePanelReport, string, bool, error) {
	if err := validateJudgePanelOptions(opts); err != nil {
		return JudgePanelReport{}, "", false, err
	}
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		return JudgePanelReport{}, "", false, refusef("judge home directory required")
	}
	if _, _, err := models.LoadPolicy(home); err != nil {
		return JudgePanelReport{}, "", false, refuseGateJudgeModelErr(err)
	}
	if err := panelValidateExplicitModels(home, opts.JudgeModels); err != nil {
		return JudgePanelReport{}, "", false, err
	}
	baseReq, truncated, err := panelPrepareBaseRequest(ctx, home, opts, tgt)
	if err != nil {
		return JudgePanelReport{}, "", false, err
	}
	agyPath, pickRes, fallback, err := panelResolveModels(ctx, home, opts)
	if err != nil {
		return JudgePanelReport{}, "", false, err
	}
	rep, err := panelRunDeliberation(ctx, opts, tgt, agyPath, pickRes, baseReq)
	if err != nil {
		return JudgePanelReport{}, "", false, err
	}
	truncated = truncated || rep.DiffTruncated
	rep.DiffTruncated = truncated
	return rep, fallback, truncated, nil
}

func refusePanelModelErr(prefix string, err error) error {
	if errors.Is(err, models.ErrPolicyBlocked) {
		return fmt.Errorf("%w: %s: %w", ErrRefused, prefix, err)
	}
	return refusef("%s: %v", prefix, err)
}

func panelValidateExplicitModels(home string, models []string) error {
	for i, raw := range models {
		if _, err := evalGateHeadlessModel(home, raw); err != nil {
			return refusePanelModelErr(fmt.Sprintf("judge panel model entry %d", i+1), err)
		}
	}
	return nil
}

func panelResolveModels(ctx context.Context, home string, opts GateOptions) (string, models.PanelPickResult, string, error) {
	agyPath, lookErr := resolveGateAgyPath(opts.AgyPath)
	needAgy := opts.JudgeRunner == nil || (opts.PanelResolver == nil && len(opts.JudgeModels) == 0)
	if needAgy && lookErr != nil {
		return "", models.PanelPickResult{}, "", refusef("judge panel unavailable: %v", lookErr)
	}
	resolver := opts.PanelResolver
	if resolver == nil {
		resolver = models.ResolveRolePanelWithOptions
	}
	callerModel := firstNonEmptyStr(opts.WorkerModel, resolveGateEnv(opts.Env, "FYR_WORKER_MODEL"))
	pickRes, err := resolver(ctx, models.ResolveRoleOptions{
		Home:         home,
		AgyPath:      agyPath,
		Role:         "judge",
		CallerModel:  callerModel,
		PersistPools: true,
	}, JudgePanelSize, opts.JudgeModels)
	if err != nil {
		return "", models.PanelPickResult{}, "", refusePanelModelErr("judge panel models unavailable", err)
	}
	if err := panelValidateResolvedSeats(home, pickRes.Seats); err != nil {
		return "", models.PanelPickResult{}, "", err
	}
	return agyPath, pickRes, panelJoinFallbacks(pickRes), nil
}

func panelValidateResolvedSeats(home string, seats []models.PanelSeatPick) error {
	if len(seats) != JudgePanelSize {
		return refusef("judge panel resolver returned %d seat(s), want %d", len(seats), JudgePanelSize)
	}
	for i, s := range seats {
		if strings.TrimSpace(s.Pick.Model) == "" {
			return refusef("judge panel seat %d resolved empty model", i+1)
		}
		id, err := evalGateHeadlessModel(home, s.Pick.Model)
		if err != nil {
			return refusePanelModelErr(fmt.Sprintf("judge panel seat %d", i+1), err)
		}
		seats[i].Pick.Model = id
	}
	return nil
}

func panelJoinFallbacks(res models.PanelPickResult) string {
	seen := make(map[string]bool)
	var parts []string
	add := func(raw string) {
		for _, seg := range strings.Split(raw, ";") {
			s := strings.TrimSpace(seg)
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			parts = append(parts, s)
		}
	}
	add(res.FallbackReason)
	for _, s := range res.Seats {
		add(s.Pick.FallbackReason)
	}
	return strings.Join(parts, "; ")
}

func panelPrepareBaseRequest(ctx context.Context, home string, opts GateOptions, tgt gateTarget) (JudgeRequest, bool, error) {
	diffText, truncated, err := readGateJudgeDiff(ctx, tgt.mainRoot, tgt.mergeBase, tgt.head)
	if err != nil {
		return JudgeRequest{}, false, err
	}
	stampSummary, err := readGateJudgeStamp(tgt)
	if err != nil {
		return JudgeRequest{}, false, err
	}
	repoDir := tgt.wtRoot
	if repoDir == "" {
		repoDir = tgt.mainRoot
	}
	return JudgeRequest{
		Home:             home,
		RealHome:         resolveRealHomeWithEnv(opts.RealHome, opts.Env),
		RepoDir:          repoDir,
		Target:           opts.Target,
		MergeBase:        tgt.mergeBase,
		Head:             tgt.head,
		Criterion:        opts.Judge,
		WorkerModel:      opts.WorkerModel,
		WorkerSessionID:  opts.WorkerSessionID,
		Diff:             diffText,
		StampSummary:     stampSummary,
		ContractsContext: readGateJudgeContracts(ctx, home, repoDir, tgt.mainRoot, tgt.mergeBase, tgt.head, diffText, truncated),
		DiffTruncated:    truncated,
	}, truncated, nil
}

func panelRunDeliberation(ctx context.Context, opts GateOptions, tgt gateTarget, agyPath string, pickRes models.PanelPickResult, baseReq JudgeRequest) (JudgePanelReport, error) {
	consensus := strings.TrimSpace(opts.PanelConsensus)
	if consensus == "" {
		consensus = ConsensusTwoOfThree
	}
	rep := JudgePanelReport{
		PanelID:       panelNewID(),
		Consensus:     consensus,
		MaxTries:      MaxPanelTries,
		DiffTruncated: baseReq.DiffTruncated,
	}
	var priorBlock string
	for round := 1; round <= MaxPanelTries; round++ {
		if err := ctx.Err(); err != nil {
			return JudgePanelReport{}, err
		}
		ro, err := panelRunRound(ctx, opts, agyPath, pickRes.Seats, baseReq, round, consensus, priorBlock)
		if err != nil {
			return JudgePanelReport{}, err
		}
		if err := ctx.Err(); err != nil {
			return JudgePanelReport{}, err
		}
		rep.DiffTruncated = rep.DiffTruncated || panelRoundDiffTruncated(ro.Seats)
		rep.Rounds = append(rep.Rounds, ro)
		rep.Tries = round
		if ro.Reached {
			rep.Verdict = ro.Verdict
			rep.Summary = panelFormatReachedSummary(consensus, ro)
			return rep, nil
		}
		if round < MaxPanelTries {
			priorBlock = panelBuildPriorRoundBlock(ro)
		}
	}
	return panelFinalizeEscalation(opts, tgt, rep), nil
}

func panelRoundDiffTruncated(seats []PanelSeatOutcome) bool {
	for _, s := range seats {
		if s.DiffTruncated {
			return true
		}
	}
	return false
}

func panelTallyRound(round int, consensus string, seats []PanelSeatOutcome) PanelRoundOutcome {
	ro := PanelRoundOutcome{Round: round, Seats: seats}
	hasDenied := false
	for _, s := range seats {
		if s.DeniedActions {
			hasDenied = true
		}
		switch s.Verdict {
		case "PASS":
			ro.PassCount++
		case "FAIL":
			ro.FailCount++
		case "CANCELED":
			ro.CanceledCount++
		default:
			ro.ErrorCount++
		}
	}
	ro.Verdict, ro.Reached = panelEvalConsensus(consensus, ro.PassCount, ro.FailCount, hasDenied)
	return ro
}

func panelEvalConsensus(consensus string, passCount, failCount int, hasDeniedActions bool) (string, bool) {
	if consensus == ConsensusThreeOfThree {
		if passCount == JudgePanelSize && !hasDeniedActions {
			return "PASS", true
		}
		if failCount == JudgePanelSize {
			return "FAIL", true
		}
		return "", false
	}
	if failCount >= 2 {
		return "FAIL", true
	}
	if passCount >= 2 && !hasDeniedActions {
		return "PASS", true
	}
	return "", false
}

func panelFinalizeEscalation(opts GateOptions, tgt gateTarget, rep JudgePanelReport) JudgePanelReport {
	rep.Verdict = "ESCALATE"
	last := rep.Rounds[len(rep.Rounds)-1]
	critHash := panelCriterionHash(opts.Judge)
	artPath, artErr := panelWriteDissentArtifact(tgt.mainRoot, opts.Target, critHash, rep, time.Now().UTC())
	if artErr == nil {
		rep.ArtifactPath = artPath
		rep.Summary = fmt.Sprintf("panel exhausted %d/%d tries without %s consensus (%s); dissent artifact: %s",
			rep.Tries, rep.MaxTries, rep.Consensus, panelFormatRoundCounts(last), artPath)
		return rep
	}
	rep.Summary = fmt.Sprintf("panel exhausted %d/%d tries without %s consensus (%s); dissent artifact refused (%s); %s",
		rep.Tries, rep.MaxTries, rep.Consensus, panelFormatRoundCounts(last),
		search.Printable(artErr.Error()), panelFormatInlineDissent(rep))
	return rep
}

func applyGateJudgePanel(ctx context.Context, opts GateOptions, tgt gateTarget, rep *GateReport) error {
	panelRep, fb, truncated, err := EvaluateJudgePanel(ctx, opts, tgt)
	if err != nil {
		if errors.Is(err, models.ErrPolicyBlocked) {
			cons := strings.TrimSpace(opts.PanelConsensus)
			if cons == "" {
				cons = ConsensusTwoOfThree
			}
			rep.JudgeModel = "panel:" + cons
			rep.JudgeVerdict = "ERROR"
			if opts.RecordVerdict != nil {
				_ = opts.RecordVerdict(JudgeVerdictRecord{
					TS:              time.Now().UnixMilli(),
					ProjectRoot:     tgt.mainRoot,
					RepoID:          resolveGateRepoID(ctx, tgt.mainRoot),
					Target:          opts.Target,
					Model:           rep.JudgeModel,
					WorkerModel:     firstNonEmptyStr(opts.WorkerModel, resolveGateEnv(opts.Env, "FYR_WORKER_MODEL")),
					WorkerSessionID: firstNonEmptyStr(opts.WorkerSessionID, resolveGateEnv(opts.Env, "FYR_WORKER_SESSION")),
					CriterionHash:   panelCriterionHash(opts.Judge),
					Verdict:         "ERROR",
					FailureCause:    judgeCausePolicyBlocked,
					PanelID:         panelNewID(),
					ConsensusPolicy: cons,
					RowKind:         "panel_final",
				})
			}
		}
		return err
	}
	rep.JudgeModel = "panel:" + panelRep.Consensus
	rep.JudgeVerdict = panelRep.Verdict
	rep.JudgeFallback = fb
	rep.DiffTruncated = truncated || panelRep.DiffTruncated
	rep.JudgePanel = &panelRep
	if err := panelEmitVerdictRecords(ctx, opts, tgt, panelRep, fb); err != nil {
		return err
	}
	if panelRep.Verdict != "PASS" {
		detail := sanitizeJudgeReason(panelRep.Summary)
		if detail == "" {
			detail = fmt.Sprintf("verdict=%s", search.Printable(panelRep.Verdict))
		}
		rep.Findings = append(rep.Findings, GateFinding{Check: "judge-panel", Detail: detail})
		return failf("judge panel %s: %s", strings.ToLower(panelRep.Verdict), detail)
	}
	return nil
}
