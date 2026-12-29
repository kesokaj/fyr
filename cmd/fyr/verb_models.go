package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

const bareExplainSentinel = "\x00all"

type modelsTestOverride struct {
	agySet      bool
	agyPath     string
	stderr      io.Writer
	benchRunner func(context.Context, string, string, string, string, time.Duration) (string, error)
}

var modelsTestHomes sync.Map // convHomeKey(home) -> modelsTestOverride

func modelsTestOverrideFor(home string) (ov modelsTestOverride, ok bool) {
	if home == "" {
		return ov, false
	}
	if v, found := modelsTestHomes.Load(convHomeKey(home)); found {
		return v.(modelsTestOverride), true
	}
	return ov, false
}

func resolveModelsAgy(home string) string {
	if ov, ok := modelsTestOverrideFor(home); ok && ov.agySet {
		return ov.agyPath
	}
	p, _ := dream.ResolveBinary("agy", home)
	return p
}

func modelsStderr(home string) io.Writer {
	if ov, ok := modelsTestOverrideFor(home); ok && ov.stderr != nil {
		return ov.stderr
	}
	return cliStderr(home)
}

// modelsOpts holds parsed flags for `fyr models`.
type modelsOpts struct {
	pick, tier, explain                  string
	callerFamily, callerModel            string
	model, failover, diversity, rankFeed string
	role, subfamily, effort              string
	clearRole, since                     string
	excludeFamilies                      models.PolicyCSVFlag
	disableFamilies, enableFamilies      models.PolicyCSVFlag
	disableModels, enableModels          models.PolicyCSVFlag
	allowModels, unallowModels           models.PolicyCSVFlag
	fallbackModels                       models.PolicyCSVFlag
	max, runs, softShed, hardShed, panel int
	bench, refresh, offline, jsonOut     bool
	includeDisabled, clearAllowedModels  bool
	interactive                          bool
}

type modelsParsedFlags struct {
	policySub   string
	checkTarget string
	set         map[string]bool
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
		if normRole, err := models.NormalizeRole(o.pick); err == nil {
			return models.IsCrossFamilyRole(normRole)
		}
		return false
	}
	return modelsInteractiveFeedDue(c.home, o)
}

