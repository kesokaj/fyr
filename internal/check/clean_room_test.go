package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	cleanRoomRemoteNote = "clean-room-deploy-note: AGENTS.md references DEPLOY-remote without docs/deploy.md or a concrete README.md ## Deploy command block in Git (ADR-547)"
	cleanRoomGCPNote    = "clean-room-deploy-note: AGENTS.md references DEPLOY-gcp without docs/deploy.md or a concrete README.md ## Deploy command block in Git (ADR-547)"
	cleanRoomBothNote   = "clean-room-deploy-note: AGENTS.md references DEPLOY-remote and DEPLOY-gcp without docs/deploy.md or a concrete README.md ## Deploy command block in Git (ADR-547)"
)

func TestCleanRoomDeployAdvisory(t *testing.T) {
	t.Parallel()
	trail := trailLine(t, "ADR-063", "adr", "accepted", "x")
	cases := []struct {
		name          string
		files         map[string]string
		wantNote      string
		withoutReadme bool
	}{
		{
			name: "remote_missing_git_doc",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee DEPLOY-remote.\n",
			},
			wantNote:      cleanRoomRemoteNote,
			withoutReadme: true,
		},
		{
			name: "remote_inline_backtick_missing_git_doc",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
			},
			wantNote:      cleanRoomRemoteNote,
			withoutReadme: true,
		},
		{
			name: "gcp_readme_prose_only",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\nDeploy to Cloud Run.\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_empty_fence",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n```bash\n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_comment_only_fence",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n```bash\n# gcloud run deploy my-svc\n  # step 2\n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_placeholder_only_fence",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n```bash\n  <deploy-command>  \n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_fence_in_following_h2",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\nProse only.\n\n## Usage\n\n```bash\ngo test ./...\n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_fence_in_following_h1",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\nProse only.\n\n# Appendix\n\n```bash\ngo test ./...\n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_h3_deploy_outside_h2",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Usage\n\n### Deploy\n\n```bash\ngcloud run deploy app\n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_deploying_heading_not_matched",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploying\n\n```bash\ngcloud run deploy app\n```\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_commented_fence",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n<!--\n```bash\ngcloud run deploy app\n```\n-->\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_readme_indented_block_not_fenced",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n    gcloud run deploy app\n",
			},
			wantNote: cleanRoomGCPNote,
		},
		{
			name: "gcp_comment_only_deploy_doc",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"docs/deploy.md":      "<!-- pending -->\n\n<!--\n# Deploy\n-->\n",
			},
			wantNote:      cleanRoomGCPNote,
			withoutReadme: true,
		},
		{
			name: "both_remote_and_gcp_missing_git_doc",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nGCP: `DEPLOY-gcp`\nRemote: `DEPLOY-remote`\n",
			},
			wantNote:      cleanRoomBothNote,
			withoutReadme: true,
		},
		{
			name: "tracked_deploy_doc_present",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote` and `DEPLOY-gcp`.\n",
				"docs/deploy.md":      "<!-- note -->\n# Deploy\n\nRun `go build ./cmd/app`.\n",
			},
		},
		{
			name: "readme_deploy_subsection_concrete_cmd",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n### Cloud Run\n\n```bash\n# deploy\ngcloud run deploy <service>\n```\n",
			},
		},
		{
			name: "readme_deployment_tilde_fence",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
				"README.md":           "# App\n\n## Deployment\n\n~~~sh\n./deploy.sh\n~~~\n",
			},
		},
		{
			name: "readme_deploy_prefix_with_trailing_hashes",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
				"README.md":           "# App\n\n## Deploy to Production ##\n\n```bash\nmake deploy\n```\n",
			},
		},
		{
			name: "readme_deploy_placeholder_fence_then_concrete_fence",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
				"README.md":           "# App\n\n## Deploy\n\n```bash\n<TBD>\n```\n\n```bash\n# comment\n<placeholder>\ngcloud run deploy <service>\n```\n",
			},
		},
		{
			name: "agents_deploy_local_only",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-local`.\n",
			},
		},
		{
			name: "agents_html_comment_only",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\n<!-- DEPLOY-remote -->\n<!--\nDEPLOY-gcp\n-->\n",
			},
		},
		{
			name: "agents_fenced_only",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\n```text\nDEPLOY-remote\nDEPLOY-gcp\n```\n\n~~~md\nDEPLOY-remote\n~~~\n",
			},
		},
		{
			name: "agents_noindexed",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				".fyr-noindex":        "",
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
			},
		},
		{
			name: "docs_deploy_noindexed_refused",
			files: map[string]string{
				".agents/trail.jsonl": trail,
				"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
				"docs/.fyr-noindex":   "",
				"docs/deploy.md":      "# Deploy\n\nRun build.\n",
			},
			wantNote:      cleanRoomRemoteNote,
			withoutReadme: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := tc.files
			if !tc.withoutReadme {
				files = withFullScaffold(files)
			}
			rep := run(t, repo(t, files))
			same(t, rep.Findings)
			assertCleanRoomNote(t, rep, tc.wantNote)
		})
	}

	t.Run("fresh_clone_without_trail_still_emits_note", func(t *testing.T) {
		t.Parallel()
		rep := run(t, repo(t, map[string]string{
			"AGENTS.md": "# AGENTS\n\nSee `DEPLOY-remote`.\n",
		}))
		same(t, rep.Findings)
		if !strings.Contains(notes(rep), cleanRoomRemoteNote) {
			t.Fatalf("notes = %q, want %q", notes(rep), cleanRoomRemoteNote)
		}
	})

	t.Run("docs_deploy_untracked_refused", func(t *testing.T) {
		t.Parallel()
		dir := repo(t, map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
		})
		if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "docs", "deploy.md"), []byte("# Deploy\n\nRun build.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rep := run(t, dir)
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomRemoteNote)
	})

	t.Run("docs_deploy_intra_symlink_refused", func(t *testing.T) {
		t.Parallel()
		dir := repo(t, map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
			"docs/real.txt":       "# Deploy\n\nRun build.\n",
		})
		if err := os.Symlink("real.txt", filepath.Join(dir, "docs", "deploy.md")); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "docs/deploy.md")
		git(t, dir, "commit", "-q", "-m", "symlink deploy doc")
		rep := run(t, dir)
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomRemoteNote)
	})

	t.Run("docs_deploy_outside_symlink_refused", func(t *testing.T) {
		t.Parallel()
		outside := filepath.Join(t.TempDir(), "deploy.md")
		if err := os.WriteFile(outside, []byte("# Deploy\n\nRun build.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		dir := repo(t, map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
		})
		if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "docs", "deploy.md")); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "docs/deploy.md")
		git(t, dir, "commit", "-q", "-m", "outside symlink deploy doc")
		rep := run(t, dir)
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomRemoteNote)
	})

	t.Run("readme_symlink_refused", func(t *testing.T) {
		t.Parallel()
		dir := repo(t, map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
			"real.txt":            "# App\n\n## Deploy\n\n```bash\ngcloud run deploy <service>\n```\n",
		})
		if err := os.Symlink("real.txt", filepath.Join(dir, "README.md")); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "README.md")
		git(t, dir, "commit", "-q", "-m", "symlink readme")
		rep := run(t, dir)
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomGCPNote)
	})

	t.Run("agents_symlink_refused", func(t *testing.T) {
		t.Parallel()
		dir := repo(t, map[string]string{
			".agents/trail.jsonl": trail,
			"real.txt":            "# AGENTS\n\nSee `DEPLOY-remote`.\n",
		})
		if err := os.Symlink("real.txt", filepath.Join(dir, "AGENTS.md")); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "AGENTS.md")
		git(t, dir, "commit", "-q", "-m", "symlink agents")
		rep := run(t, dir)
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, "")
	})

	t.Run("readme_deploy_inline_commented_placeholder_emits_note", func(t *testing.T) {
		t.Parallel()
		rep := run(t, repo(t, withFullScaffold(map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
			"README.md":           "# App\n\n## Deploy\n\n```bash\n<build command>      # build artifact\n<deploy command>     # deploy to target\n<rollback command>   # revert to previous good build\n```\n",
		})))
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomRemoteNote)
	})

	t.Run("readme_deploy_mermaid_only_emits_note", func(t *testing.T) {
		t.Parallel()
		rep := run(t, repo(t, withFullScaffold(map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-gcp`.\n",
			"README.md":           "# App\n\n## Deploy\n\n```mermaid\nflowchart LR\n  A --> B\n```\n",
		})))
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomGCPNote)
	})

	t.Run("inline_code_html_comment_markers_do_not_corrupt_state", func(t *testing.T) {
		t.Parallel()
		rep := run(t, repo(t, withFullScaffold(map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nIgnore `<!--` markers.\nSee `DEPLOY-remote`.\n",
			"README.md":           "# App\n\n## Overview\n\nAvoid `<!--` comments.\n\n## Deploy\n\nFollow DEPLOY-remote.\n",
		})))
		same(t, rep.Findings)
		assertCleanRoomNote(t, rep, cleanRoomRemoteNote)

		repOK := run(t, repo(t, withFullScaffold(map[string]string{
			".agents/trail.jsonl": trail,
			"AGENTS.md":           "# AGENTS\n\nIgnore `<!--` markers.\nSee `DEPLOY-gcp`.\n",
			"README.md":           "# App\n\nAvoid `<!--` comments.\n\n## Deploy\n\n```bash\ngcloud run deploy demo --region us-central1\n```\n",
		})))
		same(t, repOK.Findings)
		assertCleanRoomNote(t, repOK, "")
	})

	t.Run("zero_total_notes_when_root_docs_present_and_satisfied", func(t *testing.T) {
		t.Parallel()
		rep := run(t, repo(t, withFullScaffold(map[string]string{
			".agents/trail.jsonl": trail,
			"internal/a.go":       "package a\n",
			"internal/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestLive(t *testing.T) {}\n",
			"PRD.md":              "# PRD\n\n## Must\n\n- **R1** — build cleanly.\n  <!-- enforced by: TestLive -->\n",
			"SDD.md":              "# SDD\n\n## Components\n\n| M1 | a | x | R1 |\n\n## Trace\n\n| R1 | M1 |\n",
			"TDD.md":              "# TDD\n\n## Trace\n\n| M1 | T1 | TestLive |\n",
			"AGENTS.md":           "# AGENTS\n\nSee `DEPLOY-remote`.\n",
			"docs/deploy.md":      "# Deploy\n\nRun build.\n",
		})))
		same(t, rep.Findings)
		if len(rep.Notes) != 0 {
			t.Fatalf("rep.Notes = %q, want 0 notes", rep.Notes)
		}
	})
}

func assertCleanRoomNote(t *testing.T, rep Report, want string) {
	t.Helper()
	var got []string
	for _, n := range rep.Notes {
		if strings.HasPrefix(n, "clean-room-deploy-note:") {
			got = append(got, n)
		}
	}
	if want == "" {
		if len(got) != 0 {
			t.Fatalf("unexpected clean-room notes %q, want 0", got)
		}
		return
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("clean-room notes = %q, want [%q]", got, want)
	}
}
