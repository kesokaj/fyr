package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

// Exit codes for `fyr continue spawn` and gate.Spawn.
const (
	SpawnExitOK       = 0
	SpawnExitError    = 1
	SpawnExitUsage    = 2
	SpawnExitFallback = 3
	SpawnExitGuard    = 4
)

const sec = "secret_path"

// Machine-readable status codes returned in SpawnResult.Code.
const (
	SpawnCodeOK               = "ok"
	SpawnCodeAPIError         = "api_error"
	SpawnCodeUsage            = "usage"
	SpawnCodeDisabled         = "disabled"
	SpawnCodeMissingEnv       = "missing_env"
	SpawnCodeSandboxBlocked   = "sandbox_blocked"
	SpawnCodeDirtyTree        = "dirty_tree"
	SpawnCodeMissingHandoff   = "missing_handoff"
	SpawnCodeNothingQueued    = "nothing_queued"
	SpawnCodeMaxHops          = "max_hops"
	SpawnCodeAlreadySpawned   = "already_spawned"
	SpawnCodeStalled          = "stalled"
	SpawnCodeWorkerMode       = "worker_mode"
	SpawnCodeReleaseGuard     = "release_guard"
	SpawnCodeSecretPath       = sec
	SpawnCodeModelUnavailable = "model_unavailable"
)

// SpawnOptions configures gate.Spawn.
type SpawnOptions struct {
	Dir           string
	Home          string
	HandoffID     string
	PromptFile    string
	StdinPrompt   string
	Title         string
	Model         string
	Role          string
	EnvironmentID string
	Tags          []string
	AllowDirty    bool
	ArchiveParent bool
	DryRun        bool

	// Optional seams for tests and callers.
	Creator          conversations.Creator
	Getenv           func(string) string
	Now              func() time.Time
	AllowEvalModel   bool
	SessionLastModel func(repoRoot, convID string) string
	SessionAgentRole func(repoRoot, convID string) string
	ModelPicker      func(ctx context.Context, home, role, callerModel string) (string, string, error)
}

// SpawnResult is the structured outcome of gate.Spawn for CLI and JSON output.
type SpawnResult struct {
	OK                   bool     `json:"ok"`
	ExitCode             int      `json:"exit_code"`
	Code                 string   `json:"code"`
	Message              string   `json:"message,omitempty"`
	FallbackManual       bool     `json:"fallback_manual"`
	DryRun               bool     `json:"dry_run,omitempty"`
	ConversationID       string   `json:"conversation_id,omitempty"`
	ConversationLink     string   `json:"conversation_link,omitempty"`
	RootConversationID   string   `json:"root_conversation_id,omitempty"`
	ParentConversationID string   `json:"parent_conversation_id,omitempty"`
	ProjectID            string   `json:"project_id,omitempty"`
	EnvironmentID        string   `json:"environment_id,omitempty"`
	ProjectRoot          string   `json:"project_root,omitempty"`
	HandoffID            string   `json:"handoff_id,omitempty"`
	PlanID               string   `json:"plan_id,omitempty"`
	Title                string   `json:"title,omitempty"`
	Tags                 []string `json:"tags,omitempty"`
	Model                string   `json:"model,omitempty"`
	ModelSource          string   `json:"model_source,omitempty"`
	Hop                  int      `json:"hop,omitempty"`
	MaxHops              int      `json:"max_hops,omitempty"`
	GitHead              string   `json:"git_head,omitempty"`
	DirtyTreeSHA         string   `json:"dirty_tree_sha,omitempty"`
	PlanCheckboxDigest   string   `json:"plan_checkbox_digest,omitempty"`
	Redacted             bool     `json:"redacted"`
	ParentArchived       bool     `json:"parent_archived"`
	Warning              string   `json:"warning,omitempty"`
	PromptPreview        string   `json:"prompt_preview,omitempty"`
	MissingEnv           []string `json:"missing_env,omitempty"`
}

// SpawnError wraps a non-zero Spawn outcome with its exit code and machine code.
type SpawnError struct {
	ExitCode int
	Code     string
	Message  string
}

