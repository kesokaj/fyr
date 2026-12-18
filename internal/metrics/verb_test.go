package metrics

import (
	"reflect"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/metrics/show"
)

func TestVerb(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"git status", []string{"git status"}},
		{"git add -A && git commit -m 'fix: x; y'", []string{"git add -A", "git commit -m"}},
		{"git add .", []string{"git add ."}},
		{"git add internal/x.go", []string{"git add"}},
		{"gofmt -l cmd internal | head", []string{"gofmt -l", "head"}},
		{"FOO=1 BAR=x sudo -n go test -race -count=1 ./...", []string{"go test -race -count"}},
		{"go run ./cmd/fyr search --refs internal/x.go --kind bug", []string{"fyr search --refs --kind"}},
		{"fyr search --refs x 2>/dev/null", []string{"fyr search --refs"}},
		{"env -u FYR_REPO fyr metrics ingest --home h", []string{"fyr metrics ingest --home"}},
		{"echo 'a; b && c' ; ls -la", []string{"echo", "ls -la"}},
		{"git push --force-with-lease=origin/main", []string{"git push --force-with-lease"}},
		{"cat > f.md <<'EOF'\nsecret line one\nrm -rf everything\nEOF\ngit diff", []string{"cat", "git diff"}},
		{"cat <<-END\n\tbody words\n\tEND", []string{"cat"}},
		{"grep -rn needle . || rg needle", []string{"grep -rn", "rg"}},
		{"x=$(git rev-parse HEAD)", []string{"git rev-parse"}},
		{"python3 -I - <<'EOF'\nimport os\nEOF", []string{"python3 -I"}},
		{"go test ./... 2>&1 | tail -3; ls &>/dev/null", []string{"go test", "tail", "ls"}},
		{"sleep 5 & wait", []string{"sleep", "wait"}},
		{"for f in a b; do git add $f; done", []string{"git add"}},
		{"if grep -q x f; then echo y; else ls; fi", []string{"grep -q", "echo", "ls"}},
		{"while read l; do echo $l; done < f", []string{"read", "echo"}},
		{"! git diff --quiet", []string{"git diff --quiet"}},
		{"go test -race -count=1 -run TestX ./...", []string{"go test -race -count -run"}},
		{"grep -rn x . ; ls -la; tar -xzvf a.tgz; head -20 f; cut -c1-200", []string{"grep -rn", "ls -la", "tar -x", "head", "cut -c"}},
		{"mysql -psecret db", []string{"mysql -p"}},
		{"echo ${A:-b} $((1+2)) $(git rev-parse HEAD)", []string{"echo", "git rev-parse"}},
		{"case $k in a) git status;; b|c) ls;; esac", []string{"git status", "ls"}},
		{"# just a comment\ngit log --oneline # trailing", []string{"git log --oneline"}},
		{"git push -f origin main", []string{"git push -f"}},
		{"fyr metrics show --json --since 2026-10-01", []string{"fyr metrics show --json --since"}},
		{"fyr metrics evals --json --harness abc1234", []string{"fyr metrics evals --json --harness"}},
		{"fyr metrics trajectory --limit 5 --json", []string{"fyr metrics trajectory --limit --json"}},
		{"fyr state export --include-memory --out b.zip", []string{"fyr state export --include-memory --out"}},
		{"fyr state import b.zip --dry-run", []string{"fyr state import --dry-run"}},
		{"fyr memory add --type user < x", []string{"fyr memory add --type"}},
		{"fyr metrics secretword --json", []string{"fyr metrics --json"}},
		{"fyr record get PLAN-2026-10-31-x", []string{"fyr record"}},
		// A quoted word is content however flag-shaped (item 55).
		{`fyr record add --title "--hunter2pass"`, []string{"fyr record add --title"}},
		{`git commit -m '--hunter2pass'`, []string{"git commit -m"}},
		{`fyr record add --title "-ab"`, []string{"fyr record add --title"}},
		{`git commit -m --"hunter2pass"`, []string{"git commit -m"}},
		{`git commit -m \--hunter2pass`, []string{"git commit -m"}},
		{`env "-u" git status`, nil},
		// The near-misses: a quoted value after `=`, a quoted program, and the
		// stated residue.
		{`fyr record add --title="--x" --status=open`, []string{"fyr record add --title --status"}},
		{`"$SB/bin/fyr" record --kind bug`, []string{"fyr record --kind"}},
		{"git commit -m --unquoted", []string{"git commit -m --unquoted"}},
		{`git commit -m"fix"`, []string{"git commit -m"}},
		{`git commit -m"ab"`, []string{"git commit -m"}},
		{`git commit -m"a""b" -a`, []string{"git commit -m -a"}},
		{`git commit --hunter"pass"`, []string{"git commit"}},
		{`git commit -m"x" --amend`, []string{"git commit -m --amend"}},
		{`git commit -ab"c"`, []string{"git commit"}},
		{"fyr record add plan --title x", []string{"fyr record add --title"}},
		{"\"$SB/bin/fyr\" record list --kind bug | grep -q .", []string{"fyr record --kind", "grep -q"}},
		// A session from before the rename names the old binary.
		{"sh-agent search --refs x", []string{"sh-agent search --refs"}},
		{"go run ./cmd/sh-agent metrics show --json", []string{"sh-agent metrics show --json"}},
		{"fyr report --dry-run", []string{"fyr report --dry-run"}},
		{"fyr serve --port 3000", []string{"fyr --port"}},
		{">/dev/null git status; > out.txt ls; 2>err cat f", []string{"git status", "ls", "cat"}},
		{"", nil},
	}
	for _, c := range cases {
		if got := Verb(c.cmd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Verb(%q)\n got %q\nwant %q", c.cmd, got, c.want)
		}
	}
}

