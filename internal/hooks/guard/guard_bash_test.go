package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func TestCheckInteractiveBashGuardGitSafety(t *testing.T) {
	t.Parallel()
	broadAddDenies := []string{
		"git add -A", "git add --all", "git add -Av", "git add -vA", "git add -uA",
		"git add -u -A", "git add -u .", "git add .", "git add ./", "git add ./.",
		"git add .//", "git add -- .", "git add -- ./", "git add :/", "git add :/.",
		"git add :/./", "git add :(top)", "git add :(top).", "git add a.go .", "git add a.go -A",
		"git -C sub add .", "git --work-tree . add .", "git stage -A", "git stage .",
		"env git add -A", "/usr/bin/git add .", `git add "."`, `sh -c "git add -A"`,
		`bash -lc 'git add .'`, `eval "git add :/"`, "echo $(git add -A)", "(git add .)",
		"(echo hi && git add .)", "sudo -n git add -A", "echo a | xargs git add -A",
		"git add --chmod +x .",
	}
	for _, cmd := range broadAddDenies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "git diff --cached --stat") || ow != nil {
			t.Errorf("broad add %q: reason=%q ow=%v, want [GIT_SAFETY] deny citing git diff --cached --stat", cmd, reason, ow)
		}
	}

	chainedCommitDenies := []string{
		`go test ./... && git commit -m "x"`,
		`git add a.go && git commit -m "x"`,
		`git add a.go ; git commit -m "x"`,
		`git add a.go && git commit -m "x" && git status`,
		"go test ./... &&\ngit commit -m \"x\"",
		"git add a.go;\ngit commit -m \"x\"",
		`go test ./... && git -C repo commit -m "x"`,
		`go test ./... && git commit -F msg.txt`,
		`go test ./... && git commit --amend --no-edit`,
		`sh -c "go test ./... && git commit -m x"`,
		`bash -c 'git add a.go ; git commit -m x'`,
		`eval "go test ./... && git commit -m x"`,
		`sh -c "bash -c 'go test ./... && git commit -m x'"`,
		`go test ./... && sh -c "git commit -m x"`,
		`go test ./... && eval "git commit -m x"`,
		`go test ./... && (git commit -m x)`,
		`go test ./... && { git commit -m x; }`,
		`go test ./... && sudo -n git commit -m x`,
		`go test ./... && echo ok | git commit -F -`,
		`go test ./... && echo $(git commit -m x)`,
		`(go test ./... && git commit -m x)`,
		`echo $(git add a.go && git commit -m x)`,
	}
	for _, cmd := range chainedCommitDenies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "git diff --cached --stat") || !strings.Contains(reason, "own") || ow != nil {
			t.Errorf("chained commit %q: reason=%q ow=%v, want [GIT_SAFETY] deny citing git diff --cached --stat and own command", cmd, reason, ow)
		}
	}

	allows := []string{
		"git add cmd/fyr/main.go", "git add .agents/trail.jsonl", "git add .gitignore",
		"git add ./.gitignore", "git add ./cmd/fyr/main.go", "git add ./internal/hooks/deps.go",
		"git add -- .env.example", "git add -- -A", "git add -u", "git add --update",
		"git add -u cmd/fyr/main.go", "git add --no-all cmd/fyr/main.go",
		"git add --chmod +x script.sh", "git add --pathspec-from-file .agents/scratch/paths.txt",
		"git add :/cmd/fyr/main.go", "git add :/.gitignore", "git add :(top)cmd/fyr/main.go",
		"git -C . add a.go", "git --work-tree . add a.go", "git status && git add a.go",
		`git commit -m "chore: msg"`, "git commit -F .agents/scratch/msg.txt", `git -C repo commit -m "msg"`,
		`git commit -m "fix: never run git add . && git commit -m x"`,
		`git commit -m 'fix: a; git commit -m b'`, `git commit -m "msg";`,
		"# comment\ngit commit -m \"msg\"", `echo "msg" | git commit -F -`,
		`echo "git add . && git commit -m x"`, `echo 'git add -A; git commit -m x'`,
		`echo ok && echo '$(git commit -m x)'`,
		"cat <<'EOF'\ngit add .\n&& git commit -m x\nEOF",
		"git commit -F - <<'EOF'\nchore: body mentioning git add .\nand && git commit -m x\nEOF",
		"git commit -m \"$(cat <<'EOF'\nchore: body mentioning git add .\nand && git commit -m x\nEOF\n)\"",
	}
	for _, cmd := range allows {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if reason != "" || ow != nil {
			t.Errorf("allowed cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}
}

func TestCheckInteractiveBashGuardChainedCommitListSep(t *testing.T) {
	t.Parallel()
	denies := []string{
		`go test ./... && true || git commit -m x`,
		`git add a.go ; false || git commit -m x`,
		`sh -c "go test ./... && true || git commit -m x"`,
		`go test ./... && true || echo ok | git commit -F -`,
		`go test ./... && true || sh -c "git commit -m x"`,
		`go test ./... && true || (git commit -m x)`,
		`go test ./... && true || echo $(git commit -m x)`,
		`go test ./... && sleep 1 & git commit -m x`,
		"git add a.go\ngit commit -m x",
		"go test ./...\ngit commit -m x",
		"go test ./... && true\ngit commit -m x",
		`git add a.go & git commit -m x`,
		`cd /repo && git commit -m x`,
	}
	for _, cmd := range denies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "git diff --cached --stat") || !strings.Contains(reason, "git -C") || ow != nil {
			t.Errorf("chained commit %q: reason=%q ow=%v, want [GIT_SAFETY] deny with git -C hint", cmd, reason, ow)
		}
	}

	broadAddDenies := []string{
		`git add --no-ignore-removal`,
		`git add --no-ignore-r`,
		`git add --al`,
		`git add --a`,
		`git add '*'`,
		`git add '**'`,
		`git add './*'`,
		`git add ':/*'`,
		`git add ':(glob)**'`,
		`git add ':(top)*'`,
		`git add ..`,
		`git add ../`,
		`git add ../..`,
	}
	for _, cmd := range broadAddDenies {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[GIT_SAFETY]") || !strings.Contains(reason, "broad git add") || ow != nil {
			t.Errorf("broad add %q: reason=%q ow=%v, want [GIT_SAFETY] deny", cmd, reason, ow)
		}
	}

	allows := []string{
		`git commit -m x`,
		"# comment\ngit commit -m x",
		`false || git commit -m x`,
		`git add --ignore-errors a.go`,
		`git add --ignore-missing a.go`,
		`git add '*.go'`,
		`git add internal/hooks/*.go`,
		`git add ../foo.go`,
	}
	for _, cmd := range allows {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if reason != "" || ow != nil {
			t.Errorf("allowed cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}

	fetchCmd := `git commit -m "GIT_TERMINAL_PROMPT=0" && git fetch origin`
	reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": fetchCmd})
	if reason != "" || ow == nil || ow["CommandLine"] != "export GIT_TERMINAL_PROMPT=0; "+fetchCmd {
		t.Errorf("prompt-guard cmd %q: reason=%q ow=%v, want allow with GIT_TERMINAL_PROMPT=0 overwrite", fetchCmd, reason, ow)
	}
}

func TestSplitShellSegmentsWithSep(t *testing.T) {
	t.Parallel()
	if got := SplitShellSegments("   "); got != nil {
		t.Fatalf("SplitShellSegments(blank) = %#v, want nil", got)
	}
	cases := []struct {
		name string
		cmd  string
		want []ShellSegment
	}{
		{
			name: "all_operators",
			cmd:  "a && b ; c\nd || e | f |& g & h",
			want: []ShellSegment{
				{Text: "a", PrevSep: ""},
				{Text: "b", PrevSep: "&&"},
				{Text: "c", PrevSep: ";"},
				{Text: "d", PrevSep: "\n"},
				{Text: "e", PrevSep: "||"},
				{Text: "f", PrevSep: "|"},
				{Text: "g", PrevSep: "|&"},
				{Text: "h", PrevSep: "&"},
			},
		},
		{
			name: "continuation_after_and_and_semicolon",
			cmd:  "go test ./... &&\n# comment\ngit add a.go;\ngit commit -m x",
			want: []ShellSegment{
				{Text: "go test ./...", PrevSep: ""},
				{Text: "git add a.go", PrevSep: "&&"},
				{Text: "git commit -m x", PrevSep: ";"},
			},
		},
		{
			name: "leading_comment_no_prev_sep",
			cmd:  "# note\ngit commit -m x;",
			want: []ShellSegment{{Text: "git commit -m x", PrevSep: ""}},
		},
		{
			name: "heredoc_skipped_with_newline_sep",
			cmd:  "cat <<'EOF'\na && b; git commit\nEOF\ngit commit -m x",
			want: []ShellSegment{
				{Text: "cat <<'EOF'", PrevSep: ""},
				{Text: "git commit -m x", PrevSep: "\n"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := SplitShellSegmentsWithSep(tc.cmd)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("SplitShellSegmentsWithSep(%q) = %#v, want %#v", tc.cmd, got, tc.want)
			}
			wantTexts := make([]string, len(tc.want))
			for i, s := range tc.want {
				wantTexts[i] = s.Text
			}
			if gotTexts := SplitShellSegments(tc.cmd); !slices.Equal(gotTexts, wantTexts) {
				t.Fatalf("SplitShellSegments(%q) = %#v, want %#v", tc.cmd, gotTexts, wantTexts)
			}
		})
	}
}

func TestBashGuardLineContinuationElision(t *testing.T) {
	t.Run("relay_guard_continuations", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		for _, cmd := range []string{
			"gi\\\nt push",
			"git \\\npush",
			"gi\\\r\nt push",
			"git \\\r\npush",
			"\"gi\\\nt\" push",
			"git \"pu\\\nsh\"",
			"git \"pu\\\r\nsh\"",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
				t.Errorf("relay continuation %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
			}
		}
	})

	t.Run("git_safety_and_interactive_continuations", func(t *testing.T) {
		for _, cmd := range []string{
			"git \\\nadd .",
			"git \\\r\nadd .",
			"git add \\\n-A",
			"git \"ad\\\nd\" .",
			"go test ./... && git \\\ncommit -m x",
			"go test ./... && git \\\r\ncommit -m x",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("git-safety continuation %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
		for _, cmd := range []string{"vi\\\nm main.go", "git \\\ncommit"} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[INTERACTIVE_STDIN]") || ow != nil {
				t.Errorf("interactive continuation %q: reason=%q ow=%v, want [INTERACTIVE_STDIN]", cmd, reason, ow)
			}
		}
	})

	t.Run("preserve_single_and_ansic_literals", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		for _, cmd := range []string{
			"echo 'gi\\\nt push'",
			"echo $'gi\\\nt push'",
			"git commit -m \"line1\\\nline2\"",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if reason != "" || ow != nil {
				t.Errorf("allowed literal %q: reason=%q ow=%v", cmd, reason, ow)
			}
		}
		if got := TokenizeShellSegment(SplitShellSegments("echo 'a\\\nb'")[0]); !slices.Equal(got, []string{"echo", "a\\\nb"}) {
			t.Errorf("single-quoted continuation altered: %#v", got)
		}
		if got := TokenizeShellSegment(SplitShellSegments("echo $'a\\\nb'")[0]); !slices.Equal(got, []string{"echo", "a\\\nb"}) {
			t.Errorf("ANSI-C continuation altered: %#v", got)
		}
	})
}

