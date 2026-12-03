package guard

import (
	"strings"
	"testing"
)

func assertGuardDeny(t *testing.T, label, wantSub string, cmds []string) {
	t.Helper()
	for _, cmd := range cmds {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if !strings.Contains(reason, wantSub) || ow != nil {
			t.Errorf("%s %q: reason=%q ow=%v, want %s", label, cmd, reason, ow, wantSub)
		}
	}
}

func assertGuardAllow(t *testing.T, label string, cmds []string) {
	t.Helper()
	for _, cmd := range cmds {
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		if reason != "" || ow != nil {
			t.Errorf("%s %q unexpectedly guarded: reason=%q ow=%v", label, cmd, reason, ow)
		}
	}
}

func TestBashGuardRound4PosixShellFlagsAndXargs(t *testing.T) {
	t.Run("relay_posix_shell_attached_o_and_xargs_opt_args", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay B1/B2", "[RELAY_GUARD]", []string{
			`sh -oerrexit -c "git push"`,
			`sh +oerrexit -c "git push"`,
			`bash -Oextglob -c "git push"`,
			`sh -coerrexit "git push"`,
			`bash -oo errexit nounset -c "git push"`,
			`sh -o`,
			`xargs --replace git push`,
			`xargs --eof git push`,
			`xargs --max-lines git push`,
			`xargs -eI git push`,
			`xargs -lI git push`,
		})
		assertGuardAllow(t, "relay B1/B2 safe", []string{
			`sh -o errexit -c "git status"`,
			`sh -oerrexit -c "git status"`,
			`bash -Oextglob -c "git status"`,
			`sh +oerrexit -c "git status"`,
			`xargs --replace={} git status`,
			`xargs --replace git status`,
			`xargs --eof=END git status`,
			`xargs --max-lines=2 git status`,
		})
	})

	t.Run("non_relay_posix_shell_and_xargs", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety B1/B2", "[GIT_SAFETY]", []string{
			`sh +oerrexit -c "git add ."`,
			`bash -Oextglob -c "git add ."`,
			`sh -oerrexit -c "git add ."`,
			`xargs --max-lines git add .`,
			`xargs --replace git add .`,
			`xargs --eof git add .`,
		})
		assertGuardDeny(t, "interactive B1/B2", "[INTERACTIVE_STDIN]", []string{
			`sh -oerrexit -c "vim a.go"`,
			`bash -Oextglob -c "vim a.go"`,
			`xargs --replace vim a.go`,
			`xargs --eof vim a.go`,
		})
		assertGuardAllow(t, "non-relay B1/B2 safe", []string{
			`sh -o errexit -c "git status"`,
			`sh -oerrexit -c "git status"`,
			`xargs --replace={} git status`,
			`xargs --replace git status`,
		})
	})
}

func TestBashGuardRound4EnvSplitAndRelayScope(t *testing.T) {
	t.Run("relay_env_split_and_non_env_dash_S", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay B3/M2", "[RELAY_GUARD]", []string{
			`env -S "X='a\\' ' GIT_CONFIG_PARAMETERS=x git push \\'"`,
			`env -S "X='a\\\\' git push"`,
			`env -S "GIT_CONFIG_PARAMETERS=x git status"`,
			`sudo -n env -S "GIT_CONFIG_COUNT=1 git status"`,
			`env -S "env -S 'GIT_CONFIG_GLOBAL=/tmp/x git status'"`,
			`env -S "echo # comment"`,
			`env -S "echo 'unclosed"`,
			`env -S 'echo trailing\'`,
			`env -S "echo 'a\\tb'"`,
			`env -S "$CMD"`,
		})
		assertGuardAllow(t, "relay B3/M2 safe", []string{
			`env -S git\_status`,
			`env -S 'git\_status'`,
			`env -S "git\_status"`,
			`env -S "X='a\\' ' git status \\'"`,
			`rg -S "foo$"`,
			`rg -S "\\w+"`,
			`git log -S "#tag"`,
			`ssh -o BatchMode=yes -S "$SOCK" host cmd`,
			`echo -- -S "$VAR"`,
		})
	})

	t.Run("non_relay_env_split_single_quote_escapes", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety B3", "[GIT_SAFETY]", []string{
			`env -S "X='a\\' ' git add . \\'"`,
			`env -S "X='a\\\\' git add ."`,
			`env -S "git add . # comment"`,
		})
		assertGuardAllow(t, "non-relay B3 safe", []string{
			`env -S git\_status`,
			`env -S 'git\_status'`,
			`env -S "X='a\\' ' git status \\'"`,
		})
	})
}

