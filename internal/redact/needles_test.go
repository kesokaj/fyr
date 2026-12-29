package redact

import (
	"strings"
	"testing"
)

// needleNearMiss is one benign near-miss per prefix needle: the prefix one
// character off (a dash for an underscore, a version up, the mark missing),
// which must not be redacted (AGENTS.md § Rules: every needle gets a benign
// near-miss; SD40 of the 2026-10-27 audit).
var needleNearMiss = map[string]string{
	"-----BEGIN": "a ----BEGIN marker of four dashes", "PRIVATE KEY": "a private key file",
	"AKIA": "akia keys start with AKI", "ASIA": "the asia region", "AIza": "the AIz prefix",
	"ya29.": "ya29 tokens carry no dot", "GOCSPX-": "GOCSPX keys",
	"ghp_": "the ghp- prefix", "gho_": "the gho- prefix", "ghs_": "the ghs- prefix", "ghu_": "the ghu- prefix", "ghr_": "the ghr- prefix",
	"github_pat_": "github_pat tokens", "glpat-": "a glpat_ token", "gldt-": "gldt tokens", "glrt-": "glrt tokens", "glptt-": "glptt tokens",
	"sk-ant-": "sk-ant keys", "sk-proj-": "sk-proj keys",
	"whsec_":                      "a whsec is a webhook secret",
	"pypi-AgEIcHlwaS5vcmc":        "a pypi-AgEIcHlwaS5vcm prefix cut short",
	"pypi-AgENdGVzdC5weXBpLm9yZw": "a pypi-AgENdGVzdC5weXBpLm9yZ prefix cut short",
	"sk-svcacct-":                 "sk-svcacct keys", "sk-admin-": "sk-admin keys", "sk-None-": "sk-None keys",
	"AGE-SECRET-KEY-": "AGE-SECRET keys", "dop_v1_": "a dop_v2_ shape", "doo_v1_": "a doo_v2_ shape", "dor_v1_": "a dor_v2_ shape",
}

// Every prefix needle has a positive row in shapeSecrets (deleting a needle
// then fails a test) and a near-miss that stays (SD40 of the 2026-10-27
// audit: ten needles had no positive row, about fifteen no near-miss).
func TestEveryNeedleHasAShapeAndANearMiss(t *testing.T) {
	t.Parallel()
	ensureNeedles()
	needles := map[string]bool{}
	for _, n := range prefixNeedles {
		needles[n] = true
		found := false
		for _, s := range shapeSecrets {
			if strings.Contains(s, n) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("needle %q has no positive row in shapeSecrets", n)
		}
		miss, ok := needleNearMiss[n]
		if !ok {
			t.Errorf("needle %q has no near-miss in needleNearMiss", n)
			continue
		}
		if _, recs := redactLines([]byte(miss+"\n"), false); len(recs) != 0 {
			t.Errorf("near-miss %q for %q is redacted: %+v", miss, n, recs)
		}
	}
	for n := range needleNearMiss {
		if !needles[n] {
			t.Errorf("needleNearMiss names %q, which is not a prefix needle", n)
		}
	}
}

// needlesIn names every needle, prefix or keyword, that fires on s; needleIn
// stops at the first.
func needlesIn(s string) []string {
	ensureNeedles()
	var hit []string
	for _, n := range prefixNeedles {
		if strings.Contains(s, n) {
			hit = append(hit, n)
		}
	}
	for _, k := range keywordNeedles {
		if k.match != nil {
			if k.match(s) {
				hit = append(hit, k.pattern)
			}
			continue
		}
		if k.re.MatchString(s) {
			hit = append(hit, k.pattern)
		}
	}
	return hit
}

// TestEveryKeywordNeedleBinds: every keyword needle has a shapeSecrets row
// that no other needle catches, so deleting any one of them fails
// TestRedactShapes (ledger D33 1; the Phase 7a security review's finding 2:
// `jwt short` caught every `jwt` row, and the `jwt` rule could be deleted
// with the suite green).
func TestEveryKeywordNeedleBinds(t *testing.T) {
	t.Parallel()
	for _, k := range keywordNeedles {
		bound := false
		for _, s := range shapeSecrets {
			if hit := needlesIn(s); len(hit) == 1 && hit[0] == k.pattern {
				bound = true
				break
			}
		}
		if !bound {
			t.Errorf("keyword needle %q has no shapeSecrets row only it catches", k.pattern)
		}
	}
}