func (e *SpawnError) Error() string { return e.Code + ": " + e.Message }

type spawnEnv struct {
	lsAddr        string
	csrf          string
	projectID     string
	convID        string
	environmentID string
}

type spawnInput struct {
	prompt          string
	defaultTitle    string
	handoffID       string
	handoffLabel    string
	handoffVerified bool
}

type spawnPrepared struct {
	home               string
	mainRoot           string
	topRoot            string
	projectRoot        string
	pol                conversations.EffectiveContinuationPolicy
	env                spawnEnv
	in                 spawnInput
	gitHead            string
	dirtyTreeSHA       string
	planCheckboxDigest string
	model              string
	modelSource        string
}

// Spawn validates policy, environment, and all mechanical anti-loop/safety
// guardrails, then spawns (or dry-runs) a continuation conversation via the
// loopback ConversationService client.
func Spawn(ctx context.Context, opts SpawnOptions) (SpawnResult, error) {
	prep, failRes, err := spawnPrepare(ctx, opts)
	if err != nil {
		return failRes, err
	}
	return spawnExecute(ctx, prep, opts)
}

func spawnPrepare(ctx context.Context, opts SpawnOptions) (spawnPrepared, SpawnResult, error) {
	if msg := spawnValidateOptions(opts); msg != "" {
		return spawnPrepFail(SpawnExitUsage, SpawnCodeUsage, msg)
	}
	home, mainRoot, topRoot, err := spawnResolveRoots(opts)
	if err != nil {
		return spawnPrepFail(SpawnExitUsage, SpawnCodeUsage, err.Error())
	}
	projectRoot := conversations.CanonicalProjectRoot(mainRoot)
	pol, res, err := spawnLoadPolicy(home, projectRoot)
	if err != nil {
		return spawnPrepared{}, res, err
	}
	getenv := spawnGetenv(opts.Getenv)
	env, res, err := spawnValidateEnv(getenv, opts)
	if err != nil {
		return spawnPrepared{}, res, err
	}
	if msg := spawnCheckWorkerEnvAndGit(ctx, mainRoot, topRoot, env.convID, getenv, opts); msg != "" {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeWorkerMode, msg)
	}
	if msg := spawnCheckReleaseLocks(topRoot); msg != "" {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeReleaseGuard, msg)
	}
	in, res, err := spawnResolveInput(home, topRoot, opts)
	if err != nil {
		return spawnPrepared{}, res, err
	}
	return spawnFinalizePrep(ctx, spawnPrepared{
		home: home, mainRoot: mainRoot, topRoot: topRoot, projectRoot: projectRoot,
		pol: pol, env: env, in: in,
	}, opts)
}

func spawnFinalizePrep(ctx context.Context, prep spawnPrepared, opts SpawnOptions) (spawnPrepared, SpawnResult, error) {
	if spawnIsNothingQueued(prep.in.prompt) {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeNothingQueued, "prompt is empty or states Nothing queued")
	}
	if msg := spawnHasWorkerKickoffMarkers(prep.in.prompt); msg != "" {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeWorkerMode, msg)
	}
	if msg := spawnCheckHumanOrReleaseGuard(prep.home, prep.topRoot, prep.in.prompt); msg != "" {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeReleaseGuard, msg)
	}
	dirtySHA, dirtyMsg, err := spawnCheckTreeAndDigest(ctx, prep.topRoot, opts.AllowDirty, prep.in.handoffVerified)
	if err != nil {
		return spawnPrepFail(SpawnExitError, SpawnCodeAPIError, err.Error())
	}
	if dirtyMsg != "" {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeDirtyTree, dirtyMsg)
	}
	prep.dirtyTreeSHA = dirtySHA
	head, err := spawnResolveGitHead(ctx, prep.topRoot)
	if err != nil {
		return spawnPrepFail(SpawnExitError, SpawnCodeAPIError, err.Error())
	}
	prep.gitHead = head
	prep.planCheckboxDigest = spawnPlanCheckboxDigest(prep.home, prep.topRoot)
	model, src, err := spawnResolveModel(ctx, prep.home, prep.topRoot, prep.env.convID, prep.pol, opts)
	if reason := spawnModelFailureReason(model, err); reason != "" {
		return spawnPrepFail(SpawnExitGuard, SpawnCodeModelUnavailable, "unable to resolve model: "+reason)
	}
	prep.model, prep.modelSource = model, src
	return prep, SpawnResult{}, nil
}