func TestBashGuardRound4AnsiCParity(t *testing.T) {
	t.Run("relay_ansic_valid_and_invalid", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay B4", "[RELAY_GUARD]", []string{
			`git $'\x70ush'`,
			`sh -c $'git\tpush'`,
			`sh -c $'true\ngit push'`,
			`sh -c $'git \\\npush'`,
			`sh -c $'git\x20push'`,
			`git $'\x70\x00ush'`,
			`git $'\uD800'`,
			`echo $'unclosed`,
			`echo $'\c' ; git push`,
			`echo $'\c\'' ; git push`,
			`echo $'\c\\' ; git push`,
			`echo $'\\' ; git push`,
			`echo hi > $'\uD800' ; git status`,
		})
		assertGuardAllow(t, "relay B4 safe", []string{
			`git $'\x73tatus'`,
			`sh -c $'git\tstatus'`,
			`echo $'hello\nworld'`,
			`echo $'\\'`,
			`echo $'\''`,
		})
	})

	t.Run("non_relay_ansic_decoding_and_fallback", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety B4", "[GIT_SAFETY]", []string{
			`git $'\x61dd' .`,
			`git $'\x61dd' . $'\uD800'`,
			`sh -c $'git\tadd\t.'`,
			`sh -c $'echo ok\ngit add .'`,
			`echo $'\c' ; git add .`,
			`echo $'\c\'' ; git add .`,
		})
		assertGuardDeny(t, "interactive B4", "[INTERACTIVE_STDIN]", []string{
			`$'\x76im' main.go`,
			`sh -c $'echo ok\nvim main.go'`,
		})
		assertGuardAllow(t, "non-relay B4 safe", []string{
			`git $'\x73tatus'`,
			`sh -c $'git\tstatus'`,
		})
	})
}

func TestBashGuardRound4RelayDynamicExpansionsAndIncludes(t *testing.T) {
	t.Run("relay_dynamic_expansions_and_git_include", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay B5/M1", "[RELAY_GUARD]", []string{
			`$CMD`,
			`${CMD}`,
			`g${x}t`,
			"`echo git` status",
			`env $CMD`,
			`sudo -n $CMD`,
			`xargs $CMD`,
			`command $CMD`,
			`nohup $CMD`,
			`timeout 10 $CMD`,
			`f() { $CMD; }`,
			`f(){$CMD;}`,
			`f() { git $SUB; }`,
			`git $SUB`,
			`git ${SUB:-push}`,
			"git `echo push`",
			`git -C repo $SUB`,
			`git -- $SUB`,
			`git -c $K=v status`,
			`git -c$K=v status`,
			`git -c "$KV" status`,
			`git --config-env=${K}=ENV status`,
			`git --config-env $K=ENV status`,
			`git -$F status`,
			`git -c include.path=/tmp/x status`,
			`git -c includeIf.gitdir:/tmp/.path=/tmp/x status`,
			`git -cinclude.path=/tmp/x status`,
			`git --config-env=include.path=P status`,
			`git --config-env includeif.gitdir:/tmp/.path=P status`,
			`$K=v git status`,
			`${K}=v git status`,
			`env $K=v git status`,
			`export $K=v`,
			`sh -c "$CMD"`,
			`sh -c $CMD`,
			`sh -c "git $SUB"`,
			`bash -c "$CMD"`,
			`eval "$CMD"`,
			`eval $CMD`,
			`eval -- "$CMD"`,
			`sh -c 'git $SUB'`,
		})
		assertGuardAllow(t, "relay B5/M1 safe", []string{
			`sh -c 'echo $HOME'`,
			`sh -c 'git status'`,
			`sh -c "echo \$HOME"`,
			`sh -c 'echo "$1"' _ "$ARG"`,
			`eval 'echo $HOME'`,
			`echo '$HOME'`,
			`echo "$HOME"`,
			`git commit -m '$foo'`,
			`git commit -m "$foo"`,
			`git -c user.name="$NAME" status`,
			`git --config-env=user.name=MY_NAME status`,
			`git -C "$DIR" status`,
			`FOO="$BAR" git status`,
			`PATH="$HOME/.local/bin:$PATH" git status`,
			`export FOO="$BAR"`,
		})
	})
}

