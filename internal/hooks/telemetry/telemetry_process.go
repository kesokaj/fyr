package telemetry

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/vet"
)

// ProcessTelemetry holds structured turn, routing, and work-wave telemetry
// rendered into Surface 3 (fyr-process.md) as clean Markdown tables.
type ProcessTelemetry struct {
	ConversationID string
	Stage          string
	ActiveRecords  []string
	ModelRouting   ProcessModelRouting
	Turns          []ProcessTurnTelemetry
	LatestWorkWave *ProcessWorkWave
}

// ProcessModelRouting describes cached role picks or fallback policy in ProcessTelemetry.
type ProcessModelRouting struct {
	Policy           string
	DiversityMode    string
	DisabledFamilies []string
	BuilderPro       string
	BuilderFlash     string
	JudgePro         string
	JudgeFlash       string
	FallbackReason   string
	UpdateTime       string
}

// ProcessTurnTelemetry records one turn's vet state inside ProcessTelemetry.
type ProcessTurnTelemetry struct {
	TurnNum       int
	Intent        string
	Gate          string
	Score         int
	DurationMS    int
	TimedOut      bool
	InjectedBytes int
	Skills        []string
	Pivots        []string
}

// ProcessWorkWave describes the newest active/completed fyr work wave.
type ProcessWorkWave struct {
	Stamp      string
	UpdateTime string
	Workers    []ProcessWorkWorker
}

// ProcessWorkWorker describes one worker status row inside ProcessWorkWave.
type ProcessWorkWorker struct {
	Name         string
	State        string
	Model        string
	BaseCheck    string
	JudgeVerdict string
	JudgeModel   string
	StepCount    int
	Commits      int
	LastStep     string
}

func normalizeProcessStage(stage string) string {
	clean := strings.TrimSpace(Printable(stage))
	if len(clean) >= 3 && clean[0] >= '0' && clean[0] <= '9' && clean[1] == '.' && clean[2] == ' ' {
		clean = strings.TrimSpace(clean[3:])
	}
	enum := normalizeUpperSnakeEnum(clean)
	if enum == "" {
		return "BUILD"
	}
	return enum
}

type ModelRoutingPick struct {
	Model          string `json:"model"`
	FallbackReason string `json:"fallback_reason"`
}

func firstModelFallbackReason(picks map[string]ModelRoutingPick) string {
	if fb := strings.TrimSpace(Printable(picks["judge:pro"].FallbackReason)); fb != "" {
		return fb
	}
	keys := make([]string, 0, len(picks))
	for k := range picks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if fb := strings.TrimSpace(Printable(picks[k].FallbackReason)); fb != "" {
			return fb
		}
	}
	return ""
}

func loadProcessRoutingPolicy(home string) (mode string, disabled []string, summary string) {
	pol := models.DefaultPolicy()
	if trimmed := strings.TrimSpace(home); trimmed != "" {
		loaded, _, err := models.LoadPolicy(trimmed)
		if err != nil {
			return "", nil, "Catalog-ranked per-role routing (models-policy.json unreadable)"
		}
		pol = loaded
	}
	mode = pol.DiversityMode
	disabled = append([]string(nil), pol.DisabledFamilies...)
	disabledText := "none"
	if len(disabled) > 0 {
		disabledText = strings.Join(disabled, ", ")
	}
	summary = fmt.Sprintf("Catalog-ranked per-role routing (diversity_mode=%s; disabled_families=%s)", mode, disabledText)
	return mode, disabled, summary
}

func buildProcessModelRoutingFromCatalog(cat ModelsCatalogFile, hasCat bool) ProcessModelRouting {
	return buildProcessModelRoutingForHome("", cat, hasCat)
}

func buildProcessModelRoutingForHome(home string, cat ModelsCatalogFile, hasCat bool) ProcessModelRouting {
	mode, disabled, summary := loadProcessRoutingPolicy(home)
	fallback := ProcessModelRouting{
		Policy:           summary,
		DiversityMode:    mode,
		DisabledFamilies: disabled,
	}
	if !hasCat || len(cat.Picks) == 0 {
		return fallback
	}
	routing := ProcessModelRouting{
		DiversityMode:    mode,
		DisabledFamilies: disabled,
		BuilderPro:       Printable(cat.Picks["builder:pro"].Model),
		BuilderFlash:     Printable(cat.Picks["builder:flash"].Model),
		JudgePro:         Printable(cat.Picks["judge:pro"].Model),
		JudgeFlash:       Printable(cat.Picks["judge:flash"].Model),
		UpdateTime:       Printable(cat.UpdatedAt),
		FallbackReason:   firstModelFallbackReason(cat.Picks),
	}
	if routing.BuilderPro == "" && routing.JudgePro == "" && routing.BuilderFlash == "" && routing.JudgeFlash == "" {
		return fallback
	}
	return routing
}

