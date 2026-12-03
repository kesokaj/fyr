package guard

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBashGuardR4Round9FinalPolish(t *testing.T) {
	t.Run("dynamic_flags_compound_declare_indirect_pos_and_depth_cap", func(t *testing.T) {
		safe := []string{
			`declare -a a=( "$HOME" )`,
			`declare x="$HOME"`,
			`export PATH="$HOME"`,
			`test -f "$p"`,
			`test "$a" = "$b"`,
			`[ "$a" != "$b" ]`,
			`[ "$a" = "$b" -a "$c" = "$d" ]`,
			`test -v MYVAR`,
			`[ -v MYVAR ]`,
			`printf -v out '%s' "$val"`,
			`printf '%s\n' "$HOME"`,
			`printf "$fmt" "$HOME"`,
			`echo "${!arr[@]}"`,
			`echo "${!arr[*]}"`,
			`echo "${!PATH*}"`,
			`[[ "$a" =~ $pat ]]`,
		}

		t.Setenv("FYR_RELAY", "1")
		assertGuardDeny(t, "relay r9 triggers", "[RELAY_GUARD]", buildR9TriggerCases("git push"))
		assertGuardAllow(t, "relay r9 triggers safe", safe)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r9 triggers", "[GIT_SAFETY]", buildR9TriggerCases("git add ."))
		assertGuardDeny(t, "interactive r9 triggers", "[INTERACTIVE_STDIN]", append(
			buildR9TriggerCases("vim main.go"),
			`op='-v a[$(vim)]'; test $op`,
			`op='-v a[$(vim)]'; [ $op ]`,
			`op='-v a[$(vim)] 1'; printf $op`,
		))
		assertGuardAllow(t, "non-relay r9 triggers safe", safe)
	})

	t.Run("producers_cross_operand_printf_trunc_subcap_and_brace_overflow", func(t *testing.T) {
		safeBoth := []string{
			`x="$HOME/foo"; [[ $n -eq 0 ]] && git status`,
			`for f in a b; do (( n++ )); done`,
			`i=0; echo "${arr[i]}"`,
			`a=( [0]=1 )`,
			`declare -i x; x='a[$(git status)]'`,
			`printf '%s\n' ` + strings.Repeat("f ", 70) + `; (( n++ ))`,
		}

		t.Setenv("FYR_RELAY", "1")
		relayDeny := append(buildR9DelayedEvalCases("git push"),
			`read -r y < <(awk 'BEGIN{printf "a[%c(git push)]", 36}'); (( y ))`,
			`read -r y < <(python3 -c 'print("a[\x24(git push)]")'); (( y ))`,
			`p='arr['; read -d x a <<< '$x'; b='(echo ok)]'; z="$p$a$b"; (( z ))`,
			`declare -i z; p='arr['; read -d x a <<< '$x'; b='(echo ok)]'; z="$p$a$b"`,
		)
		assertGuardDeny(t, "relay r9 delayed eval", "[RELAY_GUARD]", relayDeny)
		assertGuardAllow(t, "relay r9 delayed eval safe", safeBoth)

		t.Setenv("FYR_RELAY", "")
		assertGuardDeny(t, "git-safety r9 delayed eval", "[GIT_SAFETY]", buildR9DelayedEvalCases("git add ."))
		assertGuardDeny(t, "interactive r9 delayed eval", "[INTERACTIVE_STDIN]", buildR9DelayedEvalCases("vim main.go"))
		assertGuardAllow(t, "non-relay r9 delayed eval safe", append(safeBoth,
			`p='[tag]'; msg="hello (world) $USER"; (( n++ ))`,
			`echo {1..100}`,
			`mkdir -p dir/{1..50}`,
		))
	})

	t.Run("heredoc_200_stacked_linear_time_and_64kb_cap", func(t *testing.T) {
		buildStacked := func(payload string) string {
			var hdr, bodies strings.Builder
			hdr.WriteString("read a")
			for i := 1; i <= 200; i++ {
				fmt.Fprintf(&hdr, " <<'E%d'", i)
				if i == 200 {
					fmt.Fprintf(&bodies, "a[$(%s)]\nE%d\n", payload, i)
				} else {
					fmt.Fprintf(&bodies, "line %d\nE%d\n", i, i)
				}
			}
			return hdr.String() + "\n" + bodies.String() + "(( a ))"
		}
		bigBody := strings.Repeat("x", 70*1024) + "\n"
		bigDelayed := "read y <<'EOF'\n" + bigBody + "EOF\n(( y ))"
		bigBenign := "cat <<'EOF'\n" + bigBody + "EOF"

		for _, tc := range []struct {
			relay, payload, wantTag string
		}{
			{"1", "git push", "[RELAY_GUARD]"},
			{"", "git add .", "[GIT_SAFETY]"},
		} {
			t.Setenv("FYR_RELAY", tc.relay)
			stackedCmd := buildStacked(tc.payload)
			start := time.Now()
			reason, _ := CheckInteractiveBashGuard(map[string]any{"CommandLine": stackedCmd})
			elapsed := time.Since(start)
			if elapsed > 500*time.Millisecond {
				t.Fatalf("relay=%q K=200 stacked heredocs took %v, want < 500ms", tc.relay, elapsed)
			}
			if !strings.Contains(reason, tc.wantTag) {
				t.Fatalf("relay=%q K=200 stacked heredocs reason=%q, want %s", tc.relay, reason, tc.wantTag)
			}
			assertGuardDeny(t, "relay="+tc.relay+" >64KB heredoc delayed", tc.wantTag, []string{bigDelayed})
			assertGuardAllow(t, "relay="+tc.relay+" >64KB heredoc benign", []string{bigBenign})
		}
	})

	t.Run("array_lit_depth_off_by_one", func(t *testing.T) {
		got, ov := expandRawSegmentBracesMode(`a=( 1 ) X={a,b} echo ok`, true)
		if got != `a=( 1 ) X={a,b} echo ok` || ov.any {
			t.Fatalf("expandRawSegmentBracesMode = (%q, %+v), want literal unchanged with no overflow", got, ov)
		}
		for _, relay := range []string{"1", ""} {
			t.Setenv("FYR_RELAY", relay)
			assertGuardAllow(t, "relay="+relay+" post-array assign brace", []string{
				`a=( 1 ) X={1..40} echo ok`,
				`a=( 1 ) X={a,b} echo ok`,
			})
		}
	})
}