func registerModelsFlags(c *runtimeCtx) {
	o := &modelsOpts{}
	c.opts = o
	c.fs.Var(&o.allowModels, "allow-model", "with policy set: allow model `PAT` glob (repeatable or CSV)")
	c.fs.BoolVar(&o.bench, "bench", false, "probe up to --max low-evidence active models into metrics.db")
	c.fs.StringVar(&o.callerFamily, "caller-family", "", "with --pick: caller `FAMILY` (gemini, anthropic or other)")
	c.fs.StringVar(&o.callerModel, "caller-model", "", "with --pick: concrete caller model `ID` for cross-subfamily diversity")
	c.fs.BoolVar(&o.clearAllowedModels, "clear-allowed-models", false, "with policy set: clear allowed_models allowlist")
	c.fs.StringVar(&o.clearRole, "clear-role", "", "with policy set: remove saved preference for `ROLE`")
	c.fs.Var(&o.disableFamilies, "disable-family", "with policy set: disable family `FAM` (repeatable or comma-separated)")
	c.fs.Var(&o.disableModels, "disable-model", "with policy set: disable model `PAT` glob (repeatable or CSV)")
	c.fs.StringVar(&o.diversity, "diversity", "", "with policy set: diversity `MODE` (cross_family, cross_subfamily, none)")
	c.fs.StringVar(&o.effort, "effort", "", "with policy set --role: preferred `EFF` (low, medium, high, xhigh, max)")
	c.fs.Var(&o.enableFamilies, "enable-family", "with policy set: re-enable family `FAM` (repeatable or comma-separated)")
	c.fs.Var(&o.enableModels, "enable-model", "with policy set: re-enable model `PAT` glob (repeatable or CSV)")
	c.fs.Var(&o.excludeFamilies, "exclude-family", "with --pick: exclude family `FAM` (repeatable or comma-separated)")
	c.fs.StringVar(&o.explain, "explain", "", "print profile, score breakdown and stats for model `ID` (or all)")
	c.fs.StringVar(&o.failover, "failover", "", "with policy set: failover `MODE` (strict or warn)")
	c.fs.Var(&o.fallbackModels, "fallback-models", "with policy set --role: ordered fallback model `IDS` (CSV)")
	c.fs.IntVar(&o.hardShed, "hard-shed", models.DefaultHardShedHeadroomPct, "with policy set: hard shedding headroom `PCT` (0..100)")
	c.fs.BoolVar(&o.includeDisabled, "include-disabled", false, "with policy suggest: include disabled families")
	c.fs.BoolVar(&o.interactive, "interactive", false, "with policy check: evaluate in interactive mode")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the catalog, --pick, --explain, --bench or policy result as JSON")
	c.fs.IntVar(&o.max, "max", models.DefaultBenchMax, "with --bench: probe at most `N` active models (default 3)")
	c.fs.StringVar(&o.model, "model", "", "with --bench or policy set --role: target model `ID`")
	c.fs.BoolVar(&o.offline, "offline", false, "skip external Rank feed fetches")
	c.fs.IntVar(&o.panel, "panel", 0, "select a diverse `N`-seat panel (with --pick; only 3 supported)")
	c.fs.StringVar(&o.pick, "pick", "", "pick one model for `ROLE` (builder, planner, judge, security, ...)")
	c.fs.StringVar(&o.rankFeed, "rank-feed", "", "with policy set: Rank feed `MODE` (auto or off)")
	c.fs.BoolVar(&o.refresh, "refresh", false, "re-query agy models and update .config/fyr/models.json")
	c.fs.StringVar(&o.role, "role", "", "with policy set|suggest: target `ROLE`")
	c.fs.IntVar(&o.runs, "runs", 1, "with --bench: probes per target `N` (1..5, default 1)")
	c.fs.StringVar(&o.since, "since", "", "with policy suggest: window start `DATE` (YYYY-MM-DD)")
	c.fs.IntVar(&o.softShed, "soft-shed", models.DefaultSoftShedHeadroomPct, "with policy set: soft shedding headroom `PCT` (0..100)")
	c.fs.StringVar(&o.subfamily, "subfamily", "", "with policy set --role: preferred subfamily `SUB`")
	c.fs.StringVar(&o.tier, "tier", "", "with --pick: deprecated no-op `T` (routing is role-only; warns on stderr)")
	c.fs.Var(&o.unallowModels, "unallow-model", "with policy set: remove model `PAT` glob from allowlist (repeatable or CSV)")
}

func parseAndValidateModels(c *runtimeCtx) (modelsParsedFlags, error) {
	pf := modelsParsedFlags{set: map[string]bool{}}
	c.fs.Visit(func(f *flag.Flag) { pf.set[f.Name] = true })
	sub, target, err := models.ParseModelsPolicyArgs(c.fs.Args())
	if err != nil {
		return pf, usageErr(c.out, "models", err.Error())
	}
	pf.policySub, pf.checkTarget = sub, target
	o := modelsOptsOf(c)
	chk := models.ModelsCLIFlagCheck{
		PolicySub: sub, CheckTarget: target, SetFlags: pf.set,
		Pick: o.pick, Tier: o.tier, Explain: o.explain,
		CallerFamily: o.callerFamily, CallerModel: o.callerModel,
		ExcludeFamilies: o.excludeFamilies.Vals,
		Bench:           o.bench, Max: o.max, Runs: o.runs,
		Failover: o.failover, Diversity: o.diversity, RankFeed: o.rankFeed,
		Role: o.role, ClearRole: o.clearRole,
		Since: o.since, IncludeDisabled: o.includeDisabled,
		Interactive: o.interactive, Offline: o.offline,
	}
	if err := models.ValidateModelsCLIFlags(chk, isGlobalFlag); err != nil {
		return pf, usageErr(c.out, "models", err.Error())
	}
	if err := models.ValidatePanelFlag(pf.set["panel"], o.panel, o.pick, o.explain, o.bench); err != nil {
		return pf, usageErr(c.out, "models", err.Error())
	}
	return pf, nil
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
		return modelsFail(c, err)
	}
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	agyPath := resolveModelsAgy(c.home)
	cat, poolsProbed, err := loadOrRefreshCatalog(sig, c, agyPath, &pol)
	if err != nil {
		return modelsFail(c, err)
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
			return modelsFail(c, err)
		}
		if o.jsonOut {
			return writeIndentedJSON(c, pol)
		}
		fmt.Fprint(c.out, models.FormatPolicyText(pol, exists, models.PolicyPath(c.home)))
		return nil
	case "suggest":
		return runModelsPolicySuggest(c, o)
	case "check":
		return runModelsPolicyCheck(c, o, pf.checkTarget)
	default:
		return runModelsPolicySet(c, o, pf.set)
	}
}

