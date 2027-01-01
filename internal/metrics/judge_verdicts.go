package metrics

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

// Allowed JudgeVerdictRow.FailureCause values (schema 17+, D5).
const (
	FailureCauseSemantic         = "semantic"
	FailureCauseDeniedActions    = "denied_actions"
	FailureCauseSchemaTransport  = "schema_transport"
	FailureCausePolicyBlocked    = "policy_blocked"
	FailureCauseTimeout          = "timeout"
	FailureCauseRunnerError      = "runner_error"
	FailureCauseMalformedVerdict = "malformed_verdict"
)

// JudgeVerdictRow records one cross-family gate or judge verdict in metrics.db
// (schema 9+, extended in schema 11 with repo_id/worker attribution, schema 15 with panel metadata, and schema 17 with failure_cause).
type JudgeVerdictRow struct {
	ID              int64  `json:"id,omitempty"`
	TS              int64  `json:"ts"`
	ProjectRoot     string `json:"project_root"`
	RepoID          string `json:"repo_id,omitempty"`
	Target          string `json:"target"`
	Model           string `json:"model"`
	WorkerModel     string `json:"worker_model,omitempty"`
	WorkerSessionID string `json:"worker_session_id,omitempty"`
	FallbackReason  string `json:"fallback_reason"`
	CriterionHash   string `json:"criterion_hash"`
	Verdict         string `json:"verdict"`
	FailureCause    string `json:"failure_cause,omitempty"`
	PanelID         string `json:"panel_id,omitempty"`
	PanelRound      int    `json:"panel_round,omitempty"`
	PanelSeat       int    `json:"panel_seat,omitempty"`
	ConsensusPolicy string `json:"consensus_policy,omitempty"`
	RowKind         string `json:"row_kind,omitempty"`
}

const (
	verdictTSMSExpr         = `(CASE WHEN ts >= 100000000 AND ts < 100000000000 THEN ts * 1000 ELSE ts END)`
	sessionTSMSExpr         = `(CASE WHEN COALESCE(NULLIF(ended_at, 0), NULLIF(started_at, 0), 0) >= 100000000 AND COALESCE(NULLIF(ended_at, 0), NULLIF(started_at, 0), 0) < 100000000000 THEN COALESCE(NULLIF(ended_at, 0), NULLIF(started_at, 0), 0) * 1000 ELSE COALESCE(NULLIF(ended_at, 0), NULLIF(started_at, 0), 0) END)`
	workerAttributionWindow = 24 * time.Hour
)

var judgeAttributionNow = time.Now

// RecordJudgeVerdict validates and inserts row into <home>/<StateDir>/metrics.db.
func RecordJudgeVerdict(home string, row JudgeVerdictRow) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("metrics: judge_verdicts: home required")
	}
	s, err := Open(Path(home))
	if err != nil {
		return err
	}
	defer s.Close()
	return s.RecordJudgeVerdict(row)
}

// RecordJudgeVerdict validates and inserts row into s.
func (s *Store) RecordJudgeVerdict(row JudgeVerdictRow) error {
	norm, err := normalizeJudgeVerdictRow(row)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, failure_cause, panel_id, panel_round, panel_seat, consensus_policy, row_kind) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		norm.TS, norm.ProjectRoot, norm.RepoID, norm.Target, norm.Model, norm.WorkerModel, norm.WorkerSessionID, norm.FallbackReason, norm.CriterionHash, norm.Verdict, norm.FailureCause, norm.PanelID, norm.PanelRound, norm.PanelSeat, norm.ConsensusPolicy, norm.RowKind,
	)
	return err
}

