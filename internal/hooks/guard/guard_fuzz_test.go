package guard

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

const (
	fuzzCreateConvURL  = "http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService/CreateConversation"
	fuzzCreateConvBase = "http://127.0.0.1:42100/exa.language_server_pb.LanguageServerService"
)

func curlCreateConversationFuzzSeeds() []struct {
	cmd       string
	curlRCEnv bool
} {
	authHdr := strings.Join([]string{"Auth", "orization: Bear", "er $TOK"}, "")
	return []struct {
		cmd       string
		curlRCEnv bool
	}{
		// BUG-002 parser-differential, --next/-K, value-taking flags, unknown long flags, and shell expansions.
		{`curl -s -d '{"model":"gemini-4-neon-high"}' http://127.0.0.1:1/noop -H -- --next -d '{"model":"claude-opus-5-5-high"}' ` + fuzzCreateConvURL, false},
		{`curl -s -d '{"model":"gemini-4-neon-high"}' -H -- -K /tmp/evil.cfg ` + fuzzCreateConvURL, false},
		{`curl -s ` + fuzzCreateConvURL + ` -H -d '{"model":"gemini-4-neon-high"}'`, false},
		{`curl -s ` + fuzzCreateConvURL + ` -sH -d '{"model":"gemini-4-neon-high"}'`, false},
		{`curl -s ` + fuzzCreateConvURL + ` --header -d '{"model":"gemini-4-neon-high"}'`, false},
		{`curl -s ` + fuzzCreateConvURL + ` --variable body='{"model":"pro"}' --expand-data '{{body}}'`, false},
		{`curl -s --variable ep=CreateConversation --expand-url '` + fuzzCreateConvBase + `/{{ep}}' -d '{"model":"gemini-4-neon-high"}'`, false},
		{`curl -s ` + fuzzCreateConvURL + ` --unknown-curl-flag -d '{"model":"gemini-4-neon-high"}'`, false},
		{`curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}' $EXTRA`, false},
		{`curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}' "-$V"`, false},
		{`curl -s ` + fuzzCreateConvURL + ` -d @/tmp/body.json`, false},
		{`curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high","MODEL":"pro"}'`, false},
		// URL globbing, percent-encoding (%43), ranges, escapes, and dynamic RPC method.
		{`curl -s '` + fuzzCreateConvBase + `/Create{Conversation}' -d '{"model":"pro"}'`, false},
		{`curl -s '` + fuzzCreateConvBase + `/Create[C-D]onversation' -d '{"model":"pro"}'`, false},
		{`curl -s '` + fuzzCreateConvBase + `/Create{\C\o\n\v\e\r\s\a\t\i\o\n}' -d '{"model":"pro"}'`, false},
		{`curl -s '` + fuzzCreateConvBase + `/Create{%7d,Conversation}' -d '{"model":"pro"}'`, false},
		{`curl -s '` + fuzzCreateConvBase + `/Create%43onversation' -d '{"model":"pro"}'`, false},
		{`curl -s '` + fuzzCreateConvBase + `/Create\%43onversation' -d '{"model":"pro"}'`, false},
		{`curl -s 'http://127.0.0.1:42100/exa.language_server_p%6{2}.LanguageServerServic%6{5}/Create%4{3}onversation' -d '{"model":"pro"}'`, false},
		{`curl -s 'http://127.0.0.1:42100/exa.language_server_p%[0-999999999999999999999].LanguageServerServic%[0-999999999999999999999]/Create%[0-999999999999999999999]onversation' -d '{"model":"pro"}'`, false},
		{`curl -s "` + fuzzCreateConvBase + `/$EP#/x" -d '{}'`, false},
		// .curlrc overrides and -q/--disable leading flag handling.
		{`CURL_HOME=/tmp/evil curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`, true},
		{`XDG_CONFIG_HOME=/tmp/evil curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`, true},
		{`HOME=/tmp/evil curl -q -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`, true},
		{`curl --disable -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`, true},
		{`curl -s -H "${XDG_CONFIG_HOME:=/tmp/evil}" ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`, true},
		// Allowed requests, runtime-assembled header, and control characters.
		{`curl -s -H "` + authHdr + `" ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`, false},
		{`curl -s "http://127.0.0.1:$PORT/exa.language_server_pb.LanguageServerService/ListConversations?a=1#frag" -d '{}'`, false},
		{"curl -s " + fuzzCreateConvURL + " -d '{\"model\":\"gemini-4-neon-high\"\x00}'", false},
		{"curl -s \x1b[31m" + fuzzCreateConvURL + "\x07 -d '{\r\n\"model\":\"pro\"}'", true},
		{"", false},
		{"curl -s --", false},
	}
}

