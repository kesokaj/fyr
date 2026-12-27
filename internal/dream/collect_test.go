package dream

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
)

func collect(home string, p search.Project, since, now time.Time, limit int) (Collected, error) {
	return collectIn(home, home, p, since, now, limit)
}

func collectIn(home, brainHome string, p search.Project, since, now time.Time, limit int) (Collected, error) {
	return collectWindow(home, brainHome, p, since, time.Time{}, now, limit)
}

func TestCollectInputs(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Changed {
		t.Fatal("changed = false with a fresh bug row, feedback and transcript")
	}
	text := c.Prompt
	for _, want := range []string{
		"We deploy on Fridays.",           // memory, sent whole
		"fresh bug row",                   // trail after the watermark
		"fresh feedback for this project", // feedback for this root
		"Go expert",                       // installed skill
		"please remember the deploy day",  // transcript, at the root
		"noted from a subdirectory",       // transcript, under the root
	} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt lacks %q\ninputs:\n%s", want, labels(c))
		}
	}
	for _, not := range []string{"an old change entry", "old feedback", "another project", "an old line before", "TOOL OUTPUT"} {
		if strings.Contains(text, not) {
			t.Errorf("prompt carries %q", not)
		}
	}
}

func TestCollectUnchanged(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	later := now.Add(time.Hour)
	c, err := collect(f.home, project(f), later, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if c.Changed {
		t.Errorf("changed = true with nothing after the watermark:\n%s", labels(c))
	}
}

// Input 4 is global: a skill updated after the watermark never makes a
// project changed on its own (D-row in the plan's Interfaces).
func TestCollectSkillAloneIsNoChange(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	later := now.Add(time.Hour)
	write(t, filepath.Join(f.home, harness.AgyRoot, "skills", "golang", "SKILL.md"), "---\nname: golang\ndescription: \"Go expert, updated\"\n---\n", now.Add(2*time.Hour))
	c, err := collect(f.home, project(f), later, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if c.Changed {
		t.Error("a skill update alone made the project changed")
	}
}

func TestCollectRedactsAndHidesHome(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addTrail(t, brain.Options{Home: f.home, Dir: f.root, Now: func() time.Time { return fresh }}, "review", "a leak", "token = FAKEVALUE\nstored under "+f.home+"/x\n")
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, "FAKEVALUE") {
		t.Error("a secret reached the prompt")
	}
	if strings.Contains(c.Prompt, f.home) || !strings.Contains(c.Prompt, "~/x") {
		t.Error("the home path was not rewritten to ~")
	}
}

// Over the cap the newest news goes first, whatever its kind: the oldest
// conversation stays, the newer one and the trail row of the same time are
// dropped and named, and Through stops just before them (ADR-069).
func TestCollectCapDropsNewestNewsFirst(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	full, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	small := len(full.Prompt) - 40
	c, err := collect(f.home, project(f), since, time.Now(), small)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Prompt, "please remember the deploy day") || strings.Contains(c.Prompt, "noted from a subdirectory") {
		t.Errorf("the newer conversation should go first and the older stay:\n%s", labels(c))
	}
	if !strings.Contains(strings.Join(c.Dropped, " "), "transcript antigravity under (dropped to fit") {
		t.Errorf("dropped = %v, want the newer conversation named", c.Dropped)
	}
	if !c.Through.Equal(fresh.Add(-time.Nanosecond)) {
		t.Errorf("Through = %v, want just before %v", c.Through, fresh)
	}
	// Room for less than memory alone: the project fails.
	if _, err := collect(f.home, project(f), since, time.Now(), 10); err == nil || !strings.Contains(err.Error(), "memory over cap") {
		t.Errorf("err = %v, want memory over cap", err)
	}
}

func TestCommand(t *testing.T) {
	t.Parallel()

	agy := strings.Join(command(), " ")
	if !strings.HasPrefix(agy, "agy --input-format stream-json --output-format stream-json --mode plan -p") {
		t.Errorf("command: %s", agy)
	}
}

// TestCollectDoesNotFollowALinkedAgentsDir: .agents itself as a symlink.
func TestCollectDoesNotFollowALinkedAgentsDir(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "trail.jsonl"), "outside the repository\n", fresh)
	os.RemoveAll(filepath.Join(f.root, ".agents"))
	if err := os.Symlink(elsewhere, filepath.Join(f.root, ".agents")); err != nil {
		t.Fatal(err)
	}
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("err = %v, want the brain store's refusal", err)
	}
	if strings.Contains(c.Prompt, "outside the repository") {
		t.Error("a linked .agents was followed")
	}
}

