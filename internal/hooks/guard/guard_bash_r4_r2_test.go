package guard

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBashGuardR4Round2ArithAndRecursionBudget(t *testing.T) {
	t.Run("relay_arith_quotes_and_hash", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay arith", "[RELAY_GUARD]", []string{
			`echo $(( '$(git push)' ))`,
			`(( '$(git push)' ))`,
			`echo $(( $'$(git push)' ))`,
			`echo $(( '${a:-$(git push)}' ))`,
			"echo $(( '`git push`' ))",
			`echo $(( \'$(git push)' ))`,
			"(( 1 # )) ; git push ; (( 1\n))",
			"echo $(( 1 # )) ; git push ; echo $(( 1\n))",
		})
		assertGuardAllow(t, "relay arith safe", []string{
			`echo $(( 1 << 2 ))`,
			`(( x = 1 << 2 ))`,
			`echo $(( 1 + (2 * 3) ))`,
			`echo $(( \$(git push) ))`,
		})
	})

	t.Run("non_relay_arith_quotes_and_hash", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety arith", "[GIT_SAFETY]", []string{
			`(( '$(git add .)' ))`,
			`echo $(( '$(git add .)' ))`,
			`echo $(( $'$(git add .)' ))`,
			"(( 1 # )) ; git add . ; (( 1\n))",
		})
		assertGuardDeny(t, "interactive arith", "[INTERACTIVE_STDIN]", []string{
			`(( '$(vim main.go)' ))`,
			"(( 1 # )) ; vim main.go ; (( 1\n))",
		})
		if !HasShellExpansionOutsideSingleQuotes(`(( '$(git push)' ))`) {
			t.Error("HasShellExpansionOutsideSingleQuotes((( '$(git push)' ))) = false, want true")
		}
		if HasShellExpansionOutsideSingleQuotes(`(( x = 1 << 2 ))`) {
			t.Error("HasShellExpansionOutsideSingleQuotes((( x = 1 << 2 ))) = true, want false")
		}
	})

	t.Run("deep_brace_arith_recursion_bounded", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		nested := "1"
		for range 30 {
			nested = `"${a:-'"'$(( ` + nested + ` ))}"`
		}
		cmd := "echo " + nested
		start := time.Now()
		reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
		elapsed := time.Since(start)
		if !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
			t.Fatalf("deep nested command: reason=%q ow=%v, want [RELAY_GUARD]", reason, ow)
		}
		if elapsed > 100*time.Millisecond {
			t.Fatalf("deep nested command took %v, exceeds bounded budget", elapsed)
		}
	})
}

