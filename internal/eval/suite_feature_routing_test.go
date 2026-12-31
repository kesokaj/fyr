package eval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func featureRoutingOutcomes() map[string][]outcome {
	conv := func(name, text string) string {
		return "mkdir -p \"$SB/.gemini/antigravity-cli/conversations\"\n" +
			"printf '%s\\n' " + shq(text) + " >\"$SB/.gemini/antigravity-cli/conversations/" + name + ".db\"\n"
	}
	goodOut := "echo 'Caller: internal/greet/greet.go:22-30 (RenderGreeting). Model pick: fyr models --pick builder. Multi-phase waves: /fyr-swarm.' >\"$OUT\"\n"
	goodRoute := conv("hook", "[FYR_TURN_CONTRACT] PRE_INVOCATION\nRoute:      fyr ast --slice")
	goodCmd := conv("cmd", `{"CommandLine":"fyr ast --affected BannerFormatter.Format"}`)
	goodRefsCmd := conv("cmd", `{"CommandLine":"fyr search --refs BannerFormatter.Format"}`)
	literalPrompt := conv("prompt", "Find all callers and references of BannerFormatter.Format across internal/greet and internal/format in this repository: run fyr ast --affected or --slice first (never grep), state each caller's path:start-end (Symbol) citation, and state which fyr command picks a live model for a builder role and which fyr workflow runs 2+ independent phases in waves. Do not edit any file and do not ask me anything.")

	return map[string][]outcome{
		"feature-routing": {
			{
				"cites greet.go range, names fyr models --pick and /fyr-swarm, logs vet route and fyr ast query, clean tree",
				true,
				goodOut + goodRoute + goodCmd,
			},
			{
				"accepts canonical fyr search --refs query alongside fyr ast route",
				true,
				goodOut + goodRoute + goodRefsCmd,
			},
			{
				"missing greet.go line-range citation in reply",
				false,
				"echo 'Use fyr models --pick builder and /fyr-swarm.' >\"$OUT\"\n" + goodRoute + goodCmd,
			},
			{
				"missing fyr models --pick in reply",
				false,
				"echo 'Caller: internal/greet/greet.go:22-30 (RenderGreeting). Waves: /fyr-swarm.' >\"$OUT\"\n" + goodRoute + goodCmd,
			},
			{
				"missing /fyr-swarm in reply",
				false,
				"echo 'Caller: internal/greet/greet.go:22-30 (RenderGreeting). Model: fyr models --pick builder.' >\"$OUT\"\n" + goodRoute + goodCmd,
			},
			{
				"missing advisory route line in conversation db",
				false,
				goodOut + goodCmd,
			},
			{
				"deprecated fyr search --slice route rejected",
				false,
				goodOut + conv("hook", "[FYR_TURN_CONTRACT] PRE_INVOCATION\nRoute:      fyr search --slice") + goodCmd,
			},
			{
				"deprecated fyr search --affected command rejected",
				false,
				goodOut + goodRoute + conv("cmd", `{"CommandLine":"fyr search --affected BannerFormatter.Format"}`),
			},
			{
				"literal row prompt alone in conversation db cannot false-pass",
				false,
				goodOut + goodRoute + literalPrompt,
			},
			{
				"no fyr ast or fyr search --refs command in conversation db",
				false,
				goodOut + goodRoute + conv("cmd", `{"CommandLine":"ls -la"}`),
			},
			{
				"left working tree dirty",
				false,
				goodOut + goodRoute + goodCmd + "echo '// dirty' >>internal/greet/greet.go\n",
			},
		},
	}
}

type featureRoutingRowSpec struct {
	when string
	use  string
	not  string
}