func spawnModelFailureReason(model string, err error) string {
	if err != nil {
		return err.Error()
	}
	if strings.TrimSpace(model) == "" {
		return "empty model id"
	}
	if spawnHasControlChar(model) {
		return "model contains control characters"
	}
	return ""
}

func spawnExecute(ctx context.Context, p spawnPrepared, opts SpawnOptions) (SpawnResult, error) {
	if !opts.DryRun {
		unlock, _, err := conversations.AcquireContinuationLock(p.home, false)
		if err != nil {
			return spawnFail(SpawnExitError, SpawnCodeAPIError, fmt.Sprintf("acquire continuation lock: %v", err))
		}
		defer unlock()
	}

	chains, _, err := conversations.LoadContinuationChains(p.home)
	if err != nil {
		return spawnFail(SpawnExitError, SpawnCodeAPIError, fmt.Sprintf("load continuation chains: %v", err))
	}
	rootID, nextHop, res, err := spawnCheckChainGuards(chains, p)
	if err != nil {
		return res, err
	}
	req, redacted := spawnBuildCreateRequest(p, rootID, nextHop, opts)
	planID := spawnExtractPlanID(p.in.prompt)
	baseRes := spawnBaseResult(p, req, rootID, planID, nextHop, redacted)
	if opts.DryRun {
		baseRes.DryRun = true
		baseRes.PromptPreview = req.Prompt[0].Text
		return baseRes, nil
	}
	return spawnCreateAndRecord(ctx, p, &chains, req, baseRes, opts)
}

func spawnCheckChainGuards(chains conversations.ChainStore, p spawnPrepared) (string, int, SpawnResult, error) {
	if existing, ok := chains.FindByParentConvID(p.env.convID); ok {
		res, err := spawnFail(SpawnExitGuard, SpawnCodeAlreadySpawned,
			fmt.Sprintf("conversation %s already spawned child %s", p.env.convID, existing.ConversationID))
		return "", 0, res, err
	}
	parentNode, hasParent := chains.FindByConvID(p.env.convID)
	rootID, nextHop := p.env.convID, 1
	if hasParent {
		if parentNode.RootConversationID != "" {
			rootID = parentNode.RootConversationID
		}
		nextHop = parentNode.Hop + 1
	}
	if nextHop > p.pol.MaxHops {
		res, err := spawnFail(SpawnExitGuard, SpawnCodeMaxHops,
			fmt.Sprintf("hop %d/%d exceeds max_hops", nextHop, p.pol.MaxHops))
		return "", 0, res, err
	}
	if nextHop >= 2 && hasParent &&
		p.gitHead == parentNode.GitHead &&
		p.planCheckboxDigest == parentNode.PlanCheckboxDigest &&
		p.dirtyTreeSHA == parentNode.DirtyTreeSHA {
		res, err := spawnFail(SpawnExitGuard, SpawnCodeStalled,
			fmt.Sprintf("zero progress since hop %d (HEAD, plan checkboxes, and dirty tree unchanged)", parentNode.Hop))
		return "", 0, res, err
	}
	return rootID, nextHop, SpawnResult{}, nil
}

