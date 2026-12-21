package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/guard"
)

// Options are the flags of `fyr search` and `fyr index`.
type Options struct {
	Dir                   string                                                                               // working directory the command runs in
	Home                  string                                                                               // home directory (--home), for the global search index
	Words                 []string                                                                             // search words
	Refs                  string                                                                               // --refs target
	Open                  bool                                                                                 // --open
	Kind                  string                                                                               // --kind filter
	Limit                 int                                                                                  // --limit
	Global                bool                                                                                 // --global
	Rebuild               bool                                                                                 // index --rebuild
	Slice                 string                                                                               // --slice query or symbol
	Hops                  int                                                                                  // --hops (default 2)
	Budget                int                                                                                  // --budget token limit (default 2000, chars/4)
	Session               string                                                                               // --session conversation ID
	Skeleton              string                                                                               // --skeleton file path
	Symbol                string                                                                               // --symbol file path; optional Words filter symbol names
	Path                  string                                                                               // --path source symbol
	To                    string                                                                               // --to target symbol for --path
	Affected              string                                                                               // --affected file path or symbol
	Impact                string                                                                               // --impact target file path or symbol
	ImpactDiff            string                                                                               // --impact-diff base git ref ("HEAD" or <base> for <base>..HEAD)
	JSON                  bool                                                                                 // emit raw JSON for modes supporting native JSON output
	Map                   bool                                                                                 // --map repo summary
	IncludeDocs           bool                                                                                 // --include-docs opt-in for AST maps, slices and graphs
	Contracts             string                                                                               // --contracts target path, dir or symbol
	Vet                   string                                                                               // --vet prompt
	Hook                  string                                                                               // --hook event: session-start, pre-invocation, pre-tool-use or stop
	HookIn                io.Reader                                                                            // optional stdin reader for --hook
	ActiveFiles           map[string]bool                                                                      // optional in-memory active file set
	BrainRefs             func(target string) []LinkedRecord                                                   // optional callback to internal/brain.Refs
	BrainRefsForDir       func(dir, target string) []LinkedRecord                                              // dir-bound BrainRefs for --hook workspacePaths[0]
	BrainReprime          func(dir, home string) string                                                        // optional callback for compaction re-prime
	BrainTurnContext      func(dir, home, prompt string, files []string) TurnBrainContext                      // optional callback for --vet and --hook
	BrainTurnContextCtx   func(ctx context.Context, dir, home, prompt string, files []string) TurnBrainContext // optional context-aware callback for --hook
	BrainSpecBodies       func(dir, home string, paths []string) []SpecContractSource                          // optional callback returning current SPEC-* and accepted ADR-* sources
	SkillCatalog          func(home string) []SkillMeta                                                        // optional callback for --vet and --hook
	SessionStartRetention func(ctx context.Context, home string, now time.Time) string                         // optional callback for session-start retention
	SessionStartGC        func(ctx context.Context, home, root string, now time.Time) string                   // optional callback for session-start auto-GC
	SessionStartIndex     func(ctx context.Context, home, root string, now time.Time)                          // optional callback for session-start detached index refresh
	StopIndex             func(ctx context.Context, home, root string, now time.Time)                          // optional callback for write-bearing stop detached index refresh
	hookDeadline          time.Duration
	hookDispatch          func(context.Context, Options, string, string, HookInput, io.Writer) error
	nowFunc               func() time.Time
}

const (
	defaultLimit = 10
	maxLimit     = 50
	perFileCap   = 2
	snippetMax   = 200
)

var (
	errNotCheckout = guard.ErrNotCheckout
	errNotIgnored  = errors.New(`search: .agents/scratch/search.db is not gitignored; add ".agents/scratch/*" to .gitignore (/fyr-init-project does)`)
	idPattern      = regexp.MustCompile(`^(BUG|ADR)-\d{3}[a-z]?$`)
)

// usageError is a refusal of the verb's arguments: the CLI prints it on the
// caller's writer and exits 2, like every other usage error (BUG-168).
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// IsUsage reports whether err is a usage error from Search or Index.
func IsUsage(err error) bool {
	var u usageError
	return errors.As(err, &u)
}

func validate(o *Options, verb string) error {
	if o.Limit == 0 {
		o.Limit = defaultLimit
	}
	if o.Limit < 1 || o.Limit > maxLimit {
		return usageError{fmt.Sprintf("search: --limit must be between 1 and %d; see fyr help search", maxLimit)}
	}
	if o.Kind != "" {
		ok := false
		for _, k := range kinds {
			ok = ok || k == o.Kind
		}
		if !ok {
			return usageError{fmt.Sprintf("search: --kind must be one of: %s; see fyr help search", strings.Join(kinds, " "))}
		}
	}
	// index takes no words and none of search's modes, and search no
	// --rebuild: the verb table refuses them before they reach here.
	if verb == "index" {
		return nil
	}
	return validateSearchModes(o)
}

