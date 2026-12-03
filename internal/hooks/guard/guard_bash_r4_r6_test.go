package guard

import (
	"slices"
	"strings"
	"testing"
)

func TestBashGuardR4Round6FinalPolish(t *testing.T) {
	t.Run("double_bracket_additive_state_machine_and_boundaries", func(t *testing.T) {
		safe := []string{
			`[[ -n a ]]&>/dev/null && git status`,
			`[[ -n a ]]&>>/dev/null && git status`,
			`[[ -n a && -n b ]]`,
			`[[ (-n a)]] && git status`,
			`[[ "$a" == "1" && "$b" == "2" ]]`,
			`[[ -n a && -n b ]]&>/dev/null && git status`,
			`[[ ']] ' =~ (]] ) && -n a ]]`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay inDB boundaries", "[RELAY_GUARD]", []string{
			`'[[' 2>/dev/null || git push || [[ 1 ]]`,
			`"[[" 2>/dev/null || git push || [[ 1 ]]`,
			`\[[ 2>/dev/null || git push || [[ 1 ]]`,
			`command [[ 2>/dev/null || git push || [[ 1 ]]`,
			`[[ 1 ]]&>/dev/null && git push && [[ 1 ]]`,
			`[[ -n a ]]&>>/dev/null && git push && [[ -n b ]]`,
			`[[ ']] ' =~ (]] ) && -v 'a[$(git push)]' ]]`,
			`[[ 'a' =~ ( ]] ) && -v 'a[$(git push)]' ]]`,
			`f() { [[ -n a && -v 'a[$(git push)]' ]]; }; f`,
		})
		assertGuardAllow(t, "relay inDB safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety inDB boundaries", "[GIT_SAFETY]", []string{
			`'[[' 2>/dev/null || git add . || [[ 1 ]]`,
			`\[[ 2>/dev/null || git add . || [[ 1 ]]`,
			`command [[ 2>/dev/null || git add . || [[ 1 ]]`,
			`[[ 1 ]]&>/dev/null && git add . && [[ 1 ]]`,
			`[[ -n a ]]&>>/dev/null && git add . && [[ -n b ]]`,
			`[[ ']] ' =~ (]] ) && -v 'a[$(git add .)]' ]]`,
		})
		assertGuardDeny(t, "interactive inDB boundaries", "[INTERACTIVE_STDIN]", []string{
			`'[[' 2>/dev/null || vim main.go || [[ 1 ]]`,
			`command [[ 2>/dev/null || vim main.go || [[ 1 ]]`,
			`[[ -n a ]]&>/dev/null && vim main.go && [[ -n b ]]`,
			`[[ ']] ' =~ (]] ) && -v 'a[$(vim main.go)]' ]]`,
		})
		assertGuardAllow(t, "non-relay inDB safe", safe)
	})

	t.Run("brace_expansion_sequences_overflow_peeling_and_ifs_ops", func(t *testing.T) {
		pad31 := "1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31"
		leadingCommas := strings.Repeat(",", 33)
		safe := []string{
			`echo {a,b}`,
			`git add a/{x,y}.go`,
			`echo {1..3}`,
			`echo {01..03}`,
			`echo {a..e..2}`,
			`for i in {1..5}; do echo ok; done`,
			`git commit -m "fix {1..100}"`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay brace expansion", "[RELAY_GUARD]", []string{
			`{g..g}it push`,
			`git {p..p}ush`,
			`{bash,-c,"git push",` + pad31 + `}`,
			`{` + leadingCommas + `bash,-c,"git push"}`,
			`{{{{{bash,-c,"git push"},x},y},z},w}`,
			`{,{,{,{,{git,push}}}}}`,
			`echo {1..100}`,
			`echo {Z..a}`,
			`sh -c 'case ^ in [^])vim${IFS:-}];;esac'`,
		})
		assertGuardAllow(t, "relay brace expansion safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety brace expansion", "[GIT_SAFETY]", []string{
			`{g..g}it add .`,
			`git {a..a}dd .`,
			`{bash,-c,"git add .",` + pad31 + `}`,
			`{` + leadingCommas + `bash,-c,"git add ."}`,
			`{{{{{bash,-c,"git add ."},x},y},z},w}`,
			`{,{,{,{,{bash,-c,"git add ."}}}}}`,
			`sh -c 'case [ in [[=a=])git${IFS:-}add${IFS:-}.${IFS:-}];;esac'`,
		})
		assertGuardDeny(t, "interactive brace expansion", "[INTERACTIVE_STDIN]", []string{
			`{v..v}im main.go`,
			`{bash,-c,"vim main.go",` + pad31 + `}`,
			`{` + leadingCommas + `bash,-c,"vim main.go"}`,
			`{{{{{bash,-c,"vim main.go"},x},y},z},w}`,
			`sh -c 'case ^ in [^])vim${IFS:-}];;esac'`,
			`sh -c 'case ^ in [^])vim${IFS-}];;esac'`,
			`sh -c 'case ^ in [^])vim${IFS:+ }];;esac'`,
			`sh -c 'case ^ in [^])vim${IFS+ }];;esac'`,
			`sh -c 'case ^ in [^])vim${IFS#}];;esac'`,
			`sh -c 'case ^ in [^])vim${IFS%}];;esac'`,
		})
		assertGuardAllow(t, "non-relay brace expansion safe", append(safe, `echo {1..100}`))

		// Verify wordExpandScanner marks unexpanded brace words directly.
		if exps := scanTokenExpandOffsetsMode(`{g..g}it {a,b} {foo} {`, true); len(exps) != 4 ||
			!exps[0].hasUnquoted || !exps[1].hasUnquoted || exps[2].hasAny() || exps[3].hasAny() {
			t.Errorf("scanTokenExpandOffsetsMode(braces) = %#v, want [unq, unq, none, none]", exps)
		}
	})

	t.Run("compound_array_func_headers_multiline_comments_and_elements", func(t *testing.T) {
		safe := []string{
			"a=(\n 1 # c\n) git status",
			`f() { a=( 1 ) git status; }; f`,
			`function f { a=( 1 ) git status; }; f`,
			`f() { a='(1' git status; }; f`,
			`declare -ia a; a=('b[$(git status)]')`,
			`a+=([0]=1)`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay compound array r6", "[RELAY_GUARD]", []string{
			`f() { a=( 1 ) git push; }; f`,
			`function f { a=( 1 ) git push; }; f`,
			`f() { a=( ")" 1 ) git push; }; f`,
			"a=(\n 1 # c\n) git push",
			"a=(\n 1 # no newline",
			`declare -ia a; a=('b[$(git push)]')`,
			`a+=([0]='b[$(git push)]')`,
			`f() { declare -ia a; a=( 'b[$(git push)]' ); }; f`,
		})
		assertGuardAllow(t, "relay compound array r6 safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety compound array r6", "[GIT_SAFETY]", []string{
			`f() { a=( 1 ) git add .; }; f`,
			`function f { a=( 1 ) git add .; }; f`,
			"a=(\n 1 # c\n) git add .",
			`declare -ia a; a=('b[$(git add .)]')`,
			`a+=([0]='b[$(git add .)]')`,
			`f() { declare -ia a; a=( 'b[$(git add .)]' ); }; f`,
		})
		assertGuardDeny(t, "interactive compound array r6", "[INTERACTIVE_STDIN]", []string{
			`f() { a=( 1 ) vim main.go; }; f`,
			`function f { a=( 1 ) vim main.go; }; f`,
			"a=(\n 1 # c\n) vim main.go",
			`declare -ia a; a=('b[$(vim main.go)]')`,
			`a+=([0]='b[$(vim main.go)]')`,
		})
		assertGuardAllow(t, "non-relay compound array r6 safe", safe)
	})

	t.Run("delayed_eval_declare_i_two_hop_arith_and_prompt_transform", func(t *testing.T) {
		safe := []string{
			`x='hello'; (( i++ ))`,
			`x=1; echo $((x+1))`,
			`echo '${x@Q}'`,
			`echo ${x@Q}`,
			`declare -i x; x='a[$(git status)]'`,
			`echo ${x:-foo@P}`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay delayed eval", "[RELAY_GUARD]", []string{
			`x='$(git push)'; : ${x@P}`,
			`x='echo ok'; : ${x@P}`,
			`x='echo ok'; echo "${x@P}"`,
			`x='echo ok'; : ${a[0]@P}`,
			`y='$(git push)'; z="a[$y]"; (( z ))`,
			`y='$(echo ok)'; z="a[$y]"; (( z ))`,
			`y='$'; z='(git push)'; w="a[$y$z]"; (( w ))`,
			`y='$(git push)'; z="a[$y]"; echo $(( z ))`,
			`y='$(git push)'; z="a[$y]"; let z`,
			`declare -i x; y='$(git push)'; x="a[$y]"`,
			`declare -i x; y='$'; z='(git push)'; x="a[$y$z]"`,
			`declare -i x; y='$(echo ok)'; x="a[$y]"`,
		})
		assertGuardAllow(t, "relay delayed eval safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety delayed eval", "[GIT_SAFETY]", []string{
			`x='$(git add .)'; : ${x@P}`,
			`x='$(git add .)'; echo "${x@P}"`,
			`x='` + "`git add .`" + `'; : ${x@P}`,
			`y='$(git add .)'; z="a[$y]"; (( z ))`,
			`y='$(git add .)'; z="a[$y]"; echo $(( z ))`,
			`y='$(git add .)'; z="a[$y]"; let z`,
			`declare -i x; y='$(git add .)'; x="a[$y]"`,
			`typeset -i x; y='$(git add .)'; x="a[$y]"`,
			`local -i x; y='$(git add .)'; x="a[$y]"`,
		})
		assertGuardDeny(t, "interactive delayed eval", "[INTERACTIVE_STDIN]", []string{
			`x='$(vim main.go)'; : ${x@P}`,
			`y='$(vim main.go)'; z="a[$y]"; (( z ))`,
			`declare -i x; y='$(vim main.go)'; x="a[$y]"`,
		})
		assertGuardAllow(t, "non-relay delayed eval safe", safe)

		if !HasShellExpansionOutsideSingleQuotes(`: ${x@P}`) {
			t.Error("HasShellExpansionOutsideSingleQuotes(: ${x@P}) = false, want true")
		}
		if HasShellExpansionOutsideSingleQuotes(`echo '${x@P}'`) {
			t.Error("HasShellExpansionOutsideSingleQuotes(echo '${x@P}') = true, want false")
		}
		if HasShellExpansionOutsideSingleQuotes(`echo ${x@Q}`) {
			t.Error("HasShellExpansionOutsideSingleQuotes(echo ${x@Q}) = true, want false")
		}
	})

	t.Run("nested_param_expansion_in_arith_context_slice_and_subscript", func(t *testing.T) {
		safe := []string{
			`echo ${HOME:${UNSET:-0}:4}`,
			`echo ${x:-'literal'}`,
			`echo ${a[${UNSET:-0}]}`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay nested arith context", "[RELAY_GUARD]", []string{
			`echo ${HOME:${UNSET:-'a[$(git push)]'}}`,
			`echo ${HOME:${UNSET:-$'a[\x24(git push)]'}}`,
			`echo ${a[${UNSET:-'b[$(git push)]'}]}`,
			`echo ${a[${UNSET:-$'b[\x24(git push)]'}]}`,
			`echo ${HOME:${UNSET:-"a[\$(git push)]"}}`,
			`echo ${HOME:${UNSET:-a[\$(git push)]}}`,
			`echo ${HOME:${A:-${B:-'a[$(git push)]'}}}`,
		})
		assertGuardAllow(t, "relay nested arith context safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety nested arith context", "[GIT_SAFETY]", []string{
			`echo ${HOME:${UNSET:-'a[$(git add .)]'}}`,
			`echo ${HOME:${UNSET:-$'a[\x24(git add .)]'}}`,
			`echo ${a[${UNSET:-'b[$(git add .)]'}]}`,
			`echo ${a[${UNSET:-$'b[\x24(git add .)]'}]}`,
			`echo ${HOME:${UNSET:-"a[\$(git add .)]"}}`,
			`echo ${HOME:${UNSET:-a[\$(git add .)]}}`,
		})
		assertGuardDeny(t, "interactive nested arith context", "[INTERACTIVE_STDIN]", []string{
			`echo ${HOME:${UNSET:-'a[$(vim main.go)]'}}`,
			`echo ${HOME:${UNSET:-$'a[\x24(vim main.go)]'}}`,
			`echo ${a[${UNSET:-'b[$(vim main.go)]'}]}`,
			`echo ${a[${UNSET:-$'b[\x24(vim main.go)]'}]}`,
		})
		assertGuardAllow(t, "non-relay nested arith context safe", safe)

		for _, expCmd := range []string{
			`echo ${HOME:${UNSET:-'a[$(git push)]'}}`,
			`echo ${HOME:${UNSET:-$'a[\x24(git add .)]'}}`,
			`echo ${a[${UNSET:-'b[$(git push)]'}]}`,
			`echo ${a[${UNSET:-$'b[\x24(vim main.go)]'}]}`,
		} {
			if !HasShellExpansionOutsideSingleQuotes(expCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = false, want true", expCmd)
			}
			if subs := ExtractSubshellCmds(expCmd); !slices.Contains(subs, "git push") && !slices.Contains(subs, "git add .") && !slices.Contains(subs, "vim main.go") {
				t.Errorf("ExtractSubshellCmds(%q) = %#v, want embedded payload", expCmd, subs)
			}
		}
		for _, safeCmd := range safe {
			if HasShellExpansionOutsideSingleQuotes(safeCmd) {
				t.Errorf("HasShellExpansionOutsideSingleQuotes(%q) = true, want false", safeCmd)
			}
		}
	})
}
