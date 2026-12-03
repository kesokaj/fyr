package guard

import (
	"slices"
	"testing"
)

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
			`case ')' in [\)] ) git push;; esac`,
			`case ']' in [']'] ) git push;; esac`,
			`case 'a' in [a) ; git push ;; esac`,
			`echo "$(case 'a' in [a) (echo ]) ; git push ;; esac)"`,
		})
		assertGuardAllow(t, "relay case bracket safe", []string{
			`case 'a' in [[:alpha:]] ) git status;; esac`,
			`case ')' in [\)] ) git status;; esac`,
			`case ']' in [']'] ) git status;; esac`,
			`case 'a' in [[=a=]] ) git status;; esac`,
		})
		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety case bracket", "[GIT_SAFETY]", []string{
			`echo "$(case '[[=a' in [[=a) ( ( echo =]] ) ) ; git add . ;; esac)"`,
			`case x in [[=ab=]) git add . # ]) ;; esac`,
			`case ')' in [\)] ) git add .;; esac`,
			`case ']' in [']'] ) git add .;; esac`,
			`case 'a' in [a) ; git add . ;; esac`,
		})
		assertGuardDeny(t, "interactive case bracket", "[INTERACTIVE_STDIN]", []string{
			`case x in [[=ab=]) vim main.go # ]) ;; esac`,
			`echo "$(case '[[=a' in [[=a) ( ( echo =]] ) ) ; vim main.go ;; esac)"`,
		})
		assertGuardAllow(t, "non-relay case bracket safe", []string{
			`case 'a' in [[:alpha:]] ) git status;; esac`,
			`case ')' in [\)] ) git status;; esac`,
			`case ']' in [']'] ) git status;; esac`,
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

func TestBashGuardR4Round5FinalPolish(t *testing.T) {
	t.Run("case_bracket_paren_abort_brace_and_dash_residual", func(t *testing.T) {
		safe := []string{
			`case ')' in [\)] ) git status;; esac`,
			`case ')' in [')'] ) git status;; esac`,
			`case ']' in [']'] ) git status;; esac`,
			`case "[a" in x) echo ok ;; [a){echo,ok,]} ;; esac`,
			`sh -c 'case ^ in [^])echo ok ];;esac'`,
			`echo {a,b}`,
			`git add {a.go,b.go}`,
			`git commit -m "fix {a,b}"`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay case r5", "[RELAY_GUARD]", []string{
			`case "[a" in x) echo ok ;; [a){bash,-c,"git push",]} ;; esac`,
			`case "[a" in [a){bash,-c,"git push",]} ;; esac`,
			`sh -c 'case ^ in [^])vim${IFS}];;esac'`,
			`sh -c 'case ^ in [^])echo${IFS}ok];;esac'`,
			`sh -c 'case [ in [[=a=])vim${IFS}];;esac'`,
			`sh -c 'case [ in [[.a.])vim${IFS}];;esac'`,
			`sh -c 'case [ in [[=a=])git${IFS}push${IFS}];;esac'`,
			`case ')' in [\)] ) git push;; esac`,
			`case ')' in [')'] ) git push;; esac`,
			`case ']' in [']'] ) git push;; esac`,
		})
		assertGuardAllow(t, "relay case r5 safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety case r5", "[GIT_SAFETY]", []string{
			`case "[a" in x) echo ok ;; [a){bash,-c,"git add .",]} ;; esac`,
			`case "[a" in [a){bash,-c,"git add .",]} ;; esac`,
			`sh -c 'case [ in [[=a=])git${IFS}add${IFS}.${IFS}];;esac'`,
			`sh -c 'case [ in [[.a.])git${IFS}add${IFS}.${IFS}];;esac'`,
			`sh -c 'echo ok && case [ in [[=a=])git${IFS}commit${IFS}--amend${IFS}-m${IFS}];;esac'`,
		})
		assertGuardDeny(t, "interactive case r5", "[INTERACTIVE_STDIN]", []string{
			`case "[a" in x) echo ok ;; [a){bash,-c,"vim main.go",]} ;; esac`,
			`sh -c 'case ^ in [^])vim${IFS}];;esac'`,
			`sh -c 'case ^ in [^])vim$IFS];;esac'`,
			`sh -c 'case [ in [[=a=])vim${IFS}];;esac'`,
			`sh -c 'case [ in [[.a.])vim${IFS}];;esac'`,
			`sh -c 'case [ in [[=a=])git${IFS}commit${IFS}--amend${IFS}];;esac'`,
		})
		assertGuardAllow(t, "non-relay case r5 safe", append(safe, `sh -c 'case ^ in [^])echo${IFS}ok];;esac'`))
	})

	t.Run("array_subscript_procsub_and_quote_parity", func(t *testing.T) {
		safe := []string{
			`true a[0]`,
			`true a["<(git push)"]`,
			`a=([0]=1)`,
			`a=(["]"]=1)`,
			`echo "${U:-<(git push)}"`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay subscript procsub", "[RELAY_GUARD]", []string{
			"true a[`echo \\\"` <(git push) `echo \\\"`]",
			"a=([`echo \\\"` <(git push) `echo \\\"`]=1)",
			`true a[$'\'' <(git push) '']`,
			`true a[>(git push)]`,
			`echo ${U:-<(git push)}`,
		})
		assertGuardAllow(t, "relay subscript procsub safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety subscript procsub", "[GIT_SAFETY]", []string{
			"true a[`echo \\\"` <(git add .) `echo \\\"`]",
			"a=([`echo \\\"` <(git add .) `echo \\\"`]=1)",
			`true a[$'\'' <(git add .) '']`,
			`a=([>(git add .)]=1)`,
			`echo ${U:-<(git add .)}`,
		})
		assertGuardDeny(t, "interactive subscript procsub", "[INTERACTIVE_STDIN]", []string{
			"true a[`echo \\\"` <(vim main.go) `echo \\\"`]",
			`true a[$'\'' <(vim main.go) '']`,
		})
		assertGuardAllow(t, "non-relay subscript procsub safe", safe)
		for _, expCmd := range []string{
			"true a[`echo \\\"` <(git push) `echo \\\"`]",
			"a=([`echo \\\"` <(git push) `echo \\\"`]=1)",
			`true a[$'\'' <(git add .) '']`,
		} {
			if !HasShellExpansionOutsideSingleQuotes(expCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", expCmd)
			}
			if subs := ExtractSubshellCmds(expCmd); !slices.Contains(subs, "git push") && !slices.Contains(subs, "git add .") {
				t.Errorf("ExtractSubshellCmds(%q) = %#v, want embedded git payload", expCmd, subs)
			}
		}
	})

	t.Run("multi_token_compound_array_assignment_prefixes", func(t *testing.T) {
		safe := []string{
			`a=( 1 ) git status`,
			`a+=( 1 ) git status`,
			`a=( [0]=1 ) git status`,
			`a=( 1 2 3 )`,
			`a=( "$X" ) git status`,
			`a='(1' git status`,
			`a=(")" 1) git status`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay compound prefix", "[RELAY_GUARD]", []string{
			`a=( 1 ) git push`,
			`a+=( 1 ) git push`,
			`a=( [0]=1 ) git push`,
			`a=(1 echo 2) git push`,
			`a=(")" 1) git push`,
			`a=( ")" 1 ) git push`,
			`a=( \) ) git push`,
			`a=( 1 ) b=( 2 ) git push`,
			`FOO=1 a=( 1 ) git push`,
			`a=(1)foo git push`,
			`a=( 1`,
			`a=( $X ) git status`,
		})
		assertGuardAllow(t, "relay compound prefix safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety compound prefix", "[GIT_SAFETY]", []string{
			`a+=( 1 ) git add .`,
			`a=( 1 ) git add .`,
			`a=(")" 1) git add .`,
			`a=(1 echo 2) git add .`,
		})
		assertGuardDeny(t, "interactive compound prefix", "[INTERACTIVE_STDIN]", []string{
			`a=( [0]=1 ) vim main.go`,
			`a=(1 echo 2) vim main.go`,
			`a=( \) ) vim main.go`,
		})
		assertGuardAllow(t, "non-relay compound prefix safe", safe)
		if cmd, rest := UnwrapSegmentCommand([]string{"a=(", "1", ")", "git", "push"}); cmd != "git" || !slices.Equal(rest, []string{"push"}) {
			t.Errorf("UnwrapSegmentCommand(compound array) = (%q, %v), want (git, [push])", cmd, rest)
		}
	})

	t.Run("multi_clause_double_bracket_and_bare_assign_subscripts", func(t *testing.T) {
		safe := []string{
			`[[ -n a && -n b ]]`,
			`[[ -n "$a" && -f "$b" ]]`,
			`[[ "$a" == "1" && "$b" == "2" ]]`,
			`if [[ -n a && -z b ]]; then git status; fi`,
			`x='hello world'`,
			`x='foo[0]'`,
			`x+='bar[1]'`,
			`declare -i x; x='a[$(git status)]'`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay multi-clause [[ and assign", "[RELAY_GUARD]", []string{
			`[[ -n a && -v 'a[$(git push)]' ]]`,
			`[[ -z a || -v 'a[$(git push)]' ]]`,
			`[[ -n a && 'a[$(git push)]' -eq 0 ]]`,
			`[[ -n a && -n "]]" && -v 'a[$(git push)]' ]]`,
			`if [[ -n a && -v 'a[$(git push)]' ]]; then echo ok; fi`,
			"[[\n  -v 'a[$(git push)]'\n]]",
			"[[ -n a # ]]\n  && -v 'a[$(git push)]' ]]",
			`declare -i x; x='a[$(git push)]'`,
			`typeset -i x; x='a[$(git push)]'`,
			`local -i x; x='a[$(git push)]'`,
			`x='a[$(git push)]'; (( x ))`,
			`x='a[$(git push)]'; echo $((x))`,
			`x=$'a[\x24(git push)]'`,
			`x+='a[$(git push)]'`,
		})
		assertGuardAllow(t, "relay multi-clause [[ and assign safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety multi-clause [[ and assign", "[GIT_SAFETY]", []string{
			`[[ -z a || -v 'a[$(git add .)]' ]]`,
			`[[ -n a && 'a[$(git add .)]' -eq 0 ]]`,
			`declare -i x; x='a[$(git add .)]'`,
			`x+='a[$(git add .)]'`,
		})
		assertGuardDeny(t, "interactive multi-clause [[ and assign", "[INTERACTIVE_STDIN]", []string{
			`[[ -n a && -v 'a[$(vim main.go)]' ]]`,
			`[[ -n a && 'a[$(vim main.go)]' -eq 0 ]]`,
			`declare -i x; x='a[$(vim main.go)]'`,
		})
		assertGuardAllow(t, "non-relay multi-clause [[ and assign safe", safe)
	})

	t.Run("substring_parameter_expansion_arith_offsets", func(t *testing.T) {
		safe := []string{
			`echo ${HOME:0:4}`,
			`echo ${HOME: -1}`,
			`echo ${HOME:0:-1}`,
			`echo ${a[0]:0:4}`,
			`echo ${x:-'literal'}`,
			`echo ${x:+'literal'}`,
			`echo ${x:='literal'}`,
			`echo ${x:?'literal'}`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay substring slice", "[RELAY_GUARD]", []string{
			`echo ${HOME:'$(git push)'}`,
			`echo ${HOME:0:'$(git push)'}`,
			`echo ${HOME:$'\x24(git push)'}`,
			`echo ${a[0]:'$(git push)'}`,
			`echo ${@:'$(git push)'}`,
			`echo ${?:'$(git push)'}`,
			`echo ${$:'$(git push)'}`,
			`echo "${HOME:'$(git push)'}"`,
		})
		assertGuardAllow(t, "relay substring slice safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety substring slice", "[GIT_SAFETY]", []string{
			`echo ${HOME:'$(git add .)'}`,
			`echo ${HOME:0:'$(git add .)'}`,
			`echo ${HOME:$'\x24(git add .)'}`,
			`echo ${a[0]:'$(git add .)'}`,
			`echo ${@:'$(git add .)'}`,
			`echo ${?:'$(git add .)'}`,
			`echo "${HOME:'$(git add .)'}"`,
		})
		assertGuardDeny(t, "interactive substring slice", "[INTERACTIVE_STDIN]", []string{
			`echo ${HOME:'$(vim main.go)'}`,
			`echo ${HOME:$'\x24(vim main.go)'}`,
		})
		assertGuardAllow(t, "non-relay substring slice safe", safe)
		for _, expCmd := range []string{
			`echo ${HOME:'$(git push)'}`,
			`echo ${HOME:0:'$(git push)'}`,
			`echo ${HOME:$'\x24(git push)'}`,
			`echo ${a[0]:'$(git push)'}`,
		} {
			if !HasShellExpansionOutsideSingleQuotes(expCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", expCmd)
			}
		}
		for _, safeCmd := range []string{`echo ${HOME:0:4}`, `echo ${x:-'literal'}`} {
			if HasShellExpansionOutsideSingleQuotes(safeCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = true, want false", safeCmd)
			}
		}
	})
}