// No positional word or value reaches a verb: the canary sits in each place a
// command carries content.
func TestVerbDropsContent(t *testing.T) {
	t.Parallel()
	const c = "SECRETCANARY123"
	for _, cmd := range []string{
		"echo " + c,
		"git commit -m " + c,
		"git commit -m '" + c + " more'",
		"curl --header=" + c + " x",
		"cat <<EOF\n" + c + "\nEOF",
		"cat <<EOF\nok\n" + c + " ls\nEOF",
		"go run ./x " + c,
		"TOKEN=" + c + " ./run.sh",
		"echo ${X:-" + c + "}",
		"h=${p#" + c + "}; ls",
		"n=$((" + c + "+1))",
		"case $x in *" + c + "*) ls;; " + c + ") echo;; esac",
		"# " + c + " comment\nls",
		"ls # " + c,
		"mysql -p" + c + " db",
		"cut -c" + c,
		"tar -x" + c + "f",
		"cat " + c + ".md | wc -l",
		"for f in " + c + "; do echo; done",
		">" + c + " ls",
		"> " + c + " ls",
	} {
		for _, v := range Verb(cmd) {
			if strings.Contains(v, c) {
				t.Errorf("Verb(%q) kept the canary: %q", cmd, v)
			}
		}
	}
}

// Git's global options (-C dir, -c k=v, --git-dir=…) come before the
// subcommand and never hide it; a backslash-quoted here-doc is a here-doc.
func TestVerbGitGlobalsAndQuotedHeredoc(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"git -C /p add -A", []string{"git add -A"}},
		{"git -C /p commit -m x && go test ./...", []string{"git commit -m", "go test"}},
		{"git -c user.name=x -c core.fsmonitor=false push --force", []string{"git push --force"}},
		{"git --git-dir=/x --no-pager log --oneline", []string{"git log --oneline"}},
		{"cat > f <<\\EOF\nghp_abcdefABCDEF0123456789\nEOF\nls", []string{"cat", "ls"}},
		{"cat <<-\\END\n\tsk_live_token\n\tEND", []string{"cat"}},
	}
	for _, c := range cases {
		if got := Verb(c.cmd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Verb(%q)\n got %q\nwant %q", c.cmd, got, c.want)
		}
	}
}

// Content the normaliser could not parse never reaches a verb: a here-doc
// delimiter is read literally to its end (<<"$D" ends at a line $D, as in
// bash), a here-doc with no delimiter word drops the rest, and a
// token-length flag or name is not kept (security review of v2.6.0, part 1).
func TestVerbUnparsedHeredocAndLongWords(t *testing.T) {
	t.Parallel()
	const tok = "ghp_abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	for _, cmd := range []string{
		"cat <<\"$D\"\n" + tok + "\nrm -rf x\n$D",
		"cat <<$END\n" + tok + "\n$END",
		"curl --" + tok + " x",
		"npx " + tok,
		"go run ./" + tok,
	} {
		for _, v := range Verb(cmd) {
			if strings.Contains(v, tok) || strings.Contains(v, "rm") {
				t.Errorf("Verb(%q) kept %q", cmd, v)
			}
		}
	}
}

