package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/vet"
)

// ArtifactDeps supplies store and environment callbacks for telemetry artifact writes.
type ArtifactDeps struct {
	HooksDisabled    func(home, dir string) bool
	RecordVetHistory func(ctx context.Context, convID string, turnNum int, rawPrompt string, res vet.Result, pivotFiles []string, m vet.TurnMetrics) error
	ListVetHistory   func(dir, convID string, limit int) ([]vet.HistoryRow, bool)
}

// ContextKneeSentinelKey computes the once-per-bucket sentinel key shared by
// Turn-0 context-knee warnings and mid-turn hard pre-compact alerts.
func ContextKneeSentinelKey(est, knee int64) string {
	step := max(knee/2, int64(100_000))
	bucket := (est - knee) / step
	return fmt.Sprintf("__knee_warn__:%d:%d", knee, bucket)
}

// DedupContextKneeWarning emits a once-per-bucket context-knee warning when state crosses the model knee.
func DedupContextKneeWarning(home, convID, sessionModel string, state readledger.SessionState, markOnce func(convID string, genID, turnNum int, key string) bool) (string, string) {
	return DedupContextKneeWarningWithAutoContinue(home, convID, sessionModel, state, markOnce, false)
}

// DedupContextKneeWarningWithAutoContinue emits a once-per-bucket context-knee warning
// with either the default or auto-spawn-aware /fyr-handoff cue.
func DedupContextKneeWarningWithAutoContinue(home, convID, sessionModel string, state readledger.SessionState, markOnce func(convID string, genID, turnNum int, key string) bool, autoContinue bool) (string, string) {
	return DedupContextKneeWarningWithOverrides(convID, sessionModel, state, models.ContextWindowOverrides(home), markOnce, func() bool { return autoContinue })
}

// DedupContextKneeWarningWithOverrides emits a once-per-bucket context-knee warning
// using preloaded context-window overrides, invoking autoContinue only when emitted.
func DedupContextKneeWarningWithOverrides(convID, sessionModel string, state readledger.SessionState, overrides map[string]int64, markOnce func(convID string, genID, turnNum int, key string) bool, autoContinue func() bool) (string, string) {
	knee := models.ContextKneeWithOverrides(sessionModel, overrides)
	if knee <= 0 || int64(state.EstTokens) < knee {
		return "", ""
	}
	key := ContextKneeSentinelKey(int64(state.EstTokens), knee)
	if markOnce != nil && !markOnce(convID, state.GenerationID, state.TurnCount, key) {
		return "", ""
	}
	kneeLabel := fmt.Sprintf("%d tokens", knee)
	if knee >= 1000 {
		kneeLabel = fmt.Sprintf("%dK", (knee+500)/1000)
	}
	cue := ContextKneeCue(autoContinue != nil && autoContinue())
	full := fmt.Sprintf("[CONTEXT_KNEE_WARNING] Session context is ~%dk tokens (>= %s 60%% model knee) — %s.", state.EstTokens/1000, kneeLabel, cue)
	short := fmt.Sprintf("%dk tokens (>= %s 60%% model knee) — %s", state.EstTokens/1000, kneeLabel, cue)
	return full, short
}

func matchHookCatalogEntry(e models.CatalogEntry, raw, norm string) bool {
	if strings.EqualFold(e.ID, raw) || strings.EqualFold(e.ID, norm) {
		return true
	}
	return e.DisplayName != "" && strings.EqualFold(e.DisplayName, raw)
}

func isHookHighEffort(eff string) bool {
	return eff == "high" || eff == "xhigh" || eff == "max"
}

