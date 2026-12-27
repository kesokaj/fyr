package check

import (
	"strings"
	"testing"
)

func TestCheckAgentFrontmatterRuleRejectsEmptyTools(t *testing.T) {
	t.Parallel()
	const base = "name: a\ndescription: \"an agent\"\nsubagent: true\nmainAgent: false\n"

	for name, tc := range map[string]struct {
		files       map[string]string
		wantWhere   string
		wantSubstrs []string
	}{
		"empty brackets": {
			files:       map[string]string{"agents/a/agent.md": "---\n" + base + "tools: []\n---\nbody\n"},
			wantWhere:   "agents/a/agent.md",
			wantSubstrs: []string{"tools must list at least one known tool", "BUG-008"},
		},
		"spaced brackets": {
			files:       map[string]string{"agents/a/agent.md": "---\n" + base + "tools: [ ]\n---\nbody\n"},
			wantWhere:   "agents/a/agent.md",
			wantSubstrs: []string{"tools must list at least one known tool", "BUG-008"},
		},
		"blank tools": {
			files:       map[string]string{"agents/a/agent.md": "---\n" + base + "tools:\n---\nbody\n"},
			wantWhere:   "agents/a/agent.md",
			wantSubstrs: []string{"tools must list at least one known tool", "BUG-008"},
		},
		"unknown tool": {
			files:       map[string]string{"agents/a/agent.md": "---\n" + base + "tools: [view_file, Teleport]\n---\nbody\n"},
			wantWhere:   "agents/a/agent.md",
			wantSubstrs: []string{`"Teleport"`},
		},
		"project local agent empty tools": {
			files:       map[string]string{".agents/agents/local/agent.md": "---\nname: local\ndescription: \"local agent\"\nsubagent: true\nmainAgent: false\ntools: []\n---\nbody\n"},
			wantWhere:   ".agents/agents/local/agent.md",
			wantSubstrs: []string{"tools must list at least one known tool", "BUG-008"},
		},
		"valid agent": {
			files: map[string]string{
				"agents/a/agent.md":             "---\n" + base + "tools: [view_file]\n---\nbody\n",
				".agents/agents/local/agent.md": "---\nname: local\ndescription: \"local agent\"\nsubagent: true\nmainAgent: false\ntools: [view_file, grep_search]\n---\nbody\n",
			},
		},
		"noindexed agent skipped": {
			files: map[string]string{
				"agents/skip/.fyr-noindex": "",
				"agents/skip/agent.md":     "---\n" + base + "tools: []\n---\nbody\n",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rep := run(t, repo(t, tc.files))
			if tc.wantWhere == "" {
				same(t, rep.Findings)
				return
			}
			same(t, rep.Findings, tc.wantWhere+":0 frontmatter")
			if len(rep.Findings) != 1 {
				return
			}
			for _, sub := range tc.wantSubstrs {
				if !strings.Contains(rep.Findings[0].Text, sub) {
					t.Errorf("finding text = %q, want substring %q", rep.Findings[0].Text, sub)
				}
			}
		})
	}
}
