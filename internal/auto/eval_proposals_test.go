package auto

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
)

func TestProposalHeaderTarget(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		line string
		want string
	}{
		{"target harness at start", "Target: harness", "harness"},
		{"target project at start", "Target: project", "project"},
		{"scope harness at start", "scope: harness", "harness"},
		{"scope project at start", "Scope: project", "project"},
		{"project overrides harness on same line", "Target: harness Scope: project", "project"},
		{"repeated target project overrides harness", "target: harness target: project", "project"},
		{"mid-line target harness", "Meta: x target: harness", "harness"},
		{"mid-line without space ignored", "xtarget: harness", ""},
		{"empty value", "Target:   ", ""},
		{"unknown value", "Target: global", ""},
		{"unrelated header", "Class: harness-edit", ""},
	}
	for _, tc := range cases {
		if got := proposalHeaderTarget(tc.line); got != tc.want {
			t.Errorf("%s: proposalHeaderTarget(%q) = %q, want %q", tc.name, tc.line, got, tc.want)
		}
	}
}

func TestHasProposalEvidence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"evidence header", "Target: harness\nEvidence: repeated failure in 3 runs\n", true},
		{"empty evidence header", "Target: harness\nEvidence:   \n", false},
		{"valid signal_id", "signal_id: sig:global:search_grep_low\n", true},
		{"invalid signal_id", "signal_id: not-a-signal\n", false},
		{"sessions ge 2", "sessions: 2,\n", true},
		{"sessions eq 1", "sessions: 1\n", false},
		{"record reference BUG", "See BUG-123 for details.\n", true},
		{"PROPOSAL self reference does not count", "See PROPOSAL-2026-11-28-001 for details.\n", false},
		{"indented evidence ignored", "  Evidence: quoted\n\tBUG-123\n  sessions: 5\n", false},
		{"CRLF normalized", "Target: harness\r\nSessions: 3;\r\n", true},
		{"no evidence", "Target: harness\nJust a suggestion.\n", false},
	}
	for _, tc := range cases {
		if got := hasProposalEvidence(tc.body); got != tc.want {
			t.Errorf("%s: hasProposalEvidence = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestScoreProposalImpact(t *testing.T) {
	t.Parallel()
	rec := brain.Record{
		ID:      "PROPOSAL-2026-11-28-001",
		Updated: "2026-11-28T10:00:00Z",
		Body: strings.Join([]string{
			"Sessions: 2,",
			"Sessions: 5;",
			"  Sessions: 99",
			"signal_id: sig:global:a",
			"signal: sig:global:b",
			"Refs BUG-101, ADR-042, BUG-101, PROPOSAL-2026-11-28-001",
			"  BUG-999",
		}, "\r\n"),
	}
	got := scoreProposalImpact(rec, 3)
	if got.sessions != 5 {
		t.Errorf("sessions = %d, want 5", got.sessions)
	}
	// 2 unique non-PROPOSAL record refs (BUG-101, ADR-042) + 2 signal lines = 4.
	if got.signals != 4 {
		t.Errorf("signals = %d, want 4", got.signals)
	}
	if got.targets != 3 {
		t.Errorf("targets = %d, want 3", got.targets)
	}
	wantWhen := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	if !got.when.Equal(wantWhen) {
		t.Errorf("when = %v, want %v", got.when, wantWhen)
	}
}

func TestInstallPendingBannerCases(t *testing.T) {
	t.Parallel()
	t.Run("not pending", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if got := installPendingBanner(Options{Home: home}, State{}); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
	t.Run("pending without sha", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		got := installPendingBanner(Options{Home: home}, State{InstallPending: true})
		if !strings.Contains(got, "skills/ updated;") || !strings.Contains(got, "fyr install") {
			t.Fatalf("got %q, want generic pending banner", got)
		}
	})
	t.Run("pending with sha cleared when installed matches prefix", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		stPath := filepath.Join(home, harness.StateDir, "state.json")
		if err := os.MkdirAll(filepath.Dir(stPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := harness.SaveState(home, harness.State{Commit: "abcdef1234567890"}); err != nil {
			t.Fatal(err)
		}
		if got := installPendingBanner(Options{Home: home}, State{InstallPending: true, InstallPendingSHA: "abcdef1"}); got != "" {
			t.Fatalf("matching installed prefix returned %q, want empty", got)
		}
		got := installPendingBanner(Options{Home: home}, State{InstallPending: true, InstallPendingSHA: "9999999"})
		if !strings.Contains(got, "updated at 9999999") {
			t.Fatalf("mismatched sha returned %q, want updated at 9999999", got)
		}
	})
}

func TestMissingProposalTargets(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTree(t, root, "context/AGENTS.md", "# AGENTS\n")
	writeTree(t, root, "skills/alpha/SKILL.md", "---\nname: alpha\ndescription: alpha\n---\n")
	writeTree(t, root, "workflows/live_gate.py", "# live\n")

	cases := []struct {
		name        string
		harnessRoot string
		rec         brain.Record
		wantMissing []string
	}{
		{
			name:        "retired skill expires even when harnessRoot is empty",
			harnessRoot: "",
			rec: brain.Record{
				Title: "Auto, harness — tighten preflight",
				Body:  "Target: harness\n\nUpdate `skills/fyr-preflight/SKILL.md` and `skills/alpha/SKILL.md`.",
			},
			wantMissing: []string{"skills/fyr-preflight"},
		},
		{
			name:        "retired workflow preflight_gate.py expires with empty harnessRoot",
			harnessRoot: "",
			rec: brain.Record{
				Title: "Dream, harness — tweak workflows/preflight_gate.py",
				Body:  "Target: harness\nFile: workflows/preflight_gate.py\n\nFix gate.",
			},
			wantMissing: []string{"workflows/preflight_gate.py"},
		},
		{
			name:        "retired feedback-log and harness-audit expire with empty harnessRoot",
			harnessRoot: "",
			rec: brain.Record{
				Title: "Dream, harness — old skills",
				Body:  "Target: harness\n\nCheck skills/fyr-feedback-log and skills/fyr-harness-audit.",
			},
			wantMissing: []string{"skills/fyr-feedback-log", "skills/fyr-harness-audit"},
		},
		{
			name:        "missing File skill expires even when prose cites live skill",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Dream, harness — update deleted skill",
				Body:  "Dream of ~/repo, 2026-11-30.\n\nTarget: harness   Kind: skill   File: skills/gone-skill/SKILL.md\n\n    Unlike skills/alpha/SKILL.md, this needs updates.",
			},
			wantMissing: []string{"skills/gone-skill"},
		},
		{
			name:        "missing File workflow expires even when prose cites live skill",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — workflow cleanup",
				Body:  "Target: harness\nFile: workflows/deleted_gate.py\n\nCompare with skills/alpha/SKILL.md.",
			},
			wantMissing: []string{"workflows/deleted_gate.py"},
		},
		{
			name:        "live File target preserved even when prose cites missing skill",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Dream, harness — keep live file",
				Body:  "Target: harness   Kind: skill   File: skills/alpha/SKILL.md\n\n    Replaced skills/old-missing/SKILL.md.",
			},
			wantMissing: nil,
		},
		{
			name:        "prose-only skills kept when at least one skill is live",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — migrate skills/gone-a to skills/alpha",
				Body:  "Target: harness\n\nMove rules from skills/gone-a/SKILL.md to skills/alpha/SKILL.md.",
			},
			wantMissing: nil,
		},
		{
			name:        "prose-only skills expire when all mentioned skills are absent",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — cleanup",
				Body:  "Target: harness\n\nUpdate skills/gone-a/SKILL.md and skills/gone-b/SKILL.md.",
			},
			wantMissing: []string{"skills/gone-a", "skills/gone-b"},
		},
		{
			name:        "prose-only workflows kept when one workflow is live",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — compare workflows",
				Body:  "Target: harness\n\nCompare workflows/gone_gate.py and workflows/live_gate.py.",
			},
			wantMissing: nil,
		},
		{
			name:        "prose-only workflow expires when absent even if unrelated skill is live",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — fix workflow",
				Body:  "Target: harness\n\nUpdate workflows/gone_gate.py for skills/alpha/SKILL.md.",
			},
			wantMissing: []string{"workflows/gone_gate.py"},
		},
		{
			name:        "traversal paths outside harnessRoot are ignored",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — traversal test",
				Body:  "Target: harness\nFile: skills/../../etc/passwd, workflows/../escape.py\n\nIgnore skills/../escape and workflows/../bad.py.",
			},
			wantMissing: nil,
		},
		{
			name:        "skill-creation proposals preserved from missing-target expiry",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Dream, harness — draft skills for proj",
				Body:  "Target: harness\nFile: skills/brand-new/SKILL.md\n\nDraft skill.",
			},
			wantMissing: nil,
		},
		{
			name:        "missing skill / missing-skill / auto-distilled preserved",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — auto-distilled-newskill",
				Body:  "Target: harness\nmissing-skill: newskill\nFile: skills/auto-distilled-newskill/SKILL.md\n\nMissing skill draft.",
			},
			wantMissing: nil,
		},
		{
			name:        "skill-creation proposal STILL expires if citing retired target",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Dream, harness — draft skills for proj",
				Body:  "Target: harness\n\nExtends skills/fyr-preflight/SKILL.md.",
			},
			wantMissing: []string{"skills/fyr-preflight"},
		},
		{
			name:        "live explicit File workflow preserved even when prose quotes retired workflow",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — keep live_gate",
				Body:  "Target: harness\nFile: workflows/live_gate.py\n\n    Do not quote remove workflows/preflight_gate.py or skills/fyr-preflight/SKILL.md.",
			},
			wantMissing: nil,
		},
		{
			name:        "live explicit File workflow preserved with empty harnessRoot despite retired prose",
			harnessRoot: "",
			rec: brain.Record{
				Title: "Auto, harness — keep live_gate without checkout",
				Body:  "Target: harness\nFile: workflows/live_gate.py\n\n    Migration note: remove workflows/preflight_gate.py.",
			},
			wantMissing: nil,
		},
		{
			name:        "explicit non-skill File header suppresses prose retired target matching",
			harnessRoot: root,
			rec: brain.Record{
				Title: "Auto, harness — update rules/git.md",
				Body:  "Target: harness\nFile: rules/git.md\n\n    Mentions workflows/preflight_gate.py in historical note.",
			},
			wantMissing: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := missingProposalTargets(tc.harnessRoot, tc.rec)
			if strings.Join(got, ",") != strings.Join(tc.wantMissing, ",") {
				t.Errorf("missingProposalTargets = %v, want %v", got, tc.wantMissing)
			}
		})
	}
}