func runModelsPolicyCheck(c *runtimeCtx, o *modelsOpts, target string) error {
	mode := models.ModeHeadless
	if o.interactive {
		mode = models.ModeInteractive
	}
	dec, err := models.CheckPolicyForHome(c.home, target, mode)
	if err != nil {
		return modelsFail(c, err)
	}
	if o.jsonOut {
		if err := writeIndentedJSON(c, dec); err != nil {
			return err
		}
	} else {
		line := strings.TrimRight(models.FormatPolicyCheckText(dec, mode), "\r\n")
		fmt.Fprintln(c.out, search.Printable(line))
	}
	if !dec.Allowed {
		return exitCode(1)
	}
	return nil
}

func modelsFail(c *runtimeCtx, err error) error {
	fmt.Fprintf(modelsStderr(c.home), "models: %v\n", err)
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
		return modelsFail(c, err)
	}
	cat, hasCat, err := models.LoadCatalog(c.home)
	if err != nil {
		return modelsFail(c, err)
	}
	now := time.Now().UTC()
	ev, err := metrics.LoadPolicyEvidenceRO(c.home, since, now)
	if err != nil {
		return modelsFail(c, err)
	}
	rep, err := models.SuggestPolicy(cat, pol, ev, models.SuggestOptions{
		Role: o.role, Since: o.since, IncludeDisabled: o.includeDisabled,
	})
	if err != nil {
		return modelsFail(c, err)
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
		return modelsFail(c, err)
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
	mut := models.BuildPolicyMutation(models.PolicySetFlags{
		DisableFamilies: o.disableFamilies.Vals, EnableFamilies: o.enableFamilies.Vals,
		DisableModels: o.disableModels.Vals, EnableModels: o.enableModels.Vals,
		AllowModels: o.allowModels.Vals, UnallowModels: o.unallowModels.Vals,
		FallbackModels: o.fallbackModels.Vals, ClearAllowedModels: o.clearAllowedModels,
		Failover: o.failover, Diversity: o.diversity, RankFeed: o.rankFeed, SoftShed: o.softShed, HardShed: o.hardShed,
		Role: o.role, Model: o.model, Subfamily: o.subfamily, Effort: o.effort, ClearRole: o.clearRole,
	}, set)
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
		return modelsFail(c, err)
	}
	if o.jsonOut {
		return writeIndentedJSON(c, updated)
	}
	fmt.Fprint(c.out, models.FormatPolicyText(updated, true, models.PolicyPath(c.home)))
	return nil
}

func loadOrRefreshCatalog(ctx context.Context, c *runtimeCtx, agyPath string, pol *models.Policy) (models.Catalog, bool, error) {
	o := modelsOptsOf(c)
	if o.refresh || !models.CatalogExists(c.home) {
		return refreshCatalogWithFeed(ctx, c.home, agyPath, o, pol)
	}
	cat, ok, err := models.LoadCatalog(c.home)
	if err != nil {
		return models.Catalog{}, false, err
	}
	if !ok {
		return models.Catalog{}, false, fmt.Errorf("catalog missing at %s", models.CatalogPath(c.home))
	}
	if o.pick != "" {
		rebuilt, err := rebuildWarmPickCatalog(c.home, cat, pol)
		return rebuilt, false, err
	}
	rebuilt, err := rebuildWarmCatalog(ctx, c.home, o, cat, pol)
	return rebuilt, false, err
}