func TestBashGuardRound4BraceQuotesAndFallback(t *testing.T) {
	t.Run("non_relay_brace_apostrophe_ansic_and_parity", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety B6/M5/M7", "[GIT_SAFETY]", []string{
			`go test ./... && git commit -m "${x:-don't}"`,
			`FOO="${x:-don't}" git add .`,
			`git add "${x:-'a'}" .`,
			`2>/dev/null git add "${x:-don't}" .`,
			`echo "${x:-$'$(git add .)'}"`,
			`go test ./... && echo "${x:-$'$(git commit -m x)'}"`,
			`echo "${x:-'a"'"}" && git add .`,
			`echo "${x:-'a"'"}" && (git add .)`,
			`echo "${x:-'"'}" && git add . && echo '"'`,
		})
		assertGuardDeny(t, "interactive B6/M7", "[INTERACTIVE_STDIN]", []string{
			`vim "${x:-don't}"`,
			"echo \"${x:-$'`vim`'}\"",
		})
		assertGuardAllow(t, "non-relay B6 safe", []string{
			`echo "${x:-don't}"`,
			`git commit -m "${x:-don't}"`,
		})
	})

	t.Run("relay_brace_ansic_and_parity_fail_closed", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay M5/M7", "[RELAY_GUARD]", []string{
			`echo "${x:-$'$(git add .)'}"`,
			"echo \"${x:-$'`vim`'}\"",
			`echo "${x:-'a"'"}" && git add .`,
			`echo "${x:-'a"'"}" && (git add .)`,
			`echo "${x:-'"'}" && git add . && echo '"'`,
		})
	})
}

func TestBashGuardRound4CaseBracketsRedirAndNesting(t *testing.T) {
	t.Run("relay_case_brackets_redir_nested", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay B7/B8/M6", "[RELAY_GUARD]", []string{
			`case ')' in [)] ) git push;; esac`,
			"case ')' in\n  [)] ) git push;;\nesac",
			`case 'a' in [[:alpha:])] ) git push;; esac`,
			`case 'a' in [])] ) git push;; esac`,
			`echo "$(case ')' in [)] ) git push;; esac)"`,
			`2> case case x in a) git push;; esac`,
			`case x in a) case y in b) git push;; esac;; esac`,
		})
		assertGuardAllow(t, "relay B7/B8/M6 safe", []string{
			`case 'a' in [)] ) git status;; esac`,
			`2> case case x in a) git status;; esac`,
			`case x in a) case y in b) git status;; esac;; esac`,
		})
	})

	t.Run("non_relay_case_brackets_redir_nested", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety B7/B8/M6", "[GIT_SAFETY]", []string{
			`case ')' in [)] ) git add .;; esac`,
			`case 'a' in [^)] ) git add .;; esac`,
			`2> case case x in a) git add .;; esac`,
			`case x in a) case y in b) git add .;; esac;; esac`,
		})
		assertGuardDeny(t, "interactive B8/M6", "[INTERACTIVE_STDIN]", []string{
			`2> case case x in a) vim main.go;; esac`,
			`case x in a) case y in b) vim main.go;; esac;; esac`,
		})
		assertGuardAllow(t, "non-relay B7/B8/M6 safe", []string{
			`case 'a' in [)] ) git status;; esac`,
			`2> case case x in a) git status;; esac`,
			`case x in a) case y in b) git status;; esac;; esac`,
		})
	})
}

