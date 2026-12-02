package guard

import (
	"slices"
	"strings"
	"testing"
)

func TestBashGuardRedirectionsRound2(t *testing.T) {
	t.Run("relay_must_deny_redirection_bypasses_and_malformed", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		mustDeny := []string{
			"2>/dev/null git push", ">/dev/null git push", "2>&1 git push",
			"> /dev/null sh -c 'git push'", "2> /dev/null git push", ">> /tmp/out git push",
			">>out git push", "< /dev/null git push", "<in git push", "<<<str git push",
			"<<< str git push", "<>rw git push", ">|out git push", "&>/dev/null git push",
			"&>>out git push", "bash 2>/dev/null -c 'git push'", "bash 2> /dev/null -c 'git push'",
			"bash -c 2>/dev/null 'git push'", "bash -c '2>/dev/null git push'",
			"git 2>/dev/null push", "git 2> /dev/null push", "git 2>/dev/null -c alias.p=push p",
			"git -C repo 2>/dev/null push", "git -C 2>/dev/null repo push", "git>/dev/null push",
			"{fd}>/dev/null git push", `env -S "2>/dev/null git push"`,
			`eval 2>/dev/null 'git push'`, `eval '2>/dev/null git push'`,
			"case x in a) >/dev/null git push;; esac", "case x in\n  a) >/dev/null git push;;\nesac",
			"case x in a)>/dev/null git push;; esac",
			"bash < /tmp/script", "bash <<< 'git push'", "bash <> /tmp/rw", "bash <&3",
			"bash <<'EOF'\ngit push\nEOF",
			"git status >", "echo hi 2>", ">", "git > > /dev/null status", "bash <<<",
		}
		for _, cmd := range mustDeny {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
				t.Errorf("relay redirect %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
			}
		}
		mustAllow := []string{
			`echo ">"`, `echo "2>/dev/null"`, `grep ">" file.go`, `git commit -m ">"`,
			`git commit -m "2>/dev/null"`, "2>&1 git commit -m x", "2>/dev/null git status",
			"git status > /dev/null", "bash -c 'git status' < /dev/null",
			"diff <(git status) /dev/null", "if [[ a < b ]]; then git status; fi",
			"exec 3>/dev/null", "(ls) >/dev/null",
		}
		for _, cmd := range mustAllow {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); reason != "" || ow != nil {
				t.Errorf("relay safe redirect %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
			}
		}
	})

	t.Run("git_safety_and_interactive_with_redirections", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		for _, cmd := range []string{"env 2>/dev/null git add .", "2>/dev/null git add .", "git 2>/dev/null add .", "go test ./... && 2>&1 git commit -m x"} {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("git-safety redirect %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
		for _, cmd := range []string{"2>&1 git commit", "> /dev/null vim main.go"} {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[INTERACTIVE_STDIN]") || ow != nil {
				t.Errorf("interactive redirect %q: reason=%q ow=%v, want [INTERACTIVE_STDIN]", cmd, reason, ow)
			}
		}
		if cmd, rest := UnwrapSegmentCommand([]string{"2>/dev/null", "git", "push"}); cmd != "git" || !slices.Equal(rest, []string{"push"}) {
			t.Errorf("UnwrapSegmentCommand(leading redir) = (%q, %#v)", cmd, rest)
		}
		if sub, subArgs := SkipGitGlobalFlags([]string{"2>/dev/null", "push"}); sub != "push" || len(subArgs) != 0 {
			t.Errorf("SkipGitGlobalFlags(redir) = (%q, %#v)", sub, subArgs)
		}
		if sub, _ := SkipGitGlobalFlags([]string{"-C", "2>/dev/null", "repo", "push"}); sub != "push" {
			t.Errorf("SkipGitGlobalFlags(-C redir repo push) = %q, want push", sub)
		}
		if rem := UnwrapEnvOrExec("env", []string{"2>/dev/null", "git", "add", "."}); !slices.Equal(rem, []string{"git", "add", "."}) {
			t.Errorf("UnwrapEnvOrExec(redir) = %#v", rem)
		}
		if nested, ok, unparsed := extractPosixShellDashC([]string{"2>/dev/null", "-c", "git push"}, ""); !ok || unparsed || nested != "git push" {
			t.Errorf("extractPosixShellDashC(redir) = (%q, %v, %v)", nested, ok, unparsed)
		}
		if reason := checkRelayGitConfigAlias([]string{"2>/dev/null", "-c", "alias.p=push", "p"}); !strings.Contains(reason, "[RELAY_GUARD]") {
			t.Errorf("checkRelayGitConfigAlias(redir) = %q", reason)
		}
	})
}

