package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/trail"
)

const bareExplainSentinel = "\x00all"

type modelsCSVFlag struct {
	vals []string
}

func (f *modelsCSVFlag) String() string { return strings.Join(f.vals, ",") }

func (f *modelsCSVFlag) Set(s string) error {
	parts := strings.Split(s, ",")
	if len(parts) == 0 {
		return errors.New("empty value")
	}
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" {
			return fmt.Errorf("empty value in %q", s)
		}
		f.vals = append(f.vals, p)
	}
	return nil
}

// modelsOpts holds parsed flags for `fyr models`.
type modelsOpts struct {
	pick, tier, explain                  string
	callerFamily, callerModel            string
	model, failover, diversity           string
	role, subfamily, effort              string
	clearRole, since                     string
	excludeFamilies                      modelsCSVFlag
	disableFamilies, enableFamilies      modelsCSVFlag
	max, runs, softShed, hardShed, panel int
	bench, refresh, jsonOut              bool
	includeDisabled                      bool
}

type modelsParsedFlags struct {
	policySub string
	set       map[string]bool
}

func modelsOptsOf(c *runtimeCtx) *modelsOpts {
	if o, ok := c.opts.(*modelsOpts); ok {
		return o
	}
	o := &modelsOpts{}
	if c.opts == nil {
		c.opts = o
	}
	return o
}

func modelsVerb() verb {
	return verb{flags: registerModelsFlags, writesState: modelsWritesState, positional: true, run: runModels}
}

func modelsWritesState(c *runtimeCtx) bool {
	if args := c.fs.Args(); len(args) > 0 {
		return len(args) == 2 && args[0] == "policy" && (args[1] == "set" || args[1] == "reset")
	}
	o := modelsOptsOf(c)
	if (o.tier != "" && o.pick == "") || (o.explain != "" && o.pick != "") {
		return false
	}
	if o.panel != 0 && (o.pick == "" || o.panel != models.DefaultJudgePanelSeats) {
		return false
	}
	if o.bench || o.refresh || !models.CatalogExists(c.home) {
		return true
	}
	if o.pick != "" {
		if normRole, _, err := models.NormalizeRoleTier(o.pick, o.tier); err == nil {
			return models.IsCrossFamilyRole(normRole)
		}
	}
	return false
}