func spawnBuildCreateRequest(p spawnPrepared, rootID string, nextHop int, opts SpawnOptions) (conversations.CreateRequest, bool) {
	cleanPrompt := redact.Redact(p.in.prompt)
	redacted := cleanPrompt != p.in.prompt

	rawTitle := strings.TrimSpace(opts.Title)
	if rawTitle == "" {
		rawTitle = strings.TrimSpace(p.in.defaultTitle)
	}
	if rawTitle == "" {
		rawTitle = "Continuation"
	}
	cleanTitle := redact.Redact(rawTitle)
	if cleanTitle != rawTitle {
		redacted = true
	}

	var cleanTags []string
	for _, raw := range opts.Tags {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		ct := redact.Redact(t)
		if ct != t {
			redacted = true
		}
		cleanTags = append(cleanTags, ct)
	}

	header := fmt.Sprintf("[FYR_AUTO_HANDOFF hop=%d/%d root=%s parent=%s handoff=%s]\n",
		nextHop, p.pol.MaxHops, spawnShortID(rootID), spawnShortID(p.env.convID), p.in.handoffLabel)
	req := conversations.CreateRequest{
		ProjectID:     p.env.projectID,
		EnvironmentID: p.env.environmentID,
		Title:         cleanTitle,
		Tags:          cleanTags,
		Model:         p.model,
		Prompt:        []conversations.CreatePromptItem{{Text: header + cleanPrompt}},
	}
	return req, redacted
}

func spawnBaseResult(p spawnPrepared, req conversations.CreateRequest, rootID, planID string, nextHop int, redacted bool) SpawnResult {
	return SpawnResult{
		OK:                   true,
		ExitCode:             SpawnExitOK,
		Code:                 SpawnCodeOK,
		RootConversationID:   rootID,
		ParentConversationID: p.env.convID,
		ProjectID:            p.env.projectID,
		EnvironmentID:        p.env.environmentID,
		ProjectRoot:          p.projectRoot,
		HandoffID:            p.in.handoffID,
		PlanID:               planID,
		Title:                req.Title,
		Tags:                 req.Tags,
		Model:                p.model,
		ModelSource:          p.modelSource,
		Hop:                  nextHop,
		MaxHops:              p.pol.MaxHops,
		GitHead:              p.gitHead,
		DirtyTreeSHA:         p.dirtyTreeSHA,
		PlanCheckboxDigest:   p.planCheckboxDigest,
		Redacted:             redacted,
	}
}

func spawnCreateAndRecord(ctx context.Context, p spawnPrepared, chains *conversations.ChainStore, req conversations.CreateRequest, res SpawnResult, opts SpawnOptions) (SpawnResult, error) {
	creator := opts.Creator
	if creator == nil {
		hc, err := conversations.NewHTTPClient(p.env.lsAddr, p.env.csrf, nil)
		if err != nil {
			return spawnFail(SpawnExitUsage, SpawnCodeUsage, err.Error())
		}
		creator = hc
	}
	created, err := creator.Create(ctx, req)
	if err != nil {
		if errors.Is(err, conversations.ErrSandboxBlocked) {
			return spawnFail(SpawnExitFallback, SpawnCodeSandboxBlocked, err.Error())
		}
		return spawnFail(SpawnExitError, SpawnCodeAPIError, err.Error())
	}
	res.ConversationID = created.ID
	res.ConversationLink = "conversation://" + created.ID
	return spawnPersistAndArchive(ctx, creator, p, chains, res, opts)
}

func spawnPersistAndArchive(ctx context.Context, creator conversations.Creator, p spawnPrepared, chains *conversations.ChainStore, res SpawnResult, opts SpawnOptions) (SpawnResult, error) {
	now := spawnNow(opts.Now)
	chains.Record(conversations.ChainNode{
		ConversationID:       res.ConversationID,
		RootConversationID:   res.RootConversationID,
		ParentConversationID: p.env.convID,
		ProjectRoot:          p.projectRoot,
		HandoffID:            p.in.handoffID,
		PlanID:               res.PlanID,
		Hop:                  res.Hop,
		MaxHops:              res.MaxHops,
		GitHead:              p.gitHead,
		DirtyTreeSHA:         p.dirtyTreeSHA,
		PlanCheckboxDigest:   p.planCheckboxDigest,
		Model:                p.model,
		CreatedAt:            now,
	}, now)
	if err := conversations.SaveContinuationChains(p.home, *chains); err != nil {
		res.OK, res.ExitCode, res.Code, res.Message = false, SpawnExitError, SpawnCodeAPIError, fmt.Sprintf("save continuation chains: %v", err)
		return res, &SpawnError{ExitCode: SpawnExitError, Code: SpawnCodeAPIError, Message: res.Message}
	}
	var warns []string
	logLine := fmt.Sprintf(
		"spawn hop=%d/%d parent=%s child=%s model=%s handoff=%s",
		res.Hop, res.MaxHops, spawnShortID(p.env.convID), spawnShortID(res.ConversationID), p.model, p.in.handoffLabel,
	)
	if err := conversations.AppendContinuationLog(p.home, now, logLine); err != nil {
		warns = append(warns, fmt.Sprintf("append continuation log: %v", err))
	}
	if err := conversations.PruneContinuationLog(p.home, now); err != nil {
		warns = append(warns, fmt.Sprintf("prune continuation log: %v", err))
	}
	if opts.ArchiveParent || p.pol.ArchiveParent {
		if err := creator.Archive(ctx, p.env.convID); err != nil {
			res.ParentArchived = false
			warns = append(warns, fmt.Sprintf("spawned %s but failed to archive parent %s: %v", res.ConversationID, p.env.convID, err))
		} else {
			res.ParentArchived = true
		}
	}
	res.Warning = strings.Join(warns, "; ")
	return res, nil
}