func validateSearchModes(o *Options) error {
	normalizeSearchModeWords(o)
	switch modes := countSearchModes(o); {
	case modes > 1:
		return usageError{"search: words, --refs, --open, --slice, --contracts, --skeleton, --symbol, --path, --affected, --impact, --impact-diff, --map, --vet and --hook exclude each other; see fyr help search"}
	case modes == 0:
		return usageError{"search: give words, --refs <BUG-NNN|ADR-NNN|path>, --open, --slice, --contracts, --skeleton, --symbol, --path, --affected, --impact, --impact-diff, --map, --vet or --hook; see fyr help search"}
	}
	if o.ImpactDiff != "" {
		trimmed := strings.TrimSpace(o.ImpactDiff)
		if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.ContainsRune(o.ImpactDiff, 0) {
			return usageError{"search: --impact-diff ref must be non-empty, must not start with '-', and must not contain NUL; see fyr help ast"}
		}
	}
	if o.Global && (o.Impact != "" || o.ImpactDiff != "") {
		return usageError{"search: --impact and --impact-diff do not take --global; see fyr help ast"}
	}
	if o.Hook != "" && normalizeHookEvent(o.Hook) == "" {
		return usageError{"search: --hook must be one of: session-start pre-invocation pre-tool-use post-tool-use stop; see fyr help search"}
	}
	if o.Path != "" && o.To == "" {
		return usageError{"search: --path requires --to <symbol> or a target symbol argument; see fyr help search"}
	}
	return validateSearchBounds(o)
}

func normalizeSearchModeWords(o *Options) {
	if o.Path != "" && o.To == "" && len(o.Words) == 1 {
		o.To = o.Words[0]
		o.Words = nil
	}
	if o.Slice != "" && len(o.Words) > 0 {
		o.Slice = strings.TrimSpace(o.Slice + " " + strings.Join(o.Words, " "))
		o.Words = nil
	}
	if o.Vet != "" && len(o.Words) > 0 {
		o.Vet = strings.TrimSpace(o.Vet + " " + strings.Join(o.Words, " "))
		o.Words = nil
	}
}

func countSearchModes(o *Options) int {
	modes := 0
	hasWords := len(o.Words) > 0 && o.Symbol == ""
	for _, set := range []bool{hasWords, o.Refs != "", o.Open, o.Slice != "", o.Skeleton != "", o.Symbol != "", o.Path != "", o.Affected != "", o.Impact != "", o.ImpactDiff != "", o.Map, o.Vet != "", o.Hook != "", o.Contracts != ""} {
		if set {
			modes++
		}
	}
	return modes
}

func validateSearchBounds(o *Options) error {
	if o.Hops == 0 {
		if o.Impact != "" || o.ImpactDiff != "" {
			o.Hops = 4
		} else {
			o.Hops = defaultSliceHops
		}
	}
	if o.Hops < 0 || o.Hops > 6 {
		return usageError{"search: --hops must be between 0 and 6; see fyr help search"}
	}
	if o.Budget == 0 {
		o.Budget = defaultBudgetForMode(o)
	}
	if o.Budget < 50 {
		return usageError{"search: --budget must be at least 50 tokens; see fyr help search"}
	}
	return nil
}

func defaultBudgetForMode(o *Options) int {
	if o.Contracts != "" {
		return defaultContractsBudget
	}
	return defaultSliceBudget
}

// Index reconciles the index (or rebuilds it) and prints its counts.
func Index(o Options, out io.Writer) error {
	if err := validate(&o, "index"); err != nil {
		return err
	}
	sc, err := prepare(o, out)
	if err != nil {
		return err
	}
	defer sc.close()
	counts := map[string]int{}
	for _, t := range []string{"chunks", "refs"} {
		var n int
		q := `SELECT count(*) FROM ` + t + ` WHERE oid IN (SELECT oid FROM files WHERE project IN ` + sc.in() + `)`
		if err := sc.st.db.QueryRow(q, sc.keys()...).Scan(&n); err != nil {
			return err
		}
		counts[t] = n
	}
	fmt.Fprintf(out, "files    %d\nchunks   %d\nrefs     %d\nchanged  %d\nbytes    %d\nms       %d\n",
		sc.files, counts["chunks"], counts["refs"], sc.changed, sc.st.size(), sc.elapsed.Milliseconds())
	return nil
}

// Search answers one query: ranked words or --refs. --open is the brain
// store's alone (recordHits): a file holds no record, so it prints nothing
// here, after the same refusals as the other modes.
func Search(o Options, out io.Writer) error {
	if err := validate(&o, "search"); err != nil {
		return err
	}
	if o.Hook != "" {
		return RunHook(o, o.HookIn, out)
	}
	if o.Vet != "" && !o.Global {
		sc, err := prepareHookScope(o.Dir)
		if err != nil {
			return (&scope{}).runVet(o, out)
		}
		defer sc.close()
		return sc.runVet(o, out)
	}
	sc, err := prepare(o, out)
	if err != nil {
		return err
	}
	defer sc.close()
	switch {
	case o.Slice != "":
		return sc.buildContextSlice(o, out)
	case o.Contracts != "":
		return sc.buildContractsProjection(o, out)
	case o.Skeleton != "":
		return sc.buildFileSkeleton(o.Skeleton, out)
	case o.Symbol != "":
		return sc.buildSymbolBody(o, out)
	case o.Path != "":
		return sc.findSymbolPath(o, out)
	case o.Affected != "":
		return sc.findAffected(o, out)
	case o.Impact != "", o.ImpactDiff != "":
		return sc.findImpact(o, out)
	case o.Map:
		return sc.repoMapSummary(o, out)
	case o.Vet != "":
		return sc.runVet(o, out)
	case o.Refs != "":
		return sc.refs(o, out)
	case o.Open:
		return nil
	}
	return sc.words(o, out)
}