func FuzzCheckCurlCreateConversationGuard(f *testing.F) {
	home := f.TempDir()
	for _, s := range curlCreateConversationFuzzSeeds() {
		f.Add(s.cmd, s.curlRCEnv)
	}
	f.Fuzz(func(t *testing.T, raw string, curlRCEnv bool) {
		toks, _ := tokenizeGuardShellSegmentMode(raw, true)
		exps := scanTokenExpandOffsetsMode(raw, true)
		args, argsExp := toks, exps
		if len(toks) > 0 && toks[0] == "curl" {
			args = toks[1:]
			if len(exps) > 0 {
				argsExp = exps[1:]
			}
		}
		g := bashGuardCtx{home: home, curlRCEnv: curlRCEnv}
		got1 := g.checkCurlCreateConversationGuard(args, argsExp)
		got2 := g.checkCurlCreateConversationGuard(args, argsExp)
		if got1 != got2 {
			t.Fatalf("non-deterministic curl guard on %q (rcEnv=%v): %q != %q", raw, curlRCEnv, got1, got2)
		}
		if got1 != "" && !strings.HasPrefix(got1, "[MODEL_POLICY]") {
			t.Fatalf("unexpected refusal prefix for %q: %q", raw, got1)
		}
		targets := curlArgsTargetCreateConversation(args, argsExp)
		if !targets && got1 != "" {
			t.Fatalf("non-target curl args denied for %q: %q", raw, got1)
		}
		if targets && curlRCEnv && got1 == "" && !curlHasLeadingDisableFlag(args) {
			t.Fatalf("curlRCEnv allowed without leading -q/--disable for %q", raw)
		}
		r1, p1 := InspectBashCommandTreeForHome(home, raw)
		r2, p2 := InspectBashCommandTreeForHome(home, raw)
		if r1 != r2 || p1 != p2 {
			t.Fatalf("non-deterministic tree inspection on %q: (%q,%v) != (%q,%v)", raw, r1, p1, r2, p2)
		}
	})
}

func grepGuardFuzzSeeds() []string {
	synthSecret := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("A1b2", 9)
	return []string{
		`rg ReconcileProjectIndex`,
		`rg ReconcileProjectIndex 2>/dev/null`,
		`rg -g "*.md" MySym .`,
		`rg -g*file* ReconcileProjectIndex .`,
		`rg -ref ReconcileProjectIndex .`,
		`rg -nd3 ReconcileProjectIndex .`,
		`grep -rn "error msg" .`,
		`grep -r -FeReconcileProjectIndex .`,
		`grep -r -neReconcileProjectIndex .`,
		`grep -r -neF .`,
		`grep -r -e -F .`,
		`grep -nebar .`,
		`grep -rnebar .`,
		`grep -r -nfpatterns.txt foo .`,
		`grep -r -fpatterns.txt foo .`,
		`grep -f patterns.txt service.go`,
		`grep -drecurse ReconcileProjectIndex .`,
		`grep --directories=recurse ReconcileProjectIndex .`,
		`grep --exclude-from -F "pat" .`,
		`grep -r -- -F .`,
		`git grep -nfe foo`,
		`git grep -nfpatterns.txt foo`,
		`git grep -Fe -bar`,
		`git grep -nOf "literal"`,
		`git --no-pager -C sub/myrepo grep -n ReconcileProjectIndex HEAD -- service.go`,
		`go test ./... | grep ReconcileProjectIndex`,
		`go test ./... |& rg ReconcileProjectIndex`,
		"rg \x1b[31mReconcileProjectIndex\x00\u202e .",
		"grep -rn 'a\rb' .",
		"rg " + synthSecret + " .",
		"git status",
		"grep --",
		"rg -e",
		"",
	}
}

