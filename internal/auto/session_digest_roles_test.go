package auto

import (
	"strings"
	"testing"
)

func TestSessionDigestResolveStepRoleSkipsGenericThoughtAndSystem(t *testing.T) {
	t.Parallel()
	lines := []string{
		`{"type":"GENERIC","role":"thought","content":"internal thought leak"}`,
		`{"type":"GENERIC","role":"thinking","content":"internal thinking leak"}`,
		`{"type":"GENERIC","role":"system","content":"system prompt leak"}`,
		`{"type":"GENERIC","source":"SYSTEM","content":"system source leak"}`,
		`{"type":"GENERIC","role":"user","content":"Implement feature X"}`,
		`{"type":"GENERIC","role":"assistant","content":"Implemented feature X cleanly"}`,
	}
	d := buildSessionDigest("sess-role-filter", "antigravity sess-role-filter", strings.Join(lines, "\n"))
	joined := strings.Join([]string{d.Request, d.Outcome, strings.Join(d.Errors, " "), strings.Join(d.Decisions, " ")}, "\n")
	for _, leak := range []string{"internal thought leak", "internal thinking leak", "system prompt leak", "system source leak"} {
		if strings.Contains(joined, leak) {
			t.Errorf("digest leaked skipped/thinking step %q:\n%+v", leak, d)
		}
	}
	if !strings.Contains(d.Request, "Implement feature X") {
		t.Errorf("Request = %q, want user request preserved", d.Request)
	}
	if !strings.Contains(d.Outcome, "Implemented feature X cleanly") {
		t.Errorf("Outcome = %q, want assistant outcome preserved", d.Outcome)
	}
}

func TestSessionDigestChecksFailReIncludesDenied(t *testing.T) {
	t.Parallel()
	if !isErrorLine("> **Checks:** go test passed; tool call denied") {
		t.Error("isErrorLine should flag a Checks line containing denied")
	}
	if isErrorLine("> **Checks:** go test passed; no denied calls") {
		t.Error("isErrorLine should exclude a Checks line with negated 'no denied'")
	}
}
