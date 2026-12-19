package metrics

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/metrics/ingest"
)

// Trial is one run of a suite row (SPEC-fyr-eval), the unit every rate
// reads: fyr eval writes it after the trial's verdict, whether or not a
// session ran (the eval-metrics plan D13). Its sessions, when any ran, are
// ingested with Options.Run set to the same key.
type Trial struct {
	Run     string // '<stamp>/<row>/<i>', the trial's sandbox under the eval root; the key
	Label   string // 'eval=<row>'
	Harness string // gitShort(install source) plus ' (dirty)' when dirty, or 'embedded <version>'
	CLI     string // the first line of `agy --version`; "" when unknown
	Status  string // "pass", "fail" or "error"
	Cause   string // the closed set of SPEC-fyr-eval, one identifier; "" for pass
	// StartedAt and Seconds are the whole trial; SetupSeconds, SessionSeconds
	// and CheckSeconds the stage durations, nil when not measured or none ran.
	StartedAt      time.Time
	Seconds        int64
	SetupSeconds   *int64
	SessionSeconds *int64
	CheckSeconds   *int64
	// The suite's per-row fields, written by fyr eval from ADR-085 on with
	// the suite's defaults applied; zero means NULL (a trial stored before
	// then, or not known at the run).
	RowVersion            int
	Kind, Cluster, Expect string
	PolicyModel           string
	Arm                   string
	Tokens                int64
	SkillLoaded           int
}

// trialText is the longest harness, cli or run value stored: each is a
// short hash, a version line or a sandbox key, never prose.
const trialText = 120

// validate is what a trial must look like to be stored: the closed status
// set, a cause only on a fail or an error and identifier-shaped, and every
// text column printable and short, so that no prose or escape byte reaches
// the store (SPEC-fyr-metrics § Invariants).
func (t Trial) validate() error {
	switch t.Status {
	case "pass":
		if t.Cause != "" {
			return errors.New("a pass carries no cause")
		}
	case "fail", "error":
		if t.Cause == "" {
			return fmt.Errorf("a %s needs a cause", t.Status)
		}
	default:
		return fmt.Errorf("status %q: want pass, fail or error", printable(t.Status))
	}
	if t.Cause != "" && identifier(t.Cause) == "" {
		return fmt.Errorf("cause %q: not an identifier", printable(t.Cause))
	}
	if t.Run == "" || t.Harness == "" {
		return errors.New("run and harness are required")
	}
	if k, v, ok := strings.Cut(t.Label, "="); !ok || k == "" || v == "" {
		return fmt.Errorf("label %q: want KEY=VALUE", printable(t.Label))
	}
	for name, v := range map[string]string{"run": t.Run, "label": t.Label, "harness": t.Harness, "cli": t.CLI, "kind": t.Kind, "cluster": t.Cluster, "expect": t.Expect, "policy_model": t.PolicyModel, "arm": t.Arm} {
		if printable(v) != v || len(v) > trialText {
			return fmt.Errorf("%s: not printable or over %d bytes", name, trialText)
		}
	}
	if err := validateTrialCounts(t); err != nil {
		return err
	}
	if err := validateSkillLoaded(t.SkillLoaded); err != nil {
		return err
	}
	// Go's zero time is before 1970: stored, it would sit outside every
	// window and the trial would vanish from every rate (BUG-181's shape).
	if t.StartedAt.IsZero() {
		return errors.New("no start time")
	}
	return nil
}

func validateTrialCounts(t Trial) error {
	if t.RowVersion < 0 || t.Seconds < 0 || t.Tokens < 0 {
		return errors.New("a count below 0")
	}
	for _, p := range []*int64{t.SetupSeconds, t.SessionSeconds, t.CheckSeconds} {
		if p != nil && *p < 0 {
			return errors.New("a count below 0")
		}
	}
	return nil
}

func validateSkillLoaded(v int) error {
	if v < -1 || v > 1 {
		return fmt.Errorf("skill_loaded %d: want -1, 0 or 1", v)
	}
	return nil
}