func TestProposalFileHeaderValueUTF8Safe(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		line string
		want string
	}{
		{
			name: "utf8 expanding U+023A runes before file header do not panic",
			line: "Target: harness " + strings.Repeat("\u023a", 10) + " file: skills/foo",
			want: "skills/foo",
		},
		{
			name: "utf8 expanding U+023E runes before tab file header preserve case",
			line: "Scope: project " + strings.Repeat("\u023e", 8) + "\tFile: workflows/MyGate.py",
			want: "workflows/MyGate.py",
		},
		{
			name: "direct file header preserves case",
			line: "File: skills/Bar/SKILL.md",
			want: "skills/Bar/SKILL.md",
		},
		{
			name: "non target/scope prefix ignored",
			line: "Note: " + strings.Repeat("\u023a", 5) + " file: skills/foo",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := proposalFileHeaderValue(tc.line); got != tc.want {
				t.Errorf("proposalFileHeaderValue(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestProposalHeaderLinesConsolidatedDreamSurvivor(t *testing.T) {
	t.Parallel()
	orig := brain.Record{
		ID:    "PROPOSAL-2026-11-30-001",
		Title: "Dream, harness — tighten golang skill",
		Body: "Dream of ~/repo, 2026-11-30.\n" +
			"Left out: trivial noise\n\n" +
			"Target: harness   Kind: skill   File: skills/golang/SKILL.md\n" +
			"ActionScope: auto_skill\n" +
			"Signal: sig:global:search_grep_low\n\n" +
			"    Original dream insight.\n",
	}
	consolidatedBody := formatConsolidatedSurvivorBody(orig, "", 3, time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), []string{"PROPOSAL-2026-11-30-002"})
	headers := proposalHeaderLines(consolidatedBody)
	joined := strings.Join(headers, "\n")
	for _, want := range []string{
		"Occurrences: 3",
		"Target: harness   Kind: skill   File: skills/golang/SKILL.md",
		"ActionScope: auto_skill",
		"Signal: sig:global:search_grep_low",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("proposalHeaderLines missing %q in:\n%s\nconsolidated:\n%s", want, joined, consolidatedBody)
		}
	}
	rec := brain.Record{Title: orig.Title, Body: consolidatedBody}
	if gotKey := proposalDedupeKey(rec); gotKey != "file|harness|auto_skill|skills/golang/skill.md" {
		t.Errorf("proposalDedupeKey(consolidated Dream) = %q, want file|harness|auto_skill|skills/golang/skill.md", gotKey)
	}
	if got := proposalHeaderTarget("RecommendedAction: target: harness scope: harness"); got != "" {
		t.Errorf("proposalHeaderTarget(RecommendedAction) = %q, want empty", got)
	}
}

func TestMissingProposalTargetsSymlinkAndPermissionSafety(t *testing.T) {
	t.Parallel()

	t.Run("rejects symlinked targets and non-regular files", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		outside := t.TempDir()
		writeTree(t, outside, "SKILL.md", "---\nname: out\n---\n")
		writeTree(t, outside, "gate.py", "# out\n")
		writeTree(t, root, "skills/real-dir/.keep", "")
		writeTree(t, root, "workflows/dir_gate.py/.keep", "")
		if err := os.MkdirAll(filepath.Join(root, "skills", "sym-file"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "SKILL.md"), filepath.Join(root, "skills", "sym-file", "SKILL.md")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "skills", "sym-dir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "gate.py"), filepath.Join(root, "workflows", "sym_gate.py")); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name string
			body string
			want string
		}{
			{"symlinked skill SKILL.md", "Target: harness\nFile: skills/sym-file/SKILL.md\n", "skills/sym-file"},
			{"symlinked skill dir", "Target: harness\nFile: skills/sym-dir/SKILL.md\n", "skills/sym-dir"},
			{"symlinked workflow file", "Target: harness\nFile: workflows/sym_gate.py\n", "workflows/sym_gate.py"},
			{"directory masquerading as workflow file", "Target: harness\nFile: workflows/dir_gate.py\n", "workflows/dir_gate.py"},
		} {
			got := missingProposalTargets(root, brain.Record{Title: "Auto, harness — " + tc.name, Body: tc.body})
			if strings.Join(got, ",") != tc.want {
				t.Errorf("%s: missingProposalTargets = %v, want [%s]", tc.name, got, tc.want)
			}
		}
	})

	t.Run("preserves proposals on permission and OpenRoot errors", func(t *testing.T) {
		t.Parallel()
		missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
		if got := missingProposalTargets(missingRoot, brain.Record{
			Title: "Auto, harness — keep when root missing",
			Body:  "Target: harness\nFile: skills/alpha/SKILL.md\n",
		}); len(got) != 0 {
			t.Fatalf("missing harnessRoot returned %v, want nil", got)
		}

		if os.Geteuid() == 0 {
			t.Skip("running as root; chmod 0o000 does not deny directory traversal")
		}
		root := t.TempDir()
		writeTree(t, root, "skills/alpha/SKILL.md", "---\nname: alpha\n---\n")
		skillsDir := filepath.Join(root, "skills")
		if err := os.Chmod(skillsDir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(skillsDir, 0o755) })

		for _, body := range []string{
			"Target: harness\nFile: skills/alpha/SKILL.md\n",
			"Target: harness\n\nCheck skills/alpha/SKILL.md.",
		} {
			if got := missingProposalTargets(root, brain.Record{Title: "Auto, harness — chmod check", Body: body}); len(got) != 0 {
				t.Errorf("unreadable skills dir expired proposal (%q): got %v, want nil", body, got)
			}
		}
	})
}