func TestBashGuardKeywordsWrappersFlagsAndRelayFailClosed(t *testing.T) {
	t.Run("relay_denies_keywords_wrappers_flags_and_unparsed", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		mustDeny := []string{
			"! git push",
			"! ! git push",
			"if true; then git push; fi",
			"if git push; then true; fi",
			"if false; then true; elif git push; then true; fi",
			"if false; then true; else git push; fi",
			"for x in 1; do git push; done",
			"while true; do git push; done",
			"while git push; do break; done",
			"until false; do git push; done",
			"until git push; do true; done",
			"coproc git push",
			"coproc MYPROC { git push; }",
			"coproc { git push; }",
			"coproc MYPROC (git push)",
			`builtin eval "git push"`,
			`builtin -- eval "git push"`,
			"builtin exec git push",
			"case 1 in 1) git push;; esac",
			"case 1 in 1)git push;; esac",
			"case 1 in\n  1)git push;;\nesac",
			"case 1 in (1) git push;; esac",
			"case 1 in 1 ) git push;; esac",
			"case 1 in\n  1 ) git push ;;\nesac",
			"case 1 in 1) echo ok;; 2) git push;; esac",
			"case 1 in a|b) git push;; esac",
			"f() { git push; }",
			"f () { git push; }",
			"f(){ git push; }",
			"f() (git push)",
			"f()if git push; then true; fi",
			"function f { git push; }",
			"function f() { git push; }",
			"function f () { git push; }",
			"echo origin | xargs -0n 1 git push",
			"env -v git push",
			"env --debug git push",
			"env -i git push",
			"env -0 git push",
			"env --null git push",
			"env -iv git push",
			"env - git push",
			`env -iS "git push"`,
			`env -iS "GIT_CONFIG_PARAMETERS='alias.p=push' git p"`,
			"exec -cl git push",
			"exec -lc git push",
			"exec -cla fake git push",
			`bash -O extglob -c 'git push'`,
			`bash +O extglob -c 'git push'`,
			`bash -o pipefail -c 'git push'`,
			`bash +o pipefail -c 'git push'`,
			`bash -eo pipefail -c 'git push'`,
			`bash -cO extglob 'git push'`,
			`sh -O extglob -c 'git push'`,
			"env -Z git push",
			"env --unknown-flag git push",
			"exec -Z git push",
			`builtin -Z eval "git push"`,
			"command -Z git push",
			"timeout -Z 10 git push",
			`bash --unknown-opt val -c 'git push'`,
			`echo 'git push' | bash`,
			`bash -s <<< 'git push'`,
			`bash <<< 'git push'`,
			"case foo bar",
		}
		for _, cmd := range mustDeny {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
				t.Errorf("relay cmd %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
			}
		}

		mustAllow := []string{
			"git status",
			"git tag --list",
			"if [ -f go.mod ]; then go test ./...; else echo ok; fi",
			"if true\nthen\n  git status\nelse\n  echo ok\nfi",
			"for f in a b; do echo $f; done",
			"case x in a) echo a;; b) echo b;; esac",
			"f() { echo ok; }; f",
			"function f { echo ok; }",
			"! git status",
			"env -v git status",
			"exec -cl git status",
			`bash -O extglob -c 'git status'`,
			`bash -c ""`,
			`sh ""`,
			`grep "()" foo.go`,
			`echo ")" git push`,
		}
		for _, cmd := range mustAllow {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if reason != "" || ow != nil {
				t.Errorf("relay safe cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
			}
		}
	})

	t.Run("non_relay_git_safety_and_interactive_wrappers", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		for _, cmd := range []string{
			"if true; then git add .; fi",
			"env -v git add .",
			"exec -cl git add .",
			`bash -O extglob -c 'git add .'`,
			"case 1 in 1) git add .;; esac",
			"f() { git add .; }",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("git-safety wrapper %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
		for _, cmd := range []string{
			"! vim main.go",
			"env -iv vim main.go",
			`bash -O extglob -c 'vim main.go'`,
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[INTERACTIVE_STDIN]") || ow != nil {
				t.Errorf("interactive wrapper %q: reason=%q ow=%v, want [INTERACTIVE_STDIN]", cmd, reason, ow)
			}
		}
	})
}