// A quoted delimiter is read whole, to its closing quote: <<'END!' ends only
// at a line END!, never at END (security review of v2.6.0, part 1, round 2).
func TestVerbQuotedDelimiterReadWhole(t *testing.T) {
	t.Parallel()
	cmd := "cat <<'END!'\nEND\nsecretword --flag\nEND!\nls"
	if got := Verb(cmd); !reflect.DeepEqual(got, []string{"cat", "ls"}) {
		t.Fatalf("Verb(%q) = %q, want [cat ls]", cmd, got)
	}
}

// Only words the normaliser knows are command names are kept: a subcommand
// from a fixed list per tool, never npx's package, and a long flag only when
// lowercase letters, digits and dashes (operator, 2026-10-09: allowlists).
func TestVerbAllowlists(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"npx AKIAIOSFODNN7EXAMPLE", []string{"npx"}},
		{"curl --sk_live_abcdefghij x", []string{"curl"}},
		{"curl --Authorization x", []string{"curl"}},
		{"gh hunter2pass", []string{"gh"}},
		{"gh pr view 12 --json title", []string{"gh pr --json"}},
		{"git sparse-checkout set x", []string{"git sparse-checkout"}},
		{"git notarealcmd", []string{"git"}},
		{"go test -race -RACE ./...", []string{"go test -race"}},
		{"docker compose up -d", []string{"docker compose -d"}},
		{"fyr metrics show --json", []string{"fyr metrics show --json"}},
	}
	for _, c := range cases {
		if got := Verb(c.cmd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Verb(%q)\n got %q\nwant %q", c.cmd, got, c.want)
		}
	}
}

// Round 4 (operator, 2026-10-09: fix everything). go run keeps its target only
// when that target is a tool the allowlist knows; an unquoted delimiter is the
// whole word up to a shell metacharacter, read literally as bash does.
func TestVerbRound4(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"go run hunter2pass", []string{"go run"}},
		{"go run ./AKIAIOSFODNN7EXAMPLE --x", []string{"go run --x"}},
		{"go run ./cmd/fyr search --refs x", []string{"fyr search --refs"}},
		{"cat <<END!\nEND\nsecretword --flag\nEND!\nls", []string{"cat", "ls"}},
		{"cat <<$END\nsecretword\n$END\nls", []string{"cat", "ls"}},
		{"cat <<EOF;\nsecretword\nEOF\nls", []string{"cat", "ls"}},
	}
	for _, c := range cases {
		if got := Verb(c.cmd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Verb(%q)\n got %q\nwant %q", c.cmd, got, c.want)
		}
	}
}

// A delimiter mixing quoted and unquoted parts (E'ND') is not modelled: the
// rest of the command is dropped rather than read with a wrong delimiter.
func TestVerbMixedQuoteDelimiter(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{
		"cat <<E'ND'\nbody1\nE\nleak_mixed x\nEND",
		"cat <<\"E\"ND\nbody1\nE\nleak_b x\nEND",
		"cat <<'E'\"N\"D\nbody1\nE\nleak_c x\nEND",
	} {
		if got := Verb(cmd); !reflect.DeepEqual(got, []string{"cat"}) {
			t.Errorf("Verb(%q) = %q, want [cat]", cmd, got)
		}
	}
}

