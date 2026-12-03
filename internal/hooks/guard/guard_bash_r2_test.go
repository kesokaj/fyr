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
		if nested, ok, unparsed := extractPosixShellDashCWithStdinOpts([]string{"2>/dev/null", "-c", "git push"}, nil, "", false, true); !ok || unparsed || !slices.Equal(nested, []string{"git push"}) {
			t.Errorf("extractPosixShellDashCWithStdinOpts(redir) = (%#v, %v, %v)", nested, ok, unparsed)
		}
		if reason := checkRelayGitConfigAliasOpts([]string{"2>/dev/null", "-c", "alias.p=push", "p"}, nil, true); !strings.Contains(reason, "[RELAY_GUARD]") {
			t.Errorf("checkRelayGitConfigAliasOpts(redir) = %q", reason)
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

func TestBashGuardRound3(t *testing.T) {
	t.Run("relay_r3_comment_heredoc_brace_redir_noclobber_case", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		mustDeny := []string{
			"echo \"$( (true)#)\ngit push\n)\"",
			"echo \"$(case a in a)#)\ngit push\nesac)\"",
			"(true)# '\ngit push",
			"(true)# '\n$(git push)",
			"echo \"$(cat <<EOF\n)\nEOF\ngit push\n)\"",
			"echo \"$(cat <<-'EOF'\n\t)\n\tEOF\ngit push\n)\"",
			"echo \"$(cat <<E1 <<E2\n)\nE1\n)\nE2\ngit push\n)\"",
			"echo $(cat <<EOF\n)\nEOF\ngit push\n)",
			"cat <(cat <<EOF\n)\nEOF\ngit push\n)",
			"tee >(cat <<EOF\n)\nEOF\ngit push\n)",
			"(cat <<EOF\n)\nEOF\ngit push\n)",
			"echo \"$(cat <<EOF\n)\n\tEOF\ngit push\n)\"",
			"echo \"$(cat <<EOF)\"\nhello\nEOF",
			"echo \"$(cat <<\n)\"",
			"echo \"$(cat <<EOF\n$(git push)\nEOF\n)\"",
			`echo "${x:-"'"}" && git push && echo "'"`,
			`echo "${x:-'"'}" && git push && echo '"'`,
			`echo "${x:-${y:-"'"}}" && git push && echo "'"`,
			`echo "${x:-"a\"b}"}" && git push`,
			`echo "${x:-$'a}b'}" && git push`,
			`echo "${x:-\"}" && git push`,
			`echo "${x:-"'"}" && echo "$(git push)" && echo "'"`,
			`echo "${x:-$(git push)}"`,
			`echo "${x:-"$(git push)"}"`,
			`echo "${x:-'$(git push)'}"`,
			"echo \"${x:-`git push`}\"",
			"echo \"$\\\n{x:-\"'\"}\" && git push && echo \"'\"",
			`echo "${x:-"unclosed`,
			`echo "${x:-don't}" && git status`,
			`case "${x:-"'"}" in a) git push;; esac`,
			`case x in "${y:-"'"}") git push;; esac`,
			`git -C "<dir>" push`,
			`git -C ">" push`,
			`git --git-dir "<dir>" push`,
			`git -C "2>/dev/null" push`,
			`git -C "{fd}>/dev/null" push`,
			`git -c ">foo=bar" -c alias.p=push p`,
			`bash -c ">/dev/null;git-send-pack"`,
			`env -S 'git -C "<dir>" push'`,
			`(2>/dev/null git push)`,
			`({fd}>/dev/null git push)`,
			`>|/dev/null git push`,
			`2>|/dev/null bash -c 'git push'`,
			"case x in\n  @(a|+(b|c))) git push;;\nesac",
			`case x in(a) git push;; esac`,
			`echo @(a|$(git push))`,
			`echo @(a|+(b|$(git push)))`,
			`echo "$(echo "${x:-")"}" ; git push)"`,
			`!(git push)`,
			"echo ${x:- #}; git push",
			`echo "$(echo ${x:-)} ; git push)"`,
			`env -S 'git --namespace >x push'`,
			`env -S 'git -C a> push'`,
			`env -S 'env -u > GIT_CONFIG_GLOBAL=/tmp/x git status'`,
			`env -S 'git\_push'`,
			`env -S 'FOO=1\_GIT_CONFIG_PARAMETERS=x git status'`,
			`SUB=push env -S 'git "${SUB}"'`,
			`env -S 'git\tpush'`,
			`bash <(echo "git push")`,
			`sh <(echo "git push")`,
			`bash /dev/fd/3`,
			`case ') a b' in ${a:-) a b}) git push ;; esac`,
			"shopt -s extglob\necho !(a)#$(git push)",
			"!(true)# '\ngit push",
			"echo \"$(case x in a) true;; esac\r) true;; x) git push;; esac)\"",
			`echo "${x:-$'a}b'}" && git status`,
		}
		for _, cmd := range mustDeny {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
				t.Errorf("relay r3 %q: reason=%q ow=%v, want [RELAY_GUARD]", cmd, reason, ow)
			}
		}
		mustAllow := []string{
			"echo \"$( (true)#)\ngit status\n)\"",
			"(true)# '\ngit status",
			"echo \"$(cat <<EOF\n)\nEOF\ngit status\n)\"",
			"echo \"$(cat <<-EOF\n\t)\n\tEOF\ngit status\n)\"",
			"echo \"$(cat <<< ')' ; git status)\"",
			`echo "${x:-"'"}" && git status && echo "'"`,
			`echo "${HOME}/file.txt"`,
			`echo "${x:-"ok"}"`,
			`git -C "<dir>" status`,
			`git -C ">" status`,
			`bash -c ">/dev/null;git status"`,
			`>|/dev/null git status`,
			`case x in @(a|b)) echo ok;; esac`,
			`case x in(a) echo ok;; esac`,
			"case x in\n  @(a|b)) echo ok;;\nesac",
			`echo "$(echo $(echo a)#)"`,
			`echo "$(echo $((1+1))#)"`,
			`echo ${x:- #}; git status`,
		}
		for _, cmd := range mustAllow {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); reason != "" || ow != nil {
				t.Errorf("relay r3 safe %q unexpectedly guarded: reason=%q ow=%v", cmd, reason, ow)
			}
		}
	})

	t.Run("non_relay_r3_git_safety_interactive_and_helpers", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		gitSafety := []string{
			"(true)# '\ngit add .",
			"echo \"$( (true)#)\ngit add .\n)\"",
			"echo \"$(cat <<EOF\n)\nEOF\ngit add .\n)\"",
			"go test ./... && echo \"$(cat <<EOF\n)\nEOF\ngit commit -m x\n)\"",
			`echo "${x:-"'"}" && git add . && echo "'"`,
			`echo "${x:-"'"}" && git commit -m x && echo "'"`,
			`echo "${x:-"$(git add .)"}"`,
			`echo "${x:-'$(git add .)'}"`,
			`echo "${x:-'"'}" && git add . && echo '"'`,
			`echo "${x:-don't}" && git add .`,
			`git -C "<dir>" add .`,
			`git -C ">" add .`,
			`go test ./... && git -C "<dir>" commit -m x`,
			`(2>/dev/null git add .)`,
			`>|/dev/null git add .`,
			`echo ok && >|/dev/null git commit -m x`,
			">\\\n|/dev/null git add .",
			"case x in\n  @(a|b)) git add .;;\nesac",
			`case x in @(a|b)) git add .;; esac`,
			`case x in(a) git add .;; esac`,
			`echo @(a|$(git add .))`,
			`!(git add .)`,
			"echo ${x:- #}; git add .",
			`echo "$(echo ${x:-)} ; git add .)"`,
			`env -S 'git --namespace >x add .'`,
			`env -S 'git -C a> add .'`,
			`env -S 'git\_add\_.'`,
			`case ') a b' in ${a:-) a b}) git add . ;; esac`,
			"shopt -s extglob\necho !(a)#$(git add .)",
			"shopt -s extglob\necho !(a)#foo ; git add .",
			"!(true)# '\ngit add .",
			`echo "${x:-don't}" && git add . && echo "isn't"`,
			`echo "${x:-$'foo}bar" && git add . # '`,
			`echo "${x:-don't}" && git commit -m x && echo "isn't"`,
			"echo \"$(case x in a) true;; esac\r) true;; x) git add .;; esac)\"",
		}
		for _, cmd := range gitSafety {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[GIT_SAFETY]") || ow != nil {
				t.Errorf("git-safety r3 %q: reason=%q ow=%v, want [GIT_SAFETY]", cmd, reason, ow)
			}
		}
		interactive := []string{
			"(true)# '\nvim main.go",
			"echo \"$(cat <<EOF\n)\nEOF\nvim main.go\n)\"",
			`echo "${x:-"'"}" && vim main.go && echo "'"`,
			`git -C "<dir>" commit`,
			`bash -c ">/dev/null;vim"`,
			`(2>/dev/null git commit)`,
			`>|/dev/null vim`,
			"echo ${x:- #}; vim main.go",
			`env -S 'git -C a> commit'`,
			`env -S 'git\_commit'`,
			"shopt -s extglob\necho !(a)#foo ; vim main.go",
			`echo "${x:-don't}" && vim main.go && echo "isn't"`,
		}
		for _, cmd := range interactive {
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); !strings.Contains(reason, "[INTERACTIVE_STDIN]") || ow != nil {
				t.Errorf("interactive r3 %q: reason=%q ow=%v, want [INTERACTIVE_STDIN]", cmd, reason, ow)
			}
		}
		if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": `git -C "<dir>" fetch origin`}); reason != "" || ow == nil || !strings.HasPrefix(ow["CommandLine"].(string), "export GIT_TERMINAL_PROMPT=0; ") {
			t.Errorf("git prompt rewrite with quoted -C = (reason=%q, ow=%v), want rewrite", reason, ow)
		}
		for _, raw := range []string{"(2>/dev/null git status)", "({fd}>/dev/null git status)"} {
			toks, _, unparsed := tokenizeSegmentForGuard(raw)
			if unparsed {
				t.Fatalf("tokenizeSegmentForGuard(%q) unparsed=true", raw)
			}
			if cmd, _ := UnwrapSegmentCommand(toks); cmd != "git" {
				t.Errorf("UnwrapSegmentCommand(%q -> %#v) = %q, want git", raw, toks, cmd)
			}
		}
		if pos, ok := redirectOpStartPos("{bad}"); pos != 0 || ok {
			t.Errorf("redirectOpStartPos({bad}) = (%d, %v), want (0, false)", pos, ok)
		}
		if HasShellExpansionOutsideSingleQuotes(`echo "${HOME}"`) || HasShellExpansionOutsideSingleQuotes(`echo "${x:-"ok"}"`) {
			t.Error("HasShellExpansionOutsideSingleQuotes falsely flagged plain ${...}")
		}
		for _, expCmd := range []string{`echo "${x:-$(id)}"`, `echo "${x:-"$(id)"}"`, `echo "${x:-"'"}" && echo "$(id)" && echo "'"`} {
			if !HasShellExpansionOutsideSingleQuotes(expCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", expCmd)
			}
		}
	})
}