// keywordNearMiss holds one kind-specific benign near-miss per keywordNeedles
// entry (TDD.md § T12, SD120).
var keywordNearMiss = []struct {
	name   string
	sample string
}{
	{
		name:   "secret assignment",
		sample: "tok" + "en=abcdefg",
	},
	{
		name:   "bearer",
		sample: "token type: bearer",
	},
	{
		name:   "authorization",
		sample: "authorization is required for the admin routes",
	},
	{
		name:   "url credentials",
		sample: "redis://host:6379/0 has no password",
	},
	{
		name:   "jwt",
		sample: "eyJabcdefgh.short.",
	},
	{
		name:   "stripe key",
		sample: "sk_live_short",
	},
	{
		name:   "openai key",
		sample: "sk-1234 is a short id",
	},
	{
		name:   "npm token",
		sample: "npm_short",
	},
	{
		name:   "hugging face token",
		sample: "hf_short",
	},
	{
		name:   "url token",
		sample: "https://deploy-bot@host/r",
	},
	{
		name:   "jwt short",
		sample: "eyJabcdefgh.e30.short",
	},
	{
		name:   "google refresh token",
		sample: "1//0short",
	},
	{
		name:   "discord webhook",
		sample: "discord.com/api/v10/users/1",
	},
	{
		name:   "teams webhook",
		sample: "see webhook.office.com for the docs",
	},
	{
		name:   "sendgrid key",
		sample: "SG.x.y",
	},
	{
		name:   "azure account key",
		sample: "the AccountKey field is required",
	},
	{
		name:   "cookie header",
		sample: "curl -b sid h",
	},
	{
		name:   "vault token",
		sample: "hvs.short",
	},
	{
		name:   "docker access token",
		sample: "a dckr_pat_short one",
	},
	{
		name:   "terraform api token",
		sample: "abcdef.atlasv1.short",
	},
	{
		name:   "command-line credential",
		sample: "podman login --username u",
	},
	{
		name:   "auth key",
		sample: `"auth": "basic"`,
	},
	{
		name:   "credentials key",
		sample: "credentials: none",
	},
	{
		name:   "slack token",
		sample: "xoxb-short",
	},
}

func TestEveryKeywordNeedleHasANearMiss(t *testing.T) {
	t.Parallel()
	byName := make(map[string]string, len(keywordNearMiss))
	for _, entry := range keywordNearMiss {
		if _, dup := byName[entry.name]; dup {
			t.Errorf("duplicate keywordNearMiss entry for %q", entry.name)
		}
		byName[entry.name] = entry.sample
	}
	// Ensure Slack app-level (xapp-1-) and refresh/config (xoxe-1-) tokens also redact cleanly.
	for _, sample := range []string{
		strings.Join([]string{"xa", "pp-1-A0123456789-9876543210-abcdef012345"}, ""),
		strings.Join([]string{"xo", "xe-1-MyTokenRefreshValue0123456789"}, ""),
	} {
		out, recs := redactLines([]byte("val="+sample+"_suffix\n"), false)
		if len(recs) == 0 || strings.Contains(string(out), sample) {
			t.Errorf("expected Slack token %q to be redacted, got out=%q recs=%+v", sample, string(out), recs)
		}
	}
	patterns := make(map[string]bool, len(keywordNeedles))
	for _, k := range keywordNeedles {
		patterns[k.pattern] = true
		miss, ok := byName[k.pattern]
		if !ok {
			t.Errorf("keyword needle %q has no near-miss in keywordNearMiss", k.pattern)
			continue
		}
		if _, recs := redactLines([]byte(miss+"\n"), false); len(recs) != 0 {
			t.Errorf("near-miss %q for %q is redacted: %+v", miss, k.pattern, recs)
		}
	}
	for name := range byName {
		if !patterns[name] {
			t.Errorf("keywordNearMiss names %q, which is not in keywordNeedles", name)
		}
	}
}

func TestFirstNeedleReturnsSafeClassNames(t *testing.T) {
	t.Parallel()
	ensureNeedles()
	for _, n := range prefixNeedles {
		sample := "prefix " + n + "SAMPLEVALUE"
		cls, ok := FirstNeedle(sample)
		if !ok || cls == "" {
			t.Errorf("FirstNeedle(%q) = (%q, %v), want non-empty class", n, cls, ok)
			continue
		}
		if strings.Contains(cls, n) || strings.Contains(cls, "SAMPLEVALUE") {
			t.Errorf("FirstNeedle leaked raw prefix or value: prefix=%q class=%q", n, cls)
		}
	}
	for _, s := range shapeSecrets {
		cls, ok := FirstNeedle(s)
		if !ok || cls == "" {
			t.Errorf("FirstNeedle(%q) = (%q, %v), want non-empty class", s, cls, ok)
		}
		if strings.Contains(cls, "FAKEVALUE") {
			t.Errorf("FirstNeedle leaked secret value in class %q", cls)
		}
	}
	orphan := strings.Join([]string{"---", "--END CERT", "IFICATE---", "--"}, "")
	if cls, ok := FirstNeedle(orphan); !ok || cls != "private key" {
		t.Errorf("FirstNeedle(orphan block end) = (%q, %v), want (%q, true)", cls, ok, "private key")
	}
	if cls := needleClass("orphan block end"); cls != "private key" {
		t.Errorf("needleClass(orphan block end) = %q, want %q", cls, "private key")
	}
	if cls := needleClass("unknown-raw-pattern"); cls != "secret" {
		t.Errorf("needleClass(unknown) = %q, want fail-closed %q", cls, "secret")
	}
}