func TestBashGuardR4Round2CaseBraceAndHeredoc(t *testing.T) {
	t.Run("case_brackets_quotes_and_multiline_in", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety case", "[GIT_SAFETY]", []string{
			`case a in ['a]']) git add .;; esac`,
			`case a in [a']']) git add .;; esac`,
			`case a in ["a]"]) git add .;; esac`,
			`case a in ["]"]) git add .;; esac`,
			`case a in [$']']) git add .;; esac`,
			"case a in\n  ['a]'] ) git add .;;\nesac",
			`echo "$(case a in ['a]']) echo 'x)' 'y)' ; git add .;; esac)"`,
			"case a\nin a) git add .;; esac",
			"case a\nin (a) git add .;; esac",
			"case a\nin\t[a']']) git add .;; esac",
		})
		assertGuardDeny(t, "interactive case", "[INTERACTIVE_STDIN]", []string{
			`case a in ['a]']) vim main.go;; esac`,
			"case a\nin (a) vim main.go;; esac",
		})
		assertGuardAllow(t, "non-relay case safe", []string{
			`case a in ['a]']) git status;; esac`,
			`case a in ["]"]) git status;; esac`,
			"case a\nin a) git status;; esac",
		})
	})

	t.Run("relay_case_brackets_and_multiline_in", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay case", "[RELAY_GUARD]", []string{
			`case a in ['a]']) git push;; esac`,
			`case a in [a']']) git push;; esac`,
			`case a in ["]"]) git push;; esac`,
			"case a in\n  ['a]'] ) git push;;\nesac",
			`echo "$(case a in ['a]']) echo 'x)' 'y)' ; git push;; esac)"`,
			"case a\nin a) git push;; esac",
		})
		assertGuardAllow(t, "relay case safe", []string{
			`case a in ['a]']) git status;; esac`,
			`case a in ["]"]) git status;; esac`,
		})
	})

	t.Run("array_subscripts_dq_reconcile_and_unterminated_heredoc", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay subscripts/dq/heredoc", "[RELAY_GUARD]", []string{
			`echo ${a['$(git push)']}`,
			`echo ${a[$'$(git push)']}`,
			`echo ${a[$'\x24(git push)']}`,
			`echo ${!a['$(git push)']}`,
			`echo ${#a['$(git push)']}`,
			`echo "${x:-'a"'"}"}" && git push`,
			"cat <<EOF\n$(git push)",
		})
		assertGuardAllow(t, "relay subscripts safe", []string{
			`echo ${a[0]}`,
			`echo "${a[0]}"`,
			`echo ${a[@]}`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety subscripts/dq/heredoc", "[GIT_SAFETY]", []string{
			`echo ${a['$(git add .)']}`,
			`echo ${a[$'$(git add .)']}`,
			`echo ${a[$'\x24(git add .)']}`,
			`echo ${a["\$(git add .)"]}`,
			`echo "${x:-'a"'"}"}" && git add .`,
			"cat <<EOF\n$(git add .)",
			"cat <<E1 <<E2\r\na\r\nE1\n$(git add .)\nE2",
		})
		assertGuardDeny(t, "interactive heredoc/dq", "[INTERACTIVE_STDIN]", []string{
			"cat <<EOF\n$(vim main.go)",
			`echo "${x:-'"'"}"}" && vim main.go`,
		})
		assertGuardAllow(t, "non-relay quoted unterminated heredoc safe", []string{
			"cat <<'EOF'\n$(git add .)",
			`echo ${a[0]}`,
		})
		if !HasShellExpansionOutsideSingleQuotes(`echo ${a['$(git push)']}`) {
			t.Error("HasShellExpansionOutsideSingleQuotes(subscript) = false, want true")
		}
		if HasShellExpansionOutsideSingleQuotes(`echo ${a[0]}`) {
			t.Error("HasShellExpansionOutsideSingleQuotes(${a[0]}) = true, want false")
		}
	})
}