func registerModelsFlags(c *runtimeCtx) {
	o := &modelsOpts{}
	c.opts = o
	c.fs.BoolVar(&o.bench, "bench", false, "probe up to --max low-evidence active models into metrics.db")
	c.fs.StringVar(&o.callerFamily, "caller-family", "", "with --pick: caller `FAMILY` (gemini, anthropic or other)")
	c.fs.StringVar(&o.callerModel, "caller-model", "", "with --pick: concrete caller model `ID` for cross-subfamily diversity")
	c.fs.StringVar(&o.clearRole, "clear-role", "", "with policy set: remove saved preference for `ROLE`")
	c.fs.Var(&o.disableFamilies, "disable-family", "with policy set: disable family `FAM` (repeatable or comma-separated)")
	c.fs.StringVar(&o.diversity, "diversity", "", "with policy set: diversity `MODE` (cross_family, cross_subfamily, none)")
	c.fs.StringVar(&o.effort, "effort", "", "with policy set --role: preferred `EFF` (low, medium, high, xhigh, max)")
	c.fs.Var(&o.enableFamilies, "enable-family", "with policy set: re-enable family `FAM` (repeatable or comma-separated)")
	c.fs.Var(&o.excludeFamilies, "exclude-family", "with --pick: exclude family `FAM` (repeatable or comma-separated)")
	c.fs.StringVar(&o.explain, "explain", "", "print profile, score breakdown and stats for model `ID` (or all)")
	c.fs.StringVar(&o.failover, "failover", "", "with policy set: failover `MODE` (strict or warn)")
	c.fs.IntVar(&o.hardShed, "hard-shed", models.DefaultHardShedHeadroomPct, "with policy set: hard shedding headroom `PCT` (0..100)")
	c.fs.BoolVar(&o.includeDisabled, "include-disabled", false, "with policy suggest: include disabled families")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the catalog, --pick, --explain, --bench or policy result as JSON")
	c.fs.IntVar(&o.max, "max", models.DefaultBenchMax, "with --bench: probe at most `N` active models (default 3)")
	c.fs.StringVar(&o.model, "model", "", "with --bench: probe only the active non-interactive model `ID`")
	c.fs.IntVar(&o.panel, "panel", 0, "select a diverse `N`-seat panel (with --pick; only 3 supported)")
	c.fs.StringVar(&o.pick, "pick", "", "pick one model for `ROLE` (builder, planner, judge, security, ...)")
	c.fs.BoolVar(&o.refresh, "refresh", false, "re-query agy models and update .config/fyr/models.json")
	c.fs.StringVar(&o.role, "role", "", "with policy set|suggest: target `ROLE`")
	c.fs.IntVar(&o.runs, "runs", 1, "with --bench: probes per target `N` (1..5, default 1)")
	c.fs.StringVar(&o.since, "since", "", "with policy suggest: window start `DATE` (YYYY-MM-DD)")
	c.fs.IntVar(&o.softShed, "soft-shed", models.DefaultSoftShedHeadroomPct, "with policy set: soft shedding headroom `PCT` (0..100)")
	c.fs.StringVar(&o.subfamily, "subfamily", "", "with policy set --role: preferred subfamily `SUB`")
	c.fs.StringVar(&o.tier, "tier", "", "with --pick: the tier `T`, pro, flash or light")
}

func parseAndValidateModels(c *runtimeCtx) (modelsParsedFlags, error) {
	pf := modelsParsedFlags{set: map[string]bool{}}
	c.fs.Visit(func(f *flag.Flag) { pf.set[f.Name] = true })
	sub, err := models.ParseModelsPolicySubcommand(c.fs.Args())
	if err != nil {
		return pf, usageErr(c.out, "models", err.Error())
	}
	pf.policySub = sub
	o := modelsOptsOf(c)
	chk := models.ModelsCLIFlagCheck{
		PolicySub: sub, SetFlags: pf.set,
		Pick: o.pick, Tier: o.tier, Explain: o.explain,
		CallerFamily: o.callerFamily, CallerModel: o.callerModel,
		ExcludeFamilies: o.excludeFamilies.vals,
		Bench:           o.bench, Max: o.max, Runs: o.runs,
		Failover: o.failover, Diversity: o.diversity,
		Role: o.role, ClearRole: o.clearRole,
		Since: o.since, IncludeDisabled: o.includeDisabled,
	}
	if err := models.ValidateModelsCLIFlags(chk, isGlobalFlag); err != nil {
		return pf, usageErr(c.out, "models", err.Error())
	}
	if err := validateModelsPanelFlag(o, pf.set); err != nil {
		return pf, usageErr(c.out, "models", err.Error())
	}
	return pf, nil
}

func validateModelsPanelFlag(o *modelsOpts, set map[string]bool) error {
	if !set["panel"] {
		return nil
	}
	if o.bench || o.explain != "" {
		return errors.New("fyr models: --panel cannot be combined with --bench or --explain")
	}
	if o.pick == "" {
		return errors.New("fyr models: --panel requires --pick")
	}
	if o.panel != models.DefaultJudgePanelSeats {
		return fmt.Errorf("fyr models: --panel must be %d (only %d-seat panels are supported)",
			models.DefaultJudgePanelSeats, models.DefaultJudgePanelSeats)
	}
	return nil
}