func normalizeJudgeVerdictRow(r JudgeVerdictRow) (JudgeVerdictRow, error) {
	if r.TS < 0 {
		return JudgeVerdictRow{}, errors.New("metrics: judge_verdicts: negative ts")
	}
	if r.TS == 0 {
		r.TS = time.Now().UnixMilli()
	}
	r.Model = clipPrintable(r.Model, 128)
	r.CriterionHash = clipPrintable(r.CriterionHash, 128)
	r.Verdict = clipPrintable(r.Verdict, 64)
	if r.Model == "" || r.CriterionHash == "" || r.Verdict == "" {
		return JudgeVerdictRow{}, errors.New("metrics: judge_verdicts: model, criterion_hash, and verdict are required")
	}
	if pr := strings.TrimSpace(r.ProjectRoot); pr != "" {
		r.ProjectRoot = clipPrintable(filepath.Clean(pr), 256)
	} else {
		r.ProjectRoot = ""
	}
	r.RepoID = clipPrintable(r.RepoID, 256)
	if r.RepoID == "" && r.ProjectRoot != "" {
		r.RepoID = clipPrintable(ResolveRepoID(r.ProjectRoot), 256)
	}
	r.WorkerModel = clipPrintable(r.WorkerModel, 128)
	r.WorkerSessionID = clipPrintable(r.WorkerSessionID, 128)
	r.Target = clipPrintable(r.Target, 256)
	r.FallbackReason = clipPrintable(r.FallbackReason, 400)
	if err := normalizeJudgeFailureCause(&r); err != nil {
		return JudgeVerdictRow{}, err
	}
	if err := normalizeJudgePanelFields(&r); err != nil {
		return JudgeVerdictRow{}, err
	}
	return r, nil
}

func normalizeJudgeFailureCause(r *JudgeVerdictRow) error {
	raw := strings.TrimSpace(r.FailureCause)
	fc := strings.ToLower(raw)
	switch fc {
	case "", FailureCauseSemantic, FailureCauseDeniedActions, FailureCauseSchemaTransport,
		FailureCausePolicyBlocked, FailureCauseTimeout, FailureCauseRunnerError, FailureCauseMalformedVerdict:
	default:
		return fmt.Errorf("metrics: judge_verdicts: invalid failure_cause %q", clipPrintable(raw, 64))
	}
	v := strings.ToUpper(strings.TrimSpace(r.Verdict))
	switch v {
	case "PASS", "ESCALATE":
		if fc != "" {
			return fmt.Errorf("metrics: judge_verdicts: %s verdict forbids failure_cause %q", v, fc)
		}
	case "ERROR":
		if fc == "" {
			fc = FailureCauseSchemaTransport
		} else if !isJudgeErrorFailureCause(fc) {
			return fmt.Errorf("metrics: judge_verdicts: ERROR verdict forbids failure_cause %q", fc)
		}
	case "FAIL":
		if fc != "" && fc != FailureCauseSemantic && fc != FailureCauseDeniedActions {
			return fmt.Errorf("metrics: judge_verdicts: FAIL verdict forbids failure_cause %q", fc)
		}
	default:
		if fc != "" {
			return fmt.Errorf("metrics: judge_verdicts: verdict %q forbids failure_cause %q", v, fc)
		}
	}
	r.FailureCause = fc
	return nil
}

func isJudgeErrorFailureCause(fc string) bool {
	switch fc {
	case FailureCauseSchemaTransport, FailureCausePolicyBlocked, FailureCauseTimeout, FailureCauseRunnerError, FailureCauseMalformedVerdict:
		return true
	default:
		return false
	}
}

func normalizeJudgePanelFields(r *JudgeVerdictRow) error {
	if r.PanelRound < 0 || r.PanelSeat < 0 {
		return errors.New("metrics: judge_verdicts: negative panel_round or panel_seat")
	}
	r.PanelID = clipPrintable(r.PanelID, 128)
	r.ConsensusPolicy = clipPrintable(r.ConsensusPolicy, 32)
	r.RowKind = strings.ToLower(clipPrintable(r.RowKind, 32))
	if r.RowKind == "" {
		r.RowKind = "single"
	}
	switch r.RowKind {
	case "single", "panel_seat", "panel_final":
		return nil
	default:
		return fmt.Errorf("metrics: judge_verdicts: invalid row_kind %q", r.RowKind)
	}
}

func clipPrintable(s string, maxLen int) string {
	return trail.TruncateUTF8(printable(strings.TrimSpace(s)), maxLen)
}

func isSandboxJudgeProject(projectRoot string) bool {
	raw := strings.TrimSpace(projectRoot)
	if raw == "" {
		return false
	}
	slash := path.Clean(strings.ReplaceAll(filepath.ToSlash(raw), "\\", "/"))
	if hasSandboxSegment(slash) || strings.Contains("/"+slash+"/", "/.config/fyr/eval/") {
		return true
	}
	return isSystemTempPath(slash)
}

func isSystemTempPath(slash string) bool {
	for _, root := range []string{"/tmp", "/private/tmp", "/var/tmp"} {
		if slash == root || strings.HasPrefix(slash, root+"/") {
			return true
		}
	}
	return strings.HasPrefix(slash, "/var/folders/") || strings.HasPrefix(slash, "/private/var/folders/")
}

