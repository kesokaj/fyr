package fyr_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSkillsAudienceSplit pins structural ADR-535 and ADR-536 markers:
// the 5-track audience split (git human docs vs agent-only SQLite databases
// brain.db, search.db, metrics.db), required SPEC-* headings and 4-column
// failure table header, and the <= 6300 B context/AGENTS.md budget.
func TestSkillsAudienceSplit(t *testing.T) {
	t.Parallel()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "docs-ste100-80-5-track-matrix",
			path: "skills/docs-ste100-80/SKILL.md",
			want: []string{
				"Track 1", "Track 2", "Track 3", "Track 4", "Track 5",
				"4,500 B", "brain.db", "search.db", "metrics.db",
				"fyr ast --slice", "--contracts", "--skeleton",
				"docs-style", "budget", "spec-structure", "docs-style-note", "glossary.json",
			},
			forbid: []string{"`.agents/glossary.json`", "fyr search --slice"},
		},
		{
			name: "fyr-init-project-audience-split",
			path: "skills/fyr-init-project/SKILL.md",
			want: []string{"Track 1", "Track 2", "Track 3", "4,500 B", "brain.db", "SPEC-*"},
		},
		{
			name: "fyr-spec-machine-projectable",
			path: "skills/fyr-spec/SKILL.md",
			want: []string{
				"brain.db", "agent-only",
				"## Purpose", "## Interfaces", "## Data", "## Failure modes", "## Verification",
				"| Trigger | Observable result | Retry | Action |",
				"fyr ast --contracts", "spec-structure",
			},
			forbid: []string{"fyr search --contracts"},
		},
		{
			name: "spec-template-machine-projectable",
			path: "skills/fyr-init-project/assets/records/SPEC-TEMPLATE.md",
			want: []string{
				"brain.db", "agent-only",
				"## Purpose", "## Interfaces", "## Data", "## Failure modes", "## Verification",
				"| Trigger | Observable result | Retry | Action |",
				"fyr ast --contracts", "spec-structure",
			},
			forbid: []string{"fyr search --contracts"},
		},
		{
			name: "documentation-agent-5-track",
			path: "agents/documentation/agent.md",
			want: []string{
				"Track 1", "Track 2", "Track 5", "4,500 B", "brain.db",
				"| Trigger | Observable result | Retry | Action |",
				"fyr ast --contracts", "spec-structure",
			},
			forbid: []string{"fyr search --contracts"},
		},
		{
			name: "fyr-review-docs-lens-db-split",
			path: "skills/fyr-review/references/lens-briefs.md",
			want: []string{"docs-ste100-80", "brain.db", "Caution", "spec-structure"},
		},
		{
			name: "context-agents-audience-and-contracts",
			path: "context/AGENTS.md",
			want: []string{"docs-ste100-80", "agent-read", "SPEC-*", "--contracts"},
		},
	})
	if got := len(readSkill(t, "context/AGENTS.md")); got > 6300 {
		t.Errorf("context/AGENTS.md grew to %d B, want <= 6300 B (net-neutral or smaller)", got)
	}
}

var deprecatedSearchASTRe = regexp.MustCompile(`fyr search\s+--(slice|contracts|skeleton|affected|path|map)\b`)

// TestADR537AgentsSkillsNoDeprecatedShims pins the v10.0.0 migration of agents/
// and skills/ off ADR-537 deprecated shims (D1 fyr ast, D4 auto sim record
// --json-in, and D5 binary fyr auto on/off).
func TestADR537AgentsSkillsNoDeprecatedShims(t *testing.T) {
	t.Parallel()
	for _, root := range []string{"agents", "skills"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(raw), "\n") {
				if m := deprecatedSearchASTRe.FindString(line); m != "" {
					t.Errorf("%s:%d uses deprecated shim %q; use fyr ast", filepath.ToSlash(p), i+1, m)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	assertADR537SkillContracts(t)
}

func assertADR537SkillContracts(t *testing.T) {
	t.Helper()
	assertSkillTextCases(t, []skillTextCase{
		{
			name: "agents-builder-ast-and-refs",
			path: "agents/builder/agent.md",
			want: []string{"fyr ast --slice", "`--affected`", "`--skeleton`", "fyr search --refs"},
		},
		{
			name: "agents-explorer-ast-and-refs",
			path: "agents/explorer/agent.md",
			want: []string{"fyr ast --slice", "fyr ast --affected", "fyr ast --path", "fyr ast --skeleton", "fyr search --refs"},
		},
		{
			name: "agents-reviewer-ast-and-refs",
			path: "agents/reviewer/agent.md",
			want: []string{"fyr ast --affected", "fyr search --refs"},
		},
		{
			name: "agents-security-ast-and-refs",
			path: "agents/security/agent.md",
			want: []string{"fyr ast --affected", "fyr search --refs"},
		},
		{
			name: "retro-sim-record-json-in",
			path: "skills/fyr-retro/references/record-and-apply.md",
			want: []string{
				"fyr auto sim record --json-in",
				`"source_kind":"retro_harness"`,
				`"eval_verdict":"operator_verified"`,
				`"eval_verdict":"not_kept"`,
				"fyr auto sim merge <OLD-ID> <TARGET-ID> --provenance operator",
			},
			forbid: []string{
				"fyr auto sim record --provenance",
				"--root-cause", "--mechanism", "--verdict", "--proposal",
			},
		},
		{
			name:   "auto-binary-on-off",
			path:   "skills/fyr-auto/SKILL.md",
			want:   []string{"binary on/off", "fyr auto on", "--conversation-idle D", "fyr auto off"},
			forbid: []string{"--level", "--project-idle", "--user-idle"},
		},
	})
}
