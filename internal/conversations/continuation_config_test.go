package conversations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContinuationConfigStrictDecodeAndBounds(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	// Missing file returns found=false, err=nil.
	if _, found, err := LoadContinuationConfig(home); err != nil || found {
		t.Fatalf("missing config = (%v, %v), want (false, nil)", found, err)
	}

	// Valid full config round-trip with 0600 permissions.
	proj := t.TempDir()
	enabledTrue := true
	hops := 8
	preCompact := false
	phaseBound := true
	archParent := true
	want := DefaultContinuationConfig()
	want.Enabled = true
	want.MaxHops = 10
	want.ModelPolicy = "pick"
	want.DefaultModel = "gemini-4-neon-high"
	want.DefaultRole = "planner"
	want.Projects = map[string]ContinuationProjectConfig{
		CanonicalProjectRoot(proj): {
			Enabled:         &enabledTrue,
			MaxHops:         &hops,
			OnPreCompact:    &preCompact,
			OnPhaseBoundary: &phaseBound,
			ArchiveParent:   &archParent,
		},
	}
	if err := SaveContinuationConfig(home, want); err != nil {
		t.Fatalf("SaveContinuationConfig: %v", err)
	}
	info, err := os.Stat(ContinuationConfigPath(home))
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("config perm = %o, want 0600", perm)
	}

	got, found, err := LoadContinuationConfig(home)
	if err != nil || !found {
		t.Fatalf("LoadContinuationConfig = (%+v, %v, %v)", got, found, err)
	}
	if !got.Enabled || got.MaxHops != 10 || got.ModelPolicy != "pick" || got.DefaultModel != "gemini-4-neon-high" {
		t.Errorf("loaded config mismatch: %+v", got)
	}
	pGot, ok := got.Projects[CanonicalProjectRoot(proj)]
	if !ok || pGot.Enabled == nil || !*pGot.Enabled || pGot.MaxHops == nil || *pGot.MaxHops != 8 || pGot.OnPreCompact == nil || *pGot.OnPreCompact {
		t.Errorf("loaded project config mismatch: %+v (ok=%v)", pGot, ok)
	}

	// Must-fail JSON inputs: unknown keys, duplicates, nulls, trailing tokens, out-of-range bounds, bad policy.
	badCases := map[string]string{
		"not object":         `[]`,
		"unknown key":        `{"enabled":true,"extra":1}`,
		"duplicate key":      `{"enabled":true,"enabled":false}`,
		"null enabled":       `{"enabled":null}`,
		"null projects":      `{"enabled":true,"projects":null}`,
		"trailing tokens":    `{"enabled":true}{}`,
		"max_hops too low":   `{"enabled":true,"max_hops":0}`,
		"max_hops too high":  `{"enabled":true,"max_hops":21}`,
		"bad model_policy":   `{"enabled":true,"model_policy":"flash"}`,
		"project unknown":    `{"enabled":false,"projects":{"/repo":{"model_policy":"pick"}}}`,
		"project dup key":    `{"enabled":false,"projects":{"/repo":{"enabled":true,"enabled":false}}}`,
		"project dup path":   `{"enabled":false,"projects":{"/repo":{"enabled":true},"/repo":{"enabled":false}}}`,
		"project null value": `{"enabled":false,"projects":{"/repo":{"max_hops":null}}}`,
		"project bad hops":   `{"enabled":false,"projects":{"/repo":{"max_hops":25}}}`,
		"control char model": `{"enabled":true,"default_model":"bad\nmodel"}`,
	}
	for name, body := range badCases {
		h := t.TempDir()
		p := ContinuationConfigPath(h)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadContinuationConfig(h); err == nil {
			t.Errorf("%s: LoadContinuationConfig succeeded, want error", name)
		}
	}

	// Oversized (> 64 KiB) rejected.
	bigHome := t.TempDir()
	bigPath := ContinuationConfigPath(bigHome)
	_ = os.MkdirAll(filepath.Dir(bigPath), 0o700)
	_ = os.WriteFile(bigPath, []byte(`{"enabled":true,"default_model":"`+strings.Repeat("a", 65<<10)+`"}`), 0o600)
	if _, _, err := LoadContinuationConfig(bigHome); err == nil {
		t.Error("oversized continuation.json succeeded, want error")
	}

	// Symlinked continuation.json rejected.
	symHome := t.TempDir()
	symTarget := filepath.Join(t.TempDir(), "real.json")
	_ = os.WriteFile(symTarget, []byte(`{"enabled":true}`), 0o600)
	symPath := ContinuationConfigPath(symHome)
	_ = os.MkdirAll(filepath.Dir(symPath), 0o700)
	if err := os.Symlink(symTarget, symPath); err == nil {
		if _, _, err := LoadContinuationConfig(symHome); err == nil {
			t.Error("symlinked continuation.json succeeded, want error")
		}
	}
}

