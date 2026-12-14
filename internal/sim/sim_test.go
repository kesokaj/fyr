package sim

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPureHelpers(t *testing.T) {
	t.Parallel()

	t.Run("ValidProblemID", func(t *testing.T) {
		t.Parallel()
		for _, good := range []string{"SIM-P001", "SIM-P999", "SIM-P1000", "SIM-P123456789"} {
			if !ValidProblemID(good) {
				t.Errorf("ValidProblemID(%q) = false, want true", good)
			}
		}
		for _, bad := range []string{"", "SIM-P01", "SIM-P1234567890", "sim-p001", "BUG-001", "SIM-P001 "} {
			if ValidProblemID(bad) {
				t.Errorf("ValidProblemID(%q) = true, want false", bad)
			}
		}
	})

	t.Run("SHAPrefixMatch", func(t *testing.T) {
		t.Parallel()
		if !SHAPrefixMatch("deadbeef0123456789", "DEADBEE") {
			t.Fatal("expected prefix match across case")
		}
		if !SHAPrefixMatch("deadbee", "deadbeef0123456789") {
			t.Fatal("expected symmetric prefix match")
		}
		for _, pair := range [][2]string{
			{"deadbe", "deadbeef"},       // < 7 hex chars
			{"nothex123", "nothex12345"}, // non-hex
			{"deadbee", "cafebabe"},      // mismatch
			{"", "deadbee"},
		} {
			if SHAPrefixMatch(pair[0], pair[1]) {
				t.Errorf("SHAPrefixMatch(%q, %q) = true, want false", pair[0], pair[1])
			}
		}
	})

	t.Run("HasAlnum", func(t *testing.T) {
		t.Parallel()
		if !HasAlnum("---a---") || !HasAlnum("123") {
			t.Fatal("expected HasAlnum true")
		}
		if HasAlnum("") || HasAlnum("   ---!!! ") {
			t.Fatal("expected HasAlnum false")
		}
	})

	t.Run("CollectTargetPaths", func(t *testing.T) {
		t.Parallel()
		got := CollectTargetPaths(
			[]string{"fyr-bug", " ", "fyr-bug"},
			[]string{"see `skills/fyr-review/SKILL.md`, skills/fyr-bug/ and skills/ empty"},
		)
		want := []string{"skills/fyr-bug/", "skills/fyr-review/SKILL.md"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("CollectTargetPaths = %v, want %v", got, want)
		}
	})

	t.Run("CollectTerms", func(t *testing.T) {
		t.Parallel()
		got := CollectTerms(
			"fyr",
			[]string{"sig:hidden_coupling", "sig:pre-inv"},
			[]string{"first line\nsecond line", "  ", "first line"},
			4,
		)
		want := []string{"fyr", "hidden coupling", "pre inv", "first line"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("CollectTerms = %v, want %v", got, want)
		}
		capped := CollectTerms("a", []string{"sig:b", "sig:c"}, []string{"d"}, 2)
		if len(capped) != 2 {
			t.Fatalf("CollectTerms cap = %v, want len 2", capped)
		}
	})

	t.Run("ExtractSignalTokens", func(t *testing.T) {
		t.Parallel()
		var got []string
		ExtractSignalTokens("hit sig:hidden_coupling and sig:pre-inv; ignore foo:bar", func(s string) {
			got = append(got, s)
		})
		if strings.Join(got, ",") != "sig:hidden_coupling,sig:pre-inv" {
			t.Fatalf("ExtractSignalTokens = %v", got)
		}
	})

	t.Run("ParseFieldModelsAndAttemptJSON", func(t *testing.T) {
		t.Parallel()
		legacy, err := ParseFieldModels([]byte(`["model-a", " ", "model-b"]`))
		if err != nil || len(legacy) != 2 || legacy[0].Model != "model-a" {
			t.Fatalf("ParseFieldModels legacy = (%+v, %v)", legacy, err)
		}
		if _, err := ParseFieldModels([]byte(`{invalid`)); err == nil {
			t.Fatal("expected error for invalid field_models JSON")
		}
		var att Attempt
		raw := `{"id":1,"problem_id":"SIM-P001","source_kind":"operator_commit","what":"w","eval_verdict":"none","field_status":"n/a","field_models":["m1"],"provenance":"derived","created_at":"2026-11-22T00:00:00Z","updated_at":"2026-11-22T00:00:00Z"}`
		if err := json.Unmarshal([]byte(raw), &att); err != nil || len(att.FieldModels) != 1 || att.FieldModels[0].Model != "m1" {
			t.Fatalf("Attempt.UnmarshalJSON = (%+v, %v)", att.FieldModels, err)
		}
	})
}