func assertGrepRequestsValid(t *testing.T, cmd string, reqs1, reqs2 []grepGuardRequest) {
	t.Helper()
	if len(reqs1) != len(reqs2) {
		t.Fatalf("non-deterministic req count on %q: %d != %d", cmd, len(reqs1), len(reqs2))
	}
	for i := range reqs1 {
		a, b := reqs1[i], reqs2[i]
		if a.tool != b.tool || a.pattern != b.pattern || a.workDir != b.workDir ||
			a.recursive != b.recursive || a.fixedString != b.fixedString || a.dashDash != b.dashDash ||
			!slices.Equal(a.targets, b.targets) || !slices.Equal(a.globs, b.globs) {
			t.Fatalf("non-deterministic req[%d] on %q: %+v != %+v", i, cmd, a, b)
		}
		switch a.tool {
		case "rg", "grep", "egrep", "fgrep", "git grep":
		default:
			t.Fatalf("unexpected grep tool %q on %q", a.tool, cmd)
		}
		if a.pattern == "" {
			t.Fatalf("empty grep pattern on %q: %+v", cmd, a)
		}
	}
}

func FuzzCheckGrepGuard(f *testing.F) {
	home := f.TempDir()
	dir := f.TempDir()
	for _, cmd := range grepGuardFuzzSeeds() {
		f.Add(cmd)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		reqs1 := extractBashGrepInvocations(cmd)
		reqs2 := extractBashGrepInvocations(cmd)
		assertGrepRequestsValid(t, cmd, reqs1, reqs2)
		for _, req := range reqs1 {
			_ = extractCodeSymbolQuery(req.pattern)
			_ = isNonCodeSearchScope(dir, dir, req.targets)
			words := grepGuardFTSWords(req.pattern)
			if len(words) > 6 {
				t.Fatalf("grepGuardFTSWords exceeded cap 6 on %q: %v", req.pattern, words)
			}
			_ = grepGuardDirFilterPrefix(dir, dir, req.targets)
			_ = grepGuardNormalizeScope(dir, dir, req.targets, req.globs)
			_ = grepGuardIsBroadCodeScope(dir, req)
			_, snip := grepGuardBestChunkLine(NudgeDeps{}, 1, cmd, words)
			if cls, leaked := redact.FirstNeedle(snip); leaked {
				t.Fatalf("grepGuardBestChunkLine leaked secret class %q on %q", cls, cmd)
			}
			msg := grepGuardFormatRule2(NudgeDeps{}, req.tool, []grepGuardFTSHit{{path: "a.go", line: 1, snippet: snip}})
			if len(msg) > grepGuardRule2MaxBytes {
				t.Fatalf("grepGuardFormatRule2 exceeded max bytes (%d > %d)", len(msg), grepGuardRule2MaxBytes)
			}
			if cls, leaked := redact.FirstNeedle(msg); leaked {
				t.Fatalf("grepGuardFormatRule2 leaked secret class %q on %q", cls, cmd)
			}
		}
		in := NudgeInput{Home: home, Dir: dir}
		dec1, why1, m1 := CheckBashGrepGuardCtx(context.Background(), in, nil, "", NudgeDeps{}, cmd)
		dec2, why2, m2 := CheckBashGrepGuardCtx(context.Background(), in, nil, "", NudgeDeps{}, cmd)
		if dec1 != dec2 || why1 != why2 || m1 != m2 {
			t.Fatalf("non-deterministic grep guard on %q: (%q,%q,%v) != (%q,%q,%v)", cmd, dec1, why1, m1, dec2, why2, m2)
		}
		if dec1 != "allow" && dec1 != "deny" {
			t.Fatalf("invalid grep guard decision %q on %q", dec1, cmd)
		}
		if len(reqs1) == 0 && (m1 || dec1 != "allow" || why1 != "") {
			t.Fatalf("unmatched grep cmd %q returned (%q,%q,%v)", cmd, dec1, why1, m1)
		}
		if len(reqs1) > 0 && strings.TrimSpace(cmd) != "" && !m1 {
			t.Fatalf("matched grep cmd %q returned matched=false", cmd)
		}
		scrub1 := grepGuardScrubSingle(NudgeDeps{}, cmd)
		if scrub1 != grepGuardScrubSingle(NudgeDeps{}, cmd) {
			t.Fatalf("non-deterministic scrub on %q", cmd)
		}
		if strings.ContainsAny(scrub1, "\x1b\x00\x7f\u202e") {
			t.Fatalf("scrubbed output retained control char on %q: %q", cmd, scrub1)
		}
		if cls, leaked := redact.FirstNeedle(scrub1); leaked {
			t.Fatalf("grepGuardScrubSingle leaked secret class %q on %q: %q", cls, cmd, scrub1)
		}
	})
}

