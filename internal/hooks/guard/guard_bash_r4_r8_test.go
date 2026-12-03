package guard

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBashGuardR4Round8FinalFixes(t *testing.T) {
	t.Run("brace_overflow_skipassign_unwrap_cap_padding_and_ifs", func(t *testing.T) {
		midGitAdd1 := "git add {a,}{" + makeSeqList("f", 1, 16) + ",-A," + makeSeqList("f", 17, 32) + "}"
		midGitAdd2 := "git add {" + makeSeqList("f", 1, 16) + ",-A," + makeSeqList("g", 1, 16) + "}{,}"
		midEnvVim1 := "env {X0=,}{" + makeEnvRange(1, 16) + ",vim," + makeEnvRange(17, 32) + "} main.go"
		midEnvVim2 := "env {" + makeEnvRange(1, 16) + ",vim," + makeEnvRange(17, 32) + "}{,} main.go"
		deepSQGitAdd := wrapDeepQuotedBrace("{bash,-c,'git add .'}", "''", 65)
		deepDQGitAdd := wrapDeepQuotedBrace(`{bash,-c,"git add ."}`, `""`, 65)
		deepDQVim := wrapDeepQuotedBrace(`{bash,-c,"vim main.go"}`, `""`, 65)
		deepDQGitPush := wrapDeepQuotedBrace(`{bash,-c,"git push"}`, `""`, 65)
		env4100Brace := "env {" + makeEnvRange(1, 4100) + "} git add ."
		env4100LiteralGit := "env " + strings.ReplaceAll(makeEnvRange(1, 4100), ",", " ") + " git add ."
		assign4100LiteralGit := strings.ReplaceAll(makeEnvRange(1, 4100), ",", " ") + " git add ."
		evalAssignBrace := "eval X={" + makeSeqList("a", 1, 32) + ",';git add .',b}"
		shAssignBrace := "sh -c X={';git add .'," + makeSeqList("a", 1, 33) + "}"

		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r8 braces/unwrap", "[RELAY_GUARD]", []string{
			midGitAdd1,
			midGitAdd2,
			deepDQGitPush,
			env4100Brace,
			env4100LiteralGit,
			assign4100LiteralGit,
			`env -S a={'1 gi',x}t' push'`,
			`env -S X={1..40}' git push'`,
		})

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r8 braces/unwrap/ifs", "[GIT_SAFETY]", []string{
			midGitAdd1,
			midGitAdd2,
			deepSQGitAdd,
			deepDQGitAdd,
			env4100Brace,
			env4100LiteralGit,
			assign4100LiteralGit,
			`env -S a={'1 gi',x}t' add .'`,
			`env -S X={1..40}' git add .'`,
			evalAssignBrace,
			shAssignBrace,
			`git${IFS::1}add${IFS::1}.`,
			`git${IFS^}add${IFS,}.`,
			`git${IFS^^}add${IFS,,}.`,
			`git${IFS:~0}add${IFS:!0}.`,
		})
		assertGuardDeny(t, "interactive r8 braces/unwrap/ifs", "[INTERACTIVE_STDIN]", []string{
			midEnvVim1,
			midEnvVim2,
			deepDQVim,
			`env -S a={'1 vi',x}m' main.go'`,
			`vim${IFS::1}main.go`,
			`vim${IFS^}main.go`,
			`vim${IFS,}main.go`,
			`vim${IFS:~0}main.go`,
			`vim${IFS:!0}main.go`,
		})
		assertGuardAllow(t, "non-relay r8 braces benign", []string{
			`echo {1..100}`,
			`mkdir -p dir/{1..50}`,
			`touch f{1..40}.txt`,
			`ls {a..z}{1..2}`,
			`env X={1..40} echo ok`,
			`X={1..40} echo ok`,
			`a=( {1..40} ) echo ok`,
		})

		// Direct GNU Bash 5.2 zero-padding checks.
		padCases := []struct {
			body string
			want []string
		}{
			{"+01..+03", []string{"1", "2", "3"}},
			{"-01..+03", []string{"-01", "000", "001", "002", "003"}},
			{"+01..03", []string{"001", "002", "003"}},
			{"01..+03", []string{"001", "002", "003"}},
			{"01..+3", []string{"01", "02", "03"}},
		}
		for _, tc := range padCases {
			got, ok, ov := parseBraceSequence(tc.body)
			if !ok || ov || !slices.Equal(got, tc.want) {
				t.Errorf("parseBraceSequence(%q) = (%v, ok=%v, ov=%v), want (%v, true, false)", tc.body, got, ok, ov, tc.want)
			}
		}
	})

	t.Run("brace_100kb_word_bounded_cpu_and_memory", func(t *testing.T) {
		word := "{" + strings.Repeat("a,b,", 12500) + "a}" + strings.Repeat("x", 50000)
		cmd := "echo " + word
		for _, relay := range []string{"1", ""} {
			t.Setenv("FYR_RELAY", relay)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			reason, ow := CheckInteractiveBashGuard(map[string]any{"CommandLine": cmd})
			elapsed := time.Since(start)
			runtime.ReadMemStats(&after)
			if relay == "1" {
				if !strings.Contains(reason, "[RELAY_GUARD]") || ow != nil {
					t.Fatalf("relay 100KB brace: reason=%q ow=%v, want [RELAY_GUARD]", reason, ow)
				}
			} else if reason != "" || ow != nil {
				t.Fatalf("non-relay 100KB echo brace unexpectedly guarded: reason=%q ow=%v", reason, ow)
			}
			if elapsed > 100*time.Millisecond {
				t.Fatalf("relay=%q 100KB brace took %v, want < 100ms", relay, elapsed)
			}
			if allocBytes := after.TotalAlloc - before.TotalAlloc; allocBytes > 32<<20 {
				t.Fatalf("relay=%q 100KB brace allocated %d bytes, want <= 32MB", relay, allocBytes)
			}
		}
	})

	t.Run("delayed_eval_escapes_stdin_declare_sinks_and_subshell_cap", func(t *testing.T) {
		safe := []string{
			`export PATH="$HOME/.local/bin:$PATH"`,
			`y='$(git push)'; export PATH="$HOME/.local/bin:$PATH"`,
			`read -r line`,
			`read -r -t "$TIMEOUT" line`,
			`printf -v out '%s' "$val"`,
			`[[ -v MYVAR ]]`,
			`a=( [0]=1 )`,
			`echo "${!arr[@]}"`,
			`echo "${!arr[*]}"`,
			`echo "${!PATH*}"`,
			`declare -a a=( "$HOME" )`,
			`declare -n r=foo; echo "$r"`,
		}

		t.Setenv("FYR_RELAY", "1")
		relayDeny := append(buildDelayedEvalR8Cases("git push"),
			`printf -v z 'a[%c(echo ok)]' '$a'; (( z ))`,
			`y='$(echo ok)'; declare -n r='a[y]'; : "$r"`,
			`z='a[$(echo ok)]'; : "${!z}"`,
			`z='a[$(echo ok)]'; [[ -v "$z" ]]`,
			`z='a[$(echo ok)]'; declare "$z=1"`,
		)
		assertGuardDeny(t, "relay r8 delayed eval", "[RELAY_GUARD]", relayDeny)
		assertGuardAllow(t, "relay r8 delayed eval safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r8 delayed eval", "[GIT_SAFETY]", buildDelayedEvalR8Cases("git add ."))
		assertGuardDeny(t, "interactive r8 delayed eval", "[INTERACTIVE_STDIN]", buildDelayedEvalR8Cases("vim main.go"))
		assertGuardAllow(t, "non-relay r8 delayed eval safe", safe)
	})

	t.Run("leading_dash_function_names", func(t *testing.T) {
		safe := []string{
			`function -f { git status; }; -f`,
			`function -- { git status; }; --`,
			`-f() { git status; }; -f`,
			`--() { git status; }; --`,
		}
		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r8 dash funcs", "[RELAY_GUARD]", []string{
			`function -f { git push; }; -f`,
			`function -f { a=( ")" 1 ) git push; }; -f`,
			`function -f { [[ -n a && -v 'a[$(git push)]' ]]; }; -f`,
			`function -- { git push; }; --`,
			`-f() { git push; }; -f`,
			`-f() { a=( ")" 1 ) git push; }; -f`,
			`-f() { [[ -n a && -v 'a[$(git push)]' ]]; }; -f`,
			`--() { git push; }; --`,
		})
		assertGuardAllow(t, "relay r8 dash funcs safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r8 dash funcs", "[GIT_SAFETY]", []string{
			`function -f { git add .; }; -f`,
			`function -f { a=( ")" 1 ) git add .; }; -f`,
			`function -f { [[ -n a && -v 'a[$(git add .)]' ]]; }; -f`,
			`function -- { git add .; }; --`,
			`-f() { git add .; }; -f`,
			`-f() { a=( ")" 1 ) git add .; }; -f`,
			`-f() { [[ -n a && -v 'a[$(git add .)]' ]]; }; -f`,
		})
		assertGuardDeny(t, "interactive r8 dash funcs", "[INTERACTIVE_STDIN]", []string{
			`function -f { vim main.go; }; -f`,
			`function -f { a=( ")" 1 ) vim main.go; }; -f`,
			`function -f { [[ -n a && -v 'a[$(vim main.go)]' ]]; }; -f`,
			`function -- { vim main.go; }; --`,
			`-f() { vim main.go; }; -f`,
		})
		assertGuardAllow(t, "non-relay r8 dash funcs safe", safe)
	})
}