func TestContinuationConfigPrecedenceAndSentinels(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	proj := t.TempDir()

	// 5. Default (no config file): disabled, source="default".
	pol, ok := ContinuationEnabledForProject(home, proj)
	if ok || pol.Enabled || pol.Source != "default" || pol.MaxHops != DefaultContinuationMaxHops {
		t.Fatalf("default policy = (%+v, %v), want disabled default", pol, ok)
	}

	// 4. Global on: enabled, source="global".
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{Global: true}); err != nil {
		t.Fatalf("ContinuationOn(global): %v", err)
	}
	pol, ok = ContinuationEnabledForProject(home, proj)
	if !ok || !pol.Enabled || pol.Source != "global" {
		t.Fatalf("global policy = (%+v, %v), want enabled global", pol, ok)
	}

	// 3. Project off overrides global on: disabled, source="project".
	if _, _, err := ContinuationOff(home, ContinuationOffOptions{Project: true, ProjectRoot: proj}); err != nil {
		t.Fatalf("ContinuationOff(project): %v", err)
	}
	pol, ok = ContinuationEnabledForProject(home, proj)
	if ok || pol.Enabled || pol.Source != "project" {
		t.Fatalf("project-off policy = (%+v, %v), want disabled project", pol, ok)
	}

	// Project on overrides global off + carries project max_hops.
	if _, _, err := ContinuationOff(home, ContinuationOffOptions{Global: true}); err != nil {
		t.Fatalf("ContinuationOff(global): %v", err)
	}
	// Kill switch active beats project override!
	pol, ok = ContinuationEnabledForProject(home, proj)
	if ok || pol.Enabled || pol.Source != "kill_switch" {
		t.Fatalf("kill_switch policy = (%+v, %v), want disabled kill_switch", pol, ok)
	}

	// Turning project on clears kill_switch and enables project with custom hops.
	customHops := 4
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: proj, MaxHops: &customHops}); err != nil {
		t.Fatalf("ContinuationOn(project): %v", err)
	}
	pol, ok = ContinuationEnabledForProject(home, proj)
	if !ok || !pol.Enabled || pol.Source != "project" || pol.MaxHops != 4 {
		t.Fatalf("project-on policy = (%+v, %v), want enabled project max_hops=4", pol, ok)
	}

	// Global-only flags rejected on project scope (D8).
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: proj, ModelPolicy: "pick"}); err == nil {
		t.Error("ContinuationOn(project + ModelPolicy) succeeded, want error")
	}

	// 1. Project sentinel (regular file) overrides project-on -> disabled, source="sentinel".
	projSent := ContinuationProjectSentinelPath(proj)
	if err := os.MkdirAll(filepath.Dir(projSent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projSent, []byte("stop"), 0o600); err != nil {
		t.Fatal(err)
	}
	pol, ok = ContinuationEnabledForProject(home, proj)
	if ok || pol.Enabled || pol.Source != "sentinel" {
		t.Fatalf("project sentinel policy = (%+v, %v), want disabled sentinel", pol, ok)
	}
	_ = os.Remove(projSent)

	// 1b. Global sentinel as broken symlink still fails closed -> disabled, source="sentinel".
	globSent := ContinuationGlobalSentinelPath(home)
	if err := os.Symlink("/nonexistent-sentinel-target", globSent); err == nil {
		pol, ok = ContinuationEnabledForProject(home, proj)
		if ok || pol.Enabled || pol.Source != "sentinel" {
			t.Fatalf("global symlink sentinel policy = (%+v, %v), want disabled sentinel", pol, ok)
		}
		if line := ContinuationStatusLine(home, proj); !strings.Contains(line, "sentinel") {
			t.Errorf("ContinuationStatusLine(sentinel) = %q, want sentinel", line)
		}
		_ = os.Remove(globSent)
	}

	// Status & StatusLine when enabled.
	rep, text, err := ContinuationStatus(home, proj)
	if err != nil || !rep.Effective.Enabled || !strings.Contains(text, "continue:") {
		t.Fatalf("ContinuationStatus = (%+v, %q, %v)", rep, text, err)
	}
	if line := ContinuationStatusLine(home, proj); !strings.HasPrefix(line, "on (project") {
		t.Errorf("ContinuationStatusLine = %q, want on (project...)", line)
	}

	// Corrupt config: ContinuationEnabledForProject fails open (disabled), ContinuationStatus returns error.
	if err := os.WriteFile(ContinuationConfigPath(home), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	pol, ok = ContinuationEnabledForProject(home, proj)
	if ok || pol.Enabled {
		t.Fatalf("corrupt config fail-open = (%+v, %v), want disabled", pol, ok)
	}
	if _, _, err := ContinuationStatus(home, proj); err == nil {
		t.Error("ContinuationStatus(corrupt) succeeded, want error")
	}
	if line := ContinuationStatusLine(home, proj); !strings.Contains(line, "config error") {
		t.Errorf("ContinuationStatusLine(corrupt) = %q, want config error", line)
	}

	// Global kill-switch off recovers cleanly over corrupt config; dry-run does not write.
	dryHome := t.TempDir()
	if _, msg, err := ContinuationOn(dryHome, ContinuationOnOptions{Global: true, DryRun: true}); err != nil || !strings.HasPrefix(msg, "[dry-run]") {
		t.Fatalf("ContinuationOn(dry-run) = (%q, %v)", msg, err)
	}
	if _, found, err := LoadContinuationConfig(dryHome); err != nil || found {
		t.Fatalf("dry-run unexpectedly wrote config: found=%v err=%v", found, err)
	}
	if _, _, err := ContinuationOff(home, ContinuationOffOptions{Global: true}); err != nil {
		t.Fatalf("ContinuationOff(over corrupt): %v", err)
	}
	pol, ok = ContinuationEnabledForProject(home, proj)
	if ok || pol.Source != "kill_switch" {
		t.Fatalf("post-recovery policy = (%+v, %v), want kill_switch", pol, ok)
	}
}

func TestContinuationGlobalOffDoesNotResurrectSiblingProject(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	projA := t.TempDir()
	projB := t.TempDir()

	hopsB := 3
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: projA}); err != nil {
		t.Fatalf("ContinuationOn(projA): %v", err)
	}
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: projB, MaxHops: &hopsB}); err != nil {
		t.Fatalf("ContinuationOn(projB): %v", err)
	}

	// Global off (default kill switch) disables both projects while preserving projB MaxHops.
	if _, _, err := ContinuationOff(home, ContinuationOffOptions{}); err != nil {
		t.Fatalf("ContinuationOff(global): %v", err)
	}
	if pol, ok := ContinuationEnabledForProject(home, projA); ok || pol.Source != "kill_switch" {
		t.Fatalf("projA after global off = (%+v, %v), want kill_switch", pol, ok)
	}
	if pol, ok := ContinuationEnabledForProject(home, projB); ok || pol.Source != "kill_switch" {
		t.Fatalf("projB after global off = (%+v, %v), want kill_switch", pol, ok)
	}

	// Re-enabling projA clears kill_switch but must NOT resurrect projB.
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: projA}); err != nil {
		t.Fatalf("ContinuationOn(projA again): %v", err)
	}
	if polA, ok := ContinuationEnabledForProject(home, projA); !ok || !polA.Enabled || polA.Source != "project" {
		t.Fatalf("projA after re-enable = (%+v, %v), want enabled project", polA, ok)
	}
	if polB, ok := ContinuationEnabledForProject(home, projB); ok || polB.Enabled || polB.MaxHops != 3 {
		t.Fatalf("projB after projA re-enable = (%+v, %v), want disabled with max_hops=3", polB, ok)
	}
	// Turning global on afterwards re-enables projB (which was cleared back to inherit, not permanently opted out).
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{Global: true}); err != nil {
		t.Fatalf("ContinuationOn(global): %v", err)
	}
	if polB, ok := ContinuationEnabledForProject(home, projB); !ok || !polB.Enabled || polB.Source != "global" || polB.MaxHops != 3 {
		t.Fatalf("projB after global on = (%+v, %v), want enabled global with max_hops=3", polB, ok)
	}
}

