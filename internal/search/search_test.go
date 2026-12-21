package search

import (
	"bytes"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// newRepo makes a git checkout whose .gitignore ignores .agents/scratch/*,
// as /init-project writes it, with one commit.
func newRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	gitT(t, root, "init", "-q", "-b", "main")
	gitT(t, root, "config", "user.email", "test@example.invalid")
	gitT(t, root, "config", "user.name", "test")
	gitT(t, root, "config", "commit.gpgsign", "false")
	writeFile(t, root, ".gitignore", ".agents/scratch/*\n")
	writeFile(t, root, "README.md", "# demo\n\nA small demo project.\n")
	commitAll(t, root, "init")
	return root
}

// markRegistered writes root's registration marker, as `fyr index
// --register` does: without it a checkout never joins the global index
// (ADR-068).
func markRegistered(t *testing.T, home, root string) {
	t.Helper()
	if _, err := trail.Register(filepath.Join(home, harness.StateDir), root, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, root, msg string) {
	t.Helper()
	gitT(t, root, "add", "-A")
	gitT(t, root, "commit", "-q", "-m", msg)
}

func runSearch(t *testing.T, o Options) (string, error) {
	t.Helper()
	if o.Home == "" {
		o.Home = t.TempDir()
	}
	var out bytes.Buffer
	err := Search(o, &out)
	return out.String(), err
}

func mustSearch(t *testing.T, o Options) string {
	t.Helper()
	out, err := runSearch(t, o)
	if err != nil {
		t.Fatalf("search %+v: %v\n%s", o, err, out)
	}
	return out
}

func openDB(t *testing.T, root string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+projectDB(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestQualifiedGoSymbolLookup(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.com/qualdemo\n\ngo 1.24.4\n")
	writeFile(t, dir, "internal/alpha/a.go", `package alpha

type Alpha struct{}

func (a *Alpha) Execute() string { return "alpha-exec" }

func Dispatch() string { return "alpha-dispatch" }
`)
	writeFile(t, dir, "internal/beta/b.go", `package beta

type Beta struct{}

func (b *Beta) Execute() string { return "beta-exec" }

func Dispatch() string { return "beta-dispatch" }
`)
	commitAll(t, dir, "add alpha and beta packages")

	// --symbol qualified lookups
	symCases := []struct {
		name    string
		symbol  string
		words   []string
		wantSub string
		forbid  string
	}{
		{"pkg_dot_symbol", "alpha.Dispatch", nil, "alpha-dispatch", "beta-dispatch"},
		{"full_pkg_dot_symbol", "internal/beta.Dispatch", nil, "beta-dispatch", "alpha-dispatch"},
		{"ptr_recv_method", "(*Beta).Execute", nil, "beta-exec", "alpha-exec"},
		{"val_recv_method", "Alpha.Execute", nil, "alpha-exec", "beta-exec"},
		{"pkg_ptr_recv_method", "beta.(*Beta).Execute", nil, "beta-exec", "alpha-exec"},
		{"file_plus_ptr_recv_filter", "internal/alpha/a.go", []string{"(*Alpha).Execute"}, "alpha-exec", "alpha-dispatch"},
		{"file_plus_bare_filter", "internal/beta/b.go", []string{"Dispatch"}, "beta-dispatch", "beta-exec"},
	}
	for _, tc := range symCases {
		t.Run("symbol_"+tc.name, func(t *testing.T) {
			out := mustSearch(t, Options{Dir: dir, Home: home, Symbol: tc.symbol, Words: tc.words})
			if !strings.Contains(out, tc.wantSub) || strings.Contains(out, tc.forbid) {
				t.Fatalf("Search(--symbol %q %v) =\n%s\nwant %q and not %q", tc.symbol, tc.words, out, tc.wantSub, tc.forbid)
			}
		})
	}

	// Must-fail --symbol qualified lookups
	for _, tc := range []struct {
		symbol string
		words  []string
	}{
		{"gamma.Dispatch", nil},
		{"(*Gamma).Execute", nil},
		{"internal/alpha/a.go", []string{"(*Beta).Execute"}},
	} {
		if out, err := runSearch(t, Options{Dir: dir, Home: home, Symbol: tc.symbol, Words: tc.words}); err == nil {
			t.Errorf("Search(--symbol %q %v) unexpectedly succeeded:\n%s", tc.symbol, tc.words, out)
		}
	}

	// --slice qualified lookups
	sliceCases := []struct {
		name    string
		slice   string
		wantSub string
		forbid  string
	}{
		{"pkg_dot_symbol", "alpha.Dispatch", "internal/alpha/a.go", "internal/beta/b.go"},
		{"full_pkg_dot_symbol", "internal/beta.Dispatch", "internal/beta/b.go", "internal/alpha/a.go"},
		{"ptr_recv_method", "(*Beta).Execute", "Beta.Execute", "Alpha.Execute"},
		{"val_recv_method", "Alpha.Execute", "Alpha.Execute", "Beta.Execute"},
		{"bare_symbol_preserved", "Dispatch", "Dispatch", ""},
	}
	for _, tc := range sliceCases {
		t.Run("slice_"+tc.name, func(t *testing.T) {
			out := mustSearch(t, Options{Dir: dir, Home: home, Slice: tc.slice})
			if !strings.Contains(out, tc.wantSub) {
				t.Fatalf("Search(--slice %q) missing %q:\n%s", tc.slice, tc.wantSub, out)
			}
			if tc.forbid != "" && strings.Contains(out, tc.forbid) {
				t.Fatalf("Search(--slice %q) unexpectedly included %q:\n%s", tc.slice, tc.forbid, out)
			}
		})
	}
}

func TestValidateSearchModesImpactDiffWhitespace(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{" ", "   ", "\t\n", "--stat", " -v", "HEAD\x00"} {
		o := Options{ImpactDiff: bad}
		err := validate(&o, "search")
		if err == nil || !IsUsage(err) {
			t.Errorf("validate(ImpactDiff=%q) = %v, want usage error", bad, err)
		}
	}
	okOpt := Options{ImpactDiff: "HEAD"}
	if err := validate(&okOpt, "search"); err != nil {
		t.Errorf("validate(ImpactDiff=HEAD) = %v, want nil", err)
	}
}
