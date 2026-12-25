package models

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DisabledWindow is a `/usage` window with value "disabled".
	DisabledWindow = -1
	poolLimit      = 64
	poolsLimit     = 16
	quoteLimit     = 120

	windowWeekly   = "Weekly Limit Remaining"
	windowFiveHour = "Five Hour Limit Remaining"

	// AnthropicJudgeFloorFive and AnthropicJudgeFloorWeek are the minimum
	// remaining quota percentages required to dispatch an Anthropic judge/verifier
	// before falling back to the equivalent-tier Gemini model.
	AnthropicJudgeFloorFive = 30
	AnthropicJudgeFloorWeek = 20
)

// Pool is one quota pool's remaining percentages from `agy -p "/usage"`.
type Pool struct {
	Name string `json:"name"`
	Five int    `json:"five"`
	Week int    `json:"week"`
}

var (
	percentRe  = regexp.MustCompile(`^[0-9]{1,3}%$`)
	numTokenRe = regexp.MustCompile(`\d+`)
)

// UsageProbeFunc and ListModelsFunc are package hooks overridden in unit tests.
var (
	UsageProbeFunc = RunUsage
	ListModelsFunc = ListModels
)

func isRecognizedUsageWindow(window string) bool {
	return window == windowWeekly || window == windowFiveHour
}

// ParseUsage reads `/usage`: four tab-separated fields per pool and recognized
// window ("Weekly Limit Remaining", "Five Hour Limit Remaining"). Unknown
// column-2 window/model rows and non-pool header/note lines are ignored, while
// zero valid pools, missing or duplicate recognized windows, >poolsLimit pools,
// or invalid percentages on recognized windows fail closed.
func ParseUsage(text string) ([]Pool, error) {
	var pools []Pool
	index := map[string]int{}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		name, window, value, ok, err := parseUsagePoolLine(line)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		pools, err = recordPoolWindow(pools, index, seen, name, window, value)
		if err != nil {
			return nil, err
		}
	}
	if err := validateParsedPools(pools, seen); err != nil {
		return nil, err
	}
	return pools, nil
}

func parseUsagePoolLine(line string) (name, window string, value int, ok bool, err error) {
	line = strings.TrimRight(line, "\r")
	if strings.TrimSpace(line) == "" {
		return "", "", 0, false, nil
	}
	f := strings.Split(line, "\t")
	if len(f) < 2 || !isRecognizedUsageWindow(f[1]) {
		return "", "", 0, false, nil
	}
	if len(f) != 4 || strings.TrimSpace(f[0]) == "" || len(f[0]) > poolLimit {
		return "", "", 0, false, fmt.Errorf("a line that is not a pool's: %q", shortQuote(line))
	}
	value, err = parseUsageValue(f[2])
	if err != nil {
		return "", "", 0, false, err
	}
	return f[0], f[1], value, true, nil
}

func validateParsedPools(pools []Pool, seen map[string]bool) error {
	if len(pools) == 0 {
		return errors.New("no pool")
	}
	for _, p := range pools {
		if !seen[p.Name+"\t"+windowWeekly] || !seen[p.Name+"\t"+windowFiveHour] {
			return fmt.Errorf("%q lacks a window", shortQuote(p.Name))
		}
	}
	return nil
}

func recordPoolWindow(pools []Pool, index map[string]int, seen map[string]bool, name, window string, value int) ([]Pool, error) {
	if !isRecognizedUsageWindow(window) {
		return pools, nil
	}
	key := name + "\t" + window
	if seen[key] {
		return nil, fmt.Errorf("%q twice", shortQuote(name+" "+window))
	}
	i, ok := index[name]
	if !ok {
		if len(pools) == poolsLimit {
			return nil, errors.New("more pools than any account has")
		}
		i = len(pools)
		index[name] = i
		pools = append(pools, Pool{Name: name})
	}
	seen[key] = true
	switch window {
	case windowWeekly:
		pools[i].Week = value
	case windowFiveHour:
		pools[i].Five = value
	}
	return pools, nil
}

func parseUsageValue(s string) (int, error) {
	if s == "disabled" {
		return DisabledWindow, nil
	}
	if !percentRe.MatchString(s) {
		return 0, fmt.Errorf("a value that is no percentage: %q", shortQuote(s))
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "%"))
	if err != nil || n > 100 {
		return 0, fmt.Errorf("a value that is no percentage: %q", shortQuote(s))
	}
	return n, nil
}

func shortQuote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > quoteLimit {
		return s[:quoteLimit] + "…"
	}
	return s
}

// RunUsage executes `agy -p "/usage"` in probeWorkDir() with process-group cleanup.
func RunUsage(run context.Context, agy string) (string, error) {
	return runUsageForHome(run, "", agy)
}

func runUsageForHome(run context.Context, home, agy string) (string, error) {
	return runAgyProbe(run, home, agy, ModelsTimeout, 5*time.Second, "-p", "/usage")
}

// ResolveRoleOptions configures dynamic role model resolution and optional
// seams. Nil seam functions fall back to package defaults.
type ResolveRoleOptions struct {
	Home          string
	AgyPath       string
	Role          string
	Tier          string
	ExplicitModel string
	CallerFamily  string
	CallerModel   string
	PersistPools  bool
	UsageProbe    func(context.Context, string) (string, error)
	ListModels    func(context.Context, string) ([]string, error)
	Now           func() time.Time
}

func modelsNow(nowFn func() time.Time) time.Time {
	if nowFn != nil {
		return nowFn()
	}
	return usageNowFunc()
}