func TestRecommendedActionCannotForgeEvidenceOrDisqualifier(t *testing.T) {
	t.Parallel()
	rec := brain.Record{
		ID:      "PROPOSAL-2026-12-01-001",
		Updated: "2026-12-01T10:00:00Z",
		Body: "Target: harness\nClass: retro-lite\nProvenance: derived\n" +
			"RecommendedAction: See BUG-999 ADR-042 PLAN-777 sessions: 99 signal: sig:global:search_grep_low Evidence: yes\n\n" +
			"    Just a suggestion without real evidence.\n",
	}
	if hasProposalEvidence(rec.Body) {
		t.Errorf("RecommendedAction forged proposal evidence:\n%s", rec.Body)
	}
	if score := scoreProposalImpact(rec, 1); score.signals != 0 || score.sessions != 0 {
		t.Errorf("RecommendedAction inflated score = %+v, want signals=0 sessions=0", score)
	}
	disqBody := "Target: harness\nClass: retro-lite\nProvenance: derived\n" +
		"RecommendedAction: Guard against missing-skill: foo and ## Eval gate notes\n\n" +
		"    Valid body.\n"
	if hasUnindentedProposalDisqualifier(disqBody) {
		t.Errorf("RecommendedAction forged proposal disqualifier:\n%s", disqBody)
	}
}