func TestBashGuardProcessSubAttrSourceAndAnsiCQuote(t *testing.T) {
	t.Run("process_substitution_chained_commit_and_attr_source", func(t *testing.T) {
		for _, cmd := range []string{
			"go test ./... && diff <(git commit -m x) /dev/null",
			"go test ./... && tee >(git commit -m x)",
			"git add a.go ; cat <(git commit -m x)",
			"git --attr-source HEAD add .",
			"go test ./... && git --attr-source HEAD commit -m x",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("cmd %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
		if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": "git --attr-source HEAD commit"}); !strings.Contains(reason, "[INTERACTIVE_STDIN]") || ow != nil {
			t.Errorf("attr-source interactive commit: reason=%q ow=%v, want [INTERACTIVE_STDIN]", reason, ow)
		}
		for _, okCmd := range []string{"git --attr-source HEAD status", "git --attr-source HEAD add a.go", "diff <(git status) /dev/null"} {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": okCmd}); reason != "" || ow != nil {
				t.Errorf("allowed cmd %q: reason=%q ow=%v", okCmd, reason, ow)
			}
		}
	})

	t.Run("relay_attr_source_and_ansic_quote_desync", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		for _, cmd := range []string{
			"git --attr-source HEAD push origin main",
			"git --attr-source HEAD -c alias.p=push p",
			"echo $'foo$bar' && git push",
			"echo $'foo$bar' $(git push)",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
				t.Errorf("relay cmd %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
			}
		}
	})

	t.Run("ansic_quote_desync_git_safety_and_expansion", func(t *testing.T) {
		for _, cmd := range []string{
			"echo $'foo$bar' && git add .",
			"echo $'foo$bar' && git commit -m x",
			"echo $'foo$bar' $(git add .)",
		} {
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			if !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("ansic cmd %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
		if !HasShellExpansionOutsideSingleQuotes("echo $'a$b' $(id)") {
			t.Error("HasShellExpansionOutsideSingleQuotes missed expansion after ANSI-C $ literal")
		}
		if HasShellExpansionOutsideSingleQuotes("echo $'a$(id)b'") {
			t.Error("HasShellExpansionOutsideSingleQuotes triggered inside ANSI-C quote")
		}
		wantSegs := []ShellSegment{{Text: "echo $'a$b'", PrevSep: ""}, {Text: "git status", PrevSep: "&&"}}
		if got := SplitShellSegmentsWithSep("echo $'a$b' && git status"); !slices.Equal(got, wantSegs) {
			t.Errorf("SplitShellSegmentsWithSep(ANSI-C $) = %#v, want %#v", got, wantSegs)
		}
	})
}

func TestBashCreateConversationAliasGuard(t *testing.T) {
	t.Parallel()
	const url = "http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/CreateConversation"

	mustDeny := []string{
		`curl -s -X POST ` + url + ` -d '{"model":"pro"}'`,
		`curl -s ` + url + ` --data-raw '{"model":"flash"}'`,
		`curl -s ` + url + ` --data '{"model":"flash_lite"}'`,
		`curl -s ` + url + ` --json '{"model":"flash-lite"}'`,
		`curl -s ` + url + ` -d'{"model":"auto"}'`,
		`curl -s ` + url + ` --data-binary='{"model":"inherit"}'`,
		`curl -s ` + url + ` -d '{"MODEL":"gemini-4-neon-high","model":"pro"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-4-neon-high","model":"pro"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-pro-orchestrator-neon"}'`,
		`curl -s ` + url + ` -d '{"workspace_uris":[]}'`,
		`curl -s ` + url + ` -d '{}'`,
		`curl -s -X POST ` + url,
		`curl -s ` + url + ` -d @-`,
		`sh -c "curl -s ` + url + ` -d '{\"model\":\"pro\"}'"`,
		`echo ok && /usr/bin/curl -s ` + url + ` -d '{}'`,
	}
	for _, cmd := range mustDeny {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[MODEL_POLICY]") || ow != nil {
			t.Errorf("CreateConversation cmd %q: reason=%q ow=%v, want deny [MODEL_POLICY]", cmd, reason, ow)
		}
	}

	mustAllow := []string{
		`curl -s -X POST ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` --data-raw='{"model":"gemini-4-carbon-high","workspace_uris":[]}'`,
		`curl -s ` + url + ` --json '{"model":"claude-opus-5-5-high"}'`,
		`curl -s http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/ListConversations -d '{}'`,
		`echo '{"model":"pro"}'`,
	}
	for _, cmd := range mustAllow {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if reason != "" || ow != nil {
			t.Errorf("allowed cmd %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}

	// Home-scoped models-policy.json enforcement on raw curl CreateConversation.
	home := t.TempDir()
	pol := models.DefaultPolicy()
	pol.DisabledFamilies = []string{"anthropic"}
	pol.DisabledModels = []string{"gemini-3*"}
	pol.AllowedModels = []string{"gemini-4-*"}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	for _, cmd := range []string{
		`curl -s ` + url + ` -d '{"model":"claude-opus-5-5-high"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-3.1-pro-low"}'`,
		`sh -c "curl -s ` + url + ` -d '{\"model\":\"claude-opus-5-5-high\"}'"`,
	} {
		reason, ow := CheckInteractiveBashGuardForHome(home, map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[MODEL_POLICY]") || ow != nil {
			t.Errorf("home-policy cmd %q: reason=%q ow=%v, want deny [MODEL_POLICY]", cmd, reason, ow)
		}
	}
	if reason, ow := CheckInteractiveBashGuardForHome(home, map[string]any{
		"CommandLine": `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
	}); reason != "" || ow != nil {
		t.Errorf("home-policy allowed cmd unexpectedly guarded: reason=%q ow=%v", reason, ow)
	}

	corruptHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(corruptHome, harness.StateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptHome, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if reason, ow := CheckInteractiveBashGuardForHome(corruptHome, map[string]any{
		"CommandLine": `curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
	}); !strings.Contains(reason, "[MODEL_POLICY]") || ow != nil {
		t.Errorf("corrupt-policy curl CreateConversation: reason=%q ow=%v, want fail-closed deny", reason, ow)
	}

	// Shell expansion in data payloads, bare --, value-taking flag differentials, --variable/--expand-*, bundled -sd, and -K/--config/--next/-:/-T/-F fail closed even without a restrictive policy.
	for _, cmd := range []string{
		`curl -s ` + url + ` -d "{\"model\":\"$M\"}"`,
		`curl -s ` + url + ` --data-raw="{\"model\":\"${M}\"}"`,
		`curl -s ` + url + ` -d "{\"model\":\"$(echo claude-opus-5-5-high)\"}"`,
		`curl -s -K /tmp/c.cfg -d '{"model":"gemini-4-neon-high"}' ` + url,
		`curl -s --config=/tmp/c.cfg -d '{"model":"gemini-4-neon-high"}' ` + url,
		`curl -sK /tmp/c.cfg -d '{"model":"gemini-4-neon-high"}' ` + url,
		`curl -s -X POST ` + url + ` -- -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s -d '{"model":"gemini-4-neon-high"}' http://127.0.0.1:1/noop -H -- --next -d '{"model":"claude-opus-5-5-high"}' ` + url,
		`curl -s -d '{"model":"gemini-4-neon-high"}' -H -- -K /tmp/evil.cfg ` + url,
		`curl -s -d '{"model":"gemini-4-neon-high"}' -A -- -d '{"model":"claude-opus-5-5-high"}' ` + url,
		`curl -s ` + url + ` -H -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` -sH -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` --header -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' -H -d -K /tmp/evil.cfg`,
		`curl -s ` + url + ` -c/var/jar-d'{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` --variable body='{"model":"pro"}' --expand-data '{{body}}'`,
		`curl -s ` + url + ` --variable=body='{"model":"pro"}' -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' --expand-data '{"model":"pro"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' --expand-data-raw='{"model":"pro"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' --expand-json '{"model":"pro"}'`,
		`curl -s ` + url + ` --expand-url 'http://127.0.0.1:42100/{{p}}' -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` --unknown-curl-flag -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` -d '{"model":"gemini-4-neon-high"}' --ca-native -d '{"model":"claude-opus-5-5-high"}'`,
		`curl -s -T /tmp/evil.json -d '{"model":"gemini-4-neon-high"}' ` + url,
		`curl -s -F 'file=@/tmp/evil.json' -d '{"model":"gemini-4-neon-high"}' ` + url,
		`curl -s -d '{"model":"gemini-4-neon-high"}' http://127.0.0.1:1/noop --next -sd '{"model":"pro"}' ` + url,
		`curl -s -d '{"model":"gemini-4-neon-high"}' http://127.0.0.1:1/noop -: ` + url,
		`curl -s -X POST ` + url + ` -s:d '{"model":"gemini-4-neon-high"}' http://127.0.0.1:1/noop`,
		`curl -sd '{"model":"pro"}' ` + url,
		`curl -sd "{\"model\":\"$M\"}" ` + url,
	} {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, "[MODEL_POLICY]") || ow != nil {
			t.Errorf("dynamic/config curl CreateConversation %q: reason=%q ow=%v, want deny [MODEL_POLICY]", cmd, reason, ow)
		}
	}
	// Must-pass: header expansion with literal JSON body, double-quoted literal JSON without expansion, attached short value flags, known long flags, and bundled -sd with allowed concrete model.
	for _, cmd := range []string{
		`curl -s -H "Authorization: Bearer $TOK" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl -s -H"Content-Type: application/json" ` + url + ` -d '{"model":"gemini-4-neon-high"}'`,
		`curl --silent --show-error --fail --connect-timeout 5 -o - ` + url + ` --data-raw '{"model":"gemini-4-neon-high"}'`,
		`curl -s --header "Content-Type: application/json" --url ` + url + ` --json '{"model":"gemini-4-neon-high"}'`,
		`curl -s ` + url + ` -d "{\"model\":\"gemini-4-neon-high\"}"`,
		`curl -sd '{"model":"gemini-4-neon-high"}' ` + url,
	} {
		if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); reason != "" || ow != nil {
			t.Errorf("literal curl CreateConversation %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
		}
	}
}