func TestFilterExportSinceAndMergeGuards(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(24 * time.Hour)
	t2 := t0.Add(48 * time.Hour)

	probs := []Problem{
		{ID: "SIM-P001", OpenedAt: t0.Format(time.RFC3339), UpdatedAt: t0.Format(time.RFC3339)},
		{ID: "SIM-P002", OpenedAt: t0.Format(time.RFC3339), UpdatedAt: t0.Format(time.RFC3339)},
		{ID: "SIM-P003", OpenedAt: t0.Format(time.RFC3339), UpdatedAt: t0.Format(time.RFC3339)},
		{ID: "SIM-P004", OpenedAt: t0.Format(time.RFC3339), UpdatedAt: t0.Format(time.RFC3339)},
	}
	atts := []Attempt{
		{ID: 1, ProblemID: "SIM-P001", CreatedAt: t2.Format(time.RFC3339), UpdatedAt: t2.Format(time.RFC3339)},
		{ID: 2, ProblemID: "SIM-P004", CreatedAt: t0.Format(time.RFC3339), UpdatedAt: t0.Format(time.RFC3339)},
	}
	aliases := []Alias{
		{OldID: "SIM-P001", TargetID: "SIM-P002", MergedAt: t0.Format(time.RFC3339)},
		{OldID: "SIM-P002", TargetID: "SIM-P003", MergedAt: t0.Format(time.RFC3339)},
	}
	got := simFilterExportSince(probs, atts, aliases, t1)
	if len(got.Attempts) != 1 || got.Attempts[0].ID != 1 {
		t.Fatalf("filtered attempts = %+v, want only ID 1", got.Attempts)
	}
	if len(got.Aliases) != 2 || len(got.Problems) != 3 {
		t.Fatalf("alias closure failed: probs=%d aliases=%d", len(got.Problems), len(got.Aliases))
	}

	// Must-fail: self-alias refused by validateStateExport.
	var refuseHit bool
	r := runner{d: StoreDeps{
		Refuse: func(f string, a ...any) error { refuseHit = true; return errors.New("refused") },
	}}
	_, err := r.validateStateExport(StateExport{
		Aliases: []Alias{{OldID: "SIM-P001", TargetID: "SIM-P001", MergedAt: t1.Format(time.RFC3339)}},
	})
	if err == nil || !refuseHit {
		t.Fatalf("validateStateExport self-alias = (%v, refuseHit=%v), want refusal", err, refuseHit)
	}

	// Must-fail: cycle in decideAliasMerge refused.
	refuseHit = false
	stats := ImportStats{}
	_, _, err = r.decideAliasMerge(
		Alias{OldID: "SIM-P002", TargetID: "SIM-P001"},
		map[string]string{"SIM-P001": "SIM-P002"},
		map[string]Problem{},
		&stats,
	)
	if err == nil || !refuseHit {
		t.Fatalf("decideAliasMerge cycle = (%v, refuseHit=%v), want refusal", err, refuseHit)
	}
}