func TestBashGuardCaseFunctionSubshellBackticksHeredocAndContRound2(t *testing.T) {
	t.Run("relay_case_function_cmdsub_backtick_heredoc_continuations", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		mustDeny := []string{
			`case "a)b" in "a)b" ) git push;; esac`, `case "a)b" in "a)b") git push;; esac`,
			`case "a)b" in "a)b")git push;; esac`, `case 'a)b' in 'a)b' ) git push;; esac`,
			`case x in a`, `case "a)b" in "a)b"`,
			`function f()case x in a) git push;; esac`, `function f ()case x in a) git push;; esac`,
			`function f(){(git push);}`, `function f (){(git push);}`,
			`function f()case "a)b" in "a)b" ) git push;; esac`, `function f()bogus`, `function f ()bogus`,
			`echo "$(case 1 in 1) git push;; esac)"`, `echo $(case 1 in 1) git push;; esac)`,
			`echo "$(case 1 in (1) git push;; esac)"`, `echo "$(case 1 in 1) echo ok;; 2) git push;; esac)"`,
			`echo "$(case 1 in 1) (git push);; esac)"`, `echo "$(case 1 in 1) echo "$(git push)";; esac)"`,
			"case x in\n  \"$(echo ')')\" ) git push;;\nesac",
			"echo `echo \\`git push\\``", "echo `echo \\$(git push)`",
			"echo \"`echo \\`git push\\``\"", "echo \"`echo \\\"\\`git push\\`\\\"`\"",
			"echo `echo \\`echo \\\\\\`git push\\\\\\`\\``",
			"cat <<E1 <<E2\na\nE1\nb\nE2\ngit push", "cat <<E1 <<E2\na\nE1\nb",
			"cat <<EOF\r\nbody\r\nEOF\r\ngit push", "cat <<E\\\nOF\nhi\nEOF\ngit push",
			"cat <<\"E\\\"OF\"\nhi\nE\"OF\ngit push", "cat <<$'EOF'\nhi\nEOF\ngit push",
			"cat <<EOF\nhello", "cat <<'EOF\nhello\nEOF", "cat <<EOF\n\tEOF\ngit push",
			"cat <<< 'ok'\ngit push",
			"echo \"$\\\n(git push)\"", "echo $\\\n(git push)", "cat <\\\n(git push)", "tee >\\\n(git push)",
			"echo $\\\n'\\''; git push", "echo ok &\\\n& git push", "echo hi |\\\n| git push",
			"cmd\\\n#; git push", "echo hi\\\n#; git push", "echo \"a\"\\\n#; git push",
		}
		for _, cmd := range mustDeny {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
				t.Errorf("relay r2 %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
			}
		}
		mustAllow := []string{
			`case "a)b" in "a)b" ) echo ok;; esac`, "case x in\n  a) echo ok;;\nesac",
			`function f()case x in a) echo ok;; esac`, `function f(){(echo ok);}`,
			`echo "$(case 1 in 1) echo ok;; esac)"`, "echo `echo \\`git status\\``",
			"echo \"`echo \\`git status\\``\"", `echo '$(case 1 in 1) git push;; esac)'`,
			"cat <<E\\\nOF\ngit push\nEOF\ngit status", "cat <<\"E\\\"OF\"\ngit push\nE\"OF\ngit status",
			"cat <<$'EOF'\ngit push\nEOF\ngit status", "cat <<-EOF\n\tgit push\n\tEOF\ngit status",
			"cat <<< 'ok'\ngit status", "echo ok \\\n# git push\ngit status",
			"echo \"$\\\n(git status)\"", "echo $\\\n'a; git push'", "cmd\\\n#; git status",
		}
		for _, cmd := range mustAllow {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); reason != "" || ow != nil {
				t.Errorf("relay r2 safe %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
			}
		}
	})

	t.Run("non_relay_git_safety_r2", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		for _, cmd := range []string{
			`echo "$(case 1 in 1) git add .;; esac)"`, "echo `echo \\`git add .\\``",
			`go test ./... && echo "$(case 1 in 1) git commit -m x;; esac)"`,
			"git add a.go &\\\n& git commit -m x", "echo \"$\\\n(git add .)\"",
			"cmd\\\n#; git add .", "go test ./... && cmd\\\n#; git commit -m x",
		} {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("git-safety r2 %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
	})
}