func TestContHasSentinelFailsClosedOnNonNotExistLstatError(t *testing.T) {
	t.Parallel()

	// Must-pass: absent sentinel dirs (ENOENT -> fs.ErrNotExist) keep continuation enabled.
	home := t.TempDir()
	projClean := t.TempDir()
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: projClean}); err != nil {
		t.Fatalf("ContinuationOn(projClean): %v", err)
	}
	if g, p := contHasSentinel(home, projClean); g || p {
		t.Fatalf("contHasSentinel(clean) = (%v, %v), want (false, false)", g, p)
	}
	if pol, ok := ContinuationEnabledForProject(home, projClean); !ok || !pol.Enabled || pol.Source != "project" {
		t.Fatalf("clean project policy = (%+v, %v), want enabled project", pol, ok)
	}

	// Must-fail-closed: regular file at .agents/scratch triggers ENOTDIR on Lstat(sentinel).
	projBad := t.TempDir()
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: projBad}); err != nil {
		t.Fatalf("ContinuationOn(projBad): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(projBad, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projBad, ".agents", "scratch"), []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if g, p := contHasSentinel("", projBad); g || !p {
		t.Fatalf("contHasSentinel(ENOTDIR project) = (%v, %v), want (false, true)", g, p)
	}
	if pol, ok := ContinuationEnabledForProject(home, projBad); ok || pol.Enabled || pol.Source != "sentinel" {
		t.Fatalf("ENOTDIR project policy = (%+v, %v), want disabled sentinel", pol, ok)
	}

	// Must-fail-closed: regular file at global sentinel parent dir triggers ENOTDIR.
	homeBad := t.TempDir()
	globalStateDir := filepath.Dir(ContinuationGlobalSentinelPath(homeBad))
	if err := os.MkdirAll(filepath.Dir(globalStateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalStateDir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if g, p := contHasSentinel(homeBad, ""); !g || p {
		t.Fatalf("contHasSentinel(ENOTDIR global) = (%v, %v), want (true, false)", g, p)
	}
	pol := ResolveContinuationPolicy(homeBad, projClean, ContinuationConfig{Enabled: true}, true)
	if pol.Enabled || pol.Source != "sentinel" {
		t.Fatalf("ResolveContinuationPolicy(ENOTDIR global) = %+v, want disabled sentinel", pol)
	}

	// Must-fail-closed on EACCES (non-root only).
	if os.Geteuid() != 0 {
		projPerm := t.TempDir()
		if _, _, err := ContinuationOn(home, ContinuationOnOptions{ProjectRoot: projPerm}); err != nil {
			t.Fatalf("ContinuationOn(projPerm): %v", err)
		}
		scratchDir := filepath.Join(projPerm, ".agents", "scratch")
		if err := os.MkdirAll(scratchDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(scratchDir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(scratchDir, 0o700) })
		if pol, ok := ContinuationEnabledForProject(home, projPerm); ok || pol.Enabled || pol.Source != "sentinel" {
			t.Fatalf("EACCES project policy = (%+v, %v), want disabled sentinel", pol, ok)
		}
	}
}

func TestContinuationConfigRejectsTierAliasDefaultModel(t *testing.T) {
	t.Parallel()

	// Must-fail: bare tier aliases in default_model are rejected on Save, Load, and ContinuationOn.
	for _, alias := range []string{"pro", "PRO", "flash", "flash_lite", "flash-lite", "auto", "inherit", "models/flash"} {
		home := t.TempDir()
		cfg := DefaultContinuationConfig()
		cfg.Enabled = true
		cfg.ModelPolicy = "explicit"
		cfg.DefaultModel = alias
		if err := SaveContinuationConfig(home, cfg); err == nil {
			t.Errorf("SaveContinuationConfig(default_model=%q) succeeded, want error", alias)
		}

		p := ContinuationConfigPath(home)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"enabled":true,"model_policy":"explicit","default_model":"`+alias+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadContinuationConfig(home); err == nil {
			t.Errorf("LoadContinuationConfig(default_model=%q) succeeded, want error", alias)
		}

		onHome := t.TempDir()
		if _, _, err := ContinuationOn(onHome, ContinuationOnOptions{
			Global: true, ModelPolicy: "explicit", DefaultModel: alias,
		}); err == nil {
			t.Errorf("ContinuationOn(default_model=%q) succeeded, want error", alias)
		}
	}

	// Must-pass: concrete model ID and empty default_model still validate cleanly.
	home := t.TempDir()
	if _, _, err := ContinuationOn(home, ContinuationOnOptions{
		Global: true, ModelPolicy: "explicit", DefaultModel: "gemini-4-neon-high",
	}); err != nil {
		t.Fatalf("ContinuationOn(concrete default_model): %v", err)
	}
}
