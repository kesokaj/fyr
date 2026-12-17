package metrics

import (
	"database/sql"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/metrics/show"
	"github.com/kesokaj/fyr/internal/models"
)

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
		jv = policyEvOrchStatusJudgeVerdict(status)
	}
	policyEvCreditJudgeVerdict(judgeAccs, judgeModel, jv, "", jSec)
}

func policyEvOrchStatusJudgeVerdict(status string) string {
	switch status {
	case "pass", "ok", "passed", "completed", "ship",
		"fail", "failed", "no-ship", "no_ship", "escalate", "escalated":
		return "COMPLETED"
	default:
		return "ERROR"
	}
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
