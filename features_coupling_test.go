package fyr_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/state"
)

// TestFeaturesDocCoupling enforces automated doc-to-code coupling for
// features/*.md: SQLite schema versions (brain.db, metrics.db, search.db) and
// fyr check rule names stay in sync with current code constants (Audit G1).
func TestFeaturesDocCoupling(t *testing.T) {
	t.Parallel()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	versions, err := currentStoreSchemas(wd)
	if err != nil {
		t.Fatalf("currentStoreSchemas: %v", err)
	}
	rules, err := extractCheckRuleNames(filepath.Join(wd, "internal/check/check.go"))
	if err != nil {
		t.Fatalf("extractCheckRuleNames: %v", err)
	}
	if violations, err := checkFeaturesCoupling(filepath.Join(wd, "features"), versions, rules); err != nil {
		t.Fatalf("checkFeaturesCoupling: %v", err)
	} else if len(violations) > 0 {
		t.Fatalf("features/*.md doc-coupling failed (%d):\n%s", len(violations), strings.Join(violations, "\n"))
	}
	t.Run("catches_stale_schema_and_undocumented_rule", func(t *testing.T) {
		testFeaturesDocCouplingBites(t, versions, rules)
	})
}

type storeSchemas struct {
	brain   int
	metrics int
	search  int
}

func currentStoreSchemas(root string) (storeSchemas, error) {
	searchVer, err := extractGoConstString(filepath.Join(root, "internal/search/store.go"), "schemaVersion")
	if err != nil {
		return storeSchemas{}, err
	}
	sv, err := strconv.Atoi(searchVer)
	if err != nil {
		return storeSchemas{}, fmt.Errorf("parse search schemaVersion %q: %w", searchVer, err)
	}
	brainMigs, err := countSliceElemsInFile(filepath.Join(root, "internal/brain/store.go"), "migrations")
	if err != nil {
		return storeSchemas{}, err
	}
	if brainMigs != state.MaxBrainSchema {
		return storeSchemas{}, fmt.Errorf("brain migrations=%d != state.MaxBrainSchema=%d", brainMigs, state.MaxBrainSchema)
	}
	metricsVer := metrics.SchemaVersion()
	if metricsVer != state.MaxMetricsSchema {
		return storeSchemas{}, fmt.Errorf("metrics.SchemaVersion()=%d != state.MaxMetricsSchema=%d", metricsVer, state.MaxMetricsSchema)
	}
	return storeSchemas{brain: brainMigs, metrics: metricsVer, search: sv}, nil
}

func extractGoConstString(path, name string) (string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return "", err
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name == name && i < len(vs.Values) {
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if ok && lit.Kind == token.STRING {
						return strconv.Unquote(lit.Value)
					}
				}
			}
		}
	}
	return "", fmt.Errorf("const %s not found in %s", name, path)
}

func countSliceElemsInFile(path, varName string) (int, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return 0, err
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name == varName && i < len(vs.Values) {
					comp, ok := vs.Values[i].(*ast.CompositeLit)
					if ok {
						return len(comp.Elts), nil
					}
				}
			}
		}
	}
	return 0, fmt.Errorf("var %s slice literal not found in %s", varName, path)
}

func extractCheckRuleNames(path string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != "ruleOrder" || i >= len(vs.Values) {
					continue
				}
				comp, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range comp.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					lit, ok := kv.Key.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					name, uerr := strconv.Unquote(lit.Value)
					if uerr != nil {
						return nil, uerr
					}
					out = append(out, name)
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("ruleOrder map not found in %s", path)
	}
	slices.Sort(out)
	return out, nil
}

// ruleDocAlias maps fine-grained Finding.Rule keys covered under a named
// parent rule in features/*.md. Any brand-new key added to ruleOrder must
// appear verbatim in backticks in features/*.md.
var ruleDocAlias = map[string]string{
	"verb":          "docsRule",
	"subverb":       "docsRule",
	"flag":          "docsRule",
	"path":          "docsRule",
	"line":          "docsRule",
	"anchor":        "docsRule",
	"spec-stale":    "specsRule",
	"spec-unlinked": "specsRule",
	"requirement":   "requirementsRule",
	"trace":         "tracesRule",
}