func buildR9TriggerCases(payload string) []string {
	deep16 := strings.Repeat("${x:-", 16) + "$(( z ))" + strings.Repeat("}", 16)
	return []string{
		fmt.Sprintf(`f=n; y='b[$(%s)]'; declare -"$f" r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`f=n; y='b[$(%s)]'; typeset -"$f" r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`f=n; y='b[$(%s)]'; local -"$f" r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`f=i; declare -"$f" z; z='a[$(%s)]'`, payload),
		fmt.Sprintf(`op=-i; declare "$op" z; z='a[$(%s)]'`, payload),
		fmt.Sprintf(`op=-n; y='b[$(%s)]'; declare "$op" r='a[y]'; : "$r"`, payload),
		fmt.Sprintf(`f=v; z='a[$(%s)]'; test -"$f" "$z"`, payload),
		fmt.Sprintf(`f=v; z='a[$(%s)]'; [ -"$f" "$z" ]`, payload),
		fmt.Sprintf(`op=-v; z='a[$(%s)]'; test "$op" "$z"`, payload),
		fmt.Sprintf(`op=-v; z='a[$(%s)]'; [ "$op" "$z" ]`, payload),
		fmt.Sprintf(`op=-v; z='a[$(%s)]'; test -n a -a "$op" "$z"`, payload),
		fmt.Sprintf(`f=v; z='a[$(%s)]'; printf -"$f" "$z" 1`, payload),
		fmt.Sprintf(`op=-v; z='a[$(%s)]'; printf "$op" "$z" 1`, payload),
		fmt.Sprintf(`op=-v; z='a[$(%s)]'; printf -v out "$op" "$z" 1`, payload),
		fmt.Sprintf(`f=v; printf -"$f" z 'a[$(%s)]'; (( z ))`, payload),
		fmt.Sprintf(`op=-v; printf "$op" z 'a[\x24(%s)]'; (( z ))`, payload),
		fmt.Sprintf(`op=-vz; printf "$op" 'a[\x24(%s)]'; (( z ))`, payload),
		fmt.Sprintf(`y='$(%s)'; z="b[$y]"; declare -a "a=( [z]=1 )"`, payload),
		fmt.Sprintf(`y='$(%s)'; z="b[$y]"; declare -a "a=( 0 [z]=1 )"`, payload),
		fmt.Sprintf(`y='$(%s)'; z="b[$y]"; declare -a "a=( ')' [z]=1 )"`, payload),
		fmt.Sprintf(`set -- 'a[$(%s)]'; : "${!@}"`, payload),
		fmt.Sprintf(`set -- 'a[$(%s)]'; : "${!*}"`, payload),
		fmt.Sprintf(`z='a[$(%s)]'; : %s`, payload, deep16),
	}
}

func buildR9DelayedEvalCases(payload string) []string {
	pad65 := strings.Repeat("0+ ", 65)
	pairs64 := strings.Repeat("0 x ", 64)
	pad4096 := strings.Repeat("a", 4096)
	var subs256 strings.Builder
	for i := 1; i <= 256; i++ {
		fmt.Fprintf(&subs256, "$(echo %d) ", i)
	}
	return []string{
		// Non-echo/printf/cat producers in <(...) and { ...; } |.
		fmt.Sprintf(`read -r y < <(awk 'BEGIN{print "a[$(%s)]"}'); (( y ))`, payload),
		fmt.Sprintf(`exec 3< <(basename 'a[$(%s)]'); read -r -u 3 y; (( y ))`, payload),
		fmt.Sprintf(`read -r y < <(compgen -W 'a[$(%s)]'); (( y ))`, payload),
		fmt.Sprintf(`{ awk 'BEGIN{print "a[$(%s)]"}'; } | { read -r y; (( y )); }`, payload),
		fmt.Sprintf(`{ basename 'a[$(%s)]'; } | { read -r y; (( y )); }`, payload),
		fmt.Sprintf(`z=$(echo 'a[$(%s)]'); (( z ))`, payload),
		// Cross-operand [ / $ and backtick splitting.
		fmt.Sprintf(`p='arr['; read -d x a <<< '$x'; b='(%s)]'; z="$p$a$b"; (( z ))`, payload),
		fmt.Sprintf(`declare -i z; p='arr['; read -d x a <<< '$x'; b='(%s)]'; z="$p$a$b"`, payload),
		fmt.Sprintf("p='arr['; read -d x a <<< '`x'; b='%s`]'; z=\"$p$a$b\"; (( z ))", payload),
		// printf hex/octal/dynamic precision and 64-round / 4096-byte truncation.
		fmt.Sprintf(`printf -v z 'a[%%.*s(%s)]' 0x1 '$a'; (( z ))`, payload),
		fmt.Sprintf(`printf -v z 'a[%%.*s(%s)]' ' 01 ' '$a'; (( z ))`, payload),
		fmt.Sprintf(`printf -v z 'a[%%.*s(%s)]' "$n" '$a'; (( z ))`, payload),
		fmt.Sprintf(`printf -v z '%%s' %s'a[' '$' '(%s)]'; (( z ))`, pad65, payload),
		fmt.Sprintf(`printf -v z '%sa[%%c(%s)]' '$x'; (( z ))`, pad4096, payload),
		fmt.Sprintf(`read y < <(printf '%%c%%s' %s'a[' '$x' '(%s)]'); (( y ))`, pairs64, payload),
		fmt.Sprintf(`printf '%%s' %s'a[' '$' '(%s)]' | { read y; (( y )); }`, pad65, payload),
		// 256-subshell cap exceeded with piped producer.
		fmt.Sprintf(`: %s; read y < <(echo 'a[$(%s)]'); (( y ))`, subs256.String(), payload),
		// Non-relay brace overflow + delayed evaluation.
		fmt.Sprintf(`for z in a{1..33}'[''$'{,'(%s)]'}; do :; done; (( z ))`, payload),
		fmt.Sprintf(`select z in a{1..33}'[''$'{,'(%s)]'}; do (( z )); break; done`, payload),
		fmt.Sprintf(`set -- a{1..33}'[''$'{,'(%s)]'}; (( $1 ))`, payload),
		fmt.Sprintf(`printf -v z '%%s' a{1..33}'[''$'{,'(%s)]'}; (( z ))`, payload),
		fmt.Sprintf(`echo a{1..33}'[''$'{,'(%s)]'} | { read z; (( z )); }`, payload),
		fmt.Sprintf(`a=( a{1..33}'[''$'{,'(%s)]'} ); (( a[0] ))`, payload),
	}
}