func TestStoreDepsGuards(t *testing.T) {
	t.Parallel()
	var usageHit, refuseHit bool
	deps := StoreDeps{
		OpenReadOnly: func(string) (Querier, func() error, error) { return nil, nil, nil },
		Usage:        func(string, ...any) error { usageHit = true; return errors.New("usage") },
		Refuse:       func(string, ...any) error { refuseHit = true; return errors.New("refuse") },
	}
	if _, err := GetProblem(deps, "/x", "bad-id"); err == nil || !usageHit {
		t.Fatalf("GetProblem bad id = (%v, usageHit=%v)", err, usageHit)
	}
	if _, err := GetProblem(deps, "/x", "SIM-P001"); err == nil || !refuseHit {
		t.Fatalf("GetProblem missing store = (%v, refuseHit=%v)", err, refuseHit)
	}
	if sl, err := RetrieveSlice(deps, "/x", Query{}); err != nil || sl.Text != "" {
		t.Fatalf("RetrieveSlice missing store = (%+v, %v)", sl, err)
	}
	if probs, err := ListProblems(deps, "/x", ListFilter{}); err != nil || len(probs) != 0 {
		t.Fatalf("ListProblems missing store = (%+v, %v)", probs, err)
	}
	refuseHit = false
	if _, err := ImportState(deps, "   ", StateExport{}, StateImportOpts{}); err == nil || !refuseHit {
		t.Fatalf("ImportState empty home = (%v, refuseHit=%v)", err, refuseHit)
	}
}

func TestSIMDiffJaccard(t *testing.T) {
	t.Parallel()

	diffA := strings.Join([]string{
		"diff --git a/skills/foo/SKILL.md b/skills/foo/SKILL.md",
		"--- a/skills/foo/SKILL.md",
		"+++ b/skills/foo/SKILL.md",
		"@@ -1,4 +1,5 @@",
		" context line",
		"-  old guidance  ",
		"+  always use read_file",
		"+   ",
		"+  always use read_file",
		"----",
	}, "\n")
	sigA := NormalizeDiffSignature(diffA)
	wantA := strings.Join([]string{"----", "+always use read_file", "-old guidance"}, "\n")
	if sigA != wantA {
		t.Fatalf("NormalizeDiffSignature =\n%q\nwant\n%q", sigA, wantA)
	}
	if got := DiffJaccard(sigA, sigA); got != 1.0 {
		t.Fatalf("DiffJaccard identical = %v, want 1.0", got)
	}
	if got := DiffJaccard("", sigA); got != 0.0 {
		t.Fatalf("DiffJaccard empty left = %v, want 0.0", got)
	}
	if got := DiffJaccard(sigA, ""); got != 0.0 {
		t.Fatalf("DiffJaccard empty right = %v, want 0.0", got)
	}

	diffB := "--- a/skills/foo/SKILL.md\r\n+++ b/skills/foo/SKILL.md\r\n@@ -1 +1 @@\r\n+always use read_file\r\n+extra line\r\n"
	sigB := NormalizeDiffSignature(diffB)
	// |A| = 3 ({+always use read_file, ----, -old guidance}), |B| = 2 ({+always use read_file, +extra line})
	// |A∩B| = 1, |A∪B| = 4 -> 0.25
	if got := DiffJaccard(sigA, sigB); got != 0.25 {
		t.Fatalf("DiffJaccard partial = %v, want 0.25 (sigA=%q sigB=%q)", got, sigA, sigB)
	}

	// Byte cap at MaxDiffSigBytes preserves complete UTF-8 and lines.
	var big strings.Builder
	for i := 0; i < 200; i++ {
		big.WriteString("+line-" + strings.Repeat("x", 40) + "-" + string(rune('a'+i%26)) + string(rune('A'+i/26)) + "\n")
	}
	if capped := NormalizeDiffSignature(big.String()); len(capped) > MaxDiffSigBytes || len(capped) == 0 {
		t.Fatalf("NormalizeDiffSignature cap len = %d, want (0, %d]", len(capped), MaxDiffSigBytes)
	}

	// InferAttribution precedence rules.
	if got := InferAttribution([]string{"a.md", "b.md"}, "kept", 2, 0, 1); got != "no_observed_effect" {
		t.Fatalf("InferAttribution(checked=2, loaded=0) = %q, want no_observed_effect", got)
	}
	if got := InferAttribution([]string{"a.md", "b.md"}, "kept", 1, 1, 1); got != "confounded" {
		t.Fatalf("InferAttribution(2 files) = %q, want confounded", got)
	}
	if got := InferAttribution([]string{"a.md"}, "kept", 0, 0, 0); got != "confounded" {
		t.Fatalf("InferAttribution(kept tie unchecked) = %q, want confounded", got)
	}
	if got := InferAttribution([]string{"a.md"}, "kept", 1, 1, 0); got != "isolated" {
		t.Fatalf("InferAttribution(kept tie loaded) = %q, want isolated", got)
	}
	if got := InferAttribution([]string{"a.md"}, "kept", 0, 0, 1); got != "isolated" {
		t.Fatalf("InferAttribution(single file delta>0) = %q, want isolated", got)
	}
}

