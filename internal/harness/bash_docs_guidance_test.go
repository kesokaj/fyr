package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type guidanceRule struct {
	rel          string
	sectionStart string
	sectionEnd   string
	want         []string
	forbid       []string
}

func guidanceScope(path, text, start, end string) (string, error) {
	if start == "" {
		return text, nil
	}
	idx := strings.Index(text, start)
	if idx < 0 {
		return "", fmt.Errorf("%s missing section %q", path, start)
	}
	sub := text[idx:]
	if end != "" {
		endIdx := strings.Index(sub, end)
		if endIdx < 0 {
			return "", fmt.Errorf("%s missing section end %q", path, end)
		}
		sub = sub[:endIdx]
	}
	return sub, nil
}

func checkGuidanceRule(text string, rule guidanceRule) error {
	scope, err := guidanceScope(rule.rel, text, rule.sectionStart, rule.sectionEnd)
	if err != nil {
		return err
	}
	var missing []string
	for _, tok := range rule.want {
		if !strings.Contains(scope, tok) {
			missing = append(missing, tok)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s missing required guidance: %s", rule.rel, strings.Join(missing, ", "))
	}
	lower := strings.ToLower(scope)
	for _, tok := range rule.forbid {
		if strings.Contains(lower, strings.ToLower(tok)) {
			return fmt.Errorf("%s contains forbidden token %q", rule.rel, tok)
		}
	}
	return nil
}

func bashDocsGuidanceRules() []guidanceRule {
	return []guidanceRule{
		{
			rel: filepath.Join("skills", "bash", "SKILL.md"),
			want: []string{
				"--json", "--help", "PRAGMA table_info", "python3 - <<'PY'",
				"jq", "fyr search", "StartLine", "EndLine",
				"./references/installer-and-privilege-hardening.md",
			},
			forbid: []string{"[redacted"},
		},
		{
			rel:    filepath.Join("skills", "bash", "references", "bash-fundamentals.md"),
			want:   []string{`ps -o stat= -p "$pid"`, "Z*", `wait "$pid"`},
			forbid: []string{"[redacted"},
		},
		{
			rel: filepath.Join("skills", "bash", "references", "installer-and-privilege-hardening.md"),
			want: []string{
				"read -r", "<<<", "tar -tvzf", "install -d -m 0700",
				"sudo -k", "shopt -u patsub_replacement", "https://", "sha256sum",
			},
			forbid: []string{"[redacted"},
		},
		{
			rel:          "README.md",
			sectionStart: "## First 5 Minutes",
			sectionEnd:   "## Top-10 Daily CLI Commands",
			want:         []string{"fyr ast --contracts"},
			forbid:       []string{"[redacted"},
		},
		{
			rel:          filepath.Join("docs", "deploy.md"),
			sectionStart: "## Prerequisites",
			sectionEnd:   "## Local build and install",
			want:         []string{"Ubuntu 26.04", "kernel.apparmor_restrict_unprivileged_userns=0", "AppArmor"},
			forbid:       []string{"[redacted"},
		},
	}
}

func TestBashSkillAndDocsGuidance(t *testing.T) {
	t.Parallel()
	for _, rule := range bashDocsGuidanceRules() {
		t.Run(rule.rel, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("..", "..", rule.rel))
			if err != nil {
				t.Fatalf("reading %s: %v", rule.rel, err)
			}
			if err := checkGuidanceRule(string(raw), rule); err != nil {
				t.Fatal(err)
			}
		})
	}
	runBashDocsGuidanceNegatives(t)
}

func runBashDocsGuidanceNegatives(t *testing.T) {
	t.Helper()
	negatives := []struct {
		name string
		text string
		rule guidanceRule
	}{
		{
			name: "missing_zombie_check",
			text: `while kill -0 "$pid" 2>/dev/null; do sleep 1; done; wait "$pid"`,
			rule: guidanceRule{rel: "timeout", want: []string{`ps -o stat= -p "$pid"`, "Z*"}},
		},
		{
			name: "redacted_placeholder_rejected",
			text: "install -d -m 0700\n[redacted by fyr]\n",
			rule: guidanceRule{rel: "installer", want: []string{"install -d -m 0700"}, forbid: []string{"[redacted"}},
		},
		{
			name: "contracts_outside_first_5_minutes",
			text: "## First 5 Minutes\nfyr ast --slice x\n## Top-10 Daily CLI Commands\nfyr ast --contracts x\n",
			rule: guidanceRule{
				rel:          "README.md",
				sectionStart: "## First 5 Minutes",
				sectionEnd:   "## Top-10 Daily CLI Commands",
				want:         []string{"fyr ast --contracts"},
			},
		},
		{
			name: "missing_apparmor_sysctl",
			text: "## Prerequisites\n- Go 1.24.4+\n## Local build and install\n",
			rule: guidanceRule{
				rel:          "docs/deploy.md",
				sectionStart: "## Prerequisites",
				sectionEnd:   "## Local build and install",
				want:         []string{"kernel.apparmor_restrict_unprivileged_userns=0"},
			},
		},
		{
			name: "missing_section_end",
			text: "## First 5 Minutes\nfyr ast --contracts x\n## Renamed Heading\n",
			rule: guidanceRule{
				rel:          "README.md",
				sectionStart: "## First 5 Minutes",
				sectionEnd:   "## Top-10 Daily CLI Commands",
				want:         []string{"fyr ast --contracts"},
			},
		},
	}
	for _, tc := range negatives {
		t.Run("must_fail_"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkGuidanceRule(tc.text, tc.rule); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