func TestBashGuardRound4ArithHeredocBangAndNudge(t *testing.T) {
	t.Run("relay_arith_and_heredoc_expansions", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardAllow(t, "relay M3/M4 safe", []string{
			`echo $((1 << 2))`,
			`echo "$((1 << 2))"`,
			`(( x = 1 << 2 ))`,
			`echo "$(echo $((1 << 2)))"`,
			"cat <<'EOF'\n$(git push)\nEOF",
			"cat <<EOF\n'\nEOF\ngit status",
		})
		assertGuardDeny(t, "relay M3/M4 deny", "[RELAY_GUARD]", []string{
			"echo \"$(cat <<EOF\n)\nEOF\ngit push\n)\"",
			`echo $(( $(git push) << 2 ))`,
			`(( a[$(git push)] = 1 ))`,
			`((git push); echo ok)`,
			"cat <<EOF\n$(git push)\nEOF",
			"cat <<EOF\n'$(git push)'\nEOF",
		})
	})

	t.Run("expansion_heredoc_and_bang_extglob", func(t *testing.T) {
		if !HasShellExpansionOutsideSingleQuotes("cat <<'EOF'\n'\nEOF\necho $(rm -rf /)") {
			t.Error("expected expansion after quoted heredoc containing apostrophe")
		}
		if HasShellExpansionOutsideSingleQuotes("cat <<'EOF'\n$(git push)\nEOF") {
			t.Error("quoted heredoc $(git push) must not trigger expansion")
		}
		if !HasShellExpansionOutsideSingleQuotes("cat <<EOF\n$(git push)\nEOF") {
			t.Error("unquoted heredoc $(git push) must trigger expansion")
		}
		if !HasShellExpansionOutsideSingleQuotes("git diff -- !(a`cmd`)") {
			t.Error("extglob !(a`cmd`) must trigger expansion")
		}
		if !HasShellExpansionOutsideSingleQuotes("!(a$(id))") {
			t.Error("extglob !(a$(id)) must trigger expansion")
		}
		if HasShellExpansionOutsideSingleQuotes("git diff -- !(foo.txt)") {
			t.Error("plain extglob !(foo.txt) must not trigger expansion")
		}
	})

	t.Run("nudge_grep_query_heredoc_and_pipes", func(t *testing.T) {
		if tool, pat, _, ok := extractBashGrepQuery("cat <<EOF\n\tEOF\ngrep MySymbol main.go\nEOF"); ok {
			t.Errorf("non-<<- heredoc with tab EOF falsely matched grep: (%q, %q)", tool, pat)
		}
		if tool, pat, _, ok := extractBashGrepQuery("cat <<-EOF\n\tEOF\ngrep MySymbol main.go"); !ok || tool != "grep" || pat != "MySymbol" {
			t.Errorf("<<- heredoc after tab EOF = (%q, %q, %v), want (grep, MySymbol, true)", tool, pat, ok)
		}
		if _, _, _, ok := extractBashGrepQuery("echo hi | grep MySymbol"); ok {
			t.Error("piped grep stage must be skipped")
		}
		if _, _, _, ok := extractBashGrepQuery("echo hi |& grep MySymbol"); ok {
			t.Error("pipe-stderr grep stage must be skipped")
		}
		if tool, pat, _, ok := extractBashGrepQuery("echo hi && grep MySymbol main.go"); !ok || tool != "grep" || pat != "MySymbol" {
			t.Errorf("chained grep after && = (%q, %q, %v), want (grep, MySymbol, true)", tool, pat, ok)
		}
	})
}