// ClassifyHookModelWithCatalog classifies modelName using an already-loaded catalog,
// falling back to models.ClassifyModel when the catalog is absent or unmatched.
func ClassifyHookModelWithCatalog(cat models.Catalog, hasCat bool, modelName string) (fam, class, eff string, isOrch bool) {
	s := strings.TrimSpace(modelName)
	if s == "" {
		return "", "", "", false
	}
	if hasCat {
		norm := strings.TrimPrefix(strings.ToLower(s), "models/")
		for _, e := range cat.Entries {
			if matchHookCatalogEntry(e, s, norm) {
				orch := e.InteractiveOnly || e.Mode == "orchestrator" || e.Effort == "orchestrator" || models.IsInteractiveOnlyID(e.ID)
				return strings.ToLower(e.Family), models.NormalizeModelClass(e.Class, e.Tier), strings.ToLower(e.Effort), orch
			}
		}
	}
	fam, tier, eff := models.ClassifyModel(s, "")
	return fam, models.NormalizeModelClass("", tier), eff, models.IsInteractiveOnlyID(s) || eff == "orchestrator"
}

// IsFastHookClass reports whether a classified non-orchestrator model is a fast/light execution tier.
func IsFastHookClass(fam, class, eff string) bool {
	return class == "light" || (class == "fast" && ((fam == "anthropic" && eff == "low") || (fam != "anthropic" && !isHookHighEffort(eff))))
}

// ClassifyModelNudge returns the dedup sentinel key and model-tip copy for a classified non-orchestrator model.
func ClassifyModelNudge(fam, class, eff string, res vet.Result) (string, string) {
	deepWork := res.Intent == vet.IntentFeature || (res.Intent == vet.IntentBug && res.Score < 70)
	if IsFastHookClass(fam, class, eff) && deepWork {
		return "__model_nudge__:pro", "model tip: architecture/deep-debug turn on fast model — consider a pro builder/planner model or orchestrator"
	}
	if models.NormalizeModelClass(class, "") == "frontier" && (isHookHighEffort(eff) || fam == "anthropic") && res.Intent == vet.IntentTrivial {
		return "__model_nudge__:fast", "model tip: trivial turn on heavy pro reasoning model — consider a flash-tier model or orchestrator"
	}
	if (eff == "xhigh" || eff == "max") && res.Intent == vet.IntentRelease {
		return "__model_nudge__:release_effort", "model tip: release/preflight turn on max/xhigh reasoning effort — consider high or medium effort (or orchestrator) for routine release orchestration"
	}
	return "", ""
}

// SuggestSessionModelNudgeWithCatalog emits a once-per-session model nudge using an already-loaded catalog.
func SuggestSessionModelNudgeWithCatalog(cat models.Catalog, hasCat bool, convID string, genID, turnNum int, modelName string, res vet.Result, markOnce func(convID string, genID, turnNum int, key string) bool) string {
	s := strings.TrimSpace(modelName)
	if s == "" || strings.EqualFold(s, "auto") {
		return ""
	}
	fam, class, eff, isOrch := ClassifyHookModelWithCatalog(cat, hasCat, s)
	if isOrch {
		return ""
	}
	sent, tip := ClassifyModelNudge(fam, class, eff, res)
	if sent == "" {
		return ""
	}
	if markOnce == nil || markOnce(convID, genID, turnNum, sent) {
		return tip
	}
	return ""
}

// FinalizeHookEnvelope renders the banner, persists vet history, and writes the process artifact.
func FinalizeHookEnvelope(ctx context.Context, home string, cat ModelsCatalogFile, hasCat bool, deps ArtifactDeps, dir, convID string, turnNum int, rawPrompt, cleanPrompt string, in ConvInput, state readledger.SessionState, vetRes vet.Result, slice vet.SliceResult, brainCtx vet.TurnBrainContext, meta TurnBannerMeta, sections []string, start time.Time) (string, string) {
	if ctx != nil && ctx.Err() != nil {
		return "", ""
	}
	sysMsg, banner := BuildTurnEnvelopeWithMeta(&vetRes, slice, brainCtx, meta)
	if vetRes.Gate == vet.GatePassThrough && !vetRes.Bypassed && !state.Compacted && len(sections) == 0 && len(vetRes.Conflicts) == 0 {
		sysMsg, banner = "", ""
	}
	if ctx != nil && ctx.Err() != nil {
		return "", ""
	}
	if deps.RecordVetHistory != nil && rawPrompt != "" {
		durMS := 0
		if !start.IsZero() {
			durMS = int(time.Since(start).Milliseconds())
		}
		pivotFiles := vet.ExtractPromptAndSliceFiles(cleanPrompt, slice.Files)
		wctx := ctx
		if wctx == nil {
			wctx = context.Background()
		}
		_ = deps.RecordVetHistory(wctx, convID, turnNum, vet.StripSandboxPreamble(strings.TrimSpace(rawPrompt)), vetRes, pivotFiles, vet.TurnMetrics{
			DurationMS:    durMS,
			InjectedBytes: len(sysMsg),
		})
	}
	if ctx != nil && ctx.Err() != nil {
		return "", ""
	}
	WriteHookProcessArtifactWithCatalog(home, cat, hasCat, deps, dir, in, inferProcessStage(turnNum, vetRes), vetRes.MatchedRecords)
	return sysMsg, banner
}