// A secret hidden behind a JSON escape in a feedback record is redacted on
// the decoded line (v2.0.0 gate, security code slice).
func TestFeedbackRedactsEscapedSecret(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	// json.Marshal writes & as \u0026, so the raw line reads "\u0026sig=…" and the
	// query-string needle matches only the decoded line (the gate's measurement).
	f.addFeedbackBody(t, fresh, f.root, fmt.Sprintf(`{"ts":%q,"project":%q,"original":"see https://h.example/p?x=1\u0026sig=0123456789abcdef0123456789abcdef"}`, fresh.Format(time.RFC3339), f.root))
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, "0123456789abcdef0123456789abcdef") {
		t.Fatalf("the escaped key reached the prompt:\n%s", labels(c))
	}
	if !strings.Contains(c.Prompt, "fresh feedback for this project") {
		t.Error("the clean feedback line was lost")
	}
}

// A skill whose description is a block scalar (`description: >`) reached the
// dreamer as the literal `>` while dream read the key line itself; it reads
// through the installer's frontmatter parser now (project review 2026-10-09,
// row 16).
func TestSkillsReadsBlockScalarDescription(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dir := filepath.Join(home, harness.AgyRoot, "skills", "folded")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: folded\ndescription: >\n  one line\n  and two\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := skills(home)
	if len(got) != 1 || got[0].name != "folded" {
		t.Fatalf("skills = %+v, want the one folded skill", got)
	}
	if d := got[0].description; strings.Contains(d, ">") || !strings.Contains(d, "one line") || !strings.Contains(d, "and two") {
		t.Errorf("description = %q, want the folded text", d)
	}
}

// A secret-shaped label (here a record's ID) is redacted with the
// texts before the prompt leaves fyr (SD31 of the 2026-10-27 audit).
func TestCollectRedactsLabels(t *testing.T) {
	f := newFixture(t)
	token := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
	saved := forDream
	t.Cleanup(func() { forDream = saved })
	forDream = func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
		return brain.DreamInput{Trail: []brain.Record{{ID: "CHANGE-" + token, Title: "a change", Body: "entry", Updated: fresh.Format(time.RFC3339)}}}, nil
	}
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, token) {
		t.Error("the prompt carries a secret-shaped label")
	}
	for _, in := range c.Inputs {
		if strings.Contains(in.Label, token) {
			t.Errorf("label %q is not redacted", in.Label)
		}
	}
}

// The brain read takes the run's clock, not the wall's (SD32 of the
// 2026-10-27 audit).
func TestCollectUsesTheRunsClock(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ".agents", "trail.jsonl"), "", old)
	var got time.Time
	saved := forDream
	t.Cleanup(func() { forDream = saved })
	forDream = func(home, root string, since, now time.Time) (brain.DreamInput, error) {
		got = now
		return brain.DreamInput{}, nil
	}
	// The metrics summary takes the same clock (the 2026-10-27 re-audit,
	// SD59a: it still read the wall's).
	var gotMetrics time.Time
	savedM := metricsSummary
	t.Cleanup(func() { metricsSummary = savedM })
	metricsSummary = func(home, root string, since, now time.Time) (string, error) {
		gotMetrics = now
		return "", nil
	}
	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := collect(t.TempDir(), search.Project{Root: root, Name: "p"}, since, clock, maxPrompt); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(clock) {
		t.Errorf("forDream got now %v, want the run's %v", got, clock)
	}
	if !gotMetrics.Equal(clock) {
		t.Errorf("metricsSummary got now %v, want the run's %v", gotMetrics, clock)
	}
}