// JudgeVerdicts reads stored judge verdicts from s matching optional project
// and [since, now) bounds, newest first. When project is empty (global
// aggregation), scratch/sandbox smoke project roots are excluded.
func (s *Store) JudgeVerdicts(project string, since, now time.Time) ([]JudgeVerdictRow, error) {
	where, args := judgeVerdictsWhere(project, since, now)
	cols := tableCols(s.db, "judge_verdicts")
	fcCol := `''`
	if cols["failure_cause"] {
		fcCol = `COALESCE(failure_cause, '')`
	}
	panelCols := `'', 0, 0, '', 'single'`
	if cols["row_kind"] {
		panelCols = `COALESCE(panel_id, ''), COALESCE(panel_round, 0), COALESCE(panel_seat, 0), COALESCE(consensus_policy, ''), COALESCE(NULLIF(row_kind, ''), 'single')`
	}
	q := `SELECT id, ts, project_root, COALESCE(repo_id, ''), target, model, COALESCE(worker_model, ''), COALESCE(worker_session_id, ''), fallback_reason, criterion_hash, verdict, ` + fcCol + `, ` + panelCols + ` FROM judge_verdicts`
	if where != "" {
		q += ` WHERE ` + where
	}
	q += ` ORDER BY ` + verdictTSMSExpr + ` DESC, id DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	excludeSandbox := strings.TrimSpace(project) == ""
	var out []JudgeVerdictRow
	for rows.Next() {
		var r JudgeVerdictRow
		if err := rows.Scan(&r.ID, &r.TS, &r.ProjectRoot, &r.RepoID, &r.Target, &r.Model, &r.WorkerModel, &r.WorkerSessionID, &r.FallbackReason, &r.CriterionHash, &r.Verdict, &r.FailureCause, &r.PanelID, &r.PanelRound, &r.PanelSeat, &r.ConsensusPolicy, &r.RowKind); err != nil {
			return nil, err
		}
		if excludeSandbox && isSandboxJudgeProject(r.ProjectRoot) {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InferWorkerAttribution best-effort resolves (workerModel, workerSessionID) from
// <home>/<StateDir>/metrics.db for a gate/land target when not explicitly set.
func InferWorkerAttribution(home, projectRoot, target string) (string, string) {
	if strings.TrimSpace(home) == "" || (strings.TrimSpace(projectRoot) == "" && strings.TrimSpace(target) == "") {
		return "", ""
	}
	s, err := Open(Path(home))
	if err != nil {
		return "", ""
	}
	defer s.Close()
	return s.inferWorkerAttribution(projectRoot, target)
}

func (s *Store) inferWorkerAttribution(projectRoot, target string) (string, string) {
	tgt := strings.TrimSpace(target)
	proj := ""
	if strings.TrimSpace(projectRoot) != "" {
		proj = filepath.Clean(projectRoot)
	}
	cutoffMS := judgeAttributionNow().Add(-workerAttributionWindow).UnixMilli()
	if tgt != "" && filepath.IsAbs(tgt) {
		if mod, sid := s.inferSessionByProject(filepath.Clean(tgt), "", cutoffMS); mod != "" {
			return mod, sid
		}
	}
	if tgt != "" {
		if mod := s.inferWaveWorkerModel(proj, tgt); mod != "" {
			_, sid := s.inferSessionByProject(proj, mod, cutoffMS)
			return mod, sid
		}
	}
	if proj != "" {
		return s.inferSessionByProject(proj, "", cutoffMS)
	}
	return "", ""
}

func (s *Store) inferWaveWorkerModel(proj, tgt string) string {
	workerCand := strings.TrimPrefix(tgt, "work/")
	if _, base, ok := strings.Cut(tgt, "/"); ok && !strings.HasPrefix(tgt, "/") {
		workerCand = base
	}
	var mod string
	_ = s.db.QueryRow(
		`SELECT model FROM work_waves WHERE (worker = ? OR worker = ? OR stamp || '/' || worker = ?) AND (? = '' OR project_root = '' OR project_root = ?) AND COALESCE(model, '') != '' ORDER BY updated_at DESC LIMIT 1`,
		tgt, workerCand, tgt, proj, proj,
	).Scan(&mod)
	return mod
}

func (s *Store) inferSessionByProject(proj, modelFilter string, cutoffMS int64) (string, string) {
	if proj == "" {
		return "", ""
	}
	repoID := ResolveRepoID(proj)
	var sid, mod string
	err := s.db.QueryRow(`SELECT id, COALESCE(model, '') FROM sessions
		WHERE COALESCE(model, '') != ''
			AND (? = '' OR model = ?)
			AND COALESCE(LOWER(agent_type), '') NOT IN ('reviewer', 'security', 'verifier', 'dreamer')
			AND `+sessionTSMSExpr+` >= ?
			AND (project_root = ? OR substr(project_root, 1, length(?)) = ? OR (? != '' AND repo_id = ?))
		ORDER BY CASE WHEN project_root = ? THEN 0 ELSE 1 END, `+sessionTSMSExpr+` DESC
		LIMIT 1`,
		modelFilter, modelFilter, cutoffMS, proj, proj+"/", proj+"/", repoID, repoID, proj,
	).Scan(&sid, &mod)
	if err != nil {
		return "", ""
	}
	return mod, sid
}

func judgeVerdictsWhere(project string, since, now time.Time) (string, []any) {
	var conds []string
	var args []any
	if !since.IsZero() {
		conds = append(conds, verdictTSMSExpr+` >= ?`)
		args = append(args, since.UnixMilli())
	}
	if !now.IsZero() {
		conds = append(conds, verdictTSMSExpr+` < ?`)
		args = append(args, now.UnixMilli())
	}
	if strings.TrimSpace(project) != "" {
		p := filepath.Clean(project)
		conds = append(conds, `(project_root = ? OR substr(project_root, 1, length(?)) = ?)`)
		args = append(args, p, p+"/", p+"/")
	}
	return strings.Join(conds, ` AND `), args
}

// Judge pairing diversity classifications returned by ClassifyJudgePairing.
const (
	JudgePairingCrossFamily    = "cross_family"
	JudgePairingCrossSubfamily = "cross_subfamily"
	JudgePairingSameModel      = "same_model"
	JudgePairingUnknown        = "unknown"
)

var pairingFamilyKeywords = []struct {
	family   string
	keywords []string
}{
	{"gemini", []string{"gemini"}},
	{"anthropic", []string{"claude", "anthropic", "opus", "sonnet", "haiku"}},
	{"openai", []string{"gpt", "openai"}},
	{"deepseek", []string{"deepseek"}},
	{"mistral", []string{"mistral", "codestral", "mixtral"}},
	{"meta", []string{"llama"}},
	{"qwen", []string{"qwen"}},
	{"xai", []string{"grok"}},
}

var pairingEffortSuffixes = []string{
	"-xhigh", "-high", "-medium", "-low", "-minimal", "-none", "-max",
}

// ClassifyJudgePairing classifies the model diversity between workerModel and
// judgeModel into "cross_family", "cross_subfamily", "same_model", or "unknown".
func ClassifyJudgePairing(workerModel, judgeModel string) string {
	w := normalizePairingModel(workerModel)
	j := normalizePairingModel(judgeModel)
	if w == "" || j == "" {
		return JudgePairingUnknown
	}
	if w == j || pairingBaseModel(w) == pairingBaseModel(j) {
		return JudgePairingSameModel
	}
	wf := pairingModelFamily(w)
	jf := pairingModelFamily(j)
	if wf == "" || jf == "" {
		return JudgePairingUnknown
	}
	if wf != jf {
		return JudgePairingCrossFamily
	}
	return JudgePairingCrossSubfamily
}

func pairingBaseModel(norm string) string {
	for _, suf := range pairingEffortSuffixes {
		if strings.HasSuffix(norm, suf) && len(norm) > len(suf) {
			return norm[:len(norm)-len(suf)]
		}
	}
	return norm
}

func normalizePairingModel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "models/")
	if s == "" || s == "unknown" || strings.HasPrefix(s, "panel:") || strings.HasPrefix(s, "orchestrator(") {
		return ""
	}
	return s
}

func pairingModelFamily(norm string) string {
	for _, entry := range pairingFamilyKeywords {
		if containsAnyKeyword(norm, entry.keywords) {
			return entry.family
		}
	}
	if isOpenAIReasoningModel(norm) {
		return "openai"
	}
	return ""
}

func containsAnyKeyword(s string, keywords []string) bool {
	for _, kw := range keywords {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func isOpenAIReasoningModel(norm string) bool {
	for _, p := range []string{"o1", "o3", "o4"} {
		if norm == p || strings.HasPrefix(norm, p+"-") || strings.HasPrefix(norm, p+".") {
			return true
		}
	}
	return false
}