func inferProcessStage(turnNum int, res vet.Result) string {
	switch {
	case res.Gate == vet.GateVetFirst:
		return "VET"
	case res.Intent == vet.IntentRelease:
		return "VERIFY"
	case res.Intent == vet.IntentFeature && res.Score < 65:
		return "PLAN"
	case turnNum <= 1 && res.Intent == vet.IntentQuestion:
		return "RESUME"
	default:
		return "BUILD"
	}
}

// WriteHookProcessArtifact loads the model catalog and refreshes fyr-process.md.
func WriteHookProcessArtifact(home string, deps ArtifactDeps, dir string, in ConvInput, stage string, records []vet.MatchedRecord) {
	cat, hasCat := LoadModelsCatalog(home)
	WriteHookProcessArtifactWithCatalog(home, cat, hasCat, deps, dir, in, stage, records)
}

// WriteHookProcessArtifactWithCatalog writes fyr-process.md using an already-loaded model catalog.
func WriteHookProcessArtifactWithCatalog(home string, cat ModelsCatalogFile, hasCat bool, deps ArtifactDeps, dir string, in ConvInput, stage string, records []vet.MatchedRecord) {
	if strings.TrimSpace(home) == "" || (deps.HooksDisabled != nil && deps.HooksDisabled(home, dir)) {
		return
	}
	target := ResolveProcessArtifactPathForHome(home, in)
	if target == "" {
		return
	}
	var rows []vet.HistoryRow
	if deps.ListVetHistory != nil {
		var ok bool
		rows, ok = deps.ListVetHistory(dir, in.ConversationID, 20)
		if !ok {
			return
		}
	}
	content := RenderProcessTelemetryMarkdownWithCatalog(home, cat, hasCat, in.ConversationID, stage, rows, records)
	_ = WriteProcessArtifactAtomic(target, []byte(content))
}

// WorkStatusSnapshot captures the latest wave status.json snapshot under ~/.config/fyr/work/.
type WorkStatusSnapshot struct {
	Stamp     string               `json:"stamp"`
	UpdatedAt string               `json:"updated_at"`
	Workers   []WorkWorkerSnapshot `json:"workers"`
}

// WorkWorkerSnapshot captures one worker entry in WorkStatusSnapshot.
type WorkWorkerSnapshot struct {
	Name         string `json:"name"`
	State        string `json:"state"`
	Model        string `json:"model"`
	StepCount    int    `json:"step_count"`
	Commits      int    `json:"commits"`
	BaseCheck    string `json:"base_check"`
	JudgeModel   string `json:"judge_model"`
	JudgeVerdict string `json:"judge_verdict"`
	LastStep     string `json:"last_step"`
}

// LoadLatestWorkStatus reads the newest valid wave status.json from home.
func LoadLatestWorkStatus(home string) (WorkStatusSnapshot, bool) {
	if strings.TrimSpace(home) == "" {
		return WorkStatusSnapshot{}, false
	}
	workDir := filepath.Join(home, harness.StateDir, "work")
	entries, err := os.ReadDir(workDir)
	if err != nil {
		return WorkStatusSnapshot{}, false
	}
	var stamps []string
	for _, e := range entries {
		if e.IsDir() {
			p := filepath.Join(workDir, e.Name(), "status.json")
			if st, serr := os.Lstat(p); serr == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= 4<<20 {
				stamps = append(stamps, e.Name())
			}
		}
	}
	if len(stamps) == 0 {
		return WorkStatusSnapshot{}, false
	}
	sort.Strings(stamps)
	newest := stamps[len(stamps)-1]
	data, err := os.ReadFile(filepath.Join(workDir, newest, "status.json"))
	if err != nil {
		return WorkStatusSnapshot{}, false
	}
	var snap WorkStatusSnapshot
	if err := json.Unmarshal(data, &snap); err != nil || len(snap.Workers) == 0 {
		return WorkStatusSnapshot{}, false
	}
	return snap, true
}

