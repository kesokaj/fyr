package gate

import "testing"

type checkpointPlanCase struct {
	name      string
	body      string
	wantPhase string
	wantBox   string
}

func checkpointPlanHeadingCases() []checkpointPlanCase {
	return []checkpointPlanCase{
		{
			name: "non_phase_after_done_phase",
			body: "### Phase 1 — Setup\n- [x] Done\n\n## Risks\n- [ ] Risk item\n\n" +
				"### Notes\n- [ ] Note item\n\n### Phase 2 — Build (after: Phase 1)\n- [ ] Wire flag\n",
			wantPhase: "Phase 2 — Build",
			wantBox:   "Wire flag",
		},
		{
			name:      "non_phase_after_empty_phase",
			body:      "### Phase 1 — Empty\n## Notes\n- [ ] Stray note\n### Phase 2 — Ready (after: Phase 1)\n- [ ] Start P2\n",
			wantPhase: "Phase 2 — Ready",
			wantBox:   "Start P2",
		},
		{
			name:      "subheading_stays_in_phase",
			body:      "### Phase 1 — Core\n- [x] Top done\n#### Details\n- [ ] Nested box\n\n### Phase 2 — Next (after: Phase 1)\n- [ ] Blocked\n",
			wantPhase: "Phase 1 — Core",
			wantBox:   "Nested box",
		},
		{
			name: "fenced_backtick_and_tilde_ignored",
			body: "### Phase 1 — Done\n- [x] Done\n```markdown\n## Risks\n- [ ] Backtick box\n```\n" +
				"~~~\n### Phase 99 — Fake\n- [ ] Tilde box\n~~~\n" +
				"### Phase 2 — Real (after: Phase 1)\n```\n## NonPhase inside fence\n- [ ] Ignored inside P2\n```\n- [ ] Real P2 box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real P2 box",
		},
	}
}

func checkpointPlanDepCases() []checkpointPlanCase {
	return []checkpointPlanCase{
		{
			name:      "after_none_bypass",
			body:      "### Phase 1 — Blocked (after: Phase 2)\n- [ ] Wait\n### Phase 2 — Free (after: none)\n- [ ] Run first\n",
			wantPhase: "Phase 2 — Free",
			wantBox:   "Run first",
		},
		{
			name:      "multi_dep_blocks_until_all_done",
			body:      "### Phase 1 — A\n- [x] Done A\n### Phase 3 — Joined (after: Phase 1, Phase 2)\n- [ ] Wait\n### Phase 2 — B (after: none)\n- [ ] Finish B\n",
			wantPhase: "Phase 2 — B",
			wantBox:   "Finish B",
		},
		{
			name:      "multi_dep_ready_when_all_done",
			body:      "### Phase 1 — A\n- [x] Done A\n### Phase 2 — B\n- [x] Done B\n### Phase 3 — Joined (after: Phase 1, Phase 2)\n- [ ] Run joined\n",
			wantPhase: "Phase 3 — Joined",
			wantBox:   "Run joined",
		},
		{name: "star_checkbox", body: "### Phase 1 — Star\n* [ ] Star item\n", wantPhase: "Phase 1 — Star", wantBox: "Star item"},
		{name: "no_phase_fallback", body: "## Overview\n- [ ] Fallback task\n- [ ] Second\n", wantPhase: "Overview", wantBox: "Fallback task"},
		{name: "all_done_empty", body: "### Phase 1 — One\n- [x] Done 1\n### Phase 2 — Two (after: Phase 1)\n- [x] Done 2\n"},
	}
}

func TestExtractActivePhaseAndBox(t *testing.T) {
	t.Parallel()
	cases := append(checkpointPlanHeadingCases(), checkpointPlanDepCases()...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotPhase, gotBox := ExtractActivePhaseAndBox(tc.body)
			if gotPhase != tc.wantPhase || gotBox != tc.wantBox {
				t.Fatalf("ExtractActivePhaseAndBox() = (%q, %q), want (%q, %q)", gotPhase, gotBox, tc.wantPhase, tc.wantBox)
			}
		})
	}
}

func TestCheckpointNonPhaseHeadingDoesNotInflateOpenCount(t *testing.T) {
	t.Parallel()
	var st checkpointPhaseScan
	for _, line := range []string{
		"### Phase 1 — Open", "- [ ] Real task", "", "## Risks", "- [ ] Risk 1", "### Notes", "- [ ] Note 1",
	} {
		checkpointScanLine(&st, line, 0, 0)
	}
	if len(st.phases) != 1 || st.phases[0].openCount != 1 || st.phases[0].firstBox != "Real task" {
		t.Fatalf("phases = %+v, want single phase with openCount=1 and firstBox=%q", st.phases, "Real task")
	}
}

func TestCheckpointScanFenceState(t *testing.T) {
	t.Parallel()
	cases := []checkpointPlanCase{
		{
			name: "tilde_inside_backtick_fence_does_not_close_early",
			body: "### Phase 1 — Done\n- [x] Done\n```markdown\n~~~\n### Phase 99 — Fake\n- [ ] Fake box\n```\n" +
				"### Phase 2 — Real (after: Phase 1)\n- [ ] Real box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real box",
		},
		{
			name: "shorter_backtick_inside_four_backtick_fence_does_not_close_early",
			body: "### Phase 1 — Done\n- [x] Done\n````markdown\n```\n### Phase 99 — Fake\n- [ ] Fake box\n````\n" +
				"### Phase 2 — Real (after: Phase 1)\n- [ ] Real box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real box",
		},
		{
			name: "closing_fence_with_info_text_does_not_close_early",
			body: "### Phase 1 — Done\n- [x] Done\n```markdown\n```text\n### Phase 99 — Fake\n- [ ] Fake box\n```\n" +
				"### Phase 2 — Real (after: Phase 1)\n- [ ] Real box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real box",
		},
		{
			name:      "inline_triple_backtick_code_span_does_not_open_fence",
			body:      "### Phase 1 — Done\n- [x] Done\n```inline```\n### Phase 2 — Real (after: Phase 1)\n- [ ] Real box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real box",
		},
		{
			name:      "unclosed_fence_at_eof_flushes_pending_lines",
			body:      "### Phase 1 — Done\n- [x] Done\n```markdown\n### Phase 2 — Real (after: Phase 1)\n- [ ] Real box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real box",
		},
		{
			name: "unclosed_outer_fence_keeps_closed_inner_example_hidden",
			body: "### Phase 1 — Done\n- [x] Done\n````markdown\n```markdown\n### Phase 99 — Fake\n- [ ] Fake box\n```\n" +
				"### Phase 2 — Real (after: Phase 1)\n- [ ] Real box\n",
			wantPhase: "Phase 2 — Real",
			wantBox:   "Real box",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotPhase, gotBox := ExtractActivePhaseAndBox(tc.body)
			if gotPhase != tc.wantPhase || gotBox != tc.wantBox {
				t.Fatalf("ExtractActivePhaseAndBox() = (%q, %q), want (%q, %q)", gotPhase, gotBox, tc.wantPhase, tc.wantBox)
			}
		})
	}
}