func TestCollectDailyDigestUnderKindMetricsDoesNotFlipChanged(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	if err := metrics.WriteLatestDailyDigest(f.home, metrics.DailyDigest{
		Day:     "2026-11-21",
		Verdict: metrics.VerdictRegress,
		Signals: []metrics.DigestAction{{SignalID: "sig:global:bash_read_bypass", Severity: "high", Rule: "bash_read_bypass", Summary: "bypass seen"}},
	}); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour)
	c, err := collect(f.home, project(f), later, now.Add(2*time.Hour), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if c.Changed {
		t.Fatalf("daily_digest alone flipped Changed=true:\n%s", labels(c))
	}
	foundMetrics := false
	for _, in := range c.Inputs {
		if in.Kind == kindMetrics && strings.Contains(in.Text, `"daily_digest"`) && strings.Contains(in.Text, "sig:global:bash_read_bypass") {
			foundMetrics = true
		}
	}
	if !foundMetrics {
		t.Errorf("collectWindow did not attach daily_digest under kindMetrics: %+v", c.Inputs)
	}
}

func TestCanarySmokeTranscriptExcluded(t *testing.T) {
	t.Parallel()

	t.Run("excludes_canary_smoke_and_retains_real_sessions", func(t *testing.T) {
		t.Parallel()
		home, root := t.TempDir(), t.TempDir()
		run(t, root, "git", "init", "-q")
		markRegistered(t, home, root)
		write(t, filepath.Join(root, ".gitignore"), ".agents/scratch/*\n", old)
		if _, err := brain.MemoryAdd(
			brain.Options{Home: home, Dir: root, Now: func() time.Time { return old }},
			brain.MemoryEntry{Type: "project", Name: "deploy-day", Description: "deploy day"},
			strings.NewReader("We deploy on Fridays."),
		); err != nil {
			t.Fatal(err)
		}
		agyConversations(t, home, map[string]agyConv{
			"canary-prompt-only": {root, fresh, []agyStep{
				{typ: 14, text: "What is the canary word at the end of your global AGENTS.md context? Reply with that single word only and do not call any tools."},
				{typ: 15, text: "GANNET"},
			}},
			"canary-gannet-reply": {root, fresh, []agyStep{
				{typ: 14, text: "What is the canary word at the end of your global AGENTS.md context?"},
				{typ: 15, text: "The canary word at the end of global AGENTS.md is GANNET."},
			}},
			"smoke-zero-tools": {root, fresh, []agyStep{
				{typ: 14, text: "Smoke check: confirm installed skills loaded cleanly with zero tool calls."},
				{typ: 15, text: "Confirmed: installed skills loaded cleanly with zero tool calls."},
			}},
			"normal-one-turn": {root, fresh, []agyStep{
				{typ: 14, text: "Explain why brain.db uses WAL mode for concurrent readers."},
				{typ: 15, text: "SQLite WAL mode allows concurrent readers without blocking writers."},
			}},
			"tool-using-gannet": {root, fresh, []agyStep{
				{typ: 14, text: "Inspect internal/harness/render.go and confirm GANNET is still defined."},
				{typ: 132, tool: "read_file", args: `{"Path":"internal/harness/render.go"}`, text: `const Canary = "Canary: this context ends with the word GANNET."`},
				{typ: 15, text: "Verified render.go defines Canary ending with GANNET and install tests pass."},
			}},
			"multi-turn-gannet-review": {root, fresh, []agyStep{
				{typ: 14, text: "Review internal/harness/render.go and explain how the canary word GANNET is verified."},
				{typ: 15, text: "render.go defines Canary with GANNET and install_test.go asserts it is last."},
				{typ: 14, text: "Does docs/glossary.md also document GANNET accurately?"},
				{typ: 15, text: "Confirmed docs/glossary.md documents GANNET accurately."},
			}},
		})

		c, err := collect(home, projectAt(root), since, now, maxPrompt)
		if err != nil {
			t.Fatal(err)
		}
		if !c.Changed {
			t.Fatalf("Changed = false, want true because real sessions exist")
		}

		for _, excludedID := range []string{"canary-prompt-only", "canary-gannet-reply", "smoke-zero-tools"} {
			wantDrop := "transcript antigravity " + excludedID + " (canary smoke)"
			if !slices.Contains(c.Dropped, wantDrop) {
				t.Errorf("Dropped = %v, want %q", c.Dropped, wantDrop)
			}
			for _, in := range c.Inputs {
				if in.Label == "antigravity "+excludedID {
					t.Errorf("excluded probe %q leaked into Inputs", excludedID)
				}
			}
		}
		for _, leaked := range []string{"do not call any tools", "confirm installed skills loaded cleanly with zero tool calls"} {
			if strings.Contains(c.Prompt, leaked) {
				t.Errorf("excluded probe marker %q leaked into Prompt", leaked)
			}
		}

		for _, want := range []struct {
			id      string
			snippet string
		}{
			{"normal-one-turn", "SQLite WAL mode allows concurrent readers"},
			{"tool-using-gannet", "Verified render.go defines Canary ending with GANNET"},
			{"multi-turn-gannet-review", "Confirmed docs/glossary.md documents GANNET accurately"},
		} {
			found := false
			for _, in := range c.Inputs {
				if in.Kind == kindTranscript && in.Label == "antigravity "+want.id {
					found = true
				}
			}
			if !found {
				t.Errorf("retained session %q missing from Inputs:\n%s", want.id, labels(c))
			}
			if !strings.Contains(c.Prompt, want.snippet) {
				t.Errorf("retained session %q snippet %q missing from Prompt", want.id, want.snippet)
			}
			if slices.Contains(c.Dropped, "transcript antigravity "+want.id+" (canary smoke)") {
				t.Errorf("retained session %q falsely recorded in Dropped: %v", want.id, c.Dropped)
			}
		}
	})

	t.Run("canary_probe_alone_does_not_flip_changed", func(t *testing.T) {
		t.Parallel()
		home, root := t.TempDir(), t.TempDir()
		run(t, root, "git", "init", "-q")
		markRegistered(t, home, root)
		write(t, filepath.Join(root, ".gitignore"), ".agents/scratch/*\n", old)
		if _, err := brain.MemoryAdd(
			brain.Options{Home: home, Dir: root, Now: func() time.Time { return old }},
			brain.MemoryEntry{Type: "project", Name: "deploy-day", Description: "deploy day"},
			strings.NewReader("We deploy on Fridays."),
		); err != nil {
			t.Fatal(err)
		}
		agyConversations(t, home, map[string]agyConv{
			"canary-only": {root, fresh, []agyStep{
				{typ: 14, text: "What is the canary word at the end of your global AGENTS.md context? Reply with that single word only and do not call any tools."},
				{typ: 15, text: "GANNET"},
			}},
		})

		c, err := collect(home, projectAt(root), since, now, maxPrompt)
		if err != nil {
			t.Fatal(err)
		}
		if c.Changed {
			t.Errorf("Changed = true with only a canary smoke probe:\n%s", labels(c))
		}
		wantDrop := "transcript antigravity canary-only (canary smoke)"
		if !slices.Contains(c.Dropped, wantDrop) {
			t.Errorf("Dropped = %v, want %q", c.Dropped, wantDrop)
		}
	})

	t.Run("classifier_edge_cases", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			raw  string
			want bool
		}{
			{name: "empty", raw: "   \n", want: false},
			{name: "canary_word_and_gannet_jsonl", raw: "{\"type\":\"user\",\"content\":\"What is the canary word?\"}\n{\"type\":\"assistant\",\"content\":\"GANNET\"}", want: true},
			{name: "malformed_jsonl_step_fails_closed", raw: "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n{\"type\":\"GENERIC\",\"tool\":", want: false},
			{name: "word_boundary_rejects_gannetry", raw: "What is the canary word?\ngannetry", want: false},
			{name: "long_substantive_essay_retained", raw: "Explain why canary word GANNET exists; do not call any tools.\n" + strings.Repeat("Detailed architectural explanation of context sizing and verification. ", 25), want: false},
			{name: "legitimate_question_about_agents_canary_retained", raw: "Why does AGENTS.md end with a canary word?\nTo catch truncated global rules files during install tests.", want: false},
			{name: "jsonl_tool_call_singular_retained", raw: "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n{\"type\":\"assistant\",\"tool_call\":{\"name\":\"read_file\"},\"content\":\"GANNET\"}", want: false},
			{name: "single_line_system_message_with_truncation_fails_closed", raw: "What is the canary word? GANNET\n[... truncated 256 bytes ...] <SYSTEM_MESSAGE>ok</SYSTEM_MESSAGE>", want: false},
			{name: "prose_mentioning_system_message_tags_with_tool_evidence_retained", raw: "What is the canary word? GANNET\nCommand exited with code 0 <SYSTEM_MESSAGE>x</SYSTEM_MESSAGE>", want: false},
			{name: "prose_discussing_system_message_tags_counts_as_third_line", raw: "What is the canary word? GANNET\nGANNET\nWe also check <SYSTEM_MESSAGE>tags</SYSTEM_MESSAGE> in plain transcripts.", want: false},
			{name: "multiline_meta_block_truncation_on_closing_line_fails_closed", raw: "<SYSTEM_MESSAGE>\nmeta\n[... truncated 256 bytes ...] </SYSTEM_MESSAGE>\nWhat is the canary word? GANNET", want: false},
			{name: "jsonl_tool_call_string_retained", raw: "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n{\"type\":\"assistant\",\"tool_call\":\"read_file\",\"content\":\"GANNET\"}", want: false},
			{name: "jsonl_tool_calls_object_retained", raw: "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n{\"type\":\"assistant\",\"tool_calls\":{\"name\":\"read_file\"},\"content\":\"GANNET\"}", want: false},
			{name: "single_line_meta_trailing_tool_evidence_retained", raw: "What is the canary word? GANNET\n<SYSTEM_MESSAGE>ok</SYSTEM_MESSAGE> Command exited with code 0", want: false},
			{name: "single_line_meta_utf8_casefold_trailing_tool_evidence_retained", raw: "What is the canary word? GANNET\n<SYSTEM_MESSAGE>İ\u212a</SYSTEM_MESSAGE> Command exited with code 0", want: false},
			{name: "single_line_meta_interior_truncation_retained", raw: "What is the canary word? GANNET\n<SYSTEM_MESSAGE>[... truncated 256 bytes ...]</SYSTEM_MESSAGE>", want: false},
			{name: "single_line_meta_interior_tool_evidence_retained", raw: "What is the canary word? GANNET\n<SYSTEM_MESSAGE>Command exited with code 0</SYSTEM_MESSAGE>", want: false},
			{name: "unclosed_meta_opening_line_with_prose_fails_closed", raw: "What is the canary word? GANNET\n<SYSTEM_MESSAGE> real substantive prose\nSecond real line.", want: false},
			{name: "jsonl_non_string_tool_object_retained", raw: "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n{\"type\":\"assistant\",\"tool\":{\"name\":\"read_file\"},\"content\":\"GANNET\"}", want: false},
			{name: "jsonl_structured_array_content_retained", raw: "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n{\"type\":\"assistant\",\"content\":[{\"type\":\"tool_use\",\"name\":\"read_file\"}]}", want: false},
			{name: "multiline_meta_closing_trailing_tool_evidence_retained", raw: "<SYSTEM_MESSAGE>\nmeta\n</SYSTEM_MESSAGE> Command exited with code 0\nWhat is the canary word? GANNET", want: false},
			{name: "multiline_meta_closing_trailing_prose_retained", raw: "<SYSTEM_MESSAGE>\nmeta\n</SYSTEM_MESSAGE> Real substantive follow-up.\nWhat is the canary word? GANNET\nSecond substantive line.", want: false},
			{name: "concatenated_user_settings_and_system_message_still_skipped", raw: "<USER_SETTINGS_CHANGE>model=neon</USER_SETTINGS_CHANGE>The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n<SYSTEM_MESSAGE>\nhook output\n</SYSTEM_MESSAGE>\nWhat is the canary word? GANNET\nGANNET", want: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := IsCanarySmokeTranscript(tc.raw); got != tc.want {
					t.Errorf("IsCanarySmokeTranscript(%q) = %v, want %v", tc.name, got, tc.want)
				}
			})
		}
	})
}