func runModels(c *runtimeCtx) error {
	pf, err := parseAndValidateModels(c)
	if err != nil {
		return err
	}
	if pf.policySub != "" {
		return runModelsPolicy(c, pf)
	}
	pol, _, err := models.LoadPolicy(c.home)
	if err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	agyPath, _ := dream.ResolveBinary("agy", c.home)
	cat, poolsProbed, err := loadOrRefreshCatalog(sig, c, agyPath, &pol)
	if err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	o := modelsOptsOf(c)
	if o.bench {
		return runModelsBench(sig, c, cat, agyPath, &pol)
	}
	if o.explain != "" {
		return runModelsExplain(c, cat, o.explain)
	}
	if o.pick != "" {
		return runModelsPick(sig, c, cat, agyPath, poolsProbed, &pol)
	}
	if o.jsonOut {
		return writeIndentedJSON(c, cat)
	}
	fmt.Fprint(c.out, models.FormatCatalogText(cat))
	return nil
}

func runModelsPolicy(c *runtimeCtx, pf modelsParsedFlags) error {
	o := modelsOptsOf(c)
	switch pf.policySub {
	case "reset":
		return runModelsPolicyReset(c, o.jsonOut)
	case "show":
		pol, exists, err := models.LoadPolicy(c.home)
		if err != nil {
			fmt.Fprintf(stderr, "models: %v\n", err)
			return exitCode(1)
		}
		if o.jsonOut {
			return writeIndentedJSON(c, pol)
		}
		fmt.Fprint(c.out, models.FormatPolicyText(pol, exists, models.PolicyPath(c.home)))
		return nil
	case "suggest":
		return runModelsPolicySuggest(c, o)
	default:
		return runModelsPolicySet(c, o, pf.set)
	}
}

func modelsFail(err error) error {
	fmt.Fprintf(stderr, "models: %v\n", err)
	return exitCode(1)
}

func runModelsPolicySuggest(c *runtimeCtx, o *modelsOpts) error {
	var since time.Time
	if strings.TrimSpace(o.since) != "" {
		var err error
		if since, err = models.ParseSuggestSinceDate(o.since); err != nil {
			return usageErr(c.out, "models", "fyr models policy suggest: "+err.Error())
		}
	}
	pol, _, err := models.LoadPolicy(c.home)
	if err != nil {
		return modelsFail(err)
	}
	cat, hasCat, err := models.LoadCatalog(c.home)
	if err != nil {
		return modelsFail(err)
	}
	now := time.Now().UTC()
	ev, err := metrics.LoadPolicyEvidenceRO(c.home, since, now)
	if err != nil {
		return modelsFail(err)
	}
	rep, err := models.SuggestPolicy(cat, pol, ev, models.SuggestOptions{
		Role: o.role, Since: o.since, IncludeDisabled: o.includeDisabled,
	})
	if err != nil {
		return modelsFail(err)
	}
	rep.HasCatalog, rep.GeneratedAt = hasCat && len(cat.Entries) > 0, now.Format(time.RFC3339)
	if o.jsonOut {
		return writeIndentedJSON(c, rep)
	}
	fmt.Fprint(c.out, models.FormatPolicySuggestText(rep))
	return nil
}

func runModelsPolicyReset(c *runtimeCtx, jsonOut bool) error {
	if err := models.ResetPolicy(c.home); err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	def := models.DefaultPolicy()
	if jsonOut {
		return writeIndentedJSON(c, struct {
			Reset  bool          `json:"reset"`
			Path   string        `json:"path"`
			Policy models.Policy `json:"policy"`
		}{Reset: true, Path: models.PolicyPath(c.home), Policy: def})
	}
	fmt.Fprintf(c.out, "Policy reset to defaults (%s removed)\n", models.PolicyPath(c.home))
	return nil
}