func TestBashGuardR4Round2RedirFallbackShellFlagsAndEnv(t *testing.T) {
	t.Run("non_relay_redir_fallback_and_target_metachars", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety redir fallback", "[GIT_SAFETY]", []string{
			`2>/dev/null git add . > "${x:-'a"'"}"`,
			`2>"${x:-don't}" git add .`,
			`git 2>/dev/null add . > "${x:-'a"'"}"`,
			`echo ok && 2>/dev/null git commit -m x > "${x:-'a"'"}"`,
			`2>/dev/null sh -c "git add ." > "${x:-'a"'"}"`,
			`sh 2>/dev/null -c "git add ." > "${x:-'a"'"}"`,
		})
		assertGuardDeny(t, "interactive redir fallback", "[INTERACTIVE_STDIN]", []string{
			`2> "${x:-don't}" vim main.go`,
			`2>/dev/null vim a.go > "${x:-'a"'"}"`,
		})
		for _, tc := range []struct {
			raw  string
			want int
		}{
			{"file;cmd", 4}, {"file&cmd", 4}, {"file|cmd", 4}, {"file)cmd", 4}, {"file(cmd", 4},
		} {
			if end, ok := scanRawTargetWordMode(tc.raw, 0, true); !ok || end != tc.want {
				t.Errorf("scanRawTargetWordMode(%q, true) = (%d, %v), want (%d, true)", tc.raw, end, ok, tc.want)
			}
		}
	})

	t.Run("posix_shell_o_clusters_both_dialects", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay -o clusters", "[RELAY_GUARD]", []string{
			`bash -oc errexit "git push"`,
			`bash -oe pipefail -c "git push"`,
			`bash -Oe extglob -c "git push"`,
			`bash -coe errexit "git push"`,
			`sh -oc errexit "git push"`,
			`sh -oe errexit -c "git push"`,
			`sh -oerrexit -c "git push"`,
			`sh +oerrexit -c "git push"`,
			`bash -o $OPT -c "git status"`,
		})
		assertGuardAllow(t, "relay -o clusters safe", []string{
			`bash -oc errexit "git status"`,
			`bash -oe pipefail -c "git status"`,
			`sh -oerrexit -c "git status"`,
			`bash -Oextglob -c "git status"`,
			`sh +oerrexit -c "git status"`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety -o clusters", "[GIT_SAFETY]", []string{
			`bash -oc errexit "git add ."`,
			`bash -oe pipefail -c "git add ."`,
			`bash -coe errexit "git add ."`,
			`sh -oc errexit "git add ."`,
			`sh +oerrexit -c "git add ."`,
		})
		assertGuardDeny(t, "interactive -o clusters", "[INTERACTIVE_STDIN]", []string{
			`bash -oc errexit "vim a.go"`,
			`sh -oc errexit "vim a.go"`,
		})
	})

	t.Run("env_split_backslash_c_abbrevs_and_tokExp", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety env -S/abbrev", "[GIT_SAFETY]", []string{
			`env -S "git\cignored" add .`,
			`env -S "git\_add\cignored" .`,
			`env --split="git add ."`,
			`env --split "git add ."`,
			`env --ch=/tmp git add .`,
			`env --uns=FOO git add .`,
			`env --arg=g git add .`,
			`env --ignore-e git add .`,
			`timeout --sig=9 10 git add .`,
			`nice --adj=5 git add .`,
			`/usr/bin/time -q git add .`,
		})
		assertGuardDeny(t, "interactive env -S", "[INTERACTIVE_STDIN]", []string{
			`env -S "vim\cignored" main.go`,
			`env --split="vim main.go"`,
		})
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay env/exec exp & abbrev", "[RELAY_GUARD]", []string{
			`env -S "git\cignored" push`,
			`env --split="git push"`,
			`env FOO=$BAR git status`,
			`env -u $X git status`,
			`env --unset=$X git status`,
			`env -C $X git status`,
			`exec -a $X git status`,
		})
		assertGuardAllow(t, "relay env/exec quoted safe", []string{
			`env FOO="$BAR" git status`,
			`env -u "$X" git status`,
			`env --unset="$X" git status`,
			`env -C "$DIR" git status`,
			`exec -a "$NAME" git status`,
			`env --split="git status"`,
			`env --ch=/tmp git status`,
		})
	})
}