func isCrossFamilyPick(role string) bool {
	if role == "" {
		return false
	}
	normRole, err := models.NormalizeRole(role)
	return err == nil && models.IsCrossFamilyRole(normRole)
}

func runModelsBench(ctx context.Context, c *runtimeCtx, cat models.Catalog, agyPath string, pol *models.Policy) error {
	o := modelsOptsOf(c)
	targets, err := models.SelectBenchTargetsWithPolicy(cat, o.model, o.max, pol)
	if err != nil {
		return modelsFail(c, err)
	}
	ov, _ := modelsTestOverrideFor(c.home)
	if len(targets) > 0 && agyPath == "" && ov.benchRunner == nil && models.UsesDefaultBenchRunner() {
		return modelsFail(c, errors.New("agy not found on PATH for --bench"))
	}
	rep, err := models.RunBenchWithOptions(ctx, c.home, agyPath, targets, func(rec models.BenchTrialRecord) error {
		return metrics.RecordTrial(c.home, metrics.TrialInput{
			Run: rec.Run, Label: "bench=sanity", Kind: "bench", Harness: cliVersion(c.home),
			Status: rec.Status, Cause: rec.Cause, StartedAt: rec.StartedAt,
			Seconds: max(rec.DurationMS/1000, 0), DurationMS: rec.DurationMS,
			Model: rec.Model, PolicyModel: rec.Model,
		})
	}, models.BenchOptions{Runs: o.runs, Runner: ov.benchRunner})
	if err != nil {
		return modelsFail(c, err)
	}
	updated := models.RebuildCatalogWithEvidenceAndPolicy(time.Now().UTC(), cat, models.AggregateWorkEvidence(c.home, loadMetricsModelEvidence(c.home)), pol)
	if err := models.SaveCatalog(c.home, updated); err != nil {
		return modelsFail(c, err)
	}
	models.FinalizeBenchReport(c.out, &rep, updated, !o.jsonOut)
	if o.jsonOut {
		return writeIndentedJSON(c, rep)
	}
	return nil
}

