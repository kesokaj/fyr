package metrics

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics/show"
	"github.com/kesokaj/fyr/internal/models"
)

type policyEvEvalAcc struct {
	label, kind, model string
	runs, pass         int
	secs, toks         []float64
}

type policyEvRoleAcc struct {
	role, model                        string
	sessions, outcomeRuns, outcomePass int
	ratingRuns, tokEffCount            int
	workerOrchRuns, workerOrchPass     int
	workerJudgeRuns, workerJudgePass   int
	outcomeSum, tokEffSum              float64
	secs, toks                         []float64
}

type policyEvJudgeAcc struct {
	model                                       string
	runs, completed, passVerdicts, failVerdicts int
	errorVerdicts, fallbackCount                int
	secs                                        []float64
}

// PolicyEvidence reads stratified Tier 1 eval trials and Tier 2 role/judge
// telemetry from s in [since, now) without writing to the store.
func (s *Store) PolicyEvidence(since, now time.Time) (models.PolicyEvidence, error) {
	if s == nil || s.db == nil {
		return models.PolicyEvidence{}, errors.New("metrics: policy evidence: nil store")
	}
	since, now = policyEvNormalizeWindow(since, now)
	return policyEvCollectFromStores(s, []*Store{s}, since, now)
}

// LoadPolicyEvidenceRO opens <home>/.config/fyr/metrics.db (and optional
// dev/fyr-eval fallback) via symlink-safe read-only snapshots and returns
// stratified Tier 1 & Tier 2 evidence. Missing stores return HasStore=false
// with nil error and zero filesystem writes.
func LoadPolicyEvidenceRO(home string, since, now time.Time) (models.PolicyEvidence, error) {
	since, now = policyEvNormalizeWindow(since, now)
	empty := models.PolicyEvidence{Since: since.UTC().Format("2006-01-02"), Until: now.UTC().Format("2006-01-02")}
	if strings.TrimSpace(home) == "" {
		return empty, nil
	}
	var evalStores []*Store
	var cleanups []func()
	defer func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()
	primary, cleanup, err := policyEvOpenPrimaryRO(home)
	if err != nil {
		return models.PolicyEvidence{}, err
	}
	if primary != nil {
		evalStores, cleanups = append(evalStores, primary), append(cleanups, cleanup)
	}
	if devStore, devCleanup, ok := OpenDevEvalFallbackRO(home); ok {
		evalStores, cleanups = append(evalStores, devStore), append(cleanups, devCleanup)
	}
	if len(evalStores) == 0 {
		return empty, nil
	}
	return policyEvCollectFromStores(primary, evalStores, since, now)
}

// PolicySuggestPointer computes an optional 1-line read-only pointer for
// `fyr report --md` when actionable model policy suggestions exist. Returns ""
// fail-open when catalog or policy is missing or invalid.
func PolicySuggestPointer(s *Store, home string, since, now time.Time) string {
	if s == nil || strings.TrimSpace(home) == "" {
		return ""
	}
	pol, _, err := models.LoadPolicy(home)
	if err != nil {
		return ""
	}
	cat, ok, err := models.LoadCatalog(home)
	if err != nil || !ok || len(cat.Entries) == 0 {
		return ""
	}
	evalStores := []*Store{s}
	if devStore, cleanup, devOK := OpenDevEvalFallbackRO(home); devOK {
		defer cleanup()
		evalStores = append(evalStores, devStore)
	}
	since, now = policyEvNormalizeWindow(since, now)
	ev, err := policyEvCollectFromStores(s, evalStores, since, now)
	if err != nil {
		return ""
	}
	if rep, err := models.SuggestPolicy(cat, pol, ev, models.SuggestOptions{}); err == nil {
		return rep.ReportPointer()
	}
	return ""
}

func policyEvNormalizeWindow(since, now time.Time) (time.Time, time.Time) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if since.IsZero() {
		since = now.AddDate(0, 0, -evidenceWindowDays)
	}
	return since.UTC(), now.UTC()
}