func runModelsPolicySet(c *runtimeCtx, o *modelsOpts, set map[string]bool) error {
	mut := buildModelsPolicyMutation(o, set)
	var mutErr error
	updated, err := models.UpdatePolicy(c.home, func(cur models.Policy) (models.Policy, error) {
		next, merr := models.ApplyPolicyMutations(cur, mut)
		if merr != nil {
			mutErr = merr
		}
		return next, merr
	})
	if mutErr != nil {
		return usageErr(c.out, "models", "fyr models policy set: "+mutErr.Error())
	}
	if err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	if o.jsonOut {
		return writeIndentedJSON(c, updated)
	}
	fmt.Fprint(c.out, models.FormatPolicyText(updated, true, models.PolicyPath(c.home)))
	return nil
}

func buildModelsPolicyMutation(o *modelsOpts, set map[string]bool) models.PolicyMutation {
	mut := models.PolicyMutation{
		DisableFamilies: o.disableFamilies.vals,
		EnableFamilies:  o.enableFamilies.vals,
		FailoverPolicy:  o.failover,
		DiversityMode:   o.diversity,
		Role:            o.role,
		ClearRole:       o.clearRole,
	}
	if set["soft-shed"] {
		v := o.softShed
		mut.SoftHeadroomPct = &v
	}
	if set["hard-shed"] {
		v := o.hardShed
		mut.HardHeadroomPct = &v
	}
	if set["subfamily"] {
		v := o.subfamily
		mut.Subfamily = &v
	}
	if set["effort"] {
		v := o.effort
		mut.Effort = &v
	}
	return mut
}

func loadOrRefreshCatalog(ctx context.Context, c *runtimeCtx, agyPath string, pol *models.Policy) (models.Catalog, bool, error) {
	o := modelsOptsOf(c)
	if o.refresh || !models.CatalogExists(c.home) {
		cat, err := models.RefreshCatalog(ctx, c.home, agyPath, loadMetricsModelEvidence(c.home))
		if err != nil {
			return cat, false, err
		}
		if o.refresh {
			cat = models.EnrichCatalogChangelog(ctx, c.home, agyPath, cat)
		}
		if isCrossFamilyPick(o.pick, o.tier) {
			return cat, false, nil
		}
		cat, probed := models.EnrichCatalogPoolsWithStatus(ctx, c.home, agyPath, cat)
		return cat, probed, nil
	}
	cat, ok, err := models.LoadCatalog(c.home)
	if err != nil {
		return models.Catalog{}, false, err
	}
	if !ok {
		return models.Catalog{}, false, fmt.Errorf("catalog missing at %s", models.CatalogPath(c.home))
	}
	if o.pick != "" {
		return cat, false, nil
	}
	return models.RebuildCatalogWithEvidenceAndPolicy(time.Now().UTC(), cat, models.AggregateWorkEvidence(c.home, loadMetricsModelEvidence(c.home)), pol), false, nil
}

func isCrossFamilyPick(role, tier string) bool {
	if role == "" {
		return false
	}
	normRole, _, err := models.NormalizeRoleTier(role, tier)
	return err == nil && models.IsCrossFamilyRole(normRole)
}

func runModelsBench(ctx context.Context, c *runtimeCtx, cat models.Catalog, agyPath string, pol *models.Policy) error {
	o := modelsOptsOf(c)
	targets, err := models.SelectBenchTargetsWithPolicy(cat, o.model, o.max, pol)
	if err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	if len(targets) > 0 && agyPath == "" && models.UsesDefaultBenchRunner() {
		fmt.Fprintln(stderr, "models: agy not found on PATH for --bench")
		return exitCode(1)
	}
	rep, err := models.RunBenchWithOptions(ctx, c.home, agyPath, targets, func(rec models.BenchTrialRecord) error {
		return metrics.RecordTrial(c.home, metrics.TrialInput{
			Run: rec.Run, Label: "bench=sanity", Kind: "bench", Harness: buildVersion(),
			Status: rec.Status, Cause: rec.Cause, StartedAt: rec.StartedAt,
			Seconds: max(rec.DurationMS/1000, 0), DurationMS: rec.DurationMS,
			Model: rec.Model, PolicyModel: rec.Model,
		})
	}, models.BenchOptions{Runs: o.runs})
	if err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	updated := models.RebuildCatalogWithEvidenceAndPolicy(time.Now().UTC(), cat, models.AggregateWorkEvidence(c.home, loadMetricsModelEvidence(c.home)), pol)
	if err := models.SaveCatalog(c.home, updated); err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	models.FinalizeBenchReport(c.out, &rep, updated, !o.jsonOut)
	if o.jsonOut {
		return writeIndentedJSON(c, rep)
	}
	return nil
}

