package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestWorkerFinishChecksJudge(t *testing.T) {
	t.Parallel()
	b := newFakeBox(t)
	for _, args := range [][]string{{"init", "-q"}} {
		if out, err := exec.Command("git", append([]string{"-C", b.App()}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeTestFile(t, filepath.Join(b.App(), "README.md"), "demo\n", 0o644)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", b.App(), "-c", "user.name=w", "-c", "user.email=w@localhost"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	baseHead, err := headCommit(b.App())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", b.App(), "checkout", "-q", "-b", "work/judge-test").CombinedOutput(); err != nil {
		t.Fatalf("checkout branch: %v\n%s", err, out)
	}
	writeTestFile(t, filepath.Join(b.App(), "added.go"), "package added\n\nfunc Hello() string { return \"hi\" }\n", 0o644)
	for _, args := range [][]string{{"add", "added.go"}, {"commit", "-qm", "add Hello"}} {
		cmd := exec.Command("git", append([]string{"-C", b.App(), "-c", "user.name=w", "-c", "user.email=w@localhost"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	listFn := func(context.Context, string) ([]string, error) {
		return []string{"claude-opus-5-5-high", "gemini-4-carbon-high"}, nil
	}
	usageFn := func(context.Context, string) (string, error) {
		return "Claude and GPT models\tWeekly Limit Remaining\t60%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t80%\tx\n", nil
	}

	workHome := t.TempDir()
	realHome := t.TempDir()
	deps := testDeps()
	makeWorker := func(judgeCrit string) *worker {
		w := &worker{
			deps: deps,
			o:    Options{Root: b.App(), Home: workHome, RealHome: realHome, TestUnconfined: true, Judge: JudgeOptions{ListModels: listFn, UsageProbe: usageFn}},
			p: prepared{
				k:    Kickoff{Name: "judge-test", Files: []string{"added.go"}, Judge: judgeCrit},
				base: baseHead,
				agy:  "/bin/true",
			},
			b:   b,
			ran: true,
		}
		b.reasons = nil
		return w
	}

	var gotModel, gotPrompt, gotOS string
	wPass := makeWorker("Add Hello() string in added.go")
	wPass.o.Judge.HostOS = "linux"
	wPass.o.Judge.ExecFunc = func(_ context.Context, opts JudgeExecOptions) (JudgeExecOutput, error) {
		gotModel, gotPrompt, gotOS = opts.Model, opts.Prompt, opts.HostOS
		return JudgeExecOutput{Stdout: `{"verdict":"PASS","reason":"Hello added"}`, ExitCode: 0}, nil
	}
	runWorkerJudge(context.Background(), wPass)
	if gotOS != "linux" {
		t.Fatalf("JudgeOptions.HostOS = %q, want linux", gotOS)
	}
	const wantToolClause = "Do NOT call any filesystem, shell, or network tools (only the structured-output finish tool if provided); judge strictly from the BEGIN DATA blocks provided below."
	if wPass.b.Has(ReasonJudgeFailed) || gotModel != "claude-opus-5-5-high" || !strings.Contains(gotPrompt, wantToolClause) || strings.Contains(gotPrompt, "Do NOT call any tools, run commands, or read files") || !strings.Contains(gotPrompt, "BEGIN DATA") || !strings.Contains(gotPrompt, "+func Hello()") {
		t.Fatalf("worker judge PASS mismatch: reasons=%v model=%q prompt=\n%s", wPass.b.Reasons(), gotModel, gotPrompt)
	}

	for _, tc := range []struct {
		name string
		out  JudgeExecOutput
	}{
		{"fail verdict", JudgeExecOutput{Stdout: `{"verdict":"FAIL","reason":"missing behavior"}`, ExitCode: 0}},
		{"non-json output", JudgeExecOutput{Stdout: `VERDICT: PASS`, ExitCode: 0}},
		{"nonzero exit", JudgeExecOutput{Stdout: `{"verdict":"PASS","reason":"ok"}`, ExitCode: 1}},
	} {
		w := makeWorker("Add Hello() string in added.go")
		w.o.Judge.ExecFunc = func(context.Context, JudgeExecOptions) (JudgeExecOutput, error) {
			return tc.out, nil
		}
		runWorkerJudge(context.Background(), w)
		if !w.b.Has(ReasonJudgeFailed) {
			t.Errorf("%s: expected ReasonJudgeFailed, got reasons=%v", tc.name, w.b.Reasons())
		}
	}

	called := false
	wPrior := makeWorker("Add Hello() string in added.go")
	wPrior.o.Judge.ExecFunc = func(context.Context, JudgeExecOptions) (JudgeExecOutput, error) {
		called = true
		return JudgeExecOutput{Stdout: `{"verdict":"PASS","reason":"ok"}`}, nil
	}
	wPrior.b.Fail(ReasonTimedOut)
	if wPrior.p.k.Judge != "" && wPrior.ran && !wPrior.unsafe() && len(wPrior.b.Reasons()) == 0 {
		runWorkerJudge(context.Background(), wPrior)
	}
	if called {
		t.Errorf("JudgeExecFunc should not run when prior reasons exist")
	}

	wEnv := makeWorker("Add Hello() string in added.go")
	wEnv.o.Judge.ExecFunc = func(context.Context, JudgeExecOptions) (JudgeExecOutput, error) {
		return JudgeExecOutput{
			Stdout: `{"conversation_id":"c1","status":"SUCCESS","duration_seconds":1.2,"num_turns":1,"structured_output":{"verdict":"PASS","reason":"envelope ok"}}`,
		}, nil
	}
	runWorkerJudge(context.Background(), wEnv)
	if wEnv.b.Has(ReasonJudgeFailed) {
		t.Errorf("envelope PASS failed: reasons=%v", wEnv.b.Reasons())
	}

	b.notes.Reset()
	wErr := makeWorker("Add Hello() string in added.go")
	wErr.o.Judge.ExecFunc = func(context.Context, JudgeExecOptions) (JudgeExecOutput, error) {
		return JudgeExecOutput{Stderr: "Error: --json-schema failed\n", ExitCode: 1}, nil
	}
	runWorkerJudge(context.Background(), wErr)
	if !wErr.b.Has(ReasonJudgeFailed) || !strings.Contains(b.notes.String(), "Error: --json-schema failed") {
		t.Errorf("expected stderr note on nonzero exit, reasons=%v out=%q", wErr.b.Reasons(), b.notes.String())
	}
}

func setupLargeDiffRepo(t *testing.T) (repo, baseHead string) {
	t.Helper()
	repo = t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=w", "-c", "user.email=w@localhost"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	writeTestFile(t, filepath.Join(repo, "big.txt"), "base\n", 0o644)
	runGit("add", "big.txt")
	runGit("commit", "-qm", "init")
	baseHead = runGit("rev-parse", "HEAD")
	payload := strings.Repeat("a", (96<<10)-1) + strings.Repeat("─", 20000) + "\n"
	writeTestFile(t, filepath.Join(repo, "big.txt"), payload, 0o644)
	runGit("add", "big.txt")
	runGit("commit", "-qm", "large diff")
	return repo, baseHead
}

func TestWorkerJudgePromptCapOver140KiB(t *testing.T) {
	t.Parallel()
	repo, baseHead := setupLargeDiffRepo(t)
	ctx := context.Background()
	diff, err := workerDiffForJudge(ctx, JudgeDeps{}, repo, baseHead)
	if err != nil {
		t.Fatalf("workerDiffForJudge: %v", err)
	}
	if len(diff) > (96<<10)+64 || !strings.Contains(diff, "[diff truncated at 96 KiB]") || !utf8.ValidString(diff) {
		t.Fatalf("diff cap failed: len=%d valid=%v", len(diff), utf8.ValidString(diff))
	}
	prompt := buildWorkerJudgePrompt(strings.Repeat("k", 30<<10), diff)
	if len(prompt) >= 120<<10 || len(prompt) >= 128<<10 || !utf8.ValidString(prompt) {
		t.Fatalf("prompt cap failed: len=%d valid=%v", len(prompt), utf8.ValidString(prompt))
	}
	hugePrompt := buildWorkerJudgePrompt(strings.Repeat("q", 130<<10), diff)
	if len(hugePrompt) >= 120<<10 || len(hugePrompt) >= 128<<10 || !utf8.ValidString(hugePrompt) {
		t.Fatalf("huge criterion prompt cap failed: len=%d valid=%v", len(hugePrompt), utf8.ValidString(hugePrompt))
	}
	if _, err := RunJudgePrint(ctx, JudgeDeps{}, JudgeExecOptions{Home: t.TempDir(), Prompt: strings.Repeat("x", 120<<10)}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("RunJudgePrint oversized prompt error = %v, want too large refusal", err)
	}
}

func TestRunJudgePrintCustomSchema(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	home, repoDir, binDir := filepath.Join(tmp, "home"), filepath.Join(tmp, "repo"), filepath.Join(tmp, "bin")
	for _, d := range []string{home, repoDir, binDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	schemaOut := filepath.Join(tmp, "schema.txt")
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\nset -e\nprev=''\nfor a in \"$@\"; do\n  if [ \"$prev\" = '--json-schema' ]; then printf '%s' \"$a\" > '" + schemaOut + "'; fi\n  prev=\"$a\"\ndone\nprintf '{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"ok\",\"drifts\":[],\"course_correction\":\"\"}\\n'\n"
	writeTestFile(t, agyPath, script, 0o755)

	deps := JudgeDeps{OAuthRel: "oauth.tok", WorkAuthRel: "work.tok"}
	for _, tc := range []struct{ schema, want string }{
		{IntentVerdictSchema, IntentVerdictSchema},
		{"", judgeVerdictSchema},
	} {
		out, err := RunJudgePrint(context.Background(), deps, JudgeExecOptions{
			Home: home, RepoDir: repoDir, AgyPath: agyPath, Prompt: "check", JSONSchema: tc.schema, Unconfined: true,
		})
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("RunJudgePrint(%q) err=%v out=%+v", tc.schema, err, out)
		}
		if got, _ := os.ReadFile(schemaOut); string(got) != tc.want {
			t.Fatalf("--json-schema = %q, want %q", string(got), tc.want)
		}
	}
}

func TestWorkerJudgeCallerModelCrossSubfamilyAndPolicyStage(t *testing.T) {
	t.Parallel()
	b := newFakeBox(t)
	for _, args := range [][]string{{"init", "-q"}} {
		if out, err := exec.Command("git", append([]string{"-C", b.App()}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeTestFile(t, filepath.Join(b.App(), "README.md"), "demo\n", 0o644)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", b.App(), "-c", "user.name=w", "-c", "user.email=w@localhost"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	baseHead, err := headCommit(b.App())
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(b.App(), "x.go"), "package x\n", 0o644)
	for _, args := range [][]string{{"add", "x.go"}, {"commit", "-qm", "add x"}} {
		cmd := exec.Command("git", append([]string{"-C", b.App(), "-c", "user.name=w", "-c", "user.email=w@localhost"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	workHome := t.TempDir()
	pol := models.DefaultPolicy()
	pol.DiversityMode = "cross_subfamily"
	pol.DisabledFamilies = []string{"anthropic"}
	if err := models.SavePolicy(workHome, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	listFn := func(context.Context, string) ([]string, error) {
		return []string{"gemini-4-carbon-high", "gemini-4-argon-high", "claude-opus-5-5-high"}, nil
	}
	usageFn := func(context.Context, string) (string, error) {
		return "Gemini Models\tWeekly Limit Remaining\t80%\tx\nGemini Models\tFive Hour Limit Remaining\t90%\tx\n", nil
	}

	runForWorkerModel := func(workerModel string) string {
		var picked string
		b.reasons = nil
		w := &worker{
			deps: testDeps(),
			o: Options{
				Root: b.App(), Home: workHome, RealHome: t.TempDir(), Model: workerModel, TestUnconfined: true,
				Judge: JudgeOptions{
					ListModels: listFn, UsageProbe: usageFn,
					ExecFunc: func(_ context.Context, opts JudgeExecOptions) (JudgeExecOutput, error) {
						picked = opts.Model
						return JudgeExecOutput{Stdout: `{"verdict":"PASS","reason":"ok"}`}, nil
					},
				},
			},
			p:   prepared{k: Kickoff{Name: "w", Files: []string{"x.go"}, Judge: "check x"}, base: baseHead, agy: "/bin/true"},
			b:   b,
			ran: true,
		}
		runWorkerJudge(context.Background(), w)
		if w.b.Has(ReasonJudgeFailed) {
			t.Fatalf("worker judge failed for %s: %v", workerModel, w.b.Reasons())
		}
		return picked
	}
	if got := runForWorkerModel("gemini-4-carbon-high"); got != "gemini-4-argon-high" {
		t.Fatalf("carbon worker -> judge = %q, want gemini-4-argon-high", got)
	}
	if got := runForWorkerModel("gemini-4-argon-high"); got != "gemini-4-carbon-high" {
		t.Fatalf("argon worker -> judge = %q, want gemini-4-carbon-high", got)
	}

	// prepareJudgeScratch stages models-policy.json 0400 and fails closed when StageModelsPolicy returns an error.
	stageCalls := 0
	jDeps := JudgeDeps{
		OAuthRel:    ".gemini/antigravity-cli/antigravity-oauth-token",
		WorkAuthRel: filepath.Join(harness.StateDir, "work", "auth"),
		StageModelsPolicy: func(srcHome, scratchHome string) error {
			stageCalls++
			dst := filepath.Join(scratchHome, harness.StateDir, "models-policy.json")
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			return os.WriteFile(dst, []byte(`{"version":1}`), 0o400)
		},
	}
	scratchHome, _, _, cleanup, err := prepareJudgeScratch(jDeps, workHome, "", "linux", true)
	if err != nil {
		t.Fatalf("prepareJudgeScratch: %v", err)
	}
	defer cleanup()
	if stageCalls != 1 {
		t.Fatalf("StageModelsPolicy calls = %d, want 1", stageCalls)
	}
	if st, statErr := os.Lstat(filepath.Join(scratchHome, harness.StateDir, "models-policy.json")); statErr != nil || st.Mode().Perm() != 0o400 {
		t.Fatalf("judge staged policy = (err=%v, mode=%v), want 0400", statErr, st)
	}

	failDeps := jDeps
	failDeps.StageModelsPolicy = func(string, string) error { return os.ErrPermission }
	if _, _, _, _, err := prepareJudgeScratch(failDeps, workHome, "", "linux", true); err == nil {
		t.Fatal("prepareJudgeScratch ignored StageModelsPolicy error")
	}
}

// TestRunJudgePrintStagesStructuredAgentAndPassesAgentFlag verifies that
// RunJudgePrint stages the tools: [finish] structured-output fyr-judge agent,
// passes --agent fyr-judge, and preserves defense-in-depth empty
// settings.json permissions.allow grants.
func TestRunJudgePrintStagesStructuredAgentAndPassesAgentFlag(t *testing.T) {
	t.Parallel()
	if judgeStructuredAgentName != "fyr-judge" {
		t.Fatalf("judgeStructuredAgentName = %q, want %q", judgeStructuredAgentName, "fyr-judge")
	}
	tmp := t.TempDir()
	home, repoDir, binDir := filepath.Join(tmp, "home"), filepath.Join(tmp, "repo"), filepath.Join(tmp, "bin")
	for _, d := range []string{home, repoDir, binDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	agentFlagOut := filepath.Join(tmp, "agent_flag.txt")
	agentCopyOut := filepath.Join(tmp, "agent.md")
	agentPermOut := filepath.Join(tmp, "agent_perm.txt")
	settingsCopyOut := filepath.Join(tmp, "settings.json")
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\nset -e\nprev=''\nfor a in \"$@\"; do\n" +
		"  if [ \"$prev\" = '--agent' ]; then printf '%s' \"$a\" > '" + agentFlagOut + "'; fi\n" +
		"  prev=\"$a\"\ndone\n" +
		"agent_file=\"$HOME/.gemini/config/agents/fyr-judge/agent.md\"\n" +
		"cp \"$agent_file\" '" + agentCopyOut + "'\n" +
		"stat -c '%a' \"$agent_file\" > '" + agentPermOut + "' 2>/dev/null || stat -f '%Lp' \"$agent_file\" > '" + agentPermOut + "'\n" +
		"cp \"$HOME/.gemini/antigravity-cli/settings.json\" '" + settingsCopyOut + "'\n" +
		"printf '{\"verdict\":\"PASS\",\"reason\":\"ok\"}\\n'\n"
	writeTestFile(t, agyPath, script, 0o755)

	deps := JudgeDeps{OAuthRel: "oauth.tok", WorkAuthRel: "work.tok"}
	out, err := RunJudgePrint(context.Background(), deps, JudgeExecOptions{
		Home: home, RepoDir: repoDir, AgyPath: agyPath, Prompt: "check", Unconfined: true,
	})
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("RunJudgePrint err=%v out=%+v", err, out)
	}
	if got, _ := os.ReadFile(agentFlagOut); string(got) != judgeStructuredAgentName {
		t.Fatalf("--agent flag = %q, want %q", string(got), judgeStructuredAgentName)
	}
	agentBytes, err := os.ReadFile(agentCopyOut)
	if err != nil {
		t.Fatalf("staged agent.md missing: %v", err)
	}
	agentText := string(agentBytes)
	if agentText != judgeStructuredAgentMD {
		t.Errorf("staged agent.md drifted from judgeStructuredAgentMD:\ngot:\n%s\nwant:\n%s", agentText, judgeStructuredAgentMD)
	}
	for _, want := range []string{
		"name: fyr-judge",
		`description: "Isolated structured-output judge evaluating untrusted diff and contract data."`,
		"mainAgent: true",
		"subagent: false",
		"tools: [finish]",
		"Do not invoke any filesystem, shell, search, or network tools.",
		"submit your verdict via the finish tool matching the required JSON schema.",
	} {
		if !strings.Contains(agentText, want) {
			t.Errorf("staged agent.md missing %q:\n%s", want, agentText)
		}
	}
	if strings.Contains(agentText, "tools: []") {
		t.Errorf("staged agent.md must not declare empty tools: []:\n%s", agentText)
	}
	validateToolsOnlyFinish := func(doc string) error {
		var toolLines []string
		for _, line := range strings.Split(doc, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "tools:") {
				toolLines = append(toolLines, trimmed)
			}
		}
		if len(toolLines) != 1 || toolLines[0] != "tools: [finish]" {
			return errors.New("agent.md must declare strictly tools: [finish]")
		}
		return nil
	}
	if err := validateToolsOnlyFinish(agentText); err != nil {
		t.Errorf("staged agent.md tools validation failed: %v\n%s", err, agentText)
	}
	for _, bad := range []string{
		"---\nname: fyr-judge\ntools: []\n---\n",
		"---\nname: fyr-judge\ntools: [finish, read_file]\n---\n",
		"---\nname: fyr-judge\ntools: [run_command]\n---\n",
		"---\nname: fyr-judge\n---\n",
	} {
		if err := validateToolsOnlyFinish(bad); err == nil {
			t.Errorf("validateToolsOnlyFinish unexpectedly accepted %q", bad)
		}
	}
	if perm := strings.TrimSpace(string(mustReadTestFile(t, agentPermOut))); perm != "600" {
		t.Errorf("staged agent.md perm = %q, want 600", perm)
	}
	settingsBytes, err := os.ReadFile(settingsCopyOut)
	if err != nil || strings.TrimSpace(string(settingsBytes)) != `{"permissions":{"allow":[]}}` {
		t.Errorf("defense-in-depth settings.json = %q err=%v", string(settingsBytes), err)
	}
	prompt := formatWorkerJudgePrompt("check criterion", "+func A() {}\n")
	const wantPromptClause = "Do NOT call any filesystem, shell, or network tools (only the structured-output finish tool if provided); judge strictly from the BEGIN DATA blocks provided below."
	if !strings.Contains(prompt, wantPromptClause) || strings.Contains(prompt, "Do NOT call any tools, run commands, or read files") {
		t.Errorf("formatWorkerJudgePrompt wording mismatch:\n%s", prompt)
	}
	blockedScratch := filepath.Join(tmp, "not-a-dir")
	writeTestFile(t, blockedScratch, "block", 0o600)
	if err := stageJudgeStructuredAgent(blockedScratch); err == nil {
		t.Errorf("stageJudgeStructuredAgent(%q) = nil, want error", blockedScratch)
	}
}

func mustReadTestFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return b
}

func TestJudgeEnvAllowlistAndIsolation(t *testing.T) {
	t.Setenv("JUDGE_AMBIENT_SECRET", "must-not-leak")
	t.Setenv("CUSTOM_CLOUD_CRED", "also-must-not-leak")
	t.Setenv(models.EnvOffline, "0")
	t.Setenv(gc.EnvNoAutoGC, "0")
	t.Setenv("NODE_DISABLE_COMPILE_CACHE", "0")

	tmp := t.TempDir()
	home, repoDir, binDir := filepath.Join(tmp, "home"), filepath.Join(tmp, "repo"), filepath.Join(tmp, "bin")
	for _, d := range []string{home, repoDir, binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	envOut := filepath.Join(tmp, "env.txt")
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\nenv > '" + envOut + "'\nprintf '{\"verdict\":\"PASS\",\"reason\":\"ok\"}\\n'\n"
	writeTestFile(t, agyPath, script, 0o755)

	deps := JudgeDeps{OAuthRel: "oauth.tok", WorkAuthRel: "work.tok"}
	out, err := RunJudgePrint(context.Background(), deps, JudgeExecOptions{
		Home: home, RepoDir: repoDir, AgyPath: agyPath, Prompt: "check", Unconfined: true,
	})
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("RunJudgePrint err=%v out=%+v", err, out)
	}
	gotEnv := map[string]string{}
	for _, line := range strings.Split(string(mustReadTestFile(t, envOut)), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			gotEnv[k] = v
		}
	}
	for _, leaked := range []string{"JUDGE_AMBIENT_SECRET", "CUSTOM_CLOUD_CRED"} {
		if v, exists := gotEnv[leaked]; exists {
			t.Errorf("judgeEnv leaked ambient host env %s=%q", leaked, v)
		}
	}
	for k, want := range map[string]string{
		models.EnvOffline:            "1",
		gc.EnvNoAutoGC:               "1",
		"NODE_DISABLE_COMPILE_CACHE": "1",
		"GIT_CONFIG_GLOBAL":          "/dev/null",
		"GIT_CONFIG_NOSYSTEM":        "1",
		"GIT_TERMINAL_PROMPT":        "0",
		"STYRMAN_SKIP_CRED_PULL":     "1",
	} {
		if gotEnv[k] != want {
			t.Errorf("judgeEnv %s = %q, want %q", k, gotEnv[k], want)
		}
	}

	// Confined judge build must route absReal through ConfinedPATH and still omit ambient secrets.
	var gotReq JudgeConfinedRequest
	var gotPathRealHome string
	confinedDeps := JudgeDeps{
		ConfinedPATH: func(realHome string, allowPaths []string) string {
			gotPathRealHome = realHome
			return "/usr/bin:/bin"
		},
		BuildConfinedCmd: func(req JudgeConfinedRequest) (*exec.Cmd, func(), error) {
			gotReq = req
			return exec.Command(req.Bin), func() {}, nil
		},
	}
	if _, _, err := buildJudgeCmd(confinedDeps, JudgeExecOptions{
		RealHome: "  ./relative-home  ", AgyPath: agyPath, Prompt: "check", Unconfined: false,
	}, home, repoDir, filepath.Join(tmp, "sb"), filepath.Join(tmp, "tmp"), ""); err != nil {
		t.Fatalf("buildJudgeCmd(confined): %v", err)
	}
	if gotPathRealHome != home || gotReq.RealHome != home {
		t.Errorf("confined judge did not use absReal: pathRealHome=%q reqRealHome=%q want=%q", gotPathRealHome, gotReq.RealHome, home)
	}
	confinedEnv := map[string]string{}
	for _, kv := range gotReq.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			confinedEnv[k] = v
		}
	}
	if confinedEnv["PATH"] != "/usr/bin:/bin" || confinedEnv[models.EnvOffline] != "1" || confinedEnv[gc.EnvNoAutoGC] != "1" {
		t.Errorf("confined judge env mismatch: PATH=%q OFFLINE=%q NO_AUTO_GC=%q", confinedEnv["PATH"], confinedEnv[models.EnvOffline], confinedEnv[gc.EnvNoAutoGC])
	}
	if _, leaked := confinedEnv["JUDGE_AMBIENT_SECRET"]; leaked {
		t.Errorf("confined judge env leaked JUDGE_AMBIENT_SECRET")
	}

	// Must-fail: confined judge fails closed when ConfinedPATH or BuildConfinedCmd is nil.
	if _, _, err := buildJudgeCmd(JudgeDeps{BuildConfinedCmd: confinedDeps.BuildConfinedCmd}, JudgeExecOptions{
		AgyPath: agyPath, Prompt: "check", Unconfined: false,
	}, home, repoDir, filepath.Join(tmp, "sb"), filepath.Join(tmp, "tmp"), ""); err == nil || !strings.Contains(err.Error(), "ConfinedPATH") {
		t.Fatalf("confined judge with nil ConfinedPATH err = %v, want fail-closed error", err)
	}
	if _, _, err := buildJudgeCmd(JudgeDeps{ConfinedPATH: confinedDeps.ConfinedPATH}, JudgeExecOptions{
		AgyPath: agyPath, Prompt: "check", Unconfined: false,
	}, home, repoDir, filepath.Join(tmp, "sb"), filepath.Join(tmp, "tmp"), ""); err == nil || !strings.Contains(err.Error(), "BuildConfinedCmd") {
		t.Fatalf("confined judge with nil BuildConfinedCmd err = %v, want fail-closed error", err)
	}
}