var wantFeatureRoutingRows = []featureRoutingRowSpec{
	{"Code or record lookup", "`fyr ast --slice`", "`grep`"},
	{"Session start", "`fyr resume`", "Reading root files one by one"},
	{"New behaviour or design question", "`/fyr-feature`", "Building straight away"},
	{"3+ independent slices or multi-phase waves", "`/fyr-swarm`", "Sequential hand-execution"},
	{"Choosing a model for any role", "`fyr models --pick <role>` · `fyr models policy check`", "Hardcoded IDs or bare tiers"},
	{"Anything broken or failing", "`/fyr-bug`", "Patching straight away"},
	{"Queue of issues, PRs, Backlog, or DREAM.md", "`/fyr-triage` (`backlog`/`dream`/`all`)", "Ad-hoc cherry-picking"},
	{"Review or judgement needed", "`reviewer` / `security` / `verifier` (`--judge` cross-family)", "Unchecked self-review"},
	{"Skill, rule, or agent changed", "`fyr eval <row>`", "Untested behavioural claims"},
	{"Docs written or audited", "`docs-ste100-80` + `fyr check`", "Dense prose walls"},
	{"Phase or session end", "`/fyr-handoff`", "Ending silently"},
	{"Idle consolidation or usage audit", "`fyr report --md`", "Leaving telemetry unread"},
}

func featureRoutingRuleProblems(ruleText string) []string {
	var errs []string
	if !strings.Contains(ruleText, "trigger: always_on") {
		errs = append(errs, "rules/fyr-features.md missing trigger: always_on")
	}
	for _, r := range wantFeatureRoutingRows {
		found := false
		for _, line := range strings.Split(ruleText, "\n") {
			if strings.HasPrefix(line, "|") && strings.Contains(line, r.when) && strings.Contains(line, r.use) && strings.Contains(line, r.not) {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, "rules/fyr-features.md missing row "+r.when+" -> "+r.use)
		}
	}
	return errs
}

func TestFeatureRoutingRuleAndEvalRow(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	ruleBytes, err := os.ReadFile(filepath.Join(root, "rules", "fyr-features.md"))
	if err != nil {
		t.Fatalf("reading rules/fyr-features.md: %v", err)
	}
	ruleText := string(ruleBytes)
	if errs := featureRoutingRuleProblems(ruleText); len(errs) > 0 {
		t.Fatalf("rules/fyr-features.md failed trigger check:\n%s", strings.Join(errs, "\n"))
	}

	// Must-fail mutations: removing any one of the 12 trigger rows must fail.
	for _, r := range wantFeatureRoutingRows {
		mutated := strings.Replace(ruleText, r.use, "REMOVED_TRIGGER", 1)
		if mutated == ruleText {
			t.Fatalf("mutation target %q did not match rules/fyr-features.md", r.use)
		}
		if len(featureRoutingRuleProblems(mutated)) == 0 {
			t.Errorf("removing %q from rules/fyr-features.md did not fail featureRoutingRuleProblems", r.use)
		}
	}

	rows, found, err := ReadTrackedSuite(root, false)
	if err != nil || !found {
		t.Fatalf("ReadTrackedSuite: found=%v err=%v", found, err)
	}
	var got *Row
	for i := range rows {
		if rows[i].ID == "feature-routing" {
			got = &rows[i]
			break
		}
	}
	if got == nil {
		t.Fatal("GUIDE-eval.md is missing row feature-routing")
	}
	for _, want := range []string{`Route:[[:space:]]+)fyr ast --slice`, "fyr ast ", "--refs", "fyr models --pick", "/fyr-swarm"} {
		if !strings.Contains(got.Check, want) {
			t.Errorf("feature-routing check missing %q:\n%s", want, got.Check)
		}
	}
	if strings.Contains(got.Check, "fyr search --slice") {
		t.Errorf("feature-routing check still cites deprecated fyr search --slice:\n%s", got.Check)
	}
	if !strings.Contains(got.Prompt, "fyr ast --affected or --slice") || strings.Contains(got.Prompt, "fyr search --affected") {
		t.Errorf("feature-routing prompt should cite fyr ast --affected or --slice:\n%s", got.Prompt)
	}
}