func runModelsPick(ctx context.Context, c *runtimeCtx, cat models.Catalog, agyPath string, poolsProbed bool, pol *models.Policy) error {
	o := modelsOptsOf(c)
	if o.panel > 0 {
		return runModelsPickPanel(ctx, c, cat, agyPath, poolsProbed, pol)
	}
	normRole, normTier, _ := models.NormalizeRoleTier(o.pick, o.tier)
	pickOpts := models.PickRoleOptions{
		Home:            c.home,
		AgyPath:         agyPath,
		ForceRefresh:    o.refresh && !poolsProbed,
		CallerFamily:    o.callerFamily,
		CallerModel:     o.callerModel,
		ExcludeFamilies: o.excludeFamilies.vals,
		Policy:          pol,
	}
	pick, pools, err := models.PickRoleFromCatalogForHome(ctx, cat, pickOpts, o.pick, o.tier)
	if err != nil {
		fmt.Fprintf(stderr, "models: %v\n", err)
		return exitCode(1)
	}
	ttl := models.AdaptivePoolQuotaTTL(cat.Pools)
	freshCached := !pickOpts.ForceRefresh && models.HasFreshPoolQuotas(cat, time.Now().UTC(), ttl)
	if agyPath == "" && !freshCached && models.IsCrossFamilyRole(normRole) && isAnthropicPick(cat.Entries, pick.Model) {
		fb, fbErr := fallbackPickWithoutAgy(cat, normRole, normTier, pickOpts)
		if fbErr != nil {
			return modelsFail(fbErr)
		}
		pick, pools = fb, nil
	}
	if len(pools) > 0 && c.home != "" && models.CheckHomeDir(c.home) == nil {
		models.PersistCatalogPoolsBestEffort(c.home, pools)
	}
	if o.jsonOut {
		return writeIndentedJSON(c, pick)
	}
	if pick.FallbackReason != "" {
		fmt.Fprintf(stderr, "fyr models: %s\n", pick.FallbackReason)
	}
	fmt.Fprintln(c.out, pick.Model)
	return nil
}

func runModelsPickPanel(ctx context.Context, c *runtimeCtx, cat models.Catalog, agyPath string, poolsProbed bool, pol *models.Policy) error {
	o := modelsOptsOf(c)
	normRole, normTier, err := models.NormalizeRoleTier(o.pick, o.tier)
	if err != nil {
		return modelsFail(err)
	}
	normCaller, err := models.NormalizeCallerFamily(o.callerFamily)
	if err != nil {
		return modelsFail(err)
	}
	livePools := resolveModelsPanelPools(ctx, c.home, agyPath, cat, o.refresh && !poolsProbed)
	req := models.PickRequest{
		CallerFamily:    normCaller,
		CallerModel:     o.callerModel,
		ExcludeFamilies: o.excludeFamilies.vals,
		Policy:          pol,
	}
	res, err := models.PickPanelFromEntriesWithPolicy(cat.Entries, livePools, normRole, normTier, req, o.panel)
	if err != nil {
		return modelsFail(err)
	}
	if o.jsonOut {
		return writeIndentedJSON(c, res)
	}
	fmt.Fprint(c.out, formatPanelPickText(res))
	return nil
}

