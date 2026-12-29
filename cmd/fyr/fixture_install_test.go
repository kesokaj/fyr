package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

type fixtureMode struct {
	rel  string
	mode fs.FileMode
}

type installFixtureTemplate struct {
	root  string
	repo  string
	home  string
	modes []fixtureMode
}

var (
	installFixtureOnce sync.Once
	installFixtureData installFixtureTemplate
	installFixtureErr  error
)

func sharedInstallFixture(t *testing.T) installFixtureTemplate {
	t.Helper()
	installFixtureOnce.Do(func() {
		installFixtureData, installFixtureErr = buildInstallFixture()
	})
	if installFixtureErr != nil {
		t.Fatalf("build install fixture: %v", installFixtureErr)
	}
	return installFixtureData
}

func cleanupInstallFixture() {
	root := installFixtureData.root
	installFixtureData.root = ""
	if root == "" {
		return
	}
	_ = os.RemoveAll(root)
}

func buildInstallFixture() (installFixtureTemplate, error) {
	if checkoutRootErr != nil {
		return installFixtureTemplate{}, checkoutRootErr
	}
	root, err := os.MkdirTemp("", "fyr-install-fixture-*")
	if err != nil {
		return installFixtureTemplate{}, err
	}
	repo := filepath.Join(root, "repo")
	home := filepath.Join(root, "home")
	if err := copyHarnessTrees(checkoutRoot, repo); err != nil {
		_ = os.RemoveAll(root)
		return installFixtureTemplate{}, err
	}
	if harness.IsCheckout(repo) {
		_ = os.RemoveAll(root)
		return installFixtureTemplate{}, fmt.Errorf("fixture repo %s unexpectedly carries .git", repo)
	}
	var out bytes.Buffer
	if err := run([]string{"install", "--repo", repo, "--home", home}, &out); err != nil {
		_ = os.RemoveAll(root)
		return installFixtureTemplate{}, fmt.Errorf("install: %w\n%s", err, out.String())
	}
	modes, err := collectFixtureModes(home)
	if err != nil {
		_ = os.RemoveAll(root)
		return installFixtureTemplate{}, err
	}
	return installFixtureTemplate{root: root, repo: repo, home: home, modes: modes}, nil
}

func copyHarnessTrees(srcRoot, dstRoot string) error {
	for _, top := range []string{"context", "skills", "agents", "commands", "rules", "workflows"} {
		src := filepath.Join(srcRoot, top)
		dst := filepath.Join(dstRoot, top)
		if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
			return fmt.Errorf("copy %s: %w", top, err)
		}
	}
	return nil
}

func collectFixtureModes(root string) ([]fixtureMode, error) {
	var modes []fixtureMode
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		modes = append(modes, fixtureMode{rel: rel, mode: info.Mode().Perm()})
		return nil
	})
	return modes, err
}

func fixturePlainRepo(t *testing.T) string {
	t.Helper()
	return sharedInstallFixture(t).repo
}

func copyPlainRepo(t *testing.T) string {
	t.Helper()
	tpl := sharedInstallFixture(t)
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(tpl.repo)); err != nil {
		t.Fatalf("copy plain repo: %v", err)
	}
	return dst
}

func copyInstallFixture(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	copyInstallFixtureInto(t, dst)
	return dst
}

func copyInstallFixtureInto(t *testing.T, dst string) {
	t.Helper()
	copyInstallFixtureImpl(t, dst, "")
}

func copyInstallFixtureForRepo(t *testing.T, repo string) string {
	t.Helper()
	dst := t.TempDir()
	copyInstallFixtureImpl(t, dst, repo)
	return dst
}

func copyInstallFixtureImpl(t *testing.T, dst, repoOverride string) {
	t.Helper()
	tpl := sharedInstallFixture(t)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatalf("mkdir fixture dst: %v", err)
	}
	if err := os.CopyFS(dst, os.DirFS(tpl.home)); err != nil {
		t.Fatalf("copy install fixture: %v", err)
	}
	if err := applyFixtureModes(dst, tpl.modes); err != nil {
		t.Fatalf("apply fixture modes: %v", err)
	}
	if err := fixupCopiedFixture(dst, tpl.home, repoOverride); err != nil {
		t.Fatalf("fixup copied fixture: %v", err)
	}
}

func applyFixtureModes(dst string, modes []fixtureMode) error {
	for _, m := range modes {
		if err := os.Chmod(filepath.Join(dst, m.rel), m.mode); err != nil {
			return err
		}
	}
	return nil
}

func fixupCopiedFixture(dst, srcHome, repoOverride string) error {
	hooksPath := filepath.Join(dst, filepath.FromSlash(harness.HooksRel))
	if err := rewriteHomePathIfPresent(hooksPath, srcHome, dst, 0o644); err != nil {
		return err
	}
	statePath := filepath.Join(dst, harness.StateDir, "state.json")
	if err := rewriteHomePathIfPresent(statePath, srcHome, dst, 0o644); err != nil {
		return err
	}
	if repoOverride == "" {
		return nil
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return err
	}
	var st harness.State
	if err := json.Unmarshal(raw, &st); err != nil {
		return err
	}
	if st.Repo == repoOverride {
		return nil
	}
	st.Repo = repoOverride
	updated, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(statePath, append(updated, '\n'), 0o644)
}

func rewriteHomePathIfPresent(path, srcHome, dstHome string, mode fs.FileMode) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Contains(raw, []byte(srcHome)) {
		return nil
	}
	fixed := bytes.ReplaceAll(raw, []byte(srcHome), []byte(dstHome))
	return os.WriteFile(path, fixed, mode)
}