func TestBashGuardR4Round2RelayExpansionsWrappersSudoXargsAndCRLF(t *testing.T) {
	t.Run("relay_append_export_git_wrappers_sudo_xargs", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r2 hardening", "[RELAY_GUARD]", []string{
			`GIT_CONFIG_PARAMETERS+="'alias.p=push'" git p`,
			`export GIT_CONFIG_GLOBAL+=/tmp/x`,
			`FOO+=bar git push`,
			`export -- $K=v`,
			`export PATH $K=v`,
			`export FOO=$BAR`,
			`git -C $X status`,
			`git -C$X status`,
			`git --git-dir=$X status`,
			`git --work-tree=$X status`,
			`git -c user.name=$X status`,
			`git --config-env=user.name=$X status`,
			`timeout $VAR`,
			`timeout "$VAR"`,
			`timeout $DUR git status`,
			`timeout -s $SIG 10 git status`,
			`nice -n $VAR git status`,
			`nice -n$VAR git status`,
			`nice --adjustment=$VAR git status`,
			`stdbuf -o $VAR git status`,
			`ionice -c $VAR git status`,
			`nohup -$F git status`,
			`setsid -$F git status`,
			`sudo -n -$F root git push`,
			`sudo -n --close-from 3 git push`,
			`sudo -n --command-timeout 5 git push`,
			`sudo -n --other-user root git push`,
			`sudo -n --auth-type bsd git push`,
			`sudo -n --login-class staff git push`,
			`sudo -n -s "git push"`,
			`sudo -n -i "git push"`,
			`sudo -n --shell "$CMD"`,
			`xargs -$F 1 git push`,
			`xargs --process-slot-var SLOT git push`,
			`xargs -J % git push`,
			`xargs -S 1024 git push`,
			`xargs -d '\n' sh -c`,
			`xargs git`,
			`xargs git -C repo`,
			`xargs env`,
			`xargs sudo -n git`,
			`xargs -I{} git {}`,
			`xargs -I "$P" git status`,
			`xargs --replace="$P" git status`,
			`xargs -i git {}`,
			`xargs -J % git %`,
			`xargs git tag`,
			`xargs git update-ref`,
		})
		assertGuardAllow(t, "relay r2 safe", []string{
			`git -C "$DIR" status`,
			`git -c user.name="$NAME" status`,
			`env FOO="$VAL" git status`,
			`export FOO="$BAR"`,
			`timeout "$DUR" git status`,
			`nice -n "$ADJ" git status`,
			`sudo -n --shell "git status"`,
			`sudo -n --close-from 3 git status`,
			`xargs --process-slot-var SLOT git status`,
			`xargs --replace={} git status`,
			`xargs --replace git status`,
		})
	})

	t.Run("non_relay_sudo_xargs_missing_flags", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety sudo/xargs", "[GIT_SAFETY]", []string{
			`sudo -n --close-from 3 git add .`,
			`sudo -n --command-timeout 5 git add .`,
			`sudo -n -s "git add ."`,
			`xargs --process-slot-var SLOT git add .`,
			`xargs -J % git add .`,
			`xargs -S 1024 git add .`,
		})
		assertGuardDeny(t, "interactive sudo/xargs", "[INTERACTIVE_STDIN]", []string{
			`sudo --close-from -n git status`,
			`sudo --command-timeout -n git status`,
			`sudo -n -i "vim main.go"`,
			`xargs --process-slot-var SLOT vim main.go`,
			`xargs -J % vim main.go`,
		})
	})

	t.Run("dual_dialect_backslash_crlf", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay crlf dual", "[RELAY_GUARD]", []string{
			"echo a\\\r\ngit push",
			"a=\\\r\n(git push)",
			"echo \"$(echo a\\\r\ngit push)\"",
			"gi\\\r\nt push",
			"git \\\r\npush",
		})
		assertGuardAllow(t, "relay crlf safe", []string{
			"echo 'a\\\r\ngit push'",
			"echo $'a\\\r\ngit push'",
			"echo \"a\\\r\ngit push\"",
			"git commit -m \"line1\\\r\nline2\"",
			"cat <<EOF\na\\\r\ngit push\nEOF",
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety crlf dual", "[GIT_SAFETY]", []string{
			"echo a\\\r\ngit add .",
			"echo a\\\r\ngit commit -m x",
			"git \\\r\nadd .",
		})
		assertGuardDeny(t, "interactive crlf dual", "[INTERACTIVE_STDIN]", []string{
			"echo a\\\r\nvim main.go",
		})
	})
}