func spawnResolveRoots(opts SpawnOptions) (home, mainRoot, topRoot string, err error) {
	home = strings.TrimSpace(opts.Home)
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return "", "", "", fmt.Errorf("resolve home: %w", err)
		}
	}
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = "."
	}
	mainRoot, topRoot, err = trail.Roots(dir)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve git checkout: %w", err)
	}
	return home, mainRoot, topRoot, nil
}

func spawnLoadPolicy(home, projectRoot string) (conversations.EffectiveContinuationPolicy, SpawnResult, error) {
	cfg, found, err := conversations.LoadContinuationConfig(home)
	if err != nil {
		res, serr := spawnFail(SpawnExitError, SpawnCodeAPIError, fmt.Sprintf("load continuation config: %v", err))
		return conversations.EffectiveContinuationPolicy{}, res, serr
	}
	pol := conversations.ResolveContinuationPolicy(home, projectRoot, cfg, found)
	if !pol.Enabled {
		res, serr := spawnFail(SpawnExitFallback, SpawnCodeDisabled, fmt.Sprintf("auto-handoff continuation is disabled (source=%s)", pol.Source))
		return conversations.EffectiveContinuationPolicy{}, res, serr
	}
	return pol, SpawnResult{}, nil
}

func spawnValidateEnv(getenv func(string) string, opts SpawnOptions) (spawnEnv, SpawnResult, error) {
	env := spawnEnv{
		lsAddr:        strings.TrimSpace(getenv("ANTIGRAVITY_LS_ADDRESS")),
		csrf:          getenv("ANTIGRAVITY_CSRF_TOKEN"),
		projectID:     strings.TrimSpace(getenv("ANTIGRAVITY_PROJECT_ID")),
		convID:        strings.TrimSpace(getenv("ANTIGRAVITY_CONVERSATION_ID")),
		environmentID: strings.TrimSpace(opts.EnvironmentID),
	}
	if env.environmentID == "" {
		env.environmentID = strings.TrimSpace(getenv("ANTIGRAVITY_ENVIRONMENT_ID"))
	}
	var missing []string
	for _, pair := range [][2]string{
		{"ANTIGRAVITY_LS_ADDRESS", env.lsAddr},
		{"ANTIGRAVITY_CSRF_TOKEN", strings.TrimSpace(env.csrf)},
		{"ANTIGRAVITY_PROJECT_ID", env.projectID},
		{"ANTIGRAVITY_CONVERSATION_ID", env.convID},
	} {
		if pair[1] == "" {
			missing = append(missing, pair[0])
		}
	}
	if len(missing) > 0 {
		res, err := spawnFail(SpawnExitFallback, SpawnCodeMissingEnv, "missing required environment variable(s): "+strings.Join(missing, ", "))
		res.MissingEnv = missing
		return spawnEnv{}, res, err
	}
	if _, err := conversations.ValidateLoopbackAddress(env.lsAddr); err != nil {
		res, serr := spawnFail(SpawnExitUsage, SpawnCodeUsage, "ANTIGRAVITY_LS_ADDRESS must be a loopback host:port")
		return spawnEnv{}, res, serr
	}
	if spawnHasControlChar(env.csrf) || spawnHasControlChar(env.projectID) || spawnHasControlChar(env.environmentID) {
		res, serr := spawnFail(SpawnExitUsage, SpawnCodeUsage, "Antigravity environment variables contain invalid control characters")
		return spawnEnv{}, res, serr
	}
	if err := conversations.ValidateConvID(env.convID); err != nil {
		res, serr := spawnFail(SpawnExitUsage, SpawnCodeUsage, fmt.Sprintf("invalid ANTIGRAVITY_CONVERSATION_ID: %v", err))
		return spawnEnv{}, res, serr
	}
	return env, SpawnResult{}, nil
}

