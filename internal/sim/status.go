package sim

import (
	"context"
	"strings"
)

// StatusSummary holds aggregate problem, attempt, and causal-attribution counts
// for the SIM ledger.
type StatusSummary struct {
	ActiveProblems   int `json:"active_problems"`
	ResolvedProblems int `json:"resolved_problems"`
	TotalAttempts    int `json:"total_attempts"`
	KeptAttempts     int `json:"kept_attempts"`
	NotKeptAttempts  int `json:"not_kept_attempts"`
	RevertedAttempts int `json:"reverted_attempts"`
	IsolatedCount    int `json:"isolated_count"`
	ConfoundedCount  int `json:"confounded_count"`
	NoEffectCount    int `json:"no_effect_count"`
	DupShortCircuits int `json:"dup_short_circuits"`
}

// GetStatus returns aggregate SIM ledger counts read-only, tolerating missing
// or pre-v5 stores without mutating brain.db.
func GetStatus(deps StoreDeps, home string) (StatusSummary, error) {
	r := runner{d: deps}
	q, closeFn, err := r.openRO(home)
	if err != nil || q == nil {
		return StatusSummary{}, err
	}
	defer closeFn()
	return simReadStatusSummary(context.Background(), q)
}

func simReadStatusSummary(ctx context.Context, q Querier) (StatusSummary, error) {
	var sum StatusSummary
	if err := simReadProblemStatusCounts(ctx, q, &sum); err != nil {
		return StatusSummary{}, err
	}
	if err := simReadAttemptStatusCounts(ctx, q, &sum); err != nil {
		return StatusSummary{}, err
	}
	return sum, nil
}

func simReadProblemStatusCounts(ctx context.Context, q Querier, sum *StatusSummary) error {
	rows, err := q.QueryContext(ctx, `SELECT COALESCE(status, '') FROM sim_problems`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			return err
		}
		simAccumulateProblemStatus(sum, status)
	}
	return rows.Err()
}

func simReadAttemptStatusCounts(ctx context.Context, q Querier, sum *StatusSummary) error {
	hasV6, err := simHasV6AttemptCols(ctx, q)
	if err != nil {
		return err
	}
	sqlq := `SELECT COALESCE(eval_verdict, ''), COALESCE(field_status, ''), '' FROM sim_attempts`
	if hasV6 {
		sqlq = `SELECT COALESCE(eval_verdict, ''), COALESCE(field_status, ''), COALESCE(attribution, '') FROM sim_attempts`
	}
	rows, err := q.QueryContext(ctx, sqlq)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var verdict, fieldSt, attr string
		if err := rows.Scan(&verdict, &fieldSt, &attr); err != nil {
			return err
		}
		simAccumulateAttemptStatus(sum, verdict, fieldSt, attr)
	}
	return rows.Err()
}

func simAccumulateProblemStatus(sum *StatusSummary, status string) {
	switch strings.TrimSpace(status) {
	case "active":
		sum.ActiveProblems++
	case "resolved":
		sum.ResolvedProblems++
	}
}

func simAccumulateAttemptStatus(sum *StatusSummary, verdict, fieldStatus, attribution string) {
	sum.TotalAttempts++
	switch strings.TrimSpace(verdict) {
	case "kept":
		sum.KeptAttempts++
	case "not_kept":
		sum.NotKeptAttempts++
	}
	if strings.TrimSpace(fieldStatus) == "reverted" {
		sum.RevertedAttempts++
	}
	switch strings.TrimSpace(attribution) {
	case AttributionIsolated:
		sum.IsolatedCount++
	case AttributionConfounded:
		sum.ConfoundedCount++
	case AttributionNoObservedEffect:
		sum.NoEffectCount++
	case AttributionDuplicateDiff:
		sum.DupShortCircuits++
	}
}