func TestInstallFixture(t *testing.T) {
	t.Parallel()
	repo := fixturePlainRepo(t)
	homeA := copyInstallFixture(t)
	homeB := copyInstallFixture(t)

	origAgents := assertFixtureHomeLayout(t, repo, homeA)
	assertFixtureIsolation(t, repo, homeA, homeB, origAgents)

	// Writable repo copy isolation + state.json repo fixup.
	repoCopy := copyPlainRepo(t)
	homeForCopy := copyInstallFixtureForRepo(t, repoCopy)
	stCopy, found, err := harness.LoadState(homeForCopy)
	if err != nil || !found || stCopy.Repo != repoCopy {
		t.Fatalf("copyInstallFixtureForRepo state: found=%v repo=%q want %q err=%v", found, stCopy.Repo, repoCopy, err)
	}
	marker := filepath.Join(repoCopy, "skills", "bash", "isolated-marker.txt")
	if err := os.WriteFile(marker, []byte("only-in-copy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "skills", "bash", "isolated-marker.txt")); !os.IsNotExist(err) {
		t.Errorf("writable repo copy leaked file into shared fixture repo: %v", err)
	}
}

func assertFixtureHomeLayout(t *testing.T, repo, home string) []byte {
	t.Helper()
	st, found, err := harness.LoadState(home)
	if err != nil || !found {
		t.Fatalf("LoadState: found=%v err=%v", found, err)
	}
	if st.Vendor != harness.VendorAntigravity || len(st.Files) == 0 {
		t.Fatalf("unexpected state: vendor=%q files=%d", st.Vendor, len(st.Files))
	}
	if info, err := os.Stat(filepath.Join(home, harness.StateDir)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("state dir stat err=%v mode=%v, want 0700", err, info)
	}
	if info, err := os.Stat(filepath.Join(home, harness.BinPath)); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("installed binary stat err=%v mode=%v, want executable", err, info)
	}
	hooksBytes, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(harness.HooksRel)))
	if err != nil {
		t.Fatalf("read hooks.json: %v", err)
	}
	var hooksDoc map[string]any
	if err := json.Unmarshal(hooksBytes, &hooksDoc); err != nil {
		t.Fatalf("parse hooks.json: %v", err)
	}
	if _, ok := hooksDoc["fyr-brain"]; !ok {
		t.Errorf("hooks.json missing fyr-brain key: %s", hooksBytes)
	}
	origAgents, err := os.ReadFile(filepath.Join(home, harness.AgyRoot, "rules", "AGENTS.md"))
	if err != nil || len(origAgents) == 0 {
		t.Fatalf("read AGENTS.md: len=%d err=%v", len(origAgents), err)
	}
	var out bytes.Buffer
	if err := run([]string{"status", "--repo", repo, "--home", home}, &out); err != nil {
		t.Fatalf("status(home): %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "drift      none") {
		t.Errorf("status(home) expected no drift:\n%s", out.String())
	}
	return origAgents
}

func assertFixtureIsolation(t *testing.T, repo, homeA, homeB string, origAgents []byte) {
	t.Helper()
	agentsPathA := filepath.Join(homeA, harness.AgyRoot, "rules", "AGENTS.md")
	if err := os.WriteFile(agentsPathA, []byte("mutated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(homeA, filepath.FromSlash(harness.HooksRel))); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run([]string{"status", "--repo", repo, "--home", homeA}, &out); exitOf(err) != 1 {
		t.Errorf("status(mutated homeA) exit = %d, want 1:\n%s", exitOf(err), out.String())
	}
	homeC := copyInstallFixture(t)
	for name, h := range map[string]string{"homeB": homeB, "homeC": homeC} {
		out.Reset()
		if err := run([]string{"status", "--repo", repo, "--home", h}, &out); err != nil {
			t.Errorf("status(%s) affected by homeA mutation: %v\n%s", name, err, out.String())
		}
		got, err := os.ReadFile(filepath.Join(h, harness.AgyRoot, "rules", "AGENTS.md"))
		if err != nil || !bytes.Equal(got, origAgents) {
			t.Errorf("%s AGENTS.md mutated or unreadable: err=%v", name, err)
		}
		if _, err := os.Stat(filepath.Join(h, filepath.FromSlash(harness.HooksRel))); err != nil {
			t.Errorf("%s hooks.json missing after homeA delete: %v", name, err)
		}
	}
}

func TestInstallFixtureCleanup(t *testing.T) {
	prev := installFixtureData
	t.Cleanup(func() { installFixtureData = prev })

	// Must-pass: idempotent when unset.
	installFixtureData = installFixtureTemplate{}
	cleanupInstallFixture()
	if installFixtureData.root != "" {
		t.Fatalf("unset cleanup left root=%q, want empty", installFixtureData.root)
	}

	// Must-pass: removes fixture root and nested contents without touching sibling dirs.
	parent := t.TempDir()
	root := filepath.Join(parent, "fyr-install-fixture-sample")
	sibling := filepath.Join(parent, "keep-sibling")
	if err := os.MkdirAll(filepath.Join(root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "home", "marker.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}

	installFixtureData = installFixtureTemplate{root: root}
	cleanupInstallFixture()

	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("expected fixture root %s removed, stat err=%v", root, err)
	}
	if installFixtureData.root != "" {
		t.Fatalf("cleanup left root=%q, want empty", installFixtureData.root)
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatalf("cleanup affected sibling dir %s: %v", sibling, err)
	}

	// Must-pass: idempotent on repeat call and when pointing at an already-removed path.
	cleanupInstallFixture()
	installFixtureData = installFixtureTemplate{root: root}
	cleanupInstallFixture()
	if installFixtureData.root != "" {
		t.Fatalf("already-removed cleanup left root=%q, want empty", installFixtureData.root)
	}
}