func TestSIMAttributionEnum(t *testing.T) {
	t.Parallel()
	var usageHit, refuseHit bool
	r := runner{d: StoreDeps{
		Usage:  func(string, ...any) error { usageHit = true; return errors.New("usage") },
		Refuse: func(string, ...any) error { refuseHit = true; return errors.New("refuse") },
	}}
	for _, valid := range []string{"", "isolated", "confounded", "no_observed_effect", "duplicate_diff"} {
		in := RecordInput{RootCause: "valid rc", What: "valid what", Cue: "short cue", Attribution: valid, DiffSig: "+line1\n-line2"}
		p, err := r.prepareRecordInput(in)
		if err != nil {
			t.Fatalf("prepareRecordInput(%q) unexpected err: %v", valid, err)
		}
		if p.Attribution != valid {
			t.Fatalf("prepared Attribution = %q, want %q", p.Attribution, valid)
		}
	}

	badRecords := []struct {
		name string
		in   RecordInput
	}{
		{"unknown attribution", RecordInput{RootCause: "rc", What: "w", Attribution: "guessed"}},
		{"cue too long", RecordInput{RootCause: "rc", What: "w", Cue: strings.Repeat("c", MaxCueBytes+1)}},
		{"cue multiline", RecordInput{RootCause: "rc", What: "w", Cue: "line1\nline2"}},
		{"cue control", RecordInput{RootCause: "rc", What: "w", Cue: "bad\x1b[31m"}},
		{"diff_sig too long", RecordInput{RootCause: "rc", What: "w", DiffSig: strings.Repeat("d", MaxDiffSigBytes+1)}},
		{"diff_sig control esc", RecordInput{RootCause: "rc", What: "w", DiffSig: "+ok\n+\x1b[31mbad"}},
		{"diff_sig invalid utf8", RecordInput{RootCause: "rc", What: "w", DiffSig: "+ok\xff"}},
	}
	for _, tc := range badRecords {
		usageHit = false
		if _, err := r.prepareRecordInput(tc.in); err == nil || !usageHit {
			t.Errorf("%s: prepareRecordInput = (%v, usageHit=%v), want usage error", tc.name, err, usageHit)
		}
	}

	// Must-fail in import validation as well, and v5 backward-compat empty attribution allowed.
	ts := "2026-12-14T00:00:00Z"
	if _, err := r.validateImportAttempt(Attempt{
		ProblemID: "SIM-P001", SourceKind: "auto_harness_edit", What: "w",
		EvalVerdict: "kept", FieldStatus: "n/a", Provenance: "derived",
		CreatedAt: ts, UpdatedAt: ts,
	}); err != nil {
		t.Fatalf("v5-shape import attempt rejected: %v", err)
	}
	for _, badAtt := range []Attempt{
		{ProblemID: "SIM-P001", What: "w", Attribution: "bogus", CreatedAt: ts, UpdatedAt: ts},
		{ProblemID: "SIM-P001", What: "w", Cue: strings.Repeat("x", MaxCueBytes+1), CreatedAt: ts, UpdatedAt: ts},
		{ProblemID: "SIM-P001", What: "w", DiffSig: "+bad\x01line", CreatedAt: ts, UpdatedAt: ts},
	} {
		refuseHit = false
		if _, err := r.validateImportAttempt(badAtt); err == nil || !refuseHit {
			t.Errorf("validateImportAttempt(%+v) = (%v, refuseHit=%v), want refusal", badAtt, err, refuseHit)
		}
	}
}