// ResolveProcessArtifactPathForHome returns the anchored fyr-process.md path under home's brain dir.
func ResolveProcessArtifactPathForHome(home string, in ConvInput) string {
	if strings.TrimSpace(home) == "" {
		return ""
	}
	if p := strings.TrimSpace(in.ArtifactDirectoryPath); p != "" {
		clean := filepath.Clean(p)
		if IsUnderBrainDirForHome(home, clean) {
			return filepath.Join(clean, "fyr-process.md")
		}
	}
	if tp := strings.TrimSpace(in.TranscriptPath); tp != "" {
		cur := filepath.Dir(filepath.Clean(tp))
		for i := 0; i < 6 && cur != "/" && cur != "."; i++ {
			if IsUnderBrainDirForHome(home, cur) {
				return filepath.Join(cur, "fyr-process.md")
			}
			cur = filepath.Dir(cur)
		}
	}
	return ""
}

// IsUnderBrainDirForHome verifies dir is a direct regular subdir of home/.gemini/antigravity-cli/brain.
func IsUnderBrainDirForHome(home, dir string) bool {
	if strings.TrimSpace(home) == "" || !filepath.IsAbs(dir) {
		return false
	}
	base := filepath.Base(dir)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return false
	}
	brainDir := filepath.Dir(dir)
	if filepath.Base(brainDir) != "brain" {
		return false
	}
	if !matchesAnchoredBrainRoot(home, brainDir) {
		return false
	}
	for _, p := range []string{brainDir, dir} {
		if !IsRegularDirOrAbsent(p) {
			return false
		}
	}
	return true
}

func matchesAnchoredBrainRoot(home, brainDir string) bool {
	cleanBrain := filepath.Clean(brainDir)
	absHome, err := filepath.Abs(strings.TrimSpace(home))
	if err != nil {
		return false
	}
	matched := cleanBrain == filepath.Join(absHome, ".gemini", "antigravity-cli", "brain")
	if !matched {
		if evalHome, err := filepath.EvalSymlinks(absHome); err == nil {
			matched = cleanBrain == filepath.Join(evalHome, ".gemini", "antigravity-cli", "brain")
		}
	}
	if !matched {
		return false
	}
	agyDir := filepath.Dir(cleanBrain)
	geminiDir := filepath.Dir(agyDir)
	return IsRegularDirOrAbsent(geminiDir) && IsRegularDirOrAbsent(agyDir)
}

// IsRegularDirOrAbsent reports whether p is absent or a non-symlink directory.
func IsRegularDirOrAbsent(p string) bool {
	st, err := os.Lstat(p)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return st.Mode()&os.ModeSymlink == 0 && st.IsDir()
}

// WriteProcessArtifactAtomic safely writes data to target via temp file + rename without following symlinks.
func WriteProcessArtifactAtomic(target string, data []byte) error {
	parent := filepath.Dir(target)
	brainDir := filepath.Dir(parent)
	if !IsRegularDirOrAbsent(brainDir) {
		return fmt.Errorf("brain dir is not a regular directory")
	}
	if st, err := os.Lstat(parent); err != nil {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	} else if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("artifact dir is not a regular directory")
	}
	if st, err := os.Lstat(target); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink target")
	}
	f, err := os.CreateTemp(parent, ".fyr-process-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func safeBacktickFence(text string) string {
	maxRun, run := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	n := 3
	if maxRun >= n {
		n = maxRun + 1
	}
	return strings.Repeat("`", n)
}