func spawnResolveInput(home, topRoot string, opts SpawnOptions) (spawnInput, SpawnResult, error) {
	if hid := strings.TrimSpace(opts.HandoffID); hid != "" {
		recs, _, err := brain.Get(brain.Options{Home: home, Dir: topRoot}, []string{hid})
		if err != nil || len(recs) == 0 {
			res, serr := spawnFail(SpawnExitGuard, SpawnCodeMissingHandoff, fmt.Sprintf("handoff record %q not found", hid))
			return spawnInput{}, res, serr
		}
		if recs[0].Kind != "handoff" {
			res, serr := spawnFail(SpawnExitGuard, SpawnCodeMissingHandoff, fmt.Sprintf("record %q has kind %q, want handoff", hid, recs[0].Kind))
			return spawnInput{}, res, serr
		}
		kickoff := unwrapKickoffFence(extractKickoffSection(recs[0].Body))
		return spawnInput{
			prompt: kickoff, defaultTitle: recs[0].Title,
			handoffID: recs[0].ID, handoffLabel: recs[0].ID, handoffVerified: true,
		}, SpawnResult{}, nil
	}
	if pf := strings.TrimSpace(opts.PromptFile); pf != "" {
		text, exitCode, code, err := spawnReadPromptFile(pf)
		if err != nil {
			res, serr := spawnFail(exitCode, code, err.Error())
			return spawnInput{}, res, serr
		}
		return spawnInput{prompt: text, handoffLabel: "none"}, SpawnResult{}, nil
	}
	if len(opts.StdinPrompt) > spawnMaxPromptBytes {
		res, serr := spawnFail(SpawnExitUsage, SpawnCodeUsage, fmt.Sprintf("stdin prompt exceeds %d bytes", spawnMaxPromptBytes))
		return spawnInput{}, res, serr
	}
	return spawnInput{prompt: opts.StdinPrompt, handoffLabel: "none"}, SpawnResult{}, nil
}

func spawnPrepFail(exitCode int, code, msg string) (spawnPrepared, SpawnResult, error) {
	res, err := spawnFail(exitCode, code, msg)
	return spawnPrepared{}, res, err
}

func spawnFail(exitCode int, code, msg string) (SpawnResult, error) {
	return SpawnResult{
		OK:             false,
		ExitCode:       exitCode,
		Code:           code,
		Message:        msg,
		FallbackManual: exitCode == SpawnExitFallback,
	}, &SpawnError{ExitCode: exitCode, Code: code, Message: msg}
}

func spawnGetenv(fn func(string) string) func(string) string {
	if fn != nil {
		return fn
	}
	return os.Getenv
}

func spawnNow(fn func() time.Time) time.Time {
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

func spawnShortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func spawnNextOpenPlanPhase(body string) string {
	var lines []string
	hasOpen := false
	for _, t := range spawnNonFenceLines(body) {
		if strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### ") {
			if hasOpen {
				return strings.Join(lines, "\n")
			}
			lines = []string{t}
			continue
		}
		if strings.HasPrefix(t, "- [ ] ") || strings.HasPrefix(t, "* [ ] ") {
			hasOpen = true
			lines = append(lines, t)
		} else if !spawnIsCheckboxLine(t) {
			lines = append(lines, t)
		}
	}
	if hasOpen {
		return strings.Join(lines, "\n")
	}
	return ""
}