func runModelsPick(ctx context.Context, c *runtimeCtx, cat models.Catalog, agyPath string, poolsProbed bool, pol *models.Policy) error {
	o := modelsOptsOf(c)
	if strings.TrimSpace(o.tier) != "" {
		fmt.Fprintf(modelsStderr(c.home), "fyr models: warning: --tier %q is deprecated and ignored (routing is role-only)\n", o.tier)
	}
	if o.panel > 0 {
		return runModelsPickPanel(ctx, c, cat, agyPath, poolsProbed, pol)
	}
	normRole, _ := models.NormalizeRole(o.pick)
	pickOpts := models.PickRoleOptions{
		Home: c.home, AgyPath: agyPath, ForceRefresh: o.refresh && !poolsProbed,
		CallerFamily: o.callerFamily, CallerModel: o.callerModel,
		ExcludeFamilies: o.excludeFamilies.Vals, Policy: pol,
	}
	pick, pools, err := models.PickRoleFromCatalogForHome(ctx, cat, pickOpts, normRole, "")
	if err != nil {
		return modelsFail(c, err)
	}
	ttl := models.AdaptivePoolQuotaTTL(cat.Pools)
	freshCached := !pickOpts.ForceRefresh && models.HasFreshPoolQuotas(cat, time.Now().UTC(), ttl)
	if agyPath == "" && !freshCached && models.IsCrossFamilyRole(normRole) && models.IsAnthropicPick(cat.Entries, pick.Model) {
		fb, fbErr := models.FallbackPickWithoutAgy(cat, normRole, "", pickOpts)
		if fbErr != nil {
			return modelsFail(c, fbErr)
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
		fmt.Fprintf(modelsStderr(c.home), "fyr models: %s\n", pick.FallbackReason)
	}
	fmt.Fprintln(c.out, pick.Model)
	return nil
}

func runModelsPickPanel(ctx context.Context, c *runtimeCtx, cat models.Catalog, agyPath string, poolsProbed bool, pol *models.Policy) error {
	o := modelsOptsOf(c)
	normRole, err := models.NormalizeRole(o.pick)
	if err != nil {
		return modelsFail(c, err)
	}
	normCaller, err := models.NormalizeCallerFamily(o.callerFamily)
	if err != nil {
		return modelsFail(c, err)
	}
	livePools, probed := models.ResolvePanelPoolsWithStatus(ctx, c.home, agyPath, cat, o.refresh && !poolsProbed)
	req := models.PickRequest{
		CallerFamily:    normCaller,
		CallerModel:     o.callerModel,
		ExcludeFamilies: o.excludeFamilies.Vals,
		Policy:          pol,
	}
	res, err := models.PickPanelFromEntriesWithPolicy(cat.Entries, livePools, normRole, "", req, o.panel)
	if err != nil {
		return modelsFail(c, err)
	}
	if probed && len(livePools) > 0 && c.home != "" && models.CheckHomeDir(c.home) == nil {
		models.PersistCatalogPoolsBestEffort(c.home, livePools)
	}
	if o.jsonOut {
		return writeIndentedJSON(c, res)
	}
	if res.FallbackReason != "" {
		fmt.Fprintf(modelsStderr(c.home), "fyr models: %s\n", res.FallbackReason)
	}
	fmt.Fprint(c.out, models.FormatPanelPickText(res))
	return nil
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
	if e, ok := models.FindCatalogEntry(cat.Entries, target); ok {
		if jsonOut {
			return writeIndentedJSON(c, e)
		}
		fmt.Fprint(c.out, models.FormatCatalogEntryDetail(e))
		return nil
	}
	fmt.Fprintf(modelsStderr(c.home), "models: no entry matching %q in %s\n", target, models.CatalogPath(c.home))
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
	fmt.Fprint(c.out, models.FormatCatalogEntriesDetail(cat.Entries))
	return nil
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
		cur.WorkMeanSeconds = models.MergeWeightedMean(cur.WorkMeanSeconds, prevWork, v.WorkMeanSeconds, v.WorkRuns)
		cur.MeanLatencySeconds = models.MergeWeightedMean(cur.MeanLatencySeconds, prevLat, v.MeanLatencySeconds, addLat)
		cur.WorkPass, cur.WorkRuns = cur.WorkPass+v.WorkPass, cur.WorkRuns+v.WorkRuns
		if v.WorkRuns > 0 {
			cur.WorkFromMetrics = true
		}
		cur.EvalPass, cur.EvalRuns = cur.EvalPass+v.EvalPass, cur.EvalRuns+v.EvalRuns
		cur.TrialPass, cur.TrialRuns = cur.TrialPass+v.TrialPass, cur.TrialRuns+v.TrialRuns
		cur.JudgePass, cur.JudgeRuns = cur.JudgePass+v.JudgePass, cur.JudgeRuns+v.JudgeRuns
		cur.RatingRuns, cur.RatingScoreSum = cur.RatingRuns+v.RatingRuns, cur.RatingScoreSum+v.RatingScoreSum
		cur.DecayedRuns, cur.DecayedSuccesses = cur.DecayedRuns+v.DecayedRuns, cur.DecayedSuccesses+v.DecayedSuccesses
		models.MergeRoleEvidence(&cur.BuilderEvidence, v.BuilderEvidence.Runs, v.BuilderEvidence.Pass, v.BuilderEvidence.DecayedRuns, v.BuilderEvidence.DecayedSuccesses)
		models.MergeRoleEvidence(&cur.JudgeEvidence, v.JudgeEvidence.Runs, v.JudgeEvidence.Pass, v.JudgeEvidence.DecayedRuns, v.JudgeEvidence.DecayedSuccesses)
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
