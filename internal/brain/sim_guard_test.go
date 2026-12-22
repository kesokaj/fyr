package brain

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSIMAlias(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	r1, err := RecordSIMAttempt(home, SIMRecordInput{RootCause: "cause alpha", What: "a1", Provenance: "derived", Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := RecordSIMAttempt(home, SIMRecordInput{RootCause: "cause beta", What: "a2", Provenance: "derived", Now: fixed.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := RecordSIMAttempt(home, SIMRecordInput{RootCause: "cause gamma", What: "a3", Provenance: "derived", Now: fixed.Add(2 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}

	// Self-merge refused as cycle; missing problem refused as not found.
	if _, err := MergeSIMProblem(home, r1.ProblemID, r1.ProblemID, "derived", fixed); !IsRefusal(err) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("self merge = %v, want cycle refusal", err)
	}
	if _, err := MergeSIMProblem(home, "SIM-P999", r1.ProblemID, "derived", fixed); !IsRefusal(err) || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing old merge = %v, want not found refusal", err)
	}

	// Multi-hop chain: P001 -> P002 -> P003.
	if _, err := MergeSIMProblem(home, r1.ProblemID, r2.ProblemID, "derived", fixed.Add(3*time.Minute)); err != nil {
		t.Fatalf("merge P1->P2: %v", err)
	}
	if _, err := MergeSIMProblem(home, r2.ProblemID, r3.ProblemID, "derived", fixed.Add(4*time.Minute)); err != nil {
		t.Fatalf("merge P2->P3: %v", err)
	}
	if _, err := MergeSIMProblem(home, r3.ProblemID, r1.ProblemID, "derived", fixed.Add(5*time.Minute)); !IsRefusal(err) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("3-hop cycle P3->P1 = %v, want cycle refusal", err)
	}

	// GetSIMProblem via old alias resolves transitively and aggregates all attempts.
	det, err := GetSIMProblem(home, r1.ProblemID)
	if err != nil {
		t.Fatalf("GetSIMProblem via chain: %v", err)
	}
	if det.Problem.ID != r3.ProblemID || len(det.Aliases) != 2 || len(det.Attempts) != 3 {
		t.Fatalf("GetSIMProblem chain = %+v, want target=%s 2 aliases 3 attempts", det, r3.ProblemID)
	}

	// RecordSIMAttempt targeting old alias resolves to canonical ID.
	r4, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:  r1.ProblemID,
		What:       "attempt via old alias",
		Provenance: "derived",
		Now:        fixed.Add(6 * time.Minute),
	})
	if err != nil || r4.ProblemID != r3.ProblemID || !r4.ResolvedAlias {
		t.Fatalf("RecordSIMAttempt via alias = (%+v, %v), want %s ResolvedAlias=true", r4, err, r3.ProblemID)
	}

	// Merged rows remain append-only with status='merged'.
	mergedList, err := ListSIMProblems(home, SIMListFilter{Status: "merged"})
	if err != nil || len(mergedList) != 2 {
		t.Fatalf("ListSIMProblems merged = (%+v, %v), want 2", mergedList, err)
	}

	// Depth-16 cycle guard rejects a 17-hop chain.
	rw, err := sql.Open("sqlite", "file:"+Path(home))
	if err != nil {
		t.Fatal(err)
	}
	for i := 100; i < 117; i++ {
		if _, err := rw.Exec(`INSERT INTO sim_aliases(old_id, target_id, merged_at) VALUES(?, ?, ?)`,
			fmt.Sprintf("SIM-P%03d", i), fmt.Sprintf("SIM-P%03d", i+1), fixed.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	rw.Close()
	if _, err := GetSIMProblem(home, "SIM-P100"); !IsRefusal(err) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("17-hop chain = %v, want depth-16 cycle refusal", err)
	}
}

func TestSIMOperatorGuard(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	opRes, err := RecordSIMAttempt(home, SIMRecordInput{
		RootCause:      "operator-owned root cause",
		MechanismClass: "structural",
		SignalID:       "sig:global:op_sig",
		Files:          []string{"skills/fyr-auto/SKILL.md"},
		What:           "operator initial fix",
		EvalVerdict:    "operator_verified",
		FieldStatus:    "pending_data",
		CommitSHA:      "aaaaaaa1111111",
		Provenance:     "operator",
		Now:            fixed,
	})
	if err != nil {
		t.Fatal(err)
	}
	derRes, err := RecordSIMAttempt(home, SIMRecordInput{
		RootCause:  "derived problem target",
		What:       "derived fix",
		Provenance: "derived",
		Now:        fixed.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Derived status mutation, root_cause overwrite, and merge are refused.
	if _, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:     opRes.ProblemID,
		ProblemStatus: "obsolete",
		What:          "trying to retire operator problem",
		Provenance:    "derived",
		Now:           fixed.Add(2 * time.Minute),
	}); !IsRefusal(err) || !strings.Contains(err.Error(), "operator-provenance") {
		t.Fatalf("derived status mutation = %v, want operator-provenance refusal", err)
	}
	if _, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:  opRes.ProblemID,
		RootCause:  "hijacked root cause",
		What:       "trying to overwrite root cause",
		Provenance: "derived",
		Now:        fixed.Add(2 * time.Minute),
	}); !IsRefusal(err) || !strings.Contains(err.Error(), "operator-provenance") {
		t.Fatalf("derived root_cause overwrite = %v, want operator-provenance refusal", err)
	}
	if _, err := MergeSIMProblem(home, opRes.ProblemID, derRes.ProblemID, "derived", fixed.Add(2*time.Minute)); !IsRefusal(err) || !strings.Contains(err.Error(), "operator-provenance") {
		t.Fatalf("derived merge of operator problem = %v, want operator-provenance refusal", err)
	}

	// 2. Derived attempt append referencing operator problem IS allowed without mutating sim_problems.
	before, err := GetSIMProblem(home, opRes.ProblemID)
	if err != nil {
		t.Fatal(err)
	}
	appRes, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:   opRes.ProblemID,
		SignalID:    "sig:global:different",
		Files:       []string{"skills/other/SKILL.md"},
		What:        "derived follow-up attempt",
		EvalVerdict: "not_kept",
		FieldStatus: "n/a",
		Provenance:  "derived",
		Now:         fixed.Add(3 * time.Minute),
	})
	if err != nil || appRes.ProblemID != opRes.ProblemID || appRes.CreatedProblem {
		t.Fatalf("derived attempt append on operator problem = (%+v, %v)", appRes, err)
	}
	after, err := GetSIMProblem(home, opRes.ProblemID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Problem != before.Problem || len(after.Attempts) != 2 {
		t.Fatalf("operator problem changed or missing attempt:\nbefore=%+v\nafter =%+v (attempts=%d)", before.Problem, after.Problem, len(after.Attempts))
	}

	// 3. Stage B field update leaves operator problem status untouched.
	ok, err := UpdateSIMAttemptFieldOutcome(home, SIMFieldUpdate{
		CommitSHA:   "aaaaaaa",
		FieldStatus: "recovered",
		Now:         fixed.Add(4 * time.Minute),
	})
	if err != nil || !ok {
		t.Fatalf("UpdateSIMAttemptFieldOutcome on operator attempt = (%v, %v)", ok, err)
	}
	afterField, _ := GetSIMProblem(home, opRes.ProblemID)
	if afterField.Problem.Status != "active" {
		t.Fatalf("operator problem status flipped to %q on recovered, want active", afterField.Problem.Status)
	}

	// 4. Explicit operator write transitions status; subsequent derived not_kept does NOT reopen it.
	if _, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:     opRes.ProblemID,
		ProblemStatus: "resolved",
		What:          "operator marks resolved",
		Provenance:    "operator",
		Now:           fixed.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("operator status transition: %v", err)
	}
	if _, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:   opRes.ProblemID,
		What:        "derived failed attempt against resolved operator problem",
		EvalVerdict: "not_kept",
		Provenance:  "derived",
		Now:         fixed.Add(6 * time.Minute),
	}); err != nil {
		t.Fatalf("derived append on resolved operator problem: %v", err)
	}
	afterOp, _ := GetSIMProblem(home, opRes.ProblemID)
	if afterOp.Problem.Status != "resolved" {
		t.Fatalf("resolved operator problem status = %q after derived not_kept, want resolved", afterOp.Problem.Status)
	}
	if _, err := MergeSIMProblem(home, opRes.ProblemID, derRes.ProblemID, "operator", fixed.Add(7*time.Minute)); err != nil {
		t.Fatalf("operator merge of operator problem: %v", err)
	}
}