func checkFeaturesCoupling(featuresDir string, v storeSchemas, rules []string) ([]string, error) {
	entries, err := os.ReadDir(featuresDir)
	if err != nil {
		return nil, err
	}
	docs := map[string]string{}
	var allText strings.Builder
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(featuresDir, e.Name()))
		if rerr != nil {
			return nil, rerr
		}
		docs[e.Name()] = string(b)
		allText.Write(b)
		allText.WriteByte('\n')
	}
	var violations []string
	schemaPins := []struct {
		file, db string
		ver      int
	}{
		{"brain-and-memory.md", "brain.db", v.brain},
		{"delivery-and-customization.md", "brain.db", v.brain},
		{"metrics-and-reports.md", "metrics.db", v.metrics},
		{"delivery-and-customization.md", "metrics.db", v.metrics},
		{"dream-and-auto.md", "metrics.db", v.metrics},
		{"hooks-and-ast-graph.md", "search.db", v.search},
	}
	for _, pin := range schemaPins {
		text, ok := docs[pin.file]
		if !ok {
			violations = append(violations, fmt.Sprintf("missing feature guide features/%s", pin.file))
			continue
		}
		pat := regexp.MustCompile(regexp.QuoteMeta(pin.db) + "`?\\s+`?v" + strconv.Itoa(pin.ver) + `\b`)
		if !pat.MatchString(text) {
			violations = append(violations, fmt.Sprintf("features/%s does not cite current %s v%d", pin.file, pin.db, pin.ver))
		}
	}
	if strings.Contains(docs["metrics-and-reports.md"], "no `metrics.db` schema bump") ||
		strings.Contains(docs["metrics-and-reports.md"], "no metrics.db schema bump") {
		violations = append(violations, "features/metrics-and-reports.md contains stale 'no metrics.db schema bump' note")
	}
	combined := allText.String()
	for _, r := range rules {
		tokenName := r
		if alias, ok := ruleDocAlias[r]; ok {
			tokenName = alias
		}
		if !strings.Contains(combined, "`"+tokenName+"`") {
			violations = append(violations, fmt.Sprintf("features/*.md missing documented fyr check rule `%s` (for ruleOrder key %q)", tokenName, r))
		}
	}
	if !strings.Contains(docs["workflows-and-build-control.md"], "`agentFrontmatterRule`") {
		violations = append(violations, "features/workflows-and-build-control.md missing `agentFrontmatterRule`")
	}
	return violations, nil
}

func testFeaturesDocCouplingBites(t *testing.T, v storeSchemas, rules []string) {
	dir := t.TempDir()
	files := map[string]string{
		"brain-and-memory.md":            fmt.Sprintf("brain.db v%d\n", v.brain),
		"delivery-and-customization.md":  fmt.Sprintf("brain.db v%d, metrics.db v%d\n", v.brain, v.metrics),
		"metrics-and-reports.md":         fmt.Sprintf("metrics.db v%d\n", v.metrics-1),
		"dream-and-auto.md":              fmt.Sprintf("metrics.db v%d\n", v.metrics),
		"hooks-and-ast-graph.md":         fmt.Sprintf("search.db v%d `route-drift` `client-route-drift`\n", v.search),
		"workflows-and-build-control.md": "`docsRule` `flag-undoc` `budget` `frontmatter` `agentFrontmatterRule` `test-ref` `docs-style` `design-ref` `todo-sync` `scaffold-docs` `eval-overfit` `bug-trail` `specsRule` `spec-structure` `requirementsRule` `tracesRule`\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	violations, err := checkFeaturesCoupling(dir, v, append(slices.Clone(rules), "new-synthetic-rule"))
	if err != nil {
		t.Fatalf("checkFeaturesCoupling: %v", err)
	}
	joined := strings.Join(violations, "\n")
	if !strings.Contains(joined, "metrics-and-reports.md") || !strings.Contains(joined, "new-synthetic-rule") {
		t.Fatalf("expected stale metrics schema and missing new-synthetic-rule violations, got:\n%s", joined)
	}
}

var bareMkdirLockRe = regexp.MustCompile(`(?m)\b(?:while\s+!\s*mkdir|until\s+mkdir)\b`)

// TestNoBareMkdirShellLocks graduates BUG-005 / MEMORY-shell-lock-noclobber-over-mkdir
// from prose into a mechanical static ratchet: tracked *.sh scripts and *_test.go
// fixtures must use POSIX noclobber (set -C > lockfile) or flock, never bare
// mkdir mutex spinlocks (flaky under Linux uutils coreutils 0.10.0).
func TestNoBareMkdirShellLocks(t *testing.T) {
	t.Parallel()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	violations, err := scanBareMkdirLocks(wd)
	if err != nil {
		t.Fatalf("scanBareMkdirLocks: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("bare mkdir shell mutex spinlocks found (BUG-005):\n%s", strings.Join(violations, "\n"))
	}
	t.Run("catches_bare_mkdir_spinlock", func(t *testing.T) {
		dir := t.TempDir()
		evalDir := filepath.Join(dir, ".agents", "eval")
		if err := os.MkdirAll(evalDir, 0o755); err != nil {
			t.Fatal(err)
		}
		bad := "#!/bin/sh\nwhile ! mkdir \"$REC/agy.lock\" 2>/dev/null; do sleep 0.01; done\n"
		if err := os.WriteFile(filepath.Join(evalDir, "fixture.sh"), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := scanBareMkdirLocks(dir)
		if err != nil || len(got) != 1 || !strings.Contains(got[0], ".agents/eval/fixture.sh:2") {
			t.Fatalf("scanBareMkdirLocks = (%q, %v), want 1 hit at .agents/eval/fixture.sh:2", got, err)
		}
	})
}

func scanBareMkdirLocks(root string) ([]string, error) {
	var violations []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || relSlash == ".agents/scratch" || relSlash == ".agents/skills" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		name := d.Name()
		if name == "features_coupling_test.go" || (!strings.HasSuffix(name, ".sh") && !strings.HasSuffix(name, "_test.go")) {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		for i, line := range strings.Split(string(b), "\n") {
			if bareMkdirLockRe.MatchString(line) {
				violations = append(violations, fmt.Sprintf("%s:%d: %s", relSlash, i+1, strings.TrimSpace(line)))
			}
		}
		return nil
	})
	return violations, err
}