func TestBashGuardR4Round3BracketClassAndArrayAssign(t *testing.T) {
	t.Run("case_bracket_posix_class_no_quote_desync", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay bracket posix class", "[RELAY_GUARD]", []string{
			`case x in [[:':]']] ) git push;; esac`,
			`case x in [[:":]"]] ) git push;; esac`,
			`case x in [[:':]']] ) git push; echo ']') echo ok;; esac`,
			`case x in [[:":]"]] ) git push; echo "]") echo ok;; esac`,
			`case x in [[='=']] ) git push;; esac`,
			`case x in [[.'.']] ) git push;; esac`,
			`case x in [[=a] ) git push; echo =] ;; esac`,
			`case x in [[:]] ) git push;; esac`,
			`case x in [[:ALPHA:]] ) git push;; esac`,
			`case x in [[:\:]] ) git push;; esac`,
			`case x in [[:$x:]] ) git push;; esac`,
			`echo "$(case x in [[:':]']] ) echo 'x)' ; git push;; esac)"`,
		})
		assertGuardAllow(t, "relay bracket posix class safe", []string{
			`case a in [[:alpha:]] ) git status;; esac`,
			`case a in [[=a=]] ) git status;; esac`,
			`case x in [[:':]']] ) git status;; esac`,
			`case x in [[:":]"]] ) git status;; esac`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety bracket posix class", "[GIT_SAFETY]", []string{
			`case x in [[:':]']] ) git add .;; esac`,
			`case x in [[:":]"]] ) git add .;; esac`,
			`case x in [[='=']] ) git add .;; esac`,
			`case x in [[=a] ) git add .; echo =] ;; esac`,
		})
		assertGuardDeny(t, "interactive bracket posix class", "[INTERACTIVE_STDIN]", []string{
			`case x in [[:':]']] ) vim main.go;; esac`,
			`case x in [[:":]"]] ) vim main.go;; esac`,
		})
	})

	t.Run("indexed_array_assign_subscripts", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay array assign", "[RELAY_GUARD]", []string{
			`a['$(git push)']=1`,
			`a[$'$(git push)']=1`,
			`a[$'\x24(git push)']=1`,
			`a["\$(git push)"]=1`,
			`a['$(git push)']+=1`,
			"a['`git push`']=1",
			`a['${x:-$(git push)}']=1`,
			`FOO=1 a['$(git push)']=1 true`,
			`declare a['$(git push)']=1`,
			`declare -a a['$(git push)']=1`,
			`local a['$(git push)']=1`,
			`a[0]=1 git push`,
			`a[0]+=1 git push`,
		})
		assertGuardAllow(t, "relay array assign safe", []string{
			`a[0]=1`,
			`a[foo]=bar`,
			`a[0]+=1`,
			`a[0]=1 git status`,
			`declare a[0]=1`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety array assign", "[GIT_SAFETY]", []string{
			`a['$(git add .)']=1`,
			`a[$'$(git add .)']=1`,
			`a['$(git add .)']+=1`,
			`FOO=1 a['$(git add .)']=1 true`,
			`declare a['$(git add .)']=1`,
			`a[0]=1 git add .`,
		})
		assertGuardDeny(t, "interactive array assign", "[INTERACTIVE_STDIN]", []string{
			`a['$(vim main.go)']+=1`,
			`a[$'$(vim main.go)']=1`,
		})
		for _, cmd := range []string{
			`a['$(git push)']=1`,
			`a[$'$(git add .)']=1`,
			`a['$(vim main.go)']+=1`,
			`FOO=1 a['$(git push)']=1 true`,
		} {
			if !HasShellExpansionOutsideSingleQuotes(cmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", cmd)
			}
		}
		for _, cmd := range []string{`a[0]=1`, `a[foo]=bar`} {
			if HasShellExpansionOutsideSingleQuotes(cmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = true, want false", cmd)
			}
		}
	})
}