func policyEvOpenPrimaryRO(home string) (*Store, func(), error) {
	dbPath := Path(home)
	fi, err := os.Lstat(dbPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("metrics: stat %s: %w", dbPath, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("metrics: refusing non-regular or symlinked %s", dbPath)
	}
	db, cleanup, ok := openCopySQLiteFile(home, home, harness.StateDir, "metrics.db")
	if !ok {
		return nil, nil, fmt.Errorf("metrics: could not open read-only snapshot of %s", dbPath)
	}
	have, _, err := readSchemaVersion(db, dbPath)
	if err != nil || have > len(migrations) {
		cleanup()
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("metrics.db schema %d is newer than this binary (%d): %w", have, len(migrations), ErrNewerSchema)
	}
	return &Store{db: db, path: dbPath}, cleanup, nil
}

func policyEvCollectFromStores(primary *Store, evalStores []*Store, since, now time.Time) (models.PolicyEvidence, error) {
	evalRows, err := policyEvQueryEvalRows(evalStores, since, now)
	if err != nil {
		return models.PolicyEvidence{}, err
	}
	var roleRows []models.RoleTelemetryRow
	var judgeRows []models.JudgeTelemetryRow
	if primary != nil {
		if roleRows, judgeRows, err = policyEvQueryTelemetry(primary, since, now); err != nil {
			return models.PolicyEvidence{}, err
		}
	}
	return models.PolicyEvidence{
		Since: since.UTC().Format("2006-01-02"), Until: now.UTC().Format("2006-01-02"),
		HasStore: true, EvalRows: evalRows, RoleRows: roleRows, JudgeRows: judgeRows,
	}, nil
}

func policyEvQueryEvalRows(stores []*Store, since, now time.Time) ([]models.EvalStratifiedRow, error) {
	seenRuns := map[string]bool{}
	accs := map[string]*policyEvEvalAcc{}
	for _, st := range stores {
		if err := policyEvScanStoreTrials(st.db, since, now, seenRuns, accs); err != nil {
			return nil, err
		}
	}
	return policyEvFinalizeEvalRows(accs), nil
}

func policyEvScanStoreTrials(db *sql.DB, since, now time.Time, seenRuns map[string]bool, accs map[string]*policyEvEvalAcc) error {
	cols := tableCols(db, "trials")
	if len(cols) == 0 {
		return nil
	}
	modelExpr := policyEvOptCol(cols["policy_model"], `COALESCE(NULLIF(TRIM(t.policy_model), ''), COALESCE(TRIM(s.model), ''))`, `COALESCE(TRIM(s.model), '')`)
	secExpr := policyEvOptCol(cols["session_seconds"], `COALESCE(NULLIF(t.session_seconds, 0), NULLIF(t.seconds, 0), 0)`, `COALESCE(t.seconds, 0)`)
	tokExpr := policyEvOptCol(cols["tokens"], `COALESCE(t.tokens, 0)`, `0`)
	kindExpr := policyEvOptCol(cols["kind"], `LOWER(COALESCE(t.kind, ''))`, `''`)
	q := `SELECT t.run, LOWER(COALESCE(t.label, '')), ` + kindExpr + `, LOWER(t.status), ` + modelExpr + `, ` + secExpr + `, ` + tokExpr + `,
		COALESCE((SELECT SUM(COALESCE(st.tok_in,0)+COALESCE(st.tok_out,0)+COALESCE(st.cache_read,0)+COALESCE(st.cache_write,0))
			FROM sessions s2 JOIN steps st ON st.session_id = s2.id WHERE s2.run = t.run), 0)
		FROM trials t
		LEFT JOIN sessions s ON s.run = t.run AND (s.parent_id IS NULL OR s.parent_id = '')
		WHERE t.started_at >= ? AND t.started_at < ? AND LOWER(t.status) IN ('pass', 'fail')
		ORDER BY t.run, CASE WHEN TRIM(COALESCE(s.model, '')) != '' THEN 0 ELSE 1 END, COALESCE(s.started_at, 0) ASC`
	rows, err := db.Query(q, since.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := policyEvAccumulateTrialRow(rows, seenRuns, accs); err != nil {
			return err
		}
	}
	return rows.Err()
}

func policyEvOptCol(present bool, yesExpr, noExpr string) string {
	if present {
		return yesExpr
	}
	return noExpr
}

func policyEvAccumulateTrialRow(rows *sql.Rows, seenRuns map[string]bool, accs map[string]*policyEvEvalAcc) error {
	var run, label, kind, status, model string
	var secs, tok, stepTok int64
	if err := rows.Scan(&run, &label, &kind, &status, &model, &secs, &tok, &stepTok); err != nil {
		return err
	}
	m, lbl := strings.TrimSpace(model), strings.TrimSpace(label)
	if seenRuns[run] || m == "" || strings.EqualFold(m, "default") || lbl == "" {
		return nil
	}
	seenRuns[run] = true
	bucket := policyEvOptCol(kind == "bench" || strings.HasPrefix(lbl, "bench="), "bench", "eval")
	key := lbl + "\x00" + bucket + "\x00" + m
	a := accs[key]
	if a == nil {
		a = &policyEvEvalAcc{label: lbl, kind: kind, model: m}
		accs[key] = a
	} else if a.kind == "" && kind != "" {
		a.kind = kind
	}
	a.runs++
	if status == "pass" {
		a.pass++
	}
	if secs > 0 {
		a.secs = append(a.secs, float64(secs))
	}
	if tok <= 0 {
		tok = stepTok
	}
	if tok > 0 {
		a.toks = append(a.toks, float64(tok))
	}
	return nil
}

func policyEvFinalizeEvalRows(accs map[string]*policyEvEvalAcc) []models.EvalStratifiedRow {
	out := make([]models.EvalStratifiedRow, 0, len(accs))
	for _, a := range accs {
		lo, hi := Wilson(a.runs, a.pass, 1.96)
		out = append(out, models.EvalStratifiedRow{
			Label: a.label, Kind: a.kind, Model: a.model,
			Runs: a.runs, Pass: a.pass, PassRate: round4(float64(a.pass) / float64(a.runs)),
			WilsonLow: round4(lo), WilsonHigh: round4(hi),
			MedianSeconds: policyEvMedian(a.secs), MedianTokens: policyEvMedian(a.toks),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Label < out[j].Label || (out[i].Label == out[j].Label && (out[i].Model < out[j].Model || (out[i].Model == out[j].Model && out[i].Kind < out[j].Kind)))
	})
	return out
}

func policyEvQueryTelemetry(s *Store, since, now time.Time) ([]models.RoleTelemetryRow, []models.JudgeTelemetryRow, error) {
	roleAccs, judgeAccs := map[string]*policyEvRoleAcc{}, map[string]*policyEvJudgeAcc{}
	if err := policyEvScanSessions(s.db, since, now, roleAccs); err != nil {
		return nil, nil, err
	}
	if err := policyEvScanJudgeVerdicts(s.db, since, now, roleAccs, judgeAccs); err != nil {
		return nil, nil, err
	}
	if err := policyEvScanOrchestrationRuns(s.db, since, now, roleAccs, judgeAccs); err != nil {
		return nil, nil, err
	}
	return policyEvFinalizeRoles(roleAccs), policyEvFinalizeJudges(judgeAccs), nil
}

func policyEvScanSessions(db *sql.DB, since, now time.Time, roleAccs map[string]*policyEvRoleAcc) error {
	if len(tableCols(db, "sessions")) == 0 {
		return nil
	}
	hasRatings := len(tableCols(db, "session_ratings")) > 0
	ratingJoin := policyEvOptCol(hasRatings, ` LEFT JOIN session_ratings r ON r.session_id = s.id`, ``)
	ratingCols := policyEvOptCol(hasRatings, `COALESCE(r.outcome_score, 0), COALESCE(r.token_efficiency, 0)`, `0, 0`)
	q := `SELECT LOWER(COALESCE(s.agent_type, '')), TRIM(COALESCE(s.model, '')),
		COALESCE(s.duration_ms, 0), COALESCE(s.started_at, 0), COALESCE(s.ended_at, 0), ` + ratingCols + `,
		COALESCE((SELECT SUM(COALESCE(st.tok_in,0)+COALESCE(st.tok_out,0)+COALESCE(st.cache_read,0)+COALESCE(st.cache_write,0))
			FROM steps st WHERE st.session_id = s.id), 0)
		FROM sessions s` + ratingJoin + `
		WHERE ` + sessionTSMSExpr + ` >= ? AND ` + sessionTSMSExpr + ` < ?
		  AND TRIM(COALESCE(s.model, '')) != ''
		  AND LOWER(COALESCE(s.label, '')) NOT LIKE 'eval=%' AND LOWER(COALESCE(s.label, '')) NOT LIKE 'bench=%'`
	rows, err := db.Query(q, since.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := policyEvAccumulateSessionRow(rows, roleAccs); err != nil {
			return err
		}
	}
	return rows.Err()
}

func policyEvAccumulateSessionRow(rows *sql.Rows, roleAccs map[string]*policyEvRoleAcc) error {
	var agentType, model string
	var durMS, startMS, endMS, toks int64
	var outcomeScore, tokEff int
	if err := rows.Scan(&agentType, &model, &durMS, &startMS, &endMS, &outcomeScore, &tokEff, &toks); err != nil {
		return err
	}
	if model == "" || strings.EqualFold(model, "default") {
		return nil
	}
	a := policyEvEnsureRole(roleAccs, policyEvNormalizeRole(agentType), model)
	a.sessions++
	if sec := policyEvDurationSeconds(durMS, startMS, endMS); sec > 0 {
		a.secs = append(a.secs, sec)
	}
	if toks > 0 {
		a.toks = append(a.toks, float64(toks))
	}
	if outcomeScore > 0 {
		a.ratingRuns, a.outcomeRuns, a.outcomeSum = a.ratingRuns+1, a.outcomeRuns+1, a.outcomeSum+float64(outcomeScore)
		if outcomeScore >= 4 {
			a.outcomePass++
		}
		if tokEff > 0 {
			a.tokEffSum, a.tokEffCount = a.tokEffSum+float64(tokEff), a.tokEffCount+1
		}
	}
	return nil
}

func policyEvScanJudgeVerdicts(db *sql.DB, since, now time.Time, roleAccs map[string]*policyEvRoleAcc, judgeAccs map[string]*policyEvJudgeAcc) error {
	cols := tableCols(db, "judge_verdicts")
	if len(cols) == 0 {
		return nil
	}
	hasW := cols["worker_model"] && cols["worker_session_id"]
	workerExpr := policyEvOptCol(hasW, `COALESCE(NULLIF(TRIM(j.worker_model), ''), COALESCE((SELECT TRIM(s.model) FROM sessions s WHERE j.worker_session_id != '' AND s.id = j.worker_session_id), ''))`, `''`)
	agentExpr := policyEvOptCol(hasW, `COALESCE((SELECT LOWER(s.agent_type) FROM sessions s WHERE j.worker_session_id != '' AND s.id = j.worker_session_id), '')`, `''`)
	rowKindExpr := policyEvOptCol(cols["row_kind"], `LOWER(TRIM(COALESCE(j.row_kind, '')))`, `'single'`)
	q := `SELECT TRIM(COALESCE(j.model, '')), j.verdict, COALESCE(j.fallback_reason, ''), ` + workerExpr + `, ` + agentExpr + `, ` + rowKindExpr + `
		FROM judge_verdicts j WHERE ` + verdictTSMSExpr + ` >= ? AND ` + verdictTSMSExpr + ` < ?`
	rows, err := db.Query(q, since.UnixMilli(), now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := policyEvAccumulateJudgeVerdictRow(rows, roleAccs, judgeAccs); err != nil {
			return err
		}
	}
	return rows.Err()
}

func policyEvAccumulateJudgeVerdictRow(rows *sql.Rows, roleAccs map[string]*policyEvRoleAcc, judgeAccs map[string]*policyEvJudgeAcc) error {
	var judgeModel, verdict, fb, workerModel, agentType, rowKind string
	if err := rows.Scan(&judgeModel, &verdict, &fb, &workerModel, &agentType, &rowKind); err != nil {
		return err
	}
	v := show.NormJudgeVerdict(verdict)
	if rowKind == "" || rowKind == "single" || rowKind == "panel_seat" {
		policyEvCreditJudgeVerdict(judgeAccs, judgeModel, v, fb, 0)
	}
	if rowKind != "" && rowKind != "single" && rowKind != "panel_final" {
		return nil
	}
	if (v != "PASS" && v != "FAIL") || workerModel == "" || strings.EqualFold(workerModel, "default") {
		return nil
	}
	wa := policyEvEnsureRole(roleAccs, policyEvNormalizeWorkerRole(agentType), workerModel)
	wa.workerJudgeRuns, wa.outcomeRuns = wa.workerJudgeRuns+1, wa.outcomeRuns+1
	if v == "PASS" {
		wa.workerJudgePass, wa.outcomePass = wa.workerJudgePass+1, wa.outcomePass+1
	}
	return nil
}

func policyEvScanOrchestrationRuns(db *sql.DB, since, now time.Time, roleAccs map[string]*policyEvRoleAcc, judgeAccs map[string]*policyEvJudgeAcc) error {
	if len(tableCols(db, "orchestration_runs")) == 0 {
		return nil
	}
	q := `SELECT LOWER(COALESCE(kind, '')), LOWER(COALESCE(status, '')), passed, failed,
		COALESCE(duration_ms, 0), TRIM(COALESCE(worker_model, '')), TRIM(COALESCE(judge_model, '')), COALESCE(verdict, '')
		FROM orchestration_runs WHERE ts >= ? AND ts < ?`
	rows, err := db.Query(q, since.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := policyEvAccumulateOrchRow(rows, roleAccs, judgeAccs); err != nil {
			return err
		}
	}
	return rows.Err()
}

func policyEvAccumulateOrchRow(rows *sql.Rows, roleAccs map[string]*policyEvRoleAcc, judgeAccs map[string]*policyEvJudgeAcc) error {
	var kind, status, workerModel, judgeModel, verdict string
	var passed, failed int
	var durMS int64
	if err := rows.Scan(&kind, &status, &passed, &failed, &durMS, &workerModel, &judgeModel, &verdict); err != nil {
		return err
	}
	v := show.NormJudgeVerdict(verdict)
	policyEvCreditOrchWorker(roleAccs, kind, status, v, workerModel, passed, failed, durMS)
	policyEvCreditOrchJudge(judgeAccs, status, v, workerModel, judgeModel, durMS)
	return nil
}

func policyEvCreditOrchWorker(roleAccs map[string]*policyEvRoleAcc, kind, status, normVerdict, workerModel string, passed, failed int, durMS int64) {
	if workerModel == "" || strings.EqualFold(workerModel, "default") {
		return
	}
	ok, graded := policyEvOrchWorkerOutcome(status, normVerdict, passed, failed)
	if !graded {
		return
	}
	wa := policyEvEnsureRole(roleAccs, policyEvOrchWorkerRole(kind), workerModel)
	wa.workerOrchRuns, wa.outcomeRuns = wa.workerOrchRuns+1, wa.outcomeRuns+1
	if ok {
		wa.workerOrchPass, wa.outcomePass = wa.workerOrchPass+1, wa.outcomePass+1
	}
	if durMS > 0 {
		wa.secs = append(wa.secs, float64(durMS)/1000.0)
	}
}

func policyEvCreditOrchJudge(judgeAccs map[string]*policyEvJudgeAcc, status, normVerdict, workerModel, judgeModel string, durMS int64) {
	if judgeModel == "" || strings.EqualFold(judgeModel, "default") {
		return
	}
	jSec := 0.0
	if workerModel == "" && durMS > 0 {
		jSec = float64(durMS) / 1000.0
	}
	jv := normVerdict
	if jv == "" {
		clean := status == "pass" || status == "ok" || status == "passed" || status == "completed" || status == "ship"
		jv = policyEvOptCol(clean, "COMPLETED", "ERROR")
	}
	policyEvCreditJudgeVerdict(judgeAccs, judgeModel, jv, "", jSec)
}

func policyEvCreditJudgeVerdict(judgeAccs map[string]*policyEvJudgeAcc, judgeModel, normVerdict, fb string, sec float64) {
	if judgeModel == "" || strings.EqualFold(judgeModel, "default") {
		return
	}
	ja := judgeAccs[judgeModel]
	if ja == nil {
		ja = &policyEvJudgeAcc{model: judgeModel}
		judgeAccs[judgeModel] = ja
	}
	ja.runs++
	if strings.TrimSpace(fb) != "" {
		ja.fallbackCount++
	}
	if sec > 0 {
		ja.secs = append(ja.secs, sec)
	}
	switch normVerdict {
	case "PASS":
		ja.completed, ja.passVerdicts = ja.completed+1, ja.passVerdicts+1
	case "FAIL":
		ja.completed, ja.failVerdicts = ja.completed+1, ja.failVerdicts+1
	case "COMPLETED":
		ja.completed++
	default:
		ja.errorVerdicts++
	}
}

func policyEvOrchWorkerOutcome(status, normVerdict string, passed, failed int) (pass, graded bool) {
	switch normVerdict {
	case "PASS":
		return true, true
	case "FAIL":
		return false, true
	}
	switch status {
	case "pass", "ok", "passed", "completed", "ship":
		return true, true
	case "fail", "failed", "escalate", "escalated", "no-ship", "no_ship", "error":
		return false, true
	}
	if passed > 0 && failed == 0 {
		return true, true
	}
	return false, failed > 0
}

func policyEvOrchWorkerRole(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "review", "review_parallel":
		return "reviewer"
	case "audit", "audit_parallel":
		return "security"
	case "release", "preflight", "release_gate", "preflight_gate":
		return "verifier"
	default:
		return "builder"
	}
}

func policyEvNormalizeRole(agentType string) string {
	switch s := strings.ToLower(strings.TrimSpace(agentType)); s {
	case "":
		return "main"
	case "worker":
		return "builder"
	default:
		if norm, err := models.NormalizePolicyRole(s); err == nil {
			return norm
		}
		return s
	}
}

func policyEvNormalizeWorkerRole(agentType string) string {
	if r := policyEvNormalizeRole(agentType); r != "main" {
		return r
	}
	return "builder"
}

func policyEvEnsureRole(accs map[string]*policyEvRoleAcc, role, model string) *policyEvRoleAcc {
	key := role + "\x00" + model
	a := accs[key]
	if a == nil {
		a = &policyEvRoleAcc{role: role, model: model}
		accs[key] = a
	}
	return a
}

func policyEvDurationSeconds(durMS, startMS, endMS int64) float64 {
	if durMS > 0 {
		return float64(durMS) / 1000.0
	}
	sMS, eMS := normalizeMilli(startMS), normalizeMilli(endMS)
	if sMS > 0 && eMS > sMS {
		return float64(eMS-sMS) / 1000.0
	}
	return 0
}

func policyEvFinalizeRoles(accs map[string]*policyEvRoleAcc) []models.RoleTelemetryRow {
	out := make([]models.RoleTelemetryRow, 0, len(accs))
	for _, a := range accs {
		row := models.RoleTelemetryRow{
			Role: a.role, Model: a.model, Sessions: a.sessions,
			OutcomeRuns: a.outcomeRuns, OutcomePass: a.outcomePass,
			RatingRuns: a.ratingRuns, WorkerOrchRuns: a.workerOrchRuns, WorkerOrchPass: a.workerOrchPass,
			WorkerJudgeRuns: a.workerJudgeRuns, WorkerJudgePass: a.workerJudgePass,
			MedianSeconds: policyEvMedian(a.secs), MedianTokens: policyEvMedian(a.toks),
		}
		if a.outcomeRuns > 0 {
			row.PassRate = round4(float64(a.outcomePass) / float64(a.outcomeRuns))
			lo, hi := Wilson(a.outcomeRuns, a.outcomePass, 1.96)
			row.WilsonLow, row.WilsonHigh = round4(lo), round4(hi)
		}
		if a.ratingRuns > 0 {
			row.MeanOutcome = round4(a.outcomeSum / float64(a.ratingRuns))
		}
		if a.tokEffCount > 0 {
			row.MeanTokenEff = round4(a.tokEffSum / float64(a.tokEffCount))
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Role < out[j].Role || (out[i].Role == out[j].Role && out[i].Model < out[j].Model)
	})
	return out
}

func policyEvFinalizeJudges(accs map[string]*policyEvJudgeAcc) []models.JudgeTelemetryRow {
	out := make([]models.JudgeTelemetryRow, 0, len(accs))
	for _, a := range accs {
		out = append(out, models.JudgeTelemetryRow{
			Model: a.model, Runs: a.runs, Completed: a.completed,
			PassVerdicts: a.passVerdicts, FailVerdicts: a.failVerdicts,
			ErrorVerdicts: a.errorVerdicts, FallbackCount: a.fallbackCount,
			MedianSeconds: policyEvMedian(a.secs),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

func policyEvMedian(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	if m := len(cp) / 2; len(cp)%2 == 1 {
		return round4(cp[m])
	} else {
		return round4((cp[m-1] + cp[m]) / 2.0)
	}
}
