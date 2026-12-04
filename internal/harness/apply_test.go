package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestUninstallKeepsModelsPolicy(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	home := t.TempDir()
	self := []byte("#!/bin/sh\necho fyr\n")

	files, err := Plan(DirSource(repo), self)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Install(DirSource(repo), home, files, false, &out); err != nil {
		t.Fatalf("Install: %v", err)
	}

	policyPath := filepath.Join(home, StateDir, "models-policy.json")
	wantBody := "{\"disabled_families\":[\"anthropic\"],\"failover_policy\":\"strict\"}\n"
	if err := os.WriteFile(policyPath, []byte(wantBody), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := Uninstall(home, true, &out); err != nil {
		t.Fatalf("Uninstall dry-run: %v", err)
	}
	if _, err := os.Stat(policyPath); err != nil {
		t.Fatalf("dry-run uninstall removed models-policy.json: %v", err)
	}

	out.Reset()
	if err := Uninstall(home, false, &out); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gemini/config/rules/AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("managed AGENTS.md survived uninstall: err=%v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, StateDir, "state.json")); !os.IsNotExist(err) {
		t.Errorf("state.json survived uninstall: err=%v", err)
	}

	info, err := os.Lstat(policyPath)
	if err != nil {
		t.Fatalf("models-policy.json did not survive uninstall: %v", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("models-policy.json mode = %v, want regular 0600", info.Mode())
	}
	gotBody, err := os.ReadFile(policyPath)
	if err != nil || string(gotBody) != wantBody {
		t.Errorf("models-policy.json content = %q (err=%v), want %q", string(gotBody), err, wantBody)
	}
}