// The search:grep ratio counts the binary's search verbs under both names: a
// session from before the rename ran `sh-agent search` (fyr D7, D20).
func TestSQLiteVerbBothNames(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"fyr search --refs": true, "fyr index --rebuild": true,
		"sh-agent search": true, "sh-agent index": true,
		"fyr memory show": false, "sh-agent metrics show": false, "grep -rn": false,
	} {
		if got := isSQLiteVerb(v); got != want {
			t.Errorf("isSQLiteVerb(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestASTSearchAndGrepVerbClassifiers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		v    string
		want bool
	}{
		{"fyr ast", true},
		{"fyr ast --slice", true},
		{"fyr ast --affected", true},
		{"fyr astral", false},
		{"fyr search", false},
		{"fyr search --refs", false},
		{"fyr index", false},
		{"sh-agent ast", false},
		{"sh-agent search", false},
		{"grep -rn", false},
		{"", false},
	} {
		if got := show.IsASTVerb(tc.v); got != tc.want {
			t.Errorf("show.IsASTVerb(%q) = %v, want %v", tc.v, got, tc.want)
		}
	}

	for _, tc := range []struct {
		v    string
		want bool
	}{
		{"fyr search", true},
		{"fyr search --refs", true},
		{"sh-agent search", true},
		{"sh-agent search --refs", true},
		{"fyr index", false},
		{"fyr index --rebuild", false},
		{"sh-agent index", false},
		{"fyr ast", false},
		{"fyr ast --slice", false},
		{"fyr searching", false},
		{"fyr memory show", false},
		{"", false},
	} {
		if got := show.IsSearchVerb(tc.v); got != tc.want {
			t.Errorf("show.IsSearchVerb(%q) = %v, want %v", tc.v, got, tc.want)
		}
	}

	for _, tc := range []struct {
		v    string
		want bool
	}{
		{"grep", true},
		{"grep -rn", true},
		{"rg", true},
		{"rg -n", true},
		{"git grep", true},
		{"git grep -n", true},
		{"git status", false},
		{"git diff", false},
		{"git grepp", false},
		{"grepper", false},
		{"rgfoo", false},
		{"fyr search", false},
		{"", false},
	} {
		if got := show.IsGrepVerb(tc.v); got != tc.want {
			t.Errorf("show.IsGrepVerb(%q) = %v, want %v", tc.v, got, tc.want)
		}
	}

	if got := Verb("git -C /repo grep -n needle"); !reflect.DeepEqual(got, []string{"git grep -n"}) {
		t.Errorf("Verb(git grep) = %q, want [git grep -n]", got)
	}
}

func TestExtractASTSubverbs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		v    string
		want []string
	}{
		// Canonical allowlist in allowlist order regardless of CLI order.
		{"fyr ast --map --path --affected --skeleton --slice --symbol --contracts", []string{"--contracts", "--symbol", "--slice", "--skeleton", "--affected", "--path", "--map"}},
		{"fyr ast --contracts", []string{"--contracts"}},
		{"fyr ast --symbol", []string{"--symbol"}},
		{"fyr ast --slice", []string{"--slice"}},
		{"fyr ast --skeleton", []string{"--skeleton"}},
		{"fyr ast --affected", []string{"--affected"}},
		{"fyr ast --path", []string{"--path"}},
		{"fyr ast --map", []string{"--map"}},
		// Deduplicated multi-flag in allowlist order.
		{"fyr ast --slice --symbol --slice", []string{"--symbol", "--slice"}},
		// = syntax.
		{"fyr ast --symbol=Foo", []string{"--symbol"}},
		{"fyr ast --contracts=internal/a.go --slice=Bar", []string{"--contracts", "--slice"}},
		// Mixed canonical and non-mode flags.
		{"fyr ast --json --budget 500 --contracts --dir /x --global", []string{"--contracts"}},
		// Must-fail non-mode flags and bare verb.
		{"fyr ast", nil},
		{"fyr ast --help", nil},
		{"fyr ast --budget 500", nil},
		{"fyr ast --dir /x", nil},
		{"fyr ast --global", nil},
		{"fyr ast --json", nil},
		{"fyr ast --help --budget 500 --dir /x --global --json", nil},
		{"fyr ast --contracts-extra", nil},
		{"fyr ast --slice2", nil},
		// Must-fail non-AST verbs.
		{"fyr search --slice", nil},
		{"fyr search --contracts", nil},
		{"sh-agent ast --slice", nil},
		{"grep --slice", nil},
		{"", nil},
	}
	for _, tc := range cases {
		got := show.ExtractASTSubverbs(tc.v)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ExtractASTSubverbs(%q) = %q, want %q", tc.v, got, tc.want)
		}
	}
}

func TestVerbCompoundConditionalOperators(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"cd sub && fyr ast --slice Foo && fyr search --refs Bar", []string{"cd", "fyr ast --slice", "fyr search --refs"}},
		{"cd sub && rg needle || fyr search --refs Fallback", []string{"cd", "rg", "fyr search --refs"}},
		{"fyr ast --contracts internal/a.go; fyr index --rebuild; rg trailing", []string{"fyr ast --contracts", "fyr index --rebuild", "rg"}},
		{"cd a && cd b && git -C /repo grep -n needle || echo miss", []string{"cd", "cd", "git grep -n", "echo"}},
		{"fyr ast --symbol Foo && fyr ast --contracts a.go || fyr search --open", []string{"fyr ast --symbol", "fyr ast --contracts", "fyr search --open"}},
		{"go test ./... && grep -q FAIL out.log || true", []string{"go test", "grep -q", "true"}},
	}
	for _, tc := range cases {
		if got := Verb(tc.cmd); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Verb(%q)\n got %q\nwant %q", tc.cmd, got, tc.want)
		}
	}
}