func TestSIMStatusSummary(t *testing.T) {
	t.Parallel()
	deps := StoreDeps{OpenReadOnly: func(string) (Querier, func() error, error) { return nil, nil, nil }}
	empty, err := GetStatus(deps, "/missing")
	if err != nil || empty != (StatusSummary{}) {
		t.Fatalf("GetStatus missing store = (%+v, %v), want zero nil", empty, err)
	}
	wantErr := errors.New("boom")
	errDeps := StoreDeps{OpenReadOnly: func(string) (Querier, func() error, error) { return nil, nil, wantErr }}
	if _, err := GetStatus(errDeps, "/err"); !errors.Is(err, wantErr) {
		t.Fatalf("GetStatus error = %v, want boom", err)
	}

	var s StatusSummary
	for _, st := range []string{"active", "active", "resolved", "merged", "obsolete"} {
		simAccumulateProblemStatus(&s, st)
	}
	for _, row := range []struct{ verdict, field, attr string }{
		{"kept", "n/a", "isolated"},
		{"kept", "reverted", "confounded"},
		{"not_kept", "n/a", "no_observed_effect"},
		{"not_kept", "n/a", "duplicate_diff"},
		{"skipped", "n/a", ""},
	} {
		simAccumulateAttemptStatus(&s, row.verdict, row.field, row.attr)
	}
	want := StatusSummary{
		ActiveProblems:   2,
		ResolvedProblems: 1,
		TotalAttempts:    5,
		KeptAttempts:     2,
		NotKeptAttempts:  2,
		RevertedAttempts: 1,
		IsolatedCount:    1,
		ConfoundedCount:  1,
		NoEffectCount:    1,
		DupShortCircuits: 1,
	}
	if s != want {
		t.Fatalf("StatusSummary = %+v, want %+v", s, want)
	}
	if line := simFormatAttemptLine(Attempt{
		CreatedAt: "2026-12-14T00:00:00Z", SourceKind: "auto_harness_edit",
		EvalVerdict: "kept", FieldStatus: "n/a", Attribution: "isolated",
		Cue: "when skill lacks read check", What: "Added check",
	}); !strings.Contains(line, "attr=isolated") || !strings.Contains(line, "cue=when skill lacks read check") {
		t.Fatalf("simFormatAttemptLine missing attr/cue: %q", line)
	}
}