func buildProcessWorkWave(home string) *ProcessWorkWave {
	snap, ok := LoadLatestWorkStatus(home)
	if !ok {
		return nil
	}
	wave := &ProcessWorkWave{
		Stamp:      Printable(snap.Stamp),
		UpdateTime: Printable(snap.UpdatedAt),
		Workers:    make([]ProcessWorkWorker, 0, len(snap.Workers)),
	}
	for _, w := range snap.Workers {
		wave.Workers = append(wave.Workers, ProcessWorkWorker{
			Name:         Printable(w.Name),
			State:        normalizeUpperSnakeEnum(w.State),
			Model:        Printable(w.Model),
			BaseCheck:    normalizeUpperSnakeEnum(w.BaseCheck),
			JudgeVerdict: normalizeUpperSnakeEnum(w.JudgeVerdict),
			JudgeModel:   Printable(w.JudgeModel),
			StepCount:    w.StepCount,
			Commits:      w.Commits,
			LastStep:     Printable(w.LastStep),
		})
	}
	return wave
}

func buildProcessTurns(rows []vet.HistoryRow) []ProcessTurnTelemetry {
	var turns []ProcessTurnTelemetry
	for _, r := range rows {
		turn := ProcessTurnTelemetry{
			TurnNum:       r.TurnNum,
			Intent:        normalizeUpperSnakeEnum(string(r.Intent)),
			Gate:          normalizeUpperSnakeEnum(string(r.Gate)),
			Score:         r.Score,
			DurationMS:    r.DurationMS,
			TimedOut:      r.TimedOut,
			InjectedBytes: r.InjectedBytes,
		}
		for _, s := range r.SuggestedSkills {
			if name := strings.TrimSpace(Printable(s)); name != "" {
				turn.Skills = append(turn.Skills, name)
			}
		}
		for _, p := range r.PivotFiles {
			if pv := strings.TrimSpace(Printable(p)); pv != "" {
				turn.Pivots = append(turn.Pivots, pv)
			}
		}
		turns = append(turns, turn)
	}
	return turns
}

func appendProcessImprovedPrompts(sb *strings.Builder, rows []vet.HistoryRow) {
	wrotePromptHeader := false
	for _, r := range rows {
		prompt := printableMultiline(r.ImprovedPrompt)
		if prompt == "" {
			continue
		}
		if !wrotePromptHeader {
			sb.WriteString("\n## Synthesized Improved Prompts\n")
			wrotePromptHeader = true
		}
		fmt.Fprintf(sb, "\n### Turn %d\n\n%s\n", r.TurnNum, SafeBacktickTextFence(prompt))
	}
}

func RenderProcessTelemetryMarkdownWithCatalog(home string, cat ModelsCatalogFile, hasCat bool, convID, stage string, rows []vet.HistoryRow, records []vet.MatchedRecord) string {
	id := strings.TrimSpace(Printable(convID))
	if id == "" {
		id = "default"
	}
	payload := ProcessTelemetry{
		ConversationID: id,
		Stage:          normalizeProcessStage(stage),
		ModelRouting:   buildProcessModelRoutingForHome(home, cat, hasCat),
		LatestWorkWave: buildProcessWorkWave(home),
		Turns:          buildProcessTurns(rows),
	}
	for _, r := range records {
		if recID := strings.TrimSpace(Printable(r.ID)); recID != "" {
			payload.ActiveRecords = append(payload.ActiveRecords, recID)
		}
	}
	var sb strings.Builder
	sb.WriteString("# fyr Turn Telemetry\n\n")
	fmt.Fprintf(&sb, "- **Conversation:** %s\n", mdCodeSpan(payload.ConversationID))
	fmt.Fprintf(&sb, "- **Stage:** %s\n", mdCodeSpan(payload.Stage))
	if len(payload.ActiveRecords) > 0 {
		fmt.Fprintf(&sb, "- **Active Records:** %s\n", mdCodeList(payload.ActiveRecords))
	}
	appendProcessModelRouting(&sb, payload.ModelRouting)
	appendProcessWorkWaveSection(&sb, payload.LatestWorkWave)
	appendProcessTurnsSection(&sb, payload.Turns)
	appendProcessImprovedPrompts(&sb, rows)
	return sb.String()
}