// RecordTrial stores t once: a run already stored is left as it is, so
// re-recording adds no row (INSERT OR IGNORE, the eval-metrics plan D17).
func (s *Store) RecordTrial(t Trial) error {
	if err := t.validate(); err != nil {
		return fmt.Errorf("metrics: trial: %w", err)
	}
	optInt := func(p *int64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO trials(run, label, row_version, kind, cluster, expect, harness, cli,
		status, cause, started_at, seconds, setup_seconds, session_seconds, check_seconds, policy_model, arm, tokens, skill_loaded)
		VALUES (?, ?, NULLIF(?, 0), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Run, t.Label, t.RowVersion, t.Kind, t.Cluster, t.Expect, t.Harness, t.CLI,
		t.Status, t.Cause, t.StartedAt.UnixMilli(), t.Seconds, optInt(t.SetupSeconds), optInt(t.SessionSeconds), optInt(t.CheckSeconds), t.PolicyModel, t.Arm, t.Tokens, t.SkillLoaded)
	if err != nil {
		return fmt.Errorf("metrics: trial: %w", err)
	}
	return nil
}

// trialRuns is the run of every trial in the store, whatever its window: a
// session whose run is among them is counted by its trial, in the window
// the trial started in, never on its own; a session whose run names no
// trial (the trial's write failed) counts as one graded trial of its own,
// as a NULL-run session does (the review of 2026-10-31, finding 1).
func (s *Store) trialRuns() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT run FROM trials`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	claimed := map[string]bool{}
	for rows.Next() {
		var run string
		if err := rows.Scan(&run); err != nil {
			return nil, err
		}
		claimed[run] = true
	}
	return claimed, rows.Err()
}

// trialsIn reads the trials that started in the window [since, now) and
// pass the options' label filter: none in the default view, since every
// trial carries a label, and none under --project, since a trial belongs to
// no project root (its sessions do, through the clone).
func (s *Store) trialsIn(o ShowOptions, since, now time.Time) ([]trial, error) {
	if o.Project != "" || (o.Label == "" && !o.AllLabels) {
		return nil, nil
	}
	q := `SELECT label, run, status, COALESCE(started_at, 0) FROM trials WHERE started_at >= ? AND started_at < ?`
	args := []any{since.UnixMilli(), now.UnixMilli()}
	if o.Label != "" {
		q += ` AND label = ?`
		args = append(args, o.Label)
	}
	rows, err := s.db.Query(q+` ORDER BY started_at, run`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []trial
	for rows.Next() {
		var t trial
		if err := rows.Scan(&t.Label, &t.Run, &t.Status, &t.Start); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RunModels is the distinct models of the main sessions whose run is among
// runs, sorted; subagent sessions, sessions with no model, and empty runs are
// left out (F-011). The testing record's header and policy_model read them.
func (s *Store) RunModels(runs []string) ([]string, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	args := make([]any, len(runs))
	for i, r := range runs {
		args[i] = r
	}
	rows, err := s.db.Query(`SELECT DISTINCT model FROM sessions WHERE model IS NOT NULL AND model != ''
		AND (parent_id IS NULL OR parent_id = '')
		AND COALESCE(agent_type, '') = ''
		AND run IN (?`+strings.Repeat(", ?", len(runs)-1)+`) ORDER BY model`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var models []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		models = append(models, m)
	}
	return models, rows.Err()
}

// RunTokens returns the summed input, cache-read, output, and cache-write
// tokens across all sessions (parent and children) belonging to run.
func (s *Store) RunTokens(run string) (int64, error) {
	if run == "" {
		return 0, nil
	}
	var total int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(
			COALESCE(st.tok_in, 0) + COALESCE(st.cache_read, 0) + COALESCE(st.tok_out, 0) + COALESCE(st.cache_write, 0)
		), 0)
		FROM sessions s
		JOIN steps st ON st.session_id = s.id
		WHERE s.run = ?`, run).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("metrics: run tokens: %w", err)
	}
	return total, nil
}

// BackfillTrialTokens populates trials.tokens for historical zero-token trials
// that have at least one session step with positive token usage, leaving
// zero-session setup-error trials untouched so they are never rescanned.
func (s *Store) BackfillTrialTokens() (int64, error) {
	res, err := s.db.Exec(`UPDATE trials
		SET tokens = (
			SELECT COALESCE(SUM(
				COALESCE(st.tok_in, 0) + COALESCE(st.cache_read, 0) + COALESCE(st.tok_out, 0) + COALESCE(st.cache_write, 0)
			), 0)
			FROM sessions s
			JOIN steps st ON st.session_id = s.id
			WHERE s.run = trials.run
		)
		WHERE tokens = 0
		  AND EXISTS (
			SELECT 1 FROM sessions s JOIN steps st ON st.session_id = s.id
			WHERE s.run = trials.run
			  AND (COALESCE(st.tok_in, 0) + COALESCE(st.cache_read, 0) + COALESCE(st.tok_out, 0) + COALESCE(st.cache_write, 0)) > 0
		)`)
	if err != nil {
		return 0, fmt.Errorf("metrics: backfill trial tokens: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("metrics: backfill trial tokens: %w", err)
	}
	return n, nil
}

// SandboxTokens sums generation tokens from regular conversation DBs under a
// sandbox home without writing to any metrics store.
func SandboxTokens(home, sandboxHome string) int64 {
	return ingest.SandboxTokens(home, sandboxHome)
}

// TrialSkillLoadStats returns (loaded, checked) across trials in [since, now)
// where skill_loaded is 0 or 1. Pre-v16 stores return (0, 0, nil).
func (s *Store) TrialSkillLoadStats(label string, since, now time.Time) (loaded, checked int, err error) {
	if s == nil || s.db == nil {
		return 0, 0, nil
	}
	cols, err := schemaTableCols(context.Background(), s.db, "trials")
	if err != nil {
		return 0, 0, err
	}
	if !cols["skill_loaded"] {
		return 0, 0, nil
	}
	q := `SELECT COALESCE(SUM(CASE WHEN skill_loaded = 1 THEN 1 ELSE 0 END), 0), COUNT(*)
		FROM trials WHERE skill_loaded IN (0, 1) AND started_at >= ? AND started_at < ?`
	args := []any{since.UnixMilli(), now.UnixMilli()}
	if label != "" {
		q += ` AND label = ?`
		args = append(args, label)
	}
	if err := s.db.QueryRow(q, args...).Scan(&loaded, &checked); err != nil {
		return 0, 0, err
	}
	return loaded, checked, nil
}