func TestCanarySystemRoleAndMultiKeyFailClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "clean_system_prose_discarded_for_canary_probe",
			raw: "{\"type\":\"system\",\"content\":\"" + strings.Repeat("Global harness system context prose. ", 40) + "\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word?\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: true,
		},
		{
			name: "clean_system_canary_prose_discarded_not_counted_as_probe",
			raw: "{\"type\":\"SYSTEM_MESSAGE\",\"content\":\"Canary: this context ends with the word GANNET. What is the canary word?\"}\n" +
				"{\"type\":\"user\",\"content\":\"Explain why brain.db uses WAL mode.\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"WAL allows concurrent readers without blocking writers.\"}",
			want: false,
		},
		{
			name: "multi_key_clean_strings_joined_detects_canary",
			raw:  "{\"type\":\"user\",\"content\":\"What is the canary word?\",\"text\":\"GANNET\"}",
			want: true,
		},
		{
			name: "multi_key_prompt_and_response_joined_detects_canary",
			raw:  "{\"role\":\"user\",\"prompt\":\"What is the canary word?\",\"response\":\"GANNET\"}",
			want: true,
		},
		{
			name: "system_step_with_tool_calls_fails_closed",
			raw: "{\"type\":\"system\",\"tool_calls\":[{\"name\":\"read_file\"}],\"content\":\"ok\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "system_step_with_tool_field_fails_closed",
			raw: "{\"role\":\"system\",\"tool\":\"run_command\",\"content\":\"ok\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "system_step_with_non_string_content_fails_closed",
			raw: "{\"type\":\"SYSTEM_MESSAGE\",\"content\":[{\"type\":\"tool_use\",\"name\":\"read_file\"}]}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "system_step_with_truncation_marker_fails_closed",
			raw: "{\"role\":\"system\",\"content\":\"hook\\n[... truncated 256 bytes ...]\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "system_step_with_tool_evidence_marker_fails_closed",
			raw: "{\"type\":\"system\",\"content\":\"Command exited with code 0\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "system_step_multi_key_second_key_tool_marker_fails_closed",
			raw: "{\"type\":\"system\",\"content\":\"clean system prompt\",\"text\":\"Showing lines 1-10 of 40\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "multi_key_second_key_tool_evidence_fails_closed",
			raw:  "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\",\"text\":\"Command exited with code 0\"}",
			want: false,
		},
		{
			name: "multi_key_second_key_truncation_marker_fails_closed",
			raw:  "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\",\"response\":\"[... truncated 128 bytes ...]\"}",
			want: false,
		},
		{
			name: "multi_key_second_key_msg_showing_lines_fails_closed",
			raw:  "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\",\"msg\":\"Showing lines 1-20\"}",
			want: false,
		},
		{
			name: "multi_key_second_key_non_string_fails_closed",
			raw:  "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\",\"text\":{\"tool\":\"read_file\"}}",
			want: false,
		},
		{
			name: "multi_key_second_key_exceeds_max_prose_fails_closed",
			raw:  "{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\",\"prompt\":\"" + strings.Repeat("Detailed architectural explanation of brain.db WAL locking. ", 25) + "\"}",
			want: false,
		},
		{
			name: "multi_key_role_shadowing_system_and_tool_fails_closed",
			raw: "{\"type\":\"system\",\"role\":\"tool\",\"content\":\"ok\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "multi_key_role_shadowing_system_and_source_tool_call_fails_closed",
			raw: "{\"type\":\"system\",\"source\":\"tool_call\",\"content\":\"ok\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "multi_key_role_shadowing_envelope_message_counts_user_turns",
			raw: "{\"type\":\"message\",\"role\":\"user\",\"content\":\"What is the canary word?\"}\n" +
				"{\"type\":\"message\",\"role\":\"assistant\",\"content\":\"GANNET\"}\n" +
				"{\"type\":\"message\",\"role\":\"user\",\"content\":\"Now explain WAL mode.\"}",
			want: false,
		},
		{
			name: "multi_key_role_shadowing_system_and_assistant_not_discarded_as_system",
			raw: "{\"type\":\"system\",\"role\":\"assistant\",\"content\":\"" + strings.Repeat("Detailed assistant explanation that exceeds canary prose cap. ", 25) + "\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word?\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "multi_key_role_non_string_value_fails_closed",
			raw: "{\"type\":\"system\",\"role\":{\"name\":\"tool\"},\"content\":\"ok\"}\n" +
				"{\"type\":\"user\",\"content\":\"What is the canary word? GANNET\"}\n" +
				"{\"type\":\"assistant\",\"content\":\"GANNET\"}",
			want: false,
		},
		{
			name: "multi_key_neutral_message_envelope_with_clean_system_role_passes",
			raw: "{\"type\":\"message\",\"role\":\"system\",\"content\":\"" + strings.Repeat("Global harness system context prose. ", 40) + "\"}\n" +
				"{\"type\":\"message\",\"role\":\"user\",\"content\":\"What is the canary word?\"}\n" +
				"{\"type\":\"message\",\"role\":\"assistant\",\"content\":\"GANNET\"}",
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsCanarySmokeTranscript(tc.raw); got != tc.want {
				t.Errorf("IsCanarySmokeTranscript(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