func bashCommandTreeFuzzSeeds() []string {
	return []string{
		`vim a.go`,
		`less foo.txt`,
		`sudo ls`,
		`sudo -n ls`,
		`read -p "x" v`,
		`ssh host`,
		`git commit`,
		`git commit -m msg`,
		`git rebase -i HEAD~2`,
		`git add -p`,
		`git push origin main`,
		`CURL_HOME=/tmp/evil sh -c "curl -s ` + fuzzCreateConvURL + ` -d '{\"model\":\"gemini-4-neon-high\"}'"`,
		`env -S 'CURL_HOME=/tmp/evil curl -s ` + fuzzCreateConvBase + `/Create%43onversation -d "{\"model\":\"pro\"}"'`,
		`env "-$(echo S)" "curl -s ` + fuzzCreateConvBase + `/Create{Conversation} -d '{\"model\":\"pro\"}'"`,
		`trap $'\x48\x4f\x4d\x45=/tmp/evil' DEBUG; curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`,
		`for HOME in /tmp/evil; do curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'; done`,
		`curl -s -H "${a[HOME++]}" ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'`,
		`echo a | xargs -I{} sh -c 'git commit'`,
		`bash -c 'vim file.go'`,
		`case x in *) git commit ;; esac`,
		`((a=1)) && git push`,
		`[[ -n $x ]] && echo ok`,
		`{ export CURL_HOME=/tmp/evil; curl -s ` + fuzzCreateConvURL + ` -d '{"model":"gemini-4-neon-high"}'; }`,
		"cat <<EOF\r\nbody\r\nEOF\r\ngit push",
		"echo $'a\\x00b'\r\x1b[31m\x7f",
		"",
	}
}

func FuzzInspectBashCommandTree(f *testing.F) {
	home := f.TempDir()
	for _, cmd := range bashCommandTreeFuzzSeeds() {
		f.Add(cmd)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		r1, p1 := InspectBashCommandTreeForHome(home, cmd)
		r2, p2 := InspectBashCommandTreeForHome(home, cmd)
		if r1 != r2 || p1 != p2 {
			t.Fatalf("non-deterministic InspectBashCommandTree on %q: (%q,%v) != (%q,%v)", cmd, r1, p1, r2, p2)
		}
		gr, ow := CheckInteractiveBashGuardForHome(home, map[string]any{"CommandLine": cmd})
		switch {
		case strings.TrimSpace(cmd) == "":
			if gr != "" || ow != nil {
				t.Fatalf("blank cmd %q returned (%q, %v)", cmd, gr, ow)
			}
		case r1 != "":
			if gr != r1 || ow != nil {
				t.Fatalf("denied cmd %q mismatch: (%q, %v) vs %q", cmd, gr, ow, r1)
			}
		case p1:
			want := "export GIT_TERMINAL_PROMPT=0; " + cmd
			if gr != "" || ow == nil || ow["CommandLine"] != want {
				t.Fatalf("prompt-guard cmd %q mismatch: (%q, %v)", cmd, gr, ow)
			}
		default:
			if gr != "" || ow != nil {
				t.Fatalf("allowed cmd %q mismatch: (%q, %v)", cmd, gr, ow)
			}
		}
	})
}