func resolveModelsPanelPools(ctx context.Context, home, agyPath string, cat models.Catalog, forceRefresh bool) []models.Pool {
	ttl := models.AdaptivePoolQuotaTTL(cat.Pools)
	if !forceRefresh && models.HasFreshPoolQuotas(cat, time.Now().UTC(), ttl) {
		return cat.Pools
	}
	if agyPath == "" {
		return nil
	}
	if enriched, probed := models.EnrichCatalogPoolsWithStatus(ctx, home, agyPath, cat); probed {
		return enriched.Pools
	}
	return nil
}

func formatPanelPickText(res models.PanelPickResult) string {
	var b strings.Builder
	for _, s := range res.Seats {
		fam := s.Pick.Family
		if s.Pick.Subfamily != "" {
			fam += "/" + s.Pick.Subfamily
		}
		fmt.Fprintf(&b, "seat %d: %s (%s) — %s\n", s.Seat, s.Pick.Model, fam, s.Pick.Reason)
	}
	if res.FallbackReason != "" {
		fmt.Fprintf(&b, "fallback: %s\n", res.FallbackReason)
	}
	return b.String()
}

func isAnthropicPick(entries []models.CatalogEntry, modelID string) bool {
	for _, e := range entries {
		if e.ID == modelID {
			return strings.EqualFold(e.Family, "anthropic")
		}
	}
	return strings.HasPrefix(strings.ToLower(modelID), "claude")
}

func fallbackPickWithoutAgy(cat models.Catalog, normRole, normTier string, opts models.PickRoleOptions) (models.RolePick, error) {
	req := models.PickRequest{
		CallerFamily:    opts.CallerFamily,
		CallerModel:     opts.CallerModel,
		ExcludeFamilies: append(slices.Clone(opts.ExcludeFamilies), "anthropic"),
		Policy:          opts.Policy,
	}
	fb, err := models.PickFromEntriesWithPolicy(cat.Entries, nil, cat.Pools, normRole, normTier, req)
	if err != nil {
		return models.RolePick{}, fmt.Errorf("agy not found on PATH; cannot verify Anthropic quota for %s: %w", normRole, err)
	}
	fb.FallbackReason = "agy not found on PATH; cannot verify Anthropic quota — fallback to Gemini"
	return fb, nil
}