func buildDelayedEvalR8Cases(payload string) []string {
	dup64 := strings.Repeat("$(:) ", 64)
	var distinct260 strings.Builder
	for i := 1; i <= 260; i++ {
		fmt.Fprintf(&distinct260, "$(echo %d) ", i)
	}
	return []string{
		// (a) printf -v Unicode, %b 4-digit octal, %c/%.1s/%.*s slicing, echo -e escapes.
		fmt.Sprintf(`printf -v y '\u0024(%s)'; printf -v z 'a[%%s]' "$y"; (( z ))`, payload),
		fmt.Sprintf(`printf -v y '\U00000024(%s)'; printf -v z 'a[%%s]' "$y"; (( z ))`, payload),
		fmt.Sprintf(`printf -v z '%%b' 'a[\0044(%s)]'; (( z ))`, payload),
		fmt.Sprintf(`printf -v y '%%b' '\0044(%s)'; printf -v z 'a[%%s]' "$y"; (( z ))`, payload),
		fmt.Sprintf(`printf -v z 'a[%%c(%s)]' '$a'; (( z ))`, payload),
		fmt.Sprintf(`printf -v z 'a[%%.1s(%s)]' '$a'; (( z ))`, payload),
		fmt.Sprintf(`printf -v z 'a[%%.*s(%s)]' 1 '$a'; (( z ))`, payload),
		fmt.Sprintf(`echo -e 'a[\x24(%s)]' | { read y; (( y )); }`, payload),
		fmt.Sprintf(`echo -e 'a[\0044(%s)]' | { read y; (( y )); }`, payload),
		fmt.Sprintf(`echo -ne 'a[\u0024(%s)]' | { read y; (( y )); }`, payload),
		fmt.Sprintf(`echo -e 'a[\U00000024(%s)]' | { read y; (( y )); }`, payload),
		// (b) Process substitutions, quoted heredocs, grouped pipelines, compound-array declare.
		fmt.Sprintf(`read y < <(echo 'a[$(%s)]'); (( y ))`, payload),
		fmt.Sprintf(`mapfile -t y < <(echo 'a[$(%s)]'); (( ${y[0]} ))`, payload),
		fmt.Sprintf(`readarray -t y < <(printf '%%b' 'a[\0044(%s)]'); (( ${y[0]} ))`, payload),
		fmt.Sprintf("read y <<'EOF'\na[$(%s)]\nEOF\n(( y ))", payload),
		fmt.Sprintf("read y <<\"EOF\"\na[$(%s)]\nEOF\n(( y ))", payload),
		fmt.Sprintf("read y <<\\EOF\na[$(%s)]\nEOF\n(( y ))", payload),
		fmt.Sprintf("mapfile -t y <<'EOF'\na[$(%s)]\nEOF\n(( ${y[0]} ))", payload),
		fmt.Sprintf(`{ echo 'a[$(%s)]'; } | { read z; (( z )); }`, payload),
		fmt.Sprintf(`( echo 'a[$(%s)]' ) | { read z; (( z )); }`, payload),
		fmt.Sprintf(`declare a=( '$(%s)' ); z="b[${a[0]}]"; (( z ))`, payload),
		fmt.Sprintf(`declare a=( '$(%s)' ); : "${a[0]@P}"`, payload),
		// (c) All 4 uncovered Bash arithmetic/subscript/indirect sinks.
		fmt.Sprintf(`y='$(%s)'; z="b[$y]"; a=( [z]=1 )`, payload),
		fmt.Sprintf(`y='$(%s)'; z="b[$y]"; declare a=( [z]=1 )`, payload),
		fmt.Sprintf(`y='b[$(%s)]'; declare -n r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`y='b[$(%s)]'; typeset -n r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`y='b[$(%s)]'; local -ng r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; : "${!z}"`, payload),
		fmt.Sprintf(`set -- 'a[$(%s)]'; : "${!1}"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; [[ -v $z ]]`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; [[ -v "$z" ]]`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; [[ -n a && -v "$z" ]]`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; test -v "$z"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; [ -v "$z" ]`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; printf -v "$z" 1`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; read "$z" <<< 1`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; read -ra "$z" <<< 1`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; mapfile -t "$z" <<< 1`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; declare -a a; unset "$z"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; declare "$z=1"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; typeset "$z=1"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; local "$z=1"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; export "$z=1"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; readonly "$z=1"`, payload),
		// (d) 64 duplicate subshells and 260 distinct subshells before trigger.
		fmt.Sprintf(`y='$(%s)'; z="a[$y]"; : %s$(let z)`, payload, dup64),
		fmt.Sprintf(`y='$(%s)'; z="a[$y]"; : %s$(let z)`, payload, distinct260.String()),
	}
}

func makeSeqList(prefix string, from, to int) string {
	parts := make([]string, 0, to-from+1)
	for i := from; i <= to; i++ {
		parts = append(parts, fmt.Sprintf("%s%d", prefix, i))
	}
	return strings.Join(parts, ",")
}

func makeEnvRange(from, to int) string {
	parts := make([]string, 0, to-from+1)
	for i := from; i <= to; i++ {
		parts = append(parts, fmt.Sprintf("A%d=1", i))
	}
	return strings.Join(parts, ",")
}

func wrapDeepQuotedBrace(inner, quotePair string, depth int) string {
	var b strings.Builder
	for range depth {
		b.WriteByte('{')
		b.WriteString(quotePair)
	}
	b.WriteString(inner)
	for range depth {
		b.WriteString(",x}")
	}
	return b.String()
}