func TestSIMNormalizeDiffHeaderAndPairing(t *testing.T) {
	t.Parallel()

	// Must-pass: full git diff preserves '-- comment', '++ item', bare '--'/'++',
	// and in-hunk '--- a/' across multiple files while skipping real file headers.
	fullDiff := strings.Join([]string{
		"diff --git a/skills/alpha/SKILL.md b/skills/alpha/SKILL.md",
		"index 1111111..2222222 100644",
		"--- a/skills/alpha/SKILL.md",
		"+++ b/skills/alpha/SKILL.md",
		"@@ -1,4 +1,5 @@",
		"--- comment",
		"+++ item",
		"--- a/inside/hunk.md",
		"+++ b/inside/hunk.md",
		"---",
		"+++",
		"diff --git a/skills/beta/SKILL.md b/skills/beta/SKILL.md",
		"new file mode 100644",
		"--- /dev/null",
		"+++ b/skills/beta/SKILL.md",
		"@@ -0,0 +1,2 @@",
		"--- second comment",
		"+++ second item",
		`diff --git "a/with space.md" "b/with space.md"`,
		`--- "a/with space.md"`,
		`+++ "b/with space.md"`,
		"@@ -1 +1 @@",
		"-rule 01: old",
		"+rule 01: new",
	}, "\n")
	gotFull := NormalizeDiffSignature(fullDiff)
	wantFull := strings.Join([]string{
		"+++",
		"+++ b/inside/hunk.md",
		"+++ item",
		"+++ second item",
		"---",
		"--- a/inside/hunk.md",
		"--- comment",
		"--- second comment",
		"+rule 01: new",
		"-rule 01: old",
	}, "\n")
	if gotFull != wantFull {
		t.Fatalf("NormalizeDiffSignature(fullDiff) =\n%q\nwant\n%q", gotFull, wantFull)
	}

	// Must-pass: synthetic diff lacking @@ headers preserves '-- comment' / '++ item'
	// while still dropping explicit git diff headers.
	synthDiff := strings.Join([]string{
		"--- a/skills/alpha/SKILL.md",
		"+++ b/skills/alpha/SKILL.md",
		"--- /dev/null",
		"+++ /dev/null",
		"--- comment",
		"+++ item",
	}, "\n")
	gotSynth := NormalizeDiffSignature(synthDiff)
	wantSynth := "+++ item\n--- comment"
	if gotSynth != wantSynth {
		t.Fatalf("NormalizeDiffSignature(synthDiff) =\n%q\nwant\n%q", gotSynth, wantSynth)
	}

	// Must-fail: pure unified diff headers without hunk content normalize to empty.
	headersOnly := strings.Join([]string{
		"diff --git a/skills/alpha/SKILL.md b/skills/alpha/SKILL.md",
		"--- a/skills/alpha/SKILL.md",
		"+++ b/skills/alpha/SKILL.md",
		"@@ -1,1 +1,1 @@",
		" context",
	}, "\n")
	if got := NormalizeDiffSignature(headersOnly); got != "" {
		t.Fatalf("NormalizeDiffSignature(headersOnly) = %q, want empty", got)
	}

	// Must-fail: quoted path as the FIRST (or only) file drops file headers cleanly.
	quotedFirst := strings.Join([]string{
		`diff --git "a/skills/my skill/SKILL.md" "b/skills/my skill/SKILL.md"`,
		`--- "a/skills/my skill/SKILL.md"`,
		`+++ "b/skills/my skill/SKILL.md"`,
		"@@ -1 +1 @@",
		"-old",
		"+new",
	}, "\n")
	if got := NormalizeDiffSignature(quotedFirst); got != "+new\n-old" {
		t.Fatalf("NormalizeDiffSignature(quotedFirst) = %q, want %q", got, "+new\n-old")
	}
	quotedSynth := strings.Join([]string{
		`--- "a/skills/my skill/SKILL.md"`,
		`+++ "b/skills/my skill/SKILL.md"`,
		"--- comment",
		"+++ item",
	}, "\n")
	if got := NormalizeDiffSignature(quotedSynth); got != "+++ item\n--- comment" {
		t.Fatalf("NormalizeDiffSignature(quotedSynth) = %q, want %q", got, "+++ item\n--- comment")
	}

	// Paired +/- sorting by (line[1:], line[0]) keeps paired removals and additions
	// together under the 4 KiB cap instead of dropping all '-' lines after '+' lines.
	var paired strings.Builder
	for i := 0; i < 80; i++ {
		body := strings.Repeat("p", 35) + string(rune('A'+i/26)) + string(rune('a'+i%26))
		paired.WriteString("-z_" + body + "\n")
		paired.WriteString("+z_" + body + "\n")
	}
	capped := NormalizeDiffSignature(paired.String())
	if len(capped) > MaxDiffSigBytes || len(capped) == 0 {
		t.Fatalf("capped paired sig len = %d, want (0, %d]", len(capped), MaxDiffSigBytes)
	}
	lines := strings.Split(capped, "\n")
	if len(lines) < 4 || lines[0][0] != '+' || lines[1][0] != '-' || lines[0][1:] != lines[1][1:] {
		t.Fatalf("expected paired + and - lines adjacent at start, got first lines: %v", lines[:min(4, len(lines))])
	}
}