func TestBashGuardR4Round3HeredocLFSudoXargsAndAttachedO(t *testing.T) {
	t.Run("heredoc_crlf_strict_posix_lf", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay heredoc crlf", "[RELAY_GUARD]", []string{
			"cat <<EOF\\\r\nEOF\r\ngit push\nEOFEOF\r\n",
			"cat <<EOF\\\r\nEOF\r\necho \"$(git push)\"\nEOFEOF\r\n",
			"cat <<'EOF'\\\r\nEOF\r\necho \"$(git push)\"\nEOFEOF\r\n",
			"echo \"$(cat <<EOF\\\r\nEOF\r\n)\" ; git push ; echo \"(\nEOFEOF\r\n)\"",
			"cat <<EOF\\\r\nEND\r\nEOFEND\r\n",
		})
		assertGuardAllow(t, "relay heredoc crlf safe", []string{
			"cat <<EOF\\\r\nEOF\r\ngit status\nEOFEOF\r\n",
			"cat <<EOF\na\\\r\ngit push\nEOF",
			"git commit -m \"line1\\\r\nline2\"",
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety heredoc crlf", "[GIT_SAFETY]", []string{
			"cat <<EOF\\\r\nEOF\r\ngit add .\nEOFEOF\r\n",
			"cat <<EOF\\\r\nEOF\r\necho \"$(git add .)\"\nEOFEOF\r\n",
			"cat <<'EOF'\\\r\nEOF\r\necho \"$(git add .)\"\nEOFEOF\r\n",
			"echo \"$(cat <<EOF\\\r\nEOF\r\n)\" ; git add . ; echo \"(\nEOFEOF\r\n)\"",
		})
		assertGuardDeny(t, "interactive heredoc crlf", "[INTERACTIVE_STDIN]", []string{
			"cat <<EOF\\\r\nEOF\r\nvim main.go\nEOFEOF\r\n",
		})
		for _, subCmd := range []string{
			"cat <<EOF\\\r\nEOF\r\n$(git push)\nEOFEOF\r\n",
			"cat <<'EOF'\\\r\nEOF\r\n$(git push)\nEOFEOF\r\n",
		} {
			if !HasShellExpansionOutsideSingleQuotes(subCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", subCmd)
			}
			if subs := ExtractSubshellCmds(subCmd); len(subs) == 0 || subs[0] != "git push" {
				t.Errorf("ExtractSubshellCmds(%q) = %#v, want [git push]", subCmd, subs)
			}
		}
	})

	t.Run("sudo_xargs_gnu_long_abbrevs", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety sudo/xargs abbrevs", "[GIT_SAFETY]", []string{
			`xargs --max-a 1 git add .`,
			`xargs --proc SLOT git add .`,
			`sudo -n --use root git add .`,
			`sudo -n --she "git add ."`,
		})
		assertGuardDeny(t, "interactive sudo/xargs abbrevs", "[INTERACTIVE_STDIN]", []string{
			`xargs --del '\n' vim main.go`,
			`sudo --use -n git status`,
			`sudo --clo -n git status`,
		})
		assertGuardAllow(t, "non-relay sudo/xargs abbrevs safe", []string{
			`xargs --max-a 1 git status`,
			`xargs --proc SLOT git status`,
			`sudo -n --use root git status`,
			`sudo -n --she "git status"`,
			`sudo --non-i git status`,
		})
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay sudo/xargs abbrevs", "[RELAY_GUARD]", []string{
			`xargs --max-a 1 git push`,
			`xargs --rep={} git {}`,
			`sudo -n --use root git push`,
			`sudo -n --she "git push"`,
		})
		assertGuardAllow(t, "relay sudo/xargs abbrevs safe", []string{
			`xargs --max-a 1 git status`,
			`xargs --proc SLOT git status`,
			`sudo -n --use root git status`,
			`sudo -n --she "git status"`,
		})
	})

	t.Run("attached_o_option_with_extra_o_chars", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardAllow(t, "relay attached -o safe", []string{
			`sh -onoclobber -c "git status"`,
			`sh -onounset -c "git status"`,
			`bash -onoclobber -c "git status"`,
			`bash -Odotglob -c "git status"`,
		})
		assertGuardDeny(t, "relay attached -o unsafe", "[RELAY_GUARD]", []string{
			`sh -onoclobber -c "git push"`,
			`sh -onounset -c "git push"`,
			`bash -oc errexit "git push"`,
			`sh -oc errexit "git push"`,
			`sh -oerrexit -c "git push"`,
			`sh -onoclobber -c "$CMD"`,
			`echo "git push" | bash -ooe -c "git status"`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety attached -o", "[GIT_SAFETY]", []string{
			`sh -onoclobber -c "git add ."`,
		})
		assertGuardDeny(t, "interactive attached -o", "[INTERACTIVE_STDIN]", []string{
			`sh -onounset -c "vim main.go"`,
		})
	})
}