func probeUsageForHomeWith(ctx context.Context, home, agyPath string, probe func(context.Context, string) (string, error)) (string, error) {
	if probe == nil {
		probe = UsageProbeFunc
	}
	if probe == nil {
		return "", errors.New("usage probe unavailable")
	}
	if reflect.ValueOf(probe).Pointer() == reflect.ValueOf(RunUsage).Pointer() {
		return runUsageForHome(ctx, home, agyPath)
	}
	return probe(ctx, agyPath)
}

func listModelsForHomeWith(ctx context.Context, home, agyPath string, listFn func(context.Context, string) ([]string, error)) ([]string, error) {
	if listFn == nil {
		listFn = ListModelsFunc
	}
	if listFn == nil {
		return nil, errors.New("list models unavailable")
	}
	if reflect.ValueOf(listFn).Pointer() == reflect.ValueOf(ListModels).Pointer() {
		return listModelsForHome(ctx, home, agyPath)
	}
	return listFn(ctx, agyPath)
}

// ResolveRoleModelForHome resolves cross-family models dynamically from listed
// agy models without hardcoding model IDs, reading models.json from home (when
// non-empty) and persisting live /usage pools into <home>/.config/fyr/models.json.
func ResolveRoleModelForHome(ctx context.Context, home, agyPath, role, tier, explicitModel string) (string, string, error) {
	return ResolveRoleModelWithOptions(ctx, ResolveRoleOptions{
		Home: home, AgyPath: agyPath, Role: role, Tier: tier,
		ExplicitModel: explicitModel, PersistPools: true,
	})
}

func resolveExplicitModelForHome(home, raw string) (string, error) {
	pol, err := loadPanelPolicy(home)
	if err != nil {
		return "", err
	}
	var cat *Catalog
	if strings.TrimSpace(home) != "" {
		loaded, ok, catErr := LoadCatalog(home)
		if catErr != nil {
			return "", fmt.Errorf("load catalog: %w", catErr)
		}
		if ok {
			cat = &loaded
		}
	}
	return evaluateExplicitHeadlessModel(cat, pol, raw)
}

func evaluateExplicitHeadlessModel(cat *Catalog, pol Policy, raw string) (string, error) {
	resolved := strings.TrimSpace(raw)
	if cat != nil {
		resolved = ResolveCatalogModelID(*cat, raw)
	}
	if dec := pol.EvaluateModel(resolved, ModeHeadless); !dec.Allowed {
		return "", dec.Err()
	}
	return resolved, nil
}

// ResolveRoleModelWithOptions resolves a role model using opts, injecting
// optional UsageProbe/ListModels/Now seams without mutating package globals.
func ResolveRoleModelWithOptions(ctx context.Context, opts ResolveRoleOptions) (string, string, error) {
	if exp := strings.TrimSpace(opts.ExplicitModel); exp != "" {
		resolved, err := resolveExplicitModelForHome(opts.Home, exp)
		if err != nil {
			return "", "", err
		}
		return resolved, "explicit model " + resolved, nil
	}
	if strings.TrimSpace(opts.AgyPath) == "" {
		return "", "", errors.New("resolve role model: agy path required")
	}
	ids, err := listModelsForHomeWith(ctx, opts.Home, opts.AgyPath, opts.ListModels)
	if err != nil {
		return "", "", fmt.Errorf("agy models: %w", err)
	}
	if len(ids) == 0 {
		return "", "", errors.New("agy models listed no model")
	}
	entries, pools := buildListedCatalogEntriesAndPools(opts.Home, ids)
	pick, livePools, err := PickRoleFromCatalogForHome(ctx, Catalog{Entries: entries, Pools: pools}, PickRoleOptions{
		Home: opts.Home, AgyPath: opts.AgyPath, CallerFamily: opts.CallerFamily, CallerModel: opts.CallerModel,
		UsageProbe: opts.UsageProbe, Now: opts.Now,
	}, opts.Role, opts.Tier)
	if err != nil {
		return "", "", err
	}
	if opts.PersistPools && len(livePools) > 0 && opts.Home != "" {
		persistCatalogPoolsAt(opts.Home, livePools, modelsNow(opts.Now))
	}
	return pick.Model, pick.Reason, nil
}

func probeAnthropicQuotaPools(ctx context.Context, home, agyPath, role, anthropicModel, geminiFallback string, probe func(context.Context, string) (string, error)) (string, string, string, []Pool) {
	uText, err := probeUsageForHomeWith(ctx, home, agyPath, probe)
	if err != nil {
		fb := fmt.Sprintf("role=%s fallback to Gemini (%s): /usage unreadable (%s)", role, geminiFallback, shortQuote(err.Error()))
		return geminiFallback, fb, fb, nil
	}
	pools, err := ParseUsage(uText)
	if err != nil {
		fb := fmt.Sprintf("role=%s fallback to Gemini (%s): /usage parse error (%s)", role, geminiFallback, shortQuote(err.Error()))
		return geminiFallback, fb, fb, nil
	}
	model, reason, fb := evaluateAnthropicPools(pools, role, anthropicModel, geminiFallback, false)
	return model, reason, fb, pools
}

func isAnthropicEntryID(entries []CatalogEntry, modelID string) bool {
	for _, e := range entries {
		if e.ID == modelID {
			return isAnthropicFamily(e.Family) || strings.HasPrefix(strings.ToLower(e.ID), "claude")
		}
	}
	return strings.HasPrefix(strings.ToLower(modelID), "claude")
}

func findAnthropicPool(pools []Pool) (Pool, bool) {
	for _, p := range pools {
		low := strings.ToLower(p.Name)
		if strings.Contains(low, "claude") || strings.Contains(low, "anthropic") {
			return p, true
		}
	}
	return Pool{}, false
}

func formatPoolPct(n int) string {
	if n == DisabledWindow {
		return "disabled"
	}
	return strconv.Itoa(n) + "%"
}
