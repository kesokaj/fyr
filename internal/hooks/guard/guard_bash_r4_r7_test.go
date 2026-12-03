package guard

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestBashGuardR4Round7FinalFixes(t *testing.T) {
	t.Run("double_bracket_parens_coproc_time_and_hyphen_funcs", func(t *testing.T) {
		safe := []string{
			`( [[ -n a ]] ) && git status`,
			`([[ -n a ]]) && git status`,
			`( [[ -n a ]] ) && ( [[ -n b ]] ) && git status`,
			`[[ -n a && ( -n b ) ]] && git status`,
			`coproc [[ -n a && -n b ]]; wait`,
			`coproc MYNAME [[ -n a && -n b ]]; wait`,
			`time -- [[ -n a && -n b ]]`,
			`time -p -- [[ -n a && -n b ]]`,
			`f-1() { a=( ")" 1 ) git status; }; f-1`,
			`coproc a='(' git status; wait`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r7 inDB/coproc/time/func", "[RELAY_GUARD]", []string{
			`( [[ -n a ]] ) && x=vim && "$x" == main.go && [[ 1 ]]`,
			`c=sh; ( [[ 1 ]] ) && "$c" -ef -c 'git push' && [[ 1 ]]`,
			`([[ 1 ]]) && c=sh && "$c" -ef -c 'git push' && [[ 1 ]]`,
			`coproc [[ -n a && -v 'a[$(git push)]' ]]; wait`,
			`coproc MYNAME [[ -n a && -v 'a[$(git push)]' ]]; wait`,
			`time -- [[ -n a && -v 'a[$(git push)]' ]]`,
			`time -p -- [[ -n a && -v 'a[$(git push)]' ]]`,
			`time -- a=( 1 ) git push`,
			`f-1() { a=( ")" 1 ) git push; }; f-1`,
			`function f-1 { a=( ")" 1 ) git push; }; f-1`,
			`f-1() { [[ -n a && -v 'a[$(git push)]' ]]; }; f-1`,
			`coproc a='(' git push; wait`,
			`coproc MYNAME { a=( 1 ) git push; }; wait`,
		})
		assertGuardAllow(t, "relay r7 inDB/coproc/time/func safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r7 inDB/coproc/time/func", "[GIT_SAFETY]", []string{
			`coproc [[ -n a && -v 'a[$(git add .)]' ]]; wait`,
			`coproc MYNAME [[ -n a && -v 'a[$(git add .)]' ]]; wait`,
			`time -- [[ -n a && -v 'a[$(git add .)]' ]]`,
			`time -p -- [[ -n a && -v 'a[$(git add .)]' ]]`,
			`coproc a='(' git add .; wait`,
			`coproc MYNAME { a=( 1 ) git add .; }; wait`,
			`f-1() { a=( ")" 1 ) git add .; }; f-1`,
			`function f-1 { a=( ")" 1 ) git add .; }; f-1`,
		})
		assertGuardDeny(t, "interactive r7 inDB/coproc/time/func", "[INTERACTIVE_STDIN]", []string{
			`coproc [[ -n a && -v 'a[$(vim main.go)]' ]]; wait`,
			`time -- [[ -n a && -v 'a[$(vim main.go)]' ]]`,
			`coproc a='(' vim main.go; wait`,
			`f-1() { a=( ")" 1 ) vim main.go; }; f-1`,
		})
		assertGuardAllow(t, "non-relay r7 inDB/coproc/time/func safe", safe)
	})

	t.Run("brace_sequences_plus_wrap_linecont_crosscase_overflow_and_ifs", func(t *testing.T) {
		envList32 := makeEnvBraceList(32)
		envList70 := makeEnvBraceList(70)
		fileList32 := makeFileBraceList(32)
		deep69GitPush := wrapDeepBrace(`{bash,-c,"git push"}`, 69)
		deep69GitAdd := wrapDeepBrace(`{bash,-c,"git add ."}`, 69)
		deep69Vim := wrapDeepBrace(`{bash,-c,"vim main.go"}`, 69)
		deep69EmptyGitAdd := wrapDeepEmptyBrace(`{bash,-c,"git add ."}`, 69)

		safeBoth := []string{
			`echo {+1..+2}`,
			`echo {+01..+03}`,
			`echo {a..e..+2}`,
			`git add a/{x,y}.go`,
		}
		safeNonRelay := append(append([]string(nil), safeBoth...),
			`echo {A..z}`,
			`echo {z..A}`,
			`echo {Z..a}`,
			`echo {-9223372036854775808..9223372036854775807}`,
		)

		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r7 braces", "[RELAY_GUARD]", []string{
			`{g..g..+1}it push`,
			`git {p..p..+1}ush`,
			`echo {-9223372036854775808..9223372036854775807}`,
			`echo {9223372036854775807..-9223372036854775808}`,
			`echo {A..z}`,
			`echo {z..A}`,
			"{g.\\\n.g}it push",
			"{g\\\n..g}it push",
			"{g.\\\r\n.g}it push",
			`git add -{u..A..52}`,
			`{g..A..100}it push`,
			`env X={1..16}{1..16}{1..16} git push`,
			deep69GitPush,
		})
		assertGuardAllow(t, "relay r7 braces safe", safeBoth)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r7 braces", "[GIT_SAFETY]", []string{
			`{g..g..+1}it add .`,
			`git {a..a..+1}dd .`,
			"{g.\\\n.g}it add .",
			"{g\\\n..g}it add .",
			"{g.\\\r\n.g}it add .",
			`git add -{u..A..52}`,
			`git add -{A..h}`,
			`git add -{h..A}`,
			`{g..A..100}it add .`,
			`env X={1..16}{1..16}{1..16} git add .`,
			`env {A=1,B=2}{1..16}{1..16}{1..16} git add .`,
			`env {A=1,B=2}{1..16}{1..16}{1..16} {g..g}it add .`,
			`git add {1..16}{1..16}{1..16} .`,
			`env {` + envList32 + `,git} add .`,
			`env {` + envList70 + `,git} add .`,
			`git add {` + fileList32 + `,-A}`,
			`git add -{x,}{x,}{x,}{x,}{x,}{x,A}`,
			`git add -{x,}{x,}{x,}{x,}{x,}{x,}{x,}{x,}{x,}{x,A}`,
			deep69GitAdd,
			deep69EmptyGitAdd,
			`git${IFS:0:1}add${IFS:0:1}.`,
			`git${IFS/ / }add${IFS/ / }.`,
		})
		assertGuardDeny(t, "interactive r7 braces", "[INTERACTIVE_STDIN]", []string{
			`{v..v..+1}im main.go`,
			"{v.\\\n.v}im main.go",
			`{v..A..53}im main.go`,
			`{v..A..100}im main.go`,
			`git add -{A..z}`,
			`git add -{z..A}`,
			`env X={1..16}{1..16}{1..16} vim main.go`,
			`env {` + envList32 + `,vim,main.go}`,
			deep69Vim,
			`vim${IFS:0:1}main.go`,
			`vim${IFS/x}main.go`,
		})
		assertGuardAllow(t, "non-relay r7 braces safe", safeNonRelay)

		// Direct uint64 wraparound check on MinInt64..MaxInt64.
		items, ok, overflow := buildIntBraceSeq(math.MinInt64, math.MaxInt64, 1, 0)
		if !ok || !overflow || len(items) != maxBraceExpandItems {
			t.Errorf("buildIntBraceSeq(MinInt64, MaxInt64, 1) = (len=%d, ok=%v, overflow=%v), want (32, true, true)", len(items), ok, overflow)
		}
		if exps := scanTokenExpandOffsetsMode("{g.\\\n.g}it {foo}", true); len(exps) != 2 || !exps[0].hasUnquoted || exps[1].hasAny() {
			t.Errorf("scanTokenExpandOffsetsMode(linecont brace) = %#v, want [unq, none]", exps)
		}
	})

	t.Run("unmatched_open_braces_linear_time", func(t *testing.T) {
		cmd := "echo " + strings.Repeat("{", 50000) + ","
		for _, relay := range []string{"1", ""} {
			t.Setenv("FYR_RELAY", relay)
			start := time.Now()
			if reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd}); reason != "" || ow != nil {
				t.Fatalf("relay=%q unmatched braces unexpectedly guarded: reason=%q ow=%v", relay, reason, ow)
			}
			if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
				t.Fatalf("relay=%q 50KB unmatched '{' took %v, want < 500ms (O(N))", relay, elapsed)
			}
		}
	})

	t.Run("delayed_eval_all_triggers_bindings_subshells_and_prompt_octal", func(t *testing.T) {
		safe := []string{
			`x="$HOME/foo"; [[ $n -eq 0 ]] && git status`,
			`x="${HOME}/foo"; (( n++ ))`,
			`for f in a b; do (( n++ )); done`,
			`i=0; echo "${arr[i]}"`,
			`set -euo pipefail; (( n++ ))`,
			`echo $[ 1 + 2 ]`,
			`echo "hello" | while read line; do (( n++ )); done`,
			`declare -i x; x='a[$(git status)]'`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r7 delayed eval", "[RELAY_GUARD]", []string{
			`echo $[ a[$(git push)] ]`,
			`echo "$[ a[$(git push)] ]"`,
			`y='$(git push)'; z="a[$y]"; echo "${b[z]}"`,
			`y='$(git push)'; z="a[$y]"; b[z]=1`,
			`y='$(git push)'; z="a[$y]"; echo "${HOME:z}"`,
			`y='$(git push)'; z="a[$y]"; echo "${HOME:0:z}"`,
			`y='$(git push)'; z="a[$y]"; [[ z -eq 0 ]]`,
			`y='$(git push)'; z="a[$y]"; [[ 0 -ne z ]]`,
			`y='$(git push)'; z="a[$y]"; [[ -n a && z -lt 1 ]]`,
			`y='$(git push)'; z="a[$y]"; echo $[ z ]`,
			`y='$(git push)'; z="a[$y]"; echo "$[ z ]"`,
			`y='$(git push)'; z="a[$y]"; [[ -v "b[z]" ]]`,
			`y='$(git push)'; z="a[$y]"; read "b[z]" <<< x`,
			`for y in 'a[$(git push)]'; do (( y )); done`,
			`for x in '\044(git push)'; do : ${x@P}; done`,
			`printf -v y '%s' '$(git push)'; printf -v z 'a[%s]' "$y"; (( z ))`,
			`printf -v y '\044(git push)'; printf -v z 'a[%s]' "$y"; (( z ))`,
			`set -- 'a[$(git push)]'; (( $1 ))`,
			`read y <<< 'a[$(git push)]'; (( y ))`,
			`mapfile -t y <<< 'a[$(git push)]'; (( ${y[0]} ))`,
			`printf '%s\n' 'a[$(git push)]' | { read y; (( y )); }`,
			`y='$(git push)'; z="a[$y]"; echo "$(let z)"`,
			`y='$(git push)'; z="a[$y]"; echo "$( (( z )) )"`,
			`y='$(git push)'; z="a[$y]"; echo "` + "`(( z ))`" + `"`,
			`y='$(git push)'; z="a[$y]"; echo "` + "`let z`" + `"`,
			`x='\044(git push)'; : ${x@P}`,
			"x='$(git push)'; echo \"${UNSET:-${x@\\\nP}}\"",
			`for y in 'a[$(echo ok)]'; do (( y )); done`,
			`y='$(echo ok)'; z="a[$y]"; echo "${b[z]}"`,
			`y='$(echo ok)'; z="a[$y]"; [[ z -eq 0 ]]`,
		})
		assertGuardAllow(t, "relay r7 delayed eval safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r7 delayed eval", "[GIT_SAFETY]", []string{
			`echo $[ a[$(git add .)] ]`,
			`echo "$[ a[$(git add .)] ]"`,
			`y='$(git add .)'; z="a[$y]"; echo "${b[z]}"`,
			`y='$(git add .)'; z="a[$y]"; b[z]=1`,
			`y='$(git add .)'; z="a[$y]"; echo "${HOME:z}"`,
			`y='$(git add .)'; z="a[$y]"; echo "${HOME:0:z}"`,
			`y='$(git add .)'; z="a[$y]"; [[ z -eq 0 ]]`,
			`y='$(git add .)'; z="a[$y]"; echo $[ z ]`,
			`y='$(git add .)'; z="a[$y]"; [[ -v "b[z]" ]]`,
			`for y in 'a[$(git add .)]'; do (( y )); done`,
			`for x in '\044(git add .)'; do : ${x@P}; done`,
			`printf -v y '%s' '$(git add .)'; printf -v z 'a[%s]' "$y"; (( z ))`,
			`printf -v x '$(git add .)'; : ${x@P}`,
			`set -- 'a[$(git add .)]'; (( $1 ))`,
			`read y <<< 'a[$(git add .)]'; (( y ))`,
			`mapfile -t y <<< 'a[$(git add .)]'; (( ${y[0]} ))`,
			`printf '%s\n' 'a[$(git add .)]' | { read y; (( y )); }`,
			`y='$(git add .)'; z="a[$y]"; echo "$(let z)"`,
			`y='$(git add .)'; z="a[$y]"; echo "$( (( z )) )"`,
			`y='$(git add .)'; z="a[$y]"; echo "` + "`(( z ))`" + `"`,
			`x='\044(git add .)'; : ${x@P}`,
			`x='\140git add .\140'; : ${x@P}`,
			"x='$(git add .)'; echo \"${UNSET:-${x@\\\nP}}\"",
		})
		assertGuardDeny(t, "interactive r7 delayed eval", "[INTERACTIVE_STDIN]", []string{
			`echo $[ a[$(vim main.go)] ]`,
			`y='$(vim main.go)'; z="a[$y]"; echo "${b[z]}"`,
			`y='$(vim main.go)'; z="a[$y]"; b[z]=1`,
			`y='$(vim main.go)'; z="a[$y]"; echo "${HOME:z}"`,
			`y='$(vim main.go)'; z="a[$y]"; [[ z -eq 0 ]]`,
			`for y in 'a[$(vim main.go)]'; do (( y )); done`,
			`for x in '\044(vim main.go)'; do : ${x@P}; done`,
			`printf -v y '%s' '$(vim main.go)'; printf -v z 'a[%s]' "$y"; (( z ))`,
			`y='$(vim main.go)'; z="a[$y]"; echo "$(let z)"`,
			`y='$(vim main.go)'; z="a[$y]"; echo "` + "`(( z ))`" + `"`,
			`x='\044(vim main.go)'; : ${x@P}`,
		})
		assertGuardAllow(t, "non-relay r7 delayed eval safe", safe)
	})
}

func makeEnvBraceList(n int) string {
	parts := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		parts = append(parts, fmt.Sprintf("X%d=1", i))
	}
	return strings.Join(parts, ",")
}

func makeFileBraceList(n int) string {
	parts := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		parts = append(parts, fmt.Sprintf("f%d", i))
	}
	return strings.Join(parts, ",")
}

func wrapDeepBrace(inner string, depth int) string {
	var b strings.Builder
	b.WriteString(strings.Repeat("{", depth))
	b.WriteString(inner)
	for range depth {
		b.WriteString(",x}")
	}
	return b.String()
}

func wrapDeepEmptyBrace(inner string, depth int) string {
	return strings.Repeat("{,", depth) + inner + strings.Repeat("}", depth)
}