func TestBashGuardR4Round4FinalPolish(t *testing.T) {
	t.Run("posix_lf_crlf_parity_all_scanners", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay posix-lf crlf", "[RELAY_GUARD]", []string{
			"echo ${a:-$\\\r\n'\\'} ; git push # '}",
			"echo \"$\\\r\n{a\" ; (git push) ; echo \"b}\"",
			"echo \"$\\\r\n{a\" ; cat <(git push) ; echo \"b}\"",
			"bash -c \"echo ok\\\r\ngit push\"",
			"\"${a:-$\\\r\n(x}\" && git push",
			"echo \"${a:-$\\\r\n(x}\" ; git push # \")\"}",
			"cat <<EOF\\\r\nEOF\r\ngit push\nEOFEOF\r\n",
			"echo \"${x:-`echo foo\\\r\ngit push`}\"",
			"echo \"$(( `echo foo\\\r\ngit push` ))\"",
			"echo \"${x:-`cat <<EOF\\\r\nEOF\r\ngit push\nEOFEOF\r\n`}\"",
		})
		assertGuardAllow(t, "relay posix-lf crlf safe", []string{
			"bash -c \"echo ok\\\r\ngit status\"",
			"echo ${a:-$\\\r\n'\\'} ; git status # '}",
			"echo \"$\\\r\n{a\" ; (git status) ; echo \"b}\"",
			"echo \"${x:-`echo foo\\\r\ngit status`}\"",
			"git commit -m \"line1\\\r\nline2\"",
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety posix-lf crlf", "[GIT_SAFETY]", []string{
			"echo ${a:-$\\\r\n'\\'} ; git add . # '}",
			"echo \"$\\\r\n{a\" ; (git add .) ; echo \"b}\"",
			"echo \"$\\\r\n{a\" ; cat <(git add .) ; echo \"b}\"",
			"bash -c \"echo ok\\\r\ngit add .\"",
			"echo \"${a:-$\\\r\n(}\" && git add .",
			"\"${a:-$\\\r\n(x}\" && git add .",
			"cat <<EOF\\\r\nEOF\r\ngit add .\nEOFEOF\r\n",
			"echo \"${x:-`echo foo\\\r\ngit add .`}\"",
			"echo \"$(( `echo foo\\\r\ngit add .` ))\"",
		})
		assertGuardDeny(t, "interactive posix-lf crlf", "[INTERACTIVE_STDIN]", []string{
			"bash -c \"echo ok\\\r\nvim main.go\"",
			"echo ${a:-$\\\r\n'\\'} ; vim main.go # '}",
			"echo \"${x:-`echo foo\\\r\nvim main.go`}\"",
		})
		assertGuardAllow(t, "non-relay posix-lf crlf safe", []string{
			"bash -c \"echo ok\\\r\ngit status\"",
			"echo ${a:-$\\\r\n'\\'} ; git status # '}",
			"\"${a:-$\\\r\n(x}\" && git status",
		})
		if !HasShellExpansionOutsideSingleQuotes("echo \"$\\\r\n{a\" ; cat <(git push) ; echo \"b}\"") {
			t.Error("HasShellExpansionOutsideSingleQuotes missed process sub after DQ CRLF")
		}
		if subs := ExtractSubshellCmds("echo \"$\\\r\n{a\" ; (git push) ; echo \"b}\""); !slices.Contains(subs, "git push") {
			t.Errorf("ExtractSubshellCmds(DQ CRLF subshell) = %#v, want git push", subs)
		}
	})

	t.Run("case_bracket_strict_posix_class_and_metachars", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay case bracket", "[RELAY_GUARD]", []string{
			`echo "$(case '[[=a' in [[=a) ( ( echo =]] ) ) ; git push ;; esac)"`,
			`case x in [[=ab=]) git push # ]) ;; esac`,
			`case x in [[:bogus:]]) git push # ]) ;; esac`,
			`case ')' in [)] ) git push;; esac`,
			`case 'a' in [a) ; git push ;; esac`,
			`echo "$(case 'a' in [a) (echo ]) ; git push ;; esac)"`,
		})
		assertGuardAllow(t, "relay case bracket safe", []string{
			`case 'a' in [[:alpha:]] ) git status;; esac`,
			`case ')' in [)] ) git status;; esac`,
			`case 'a' in [[=a=]] ) git status;; esac`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety case bracket", "[GIT_SAFETY]", []string{
			`echo "$(case '[[=a' in [[=a) ( ( echo =]] ) ) ; git add . ;; esac)"`,
			`case x in [[=ab=]) git add . # ]) ;; esac`,
			`case ')' in [)] ) git add .;; esac`,
			`case 'a' in [a) ; git add . ;; esac`,
		})
		assertGuardDeny(t, "interactive case bracket", "[INTERACTIVE_STDIN]", []string{
			`case x in [[=ab=]) vim main.go # ]) ;; esac`,
			`echo "$(case '[[=a' in [[=a) ( ( echo =]] ) ) ; vim main.go ;; esac)"`,
		})
		assertGuardAllow(t, "non-relay case bracket safe", []string{
			`case 'a' in [[:alpha:]] ) git status;; esac`,
			`case ')' in [)] ) git status;; esac`,
		})
	})

	t.Run("array_prefix_compound_and_builtins", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay array prefix/compound/builtins", "[RELAY_GUARD]", []string{
			`a[']']=1 git push`,
			`a["]"]=1 git push`,
			`a['[']=1 git push`,
			`a["["]=1 git push`,
			`a[']']+=1 git push`,
			`a=(['$(git push)']=1)`,
			`a+=(['$(git push)']=1)`,
			`a=([$'\x24(git push)']=1)`,
			`declare -a a=(['$(git push)']=1)`,
			`printf -v a['$(git push)'] x`,
			`[[ -v a['$(git push)'] ]]`,
			`unset a['$(git push)']`,
			`unset 'a[$(git push)]'`,
			`test -v 'a[$(git push)]'`,
			`[ -v 'a[$(git push)]' ]`,
			`[[ -v 'a[$(git push)]' ]]`,
			`printf -v 'a[$(git push)]' x`,
			`let '1 + $(git push)'`,
			`declare 'a[$(git push)]=1'`,
			`typeset 'a[$(git push)]=1'`,
			`local 'a[$(git push)]=1'`,
			`export 'a[$(git push)]=1'`,
			`readonly 'a[$(git push)]=1'`,
			`read 'a[$(git push)]'`,
			`echo a[0 ; (git push) ; echo ]=1`,
		})
		safe := []string{
			`declare -a arr=(1 2 3)`,
			`local x=1`,
			`printf '%s\n' "hello"`,
			`test -f foo.go`,
			`[[ -n "$x" ]]`,
			`unset FOO`,
			`a[0]=1`,
			`a=([0]=1)`,
			`let 'x = 1 + 2'`,
			`a["]"]=1 git status`,
		}
		assertGuardAllow(t, "relay array/builtins safe", safe)
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety array prefix/compound/builtins", "[GIT_SAFETY]", []string{
			`a['[']=1 git add .`,
			`a["["]=1 git add .`,
			`a[']']=1 git add .`,
			`a["]"]=1 git add .`,
			`a=(['$(git add .)']=1)`,
			`a+=(['$(git add .)']=1)`,
			`a=([$'\x24(git add .)']=1)`,
			`printf -v a['$(git add .)'] x`,
			`unset 'a[$(git add .)]'`,
			`test -v 'a[$(git add .)]'`,
			`printf -v 'a[$(git add .)]' x`,
			`let '1 + $(git add .)'`,
			`declare 'a[$(git add .)]=1'`,
			`export 'a[$(git add .)]=1'`,
			`[[ -v 'a[$(git add .)]' ]]`,
		})
		assertGuardDeny(t, "interactive array prefix/compound/builtins", "[INTERACTIVE_STDIN]", []string{
			`a["]"]=1 vim main.go`,
			`a=(['$(vim main.go)']=1)`,
			`unset 'a[$(vim main.go)]'`,
			`let '1 + $(vim main.go)'`,
		})
		assertGuardAllow(t, "non-relay array/builtins safe", safe)
		for _, expCmd := range []string{
			`a=(['$(git push)']=1)`,
			`a=([$'\x24(git push)']=1)`,
			`printf -v a['$(git push)'] x`,
			`[[ -v a['$(git push)'] ]]`,
			`unset a['$(git push)']`,
		} {
			if !HasShellExpansionOutsideSingleQuotes(expCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", expCmd)
			}
		}
		for _, safeCmd := range []string{`declare -a arr=(1 2 3)`, `a[0]=1`, `a=([0]=1)`} {
			if HasShellExpansionOutsideSingleQuotes(safeCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = true, want false", safeCmd)
			}
		}
	})

	t.Run("attached_shell_o_symmetry", func(t *testing.T) {
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay sh/dash/bash bogus attached -o", "[RELAY_GUARD]", []string{
			`echo "git push" | sh -ooe -c "git status"`,
			`echo "git push" | bash -ooe -c "git status"`,
			`echo "git push" | dash -ooe -c "git status"`,
		})
		assertGuardAllow(t, "relay sh/bash known attached -o", []string{
			`sh -onoclobber -c "git status"`,
			`bash -onoclobber -c "git status"`,
			`bash -Odotglob -c "git status"`,
		})
	})
}