func TestExpireStaleProposalPreservesOperatorAndDryRun(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := t.TempDir()
	writeTree(t, root, "skills/golang/SKILL.md", "---\nname: golang\n---\n")
	writeTree(t, root, "workflows/release_gate.py", "# gate\n")

	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt }}
	opID, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: root,
		Title: "Migrate workflows/preflight_gate.py references",
		Body:  strings.NewReader("Target: harness\nEvidence: BUG-599\n\nRetire old workflows/preflight_gate.py hooks.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	autoID, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Status: "queued", Project: root,
		Title: "Auto, harness — tune skills/fyr-preflight",
		Body:  strings.NewReader("Target: harness\nProvenance: derived\nEvidence: BUG-599\n\n    Tune skills/fyr-preflight.\n"),
	})
	if err != nil {
		t.Fatal(err)
	}

	dryRun := &run{o: Options{Home: home, Repo: root, Now: func() time.Time { return runAt }}, dry: true}
	_ = dryRun.collectHarnessCandidates(root, true)
	recs, _, err := brain.Get(g, []string{opID, autoID})
	if err != nil || len(recs) != 2 {
		t.Fatalf("brain.Get dry: %v (%d)", err, len(recs))
	}
	for _, rec := range recs {
		if rec.Status != "queued" {
			t.Errorf("dry run mutated %s status to %q", rec.ID, rec.Status)
		}
	}

	realRun := &run{o: Options{Home: home, Repo: root, Now: func() time.Time { return runAt }}}
	_ = realRun.triggerHarnessEdit(root)
	recs, _, err = brain.Get(g, []string{opID, autoID})
	if err != nil || len(recs) != 2 {
		t.Fatalf("brain.Get real: %v (%d)", err, len(recs))
	}
	for _, rec := range recs {
		if rec.ID == opID && rec.Status != "queued" {
			t.Errorf("operator proposal %s auto-rejected by triggerHarnessEdit: status=%q", opID, rec.Status)
		}
		if rec.ID == autoID && rec.Status != "rejected" {
			t.Errorf("derived retired proposal %s not rejected by triggerHarnessEdit: status=%q", autoID, rec.Status)
		}
	}

	// ReportDate before Dream of ... stays in consolidated header block.
	bodyWithReportDate := "Occurrences: 2\nReportDate: 2026-12-01\n\nDream of ~/repo, 2026-12-01.\n\nTarget: harness   File: skills/golang/SKILL.md\n\n    Detail.\n"
	headers := strings.Join(proposalHeaderLines(bodyWithReportDate), "\n")
	if !strings.Contains(headers, "Target: harness   File: skills/golang/SKILL.md") {
		t.Errorf("proposalHeaderLines with ReportDate dropped Target/File:\n%s", headers)
	}
}
