package dream

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// skipped is a root --all leaves out before collecting, and why.
type skipped struct{ root, why string }

// targets is --project's one workspace (git checkout, non-git directory, or
// search.GlobalWorkspace), or for --all every workspace discovered from the
// search index, Antigravity conversations, brain scopes, and HarnessRepo,
// deduplicated per checkout/directory (ADR-524).
func (o Options) targets() ([]search.Project, []skipped, error) {
	if o.Project != "" {
		return o.projectTarget()
	}
	projects, err := o.Projects(o.Home)
	if err != nil {
		return nil, nil, err
	}
	scopesOf := o.Scopes
	if scopesOf == nil {
		scopesOf = brain.Scopes
	}
	scopes, err := scopesOf(o.Home)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range scopes {
		projects = append(projects, search.Project{Root: s, Name: filepath.Base(s)})
	}
	if o.HarnessRepo != "" {
		clean := filepath.Clean(o.HarnessRepo)
		projects = append(projects, search.Project{Root: clean, Name: filepath.Base(clean)})
	}
	out, skips := o.dedupeTargets(projects)
	return out, skips, nil
}

func (o Options) projectTarget() ([]search.Project, []skipped, error) {
	if o.Project == search.GlobalWorkspace {
		return []search.Project{{Root: search.GlobalWorkspace, Name: search.GlobalWorkspace}}, nil, nil
	}
	abs, err := filepath.Abs(o.Project)
	if err != nil {
		return nil, nil, err
	}
	if main, _, err := trail.Roots(abs); err == nil {
		return []search.Project{{Root: main, Name: filepath.Base(main)}}, nil, nil
	} else if !errors.Is(err, trail.ErrNotCheckout) {
		return nil, nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory", abs)
	}
	clean := filepath.Clean(abs)
	return []search.Project{{Root: clean, Name: filepath.Base(clean)}}, nil, nil
}

// dedupeTargets normalizes git subdirectories to their main checkout, deduplicates
// projects by projectKey, and separates gone/invalid entries into skips.
func (o Options) dedupeTargets(projects []search.Project) ([]search.Project, []skipped) {
	// One checkout, however reached (a linked worktree's path, a symlinked
	// parent), is one target: its records would otherwise be sent twice
	// (security review of the dream over records, finding 6).
	seen := map[string]bool{}
	var out []search.Project
	var skips []skipped
	for _, p := range projects {
		p.Root = strings.TrimSpace(p.Root)
		if p.Root == "" || IsRefusedWorkspace(p.Root, o.Home) {
			continue
		}
		if p.Root != search.GlobalWorkspace {
			p.Root = filepath.Clean(p.Root)
		}
		p = normalizeTarget(p)
		if IsRefusedWorkspace(p.Root, o.Home) {
			continue
		}
		k := projectKey(p.Root)
		if IsRefusedWorkspace(k, o.Home) || seen[k] {
			continue
		}
		seen[k] = true
		if p.Name == "" {
			p.Name = filepath.Base(p.Root)
		}
		if why := absent(p); why != "" {
			skips = append(skips, skipped{p.Root, why})
			continue
		}
		out = append(out, p)
	}
	return out, skips
}

func normalizeTarget(p search.Project) search.Project {
	if p.Root == "" || p.Root == search.GlobalWorkspace {
		return p
	}
	if main, _, err := trail.Roots(p.Root); err == nil && !trail.SameDir(p.Root, main) {
		return search.Project{Root: main, Name: filepath.Base(main)}
	}
	return p
}

// projectKey is the workspace key a path names: GlobalWorkspace as-is, the main
// worktree's root when inside a git checkout, else the path with links resolved.
func projectKey(root string) string {
	if root == search.GlobalWorkspace {
		return search.GlobalWorkspace
	}
	if main, _, err := trail.Roots(root); err == nil {
		return main
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		return r
	}
	return filepath.Clean(root)
}