func writeIndentedJSON(c *runtimeCtx, v any) error {
	enc := json.NewEncoder(c.out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func runModelsExplain(c *runtimeCtx, cat models.Catalog, target string) error {
	jsonOut := modelsOptsOf(c).jsonOut
	if target == bareExplainSentinel {
		return runModelsExplainAll(c, cat, jsonOut)
	}
	lowTarget := strings.ToLower(strings.TrimSpace(target))
	for _, e := range cat.Entries {
		if strings.EqualFold(e.ID, lowTarget) || strings.ToLower(e.Subfamily) == lowTarget {
			if jsonOut {
				return writeIndentedJSON(c, e)
			}
			fmt.Fprint(c.out, models.FormatCatalogEntryDetail(e))
			return nil
		}
	}
	fmt.Fprintf(stderr, "models: no entry matching %q in %s\n", target, models.CatalogPath(c.home))
	return exitCode(1)
}

func runModelsExplainAll(c *runtimeCtx, cat models.Catalog, jsonOut bool) error {
	if jsonOut {
		entries := cat.Entries
		if entries == nil {
			entries = []models.CatalogEntry{}
		}
		return writeIndentedJSON(c, entries)
	}
	for i, e := range cat.Entries {
		if i > 0 {
			fmt.Fprintln(c.out)
		}
		fmt.Fprint(c.out, models.FormatCatalogEntryDetail(e))
	}
	return nil
}

func refreshModelsBestEffort(parent context.Context, home string) {
	if home == "" || models.CheckHomeDir(home) != nil || trail.Command(home, "rev-parse", "--git-dir").Run() == nil {
		return
	}
	if agyPath, ok := dream.ResolveBinary("agy", home); ok {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		_, _ = models.RefreshCatalog(ctx, home, agyPath, loadMetricsModelEvidence(home))
	}
}

func loadMetricsModelEvidence(home string) map[string]models.ModelEvidence {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	out := map[string]models.ModelEvidence{}
	mergeMetricsEvidenceInto(out, loadPrimaryMetricsEvidence(home))
	if devStore, cleanup, ok := metrics.OpenDevEvalFallbackRO(home); ok {
		defer cleanup()
		if raw, err := devStore.ModelEvidence(time.Time{}, time.Time{}); err == nil {
			mergeMetricsEvidenceInto(out, raw)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func loadPrimaryMetricsEvidence(home string) map[string]metrics.ModelEvidence {
	dbPath := metrics.Path(home)
	if fi, err := os.Lstat(dbPath); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dbPath), "models-metrics-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmp)
	s, err := metrics.Snapshot(dbPath, tmp)
	if err != nil {
		return nil
	}
	defer s.Close()
	raw, err := s.ModelEvidence(time.Time{}, time.Time{})
	if err != nil || len(raw) == 0 {
		return nil
	}
	return raw
}

func mergeMetricsEvidenceInto(out map[string]models.ModelEvidence, raw map[string]metrics.ModelEvidence) {
	for k, v := range raw {
		cur := out[k]
		prevRatings := cur.RatingRuns
		prevWork := cur.WorkRuns
		prevLat := cur.WorkRuns + cur.EvalRuns
		addLat := v.WorkRuns + v.EvalRuns
		cur.WorkMeanSeconds = mergeWeightedMean(cur.WorkMeanSeconds, prevWork, v.WorkMeanSeconds, v.WorkRuns)
		cur.MeanLatencySeconds = mergeWeightedMean(cur.MeanLatencySeconds, prevLat, v.MeanLatencySeconds, addLat)
		cur.WorkPass, cur.WorkRuns = cur.WorkPass+v.WorkPass, cur.WorkRuns+v.WorkRuns
		cur.EvalPass, cur.EvalRuns = cur.EvalPass+v.EvalPass, cur.EvalRuns+v.EvalRuns
		cur.TrialPass, cur.TrialRuns = cur.TrialPass+v.TrialPass, cur.TrialRuns+v.TrialRuns
		cur.JudgePass, cur.JudgeRuns = cur.JudgePass+v.JudgePass, cur.JudgeRuns+v.JudgeRuns
		cur.RatingRuns, cur.RatingScoreSum = cur.RatingRuns+v.RatingRuns, cur.RatingScoreSum+v.RatingScoreSum
		cur.DecayedRuns, cur.DecayedSuccesses = cur.DecayedRuns+v.DecayedRuns, cur.DecayedSuccesses+v.DecayedSuccesses
		mergeMetricsRoleEvidence(&cur.BuilderEvidence, v.BuilderEvidence)
		mergeMetricsRoleEvidence(&cur.JudgeEvidence, v.JudgeEvidence)
		if v.MeanTokenEfficiency > 0 {
			eff := v.MeanTokenEfficiency
			if cur.MeanTokenEfficiency > 0 && prevRatings > 0 && v.RatingRuns > 0 {
				tot := float64(prevRatings + v.RatingRuns)
				eff = (cur.MeanTokenEfficiency*float64(prevRatings) + eff*float64(v.RatingRuns)) / tot
			}
			cur.MeanTokenEfficiency = eff
		}
		out[k] = cur
	}
}

func mergeWeightedMean(curMean float64, curN int, addMean float64, addN int) float64 {
	switch {
	case addMean <= 0:
		return curMean
	case curMean <= 0:
		return addMean
	case curN > 0 && addN > 0:
		return (curMean*float64(curN) + addMean*float64(addN)) / float64(curN+addN)
	default:
		return curMean
	}
}

func mergeMetricsRoleEvidence(dst *models.RoleEvidence, src metrics.RoleEvidence) {
	dst.Runs += src.Runs
	dst.Pass += src.Pass
	dst.DecayedRuns += src.DecayedRuns
	dst.DecayedSuccesses += src.DecayedSuccesses
}