func buildV5SIMStore(t *testing.T, home string) string {
	t.Helper()
	p := Path(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := db.Exec(migrations[i]); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	ts := fixed.UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO sim_problems(id, root_cause, norm_root_cause, mechanism_class, signal_id, target_paths, status, provenance, opened_at, updated_at)
		VALUES('SIM-P001', 'Legacy v5 problem', 'legacy v5 problem', 'prompt_guidance', 'sig:global:legacy_v5', 'skills/legacy/SKILL.md', 'active', 'derived', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sim_attempts(problem_id, source_kind, what, eval_verdict, field_status, provenance, created_at, updated_at)
		VALUES('SIM-P001', 'auto_harness_edit', 'legacy v5 attempt', 'not_kept', 'n/a', 'derived', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSIMv6AttributionAndStatus(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dbPath := buildV5SIMStore(t, home)

	// 1. Read-only queries tolerate unmigrated v5 store without mutating user_version.
	stV5, err := GetSIMStatus(home)
	if err != nil || stV5.ActiveProblems != 1 || stV5.TotalAttempts != 1 || stV5.NotKeptAttempts != 1 || stV5.DupShortCircuits != 0 {
		t.Fatalf("GetSIMStatus on v5 = (%+v, %v)", stV5, err)
	}
	detV5, err := GetSIMProblem(home, "SIM-P001")
	if err != nil || len(detV5.Attempts) != 1 || detV5.Attempts[0].Attribution != "" || detV5.Attempts[0].Cue != "" {
		t.Fatalf("GetSIMProblem on v5 = (%+v, %v)", detV5, err)
	}
	if uv := readUserVersion(t, dbPath); uv != 5 {
		t.Fatalf("user_version after read-only v5 reads = %d, want 5", uv)
	}

	// 2. Write migrates v5 -> v6 cleanly, keeping existing rows and storing v6 fields.
	sig := "+always inspect read_file path\n-skip check"
	r1, err := RecordSIMAttempt(home, SIMRecordInput{
		ProblemID:   "SIM-P001",
		SourceKind:  "auto_harness_edit",
		What:        "isolated v6 attempt",
		EvalVerdict: "kept",
		FieldStatus: "reverted",
		Cue:         "when checking skill load",
		Attribution: "isolated",
		DiffSig:     sig,
		Provenance:  "derived",
		Now:         fixed.Add(time.Hour),
	})
	if err != nil || r1.ProblemID != "SIM-P001" {
		t.Fatalf("RecordSIMAttempt v5->v6 = (%+v, %v)", r1, err)
	}
	if uv := readUserVersion(t, dbPath); uv != len(migrations) {
		t.Fatalf("user_version after migration = %d, want %d", uv, len(migrations))
	}
	for _, tc := range []struct {
		root, verdict, attr, cue string
		resolved                 bool
	}{
		{"Confounded problem", "kept", "confounded", "multi file edit", true},
		{"No effect problem", "not_kept", "no_observed_effect", "skill unread", false},
		{"Dup problem", "not_kept", "duplicate_diff", "near duplicate retry", false},
	} {
		fs := "n/a"
		if tc.resolved {
			fs = "recovered"
		}
		if _, err := RecordSIMAttempt(home, SIMRecordInput{
			RootCause: tc.root, SignalID: "sig:global:v6", What: tc.root,
			EvalVerdict: tc.verdict, FieldStatus: fs, Attribution: tc.attr, Cue: tc.cue,
			DiffSig: sig, Provenance: "derived", Now: fixed.Add(2 * time.Hour),
		}); err != nil {
			t.Fatalf("record %s: %v", tc.attr, err)
		}
	}

	st, err := GetSIMStatus(home)
	if err != nil {
		t.Fatalf("GetSIMStatus v6: %v", err)
	}
	if st.ActiveProblems != 3 || st.ResolvedProblems != 1 || st.TotalAttempts != 5 ||
		st.KeptAttempts != 2 || st.NotKeptAttempts != 3 || st.RevertedAttempts != 1 ||
		st.IsolatedCount != 1 || st.ConfoundedCount != 1 || st.NoEffectCount != 1 || st.DupShortCircuits != 1 {
		t.Fatalf("GetSIMStatus v6 counts = %+v", st)
	}

	// 3. RetrieveSIMSlice appends attr= and cue= (scrubbing home paths and secrets) within <= 6 KiB.
	if _, err := RecordSIMAttempt(home, SIMRecordInput{
		RootCause: "Cue home scrub test", SignalID: "sig:global:cue_home",
		What: "check cue", Attribution: "isolated", Cue: "check in " + home,
		Now: fixed.Add(3 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	sl, err := RetrieveSIMSlice(home, SIMQuery{Signals: []string{"sig:global:cue_home"}, MaxProblems: 1, Now: fixed.Add(4 * time.Hour)})
	if err != nil || !strings.Contains(sl.Text, "attr=isolated") || !strings.Contains(sl.Text, "cue=check in ~") || strings.Contains(sl.Text, home) {
		t.Fatalf("RetrieveSIMSlice v6 home scrub = (%+v, %v)", sl, err)
	}
	secret := "gh" + "p_" + strings.Repeat("a", 36)
	if _, err := RecordSIMAttempt(home, SIMRecordInput{
		RootCause: "Cue redaction test", SignalID: "sig:global:cue_red",
		What: "check secret cue", Attribution: "isolated", Cue: "secret " + secret,
		Now: fixed.Add(5 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	slRed, err := RetrieveSIMSlice(home, SIMQuery{Signals: []string{"sig:global:cue_red"}, MaxProblems: 1, Now: fixed.Add(6 * time.Hour)})
	if err != nil || !strings.Contains(slRed.Text, "[redacted by fyr]") || strings.Contains(slRed.Text, secret) {
		t.Fatalf("RetrieveSIMSlice v6 redaction = (%+v, %v)", slRed, err)
	}

	// 4. Must-fail validation on v6 fields.
	for name, in := range map[string]SIMRecordInput{
		"bad attribution":  {RootCause: "x", What: "y", Attribution: "bad_enum"},
		"oversize cue":     {RootCause: "x", What: "y", Cue: strings.Repeat("c", 161)},
		"control cue":      {RootCause: "x", What: "y", Cue: "bad\x1b[31mcue"},
		"oversize diff":    {RootCause: "x", What: "y", DiffSig: strings.Repeat("d", 4097)},
		"control diff_sig": {RootCause: "x", What: "y", DiffSig: "+ok\n+\x01bad"},
	} {
		if _, err := RecordSIMAttempt(home, in); !IsUsage(err) {
			t.Errorf("%s: RecordSIMAttempt err = %v, want usage error", name, err)
		}
	}
}