func appendProcessModelRouting(sb *strings.Builder, mr ProcessModelRouting) {
	sb.WriteString("\n## Model Routing\n\n")
	if mr.Policy != "" {
		fmt.Fprintf(sb, "- **Policy:** %s\n", vet.CollapseOneLine(Printable(mr.Policy), 320))
		return
	}
	sb.WriteString("| Role | Model |\n|---|---|\n")
	for _, row := range [][2]string{
		{"Builder (Pro)", mr.BuilderPro},
		{"Builder (Flash)", mr.BuilderFlash},
		{"Judge (Pro)", mr.JudgePro},
		{"Judge (Flash)", mr.JudgeFlash},
	} {
		if row[1] != "" {
			fmt.Fprintf(sb, "| %s | %s |\n", row[0], mdCodeCell(row[1]))
		}
	}
	if mr.UpdateTime != "" {
		fmt.Fprintf(sb, "\n- **Updated:** %s\n", mdCodeSpan(mr.UpdateTime))
	}
	if mr.DiversityMode != "" {
		disabledText := "none"
		if len(mr.DisabledFamilies) > 0 {
			disabledText = strings.Join(mr.DisabledFamilies, ", ")
		}
		fmt.Fprintf(sb, "- **Policy:** diversity_mode=%s; disabled_families=%s\n",
			vet.CollapseOneLine(Printable(mr.DiversityMode), 64),
			vet.CollapseOneLine(Printable(disabledText), 120))
	}
	if mr.FallbackReason != "" {
		fmt.Fprintf(sb, "- **Fallback:** %s\n", vet.CollapseOneLine(Printable(mr.FallbackReason), 220))
	}
}

func appendProcessWorkWaveSection(sb *strings.Builder, wave *ProcessWorkWave) {
	if wave == nil {
		return
	}
	sb.WriteString("\n## Latest Work Wave\n\n")
	fmt.Fprintf(sb, "- **Stamp:** %s", mdCodeSpan(wave.Stamp))
	if wave.UpdateTime != "" {
		fmt.Fprintf(sb, " · **Updated:** %s", mdCodeSpan(wave.UpdateTime))
	}
	sb.WriteByte('\n')
	if len(wave.Workers) == 0 {
		return
	}
	sb.WriteString("\n| Worker | State | Model | Base | Judge | Steps | Commits | Last Step |\n|---|---|---|---|---|---:|---:|---|\n")
	for _, w := range wave.Workers {
		judge := w.JudgeVerdict
		if w.JudgeModel != "" {
			judge += " (" + w.JudgeModel + ")"
		}
		fmt.Fprintf(sb, "| %s | %s | %s | %s | %s | %d | %d | %s |\n",
			mdTableCell(w.Name), mdTableCell(w.State), mdCodeCell(w.Model),
			mdTableCell(w.BaseCheck), mdTableCell(judge), w.StepCount, w.Commits, mdTableCell(w.LastStep))
	}
}

func appendProcessTurnsSection(sb *strings.Builder, turns []ProcessTurnTelemetry) {
	if len(turns) == 0 {
		return
	}
	sb.WriteString("\n## Turns\n\n| Turn | Intent | Gate | Score | Duration | Injected | Skills | Pivots |\n|---:|---|---|---:|---:|---:|---|---|\n")
	for _, t := range turns {
		dur := fmt.Sprintf("%d ms", t.DurationMS)
		if t.TimedOut {
			dur += " (timeout)"
		}
		fmt.Fprintf(sb, "| %d | %s | %s | %d/100 | %s | %d B | %s | %s |\n",
			t.TurnNum, mdTableCell(t.Intent), mdTableCell(t.Gate), t.Score,
			dur, t.InjectedBytes, mdTableCodeList(t.Skills), mdTableCodeList(t.Pivots))
	}
}

func mdCodeSpan(s string) string {
	clean := vet.CollapseOneLine(Printable(s), 220)
	if clean == "" {
		return ""
	}
	maxRun, cur := 0, 0
	for i := 0; i < len(clean); i++ {
		if clean[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	if strings.HasPrefix(clean, "`") || strings.HasSuffix(clean, "`") {
		return fence + " " + clean + " " + fence
	}
	return fence + clean + fence
}

func escapeTablePipes(s string) string {
	if !strings.ContainsRune(s, '|') {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 4)
	bs := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			bs++
		case '|':
			for j := 0; j < 2*bs+1; j++ {
				sb.WriteByte('\\')
			}
			sb.WriteByte('|')
			bs = 0
		default:
			for j := 0; j < bs; j++ {
				sb.WriteByte('\\')
			}
			bs = 0
			sb.WriteByte(s[i])
		}
	}
	for j := 0; j < bs; j++ {
		sb.WriteByte('\\')
	}
	return sb.String()
}

func mdTableCell(s string) string {
	clean := vet.CollapseOneLine(Printable(s), 220)
	if clean == "" {
		return "-"
	}
	return escapeTablePipes(clean)
}

func mdCodeCell(s string) string {
	clean := vet.CollapseOneLine(Printable(s), 220)
	if clean == "" {
		return "-"
	}
	return escapeTablePipes(mdCodeSpan(clean))
}

func mdCodeList(items []string) string {
	var parts []string
	for _, item := range items {
		if span := mdCodeSpan(item); span != "" {
			parts = append(parts, span)
		}
	}
	return strings.Join(parts, ", ")
}

func mdTableCodeList(items []string) string {
	var parts []string
	for _, item := range items {
		if cell := mdCodeCell(item); cell != "-" {
			parts = append(parts, cell)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}
