package conversations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

// Default continuation limits and policies for continuation.json.
const (
	DefaultContinuationMaxHops     = 6
	MinContinuationMaxHops         = 1
	MaxContinuationMaxHops         = 20
	DefaultContinuationModelPolicy = "inherit"
	DefaultContinuationRole        = "planner"

	contConfigLimit = 64 << 10
)

// ContinuationProjectConfig holds only knobs that genuinely vary per repository (D8).
type ContinuationProjectConfig struct {
	Enabled         *bool `json:"enabled,omitempty"`
	MaxHops         *int  `json:"max_hops,omitempty"`
	OnPreCompact    *bool `json:"on_pre_compact,omitempty"`
	OnPhaseBoundary *bool `json:"on_phase_boundary,omitempty"`
	ArchiveParent   *bool `json:"archive_parent,omitempty"`
}

// ContinuationConfig is continuation.json: global settings, kill switch, and project overrides.
type ContinuationConfig struct {
	Enabled         bool                                 `json:"enabled"`
	KillSwitch      bool                                 `json:"kill_switch"`
	MaxHops         int                                  `json:"max_hops"`
	OnPreCompact    bool                                 `json:"on_pre_compact"`
	OnPhaseBoundary bool                                 `json:"on_phase_boundary"`
	ArchiveParent   bool                                 `json:"archive_parent"`
	ModelPolicy     string                               `json:"model_policy"` // "inherit" | "pick" | "explicit"
	DefaultModel    string                               `json:"default_model,omitempty"`
	DefaultRole     string                               `json:"default_role,omitempty"`
	Projects        map[string]ContinuationProjectConfig `json:"projects,omitempty"`
}

// EffectiveContinuationPolicy is the resolved continuation policy for a project root.
type EffectiveContinuationPolicy struct {
	Enabled         bool   `json:"enabled"`
	Source          string `json:"source"` // "kill_switch" | "sentinel" | "project" | "global" | "default"
	MaxHops         int    `json:"max_hops"`
	OnPreCompact    bool   `json:"on_pre_compact"`
	OnPhaseBoundary bool   `json:"on_phase_boundary"`
	ArchiveParent   bool   `json:"archive_parent"`
	ModelPolicy     string `json:"model_policy"`
	DefaultModel    string `json:"default_model,omitempty"`
	DefaultRole     string `json:"default_role"`
}

// ContinuationOnOptions holds flag overrides for ContinuationOn.
type ContinuationOnOptions struct {
	Global          bool
	ProjectRoot     string
	MaxHops         *int
	OnPreCompact    *bool
	OnPhaseBoundary *bool
	ArchiveParent   *bool
	ModelPolicy     string
	DefaultModel    string
	DefaultRole     string
	DryRun          bool
}

// ContinuationOffOptions holds scope options for ContinuationOff.
type ContinuationOffOptions struct {
	Global      bool
	Project     bool
	ProjectRoot string
	DryRun      bool
}

// ContinuationStatusReport is the structured payload for `fyr continue status`.
type ContinuationStatusReport struct {
	ConfigPath      string                      `json:"config_path"`
	ConfigFound     bool                        `json:"config_found"`
	ConfigErr       string                      `json:"config_err,omitempty"`
	GlobalSentinel  bool                        `json:"global_sentinel"`
	ProjectSentinel bool                        `json:"project_sentinel"`
	ProjectRoot     string                      `json:"project_root,omitempty"`
	Config          ContinuationConfig          `json:"config"`
	Effective       EffectiveContinuationPolicy `json:"effective"`
}

// DefaultContinuationConfig returns the default disabled continuation config.
func DefaultContinuationConfig() ContinuationConfig {
	return ContinuationConfig{
		MaxHops: DefaultContinuationMaxHops, OnPreCompact: true, OnPhaseBoundary: true,
		ModelPolicy: DefaultContinuationModelPolicy, DefaultRole: DefaultContinuationRole,
	}
}

// ContinuationConfigPath returns <home>/.config/fyr/continuation.json.
func ContinuationConfigPath(home string) string {
	return filepath.Join(home, harness.StateDir, "continuation.json")
}

// ContinuationGlobalSentinelPath returns <home>/.config/fyr/no-auto-handoff.
func ContinuationGlobalSentinelPath(home string) string {
	return filepath.Join(home, harness.StateDir, "no-auto-handoff")
}

// ContinuationProjectSentinelPath returns <projectRoot>/.agents/scratch/no-auto-handoff.
func ContinuationProjectSentinelPath(projectRoot string) string {
	return filepath.Join(projectRoot, ".agents", "scratch", "no-auto-handoff")
}

// CanonicalProjectRoot resolves projectRoot to a clean canonical absolute path.
func CanonicalProjectRoot(projectRoot string) string {
	p := strings.TrimSpace(projectRoot)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if res, err := filepath.EvalSymlinks(p); err == nil {
		p = res
	}
	return filepath.Clean(p)
}

// ValidContinuationMaxHops validates max_hops is within 1..20.
func ValidContinuationMaxHops(n int) error {
	if n < MinContinuationMaxHops || n > MaxContinuationMaxHops {
		return fmt.Errorf("max_hops %d: want %d to %d", n, MinContinuationMaxHops, MaxContinuationMaxHops)
	}
	return nil
}

// ValidContinuationModelPolicy validates model_policy is inherit, pick, or explicit.
func ValidContinuationModelPolicy(policy string) error {
	switch policy {
	case "inherit", "pick", "explicit":
		return nil
	default:
		return fmt.Errorf("model_policy %q: want inherit, pick, or explicit", policy)
	}
}

func (c ContinuationConfig) validate() error {
	if err := ValidContinuationMaxHops(c.MaxHops); err != nil {
		return err
	}
	if err := ValidContinuationModelPolicy(c.ModelPolicy); err != nil {
		return err
	}
	if retHasControlChar(c.DefaultModel) || retHasControlChar(c.DefaultRole) {
		return errors.New("default_model and default_role must not contain control characters")
	}
	if models.IsTierAlias(c.DefaultModel) {
		return fmt.Errorf("default_model: bare tier alias %q is forbidden; use a concrete model ID", strings.TrimSpace(c.DefaultModel))
	}
	for k, p := range c.Projects {
		if strings.TrimSpace(k) == "" || retHasControlChar(k) {
			return fmt.Errorf("invalid project key %q", retOneLine(k))
		}
		if p.MaxHops != nil {
			if err := ValidContinuationMaxHops(*p.MaxHops); err != nil {
				return fmt.Errorf("project %q: %w", k, err)
			}
		}
	}
	return nil
}

// LoadContinuationConfig reads continuation.json strictly, refusing symlinks,
// > 64 KiB files, duplicate/unknown keys, nulls, trailing tokens, and invalid values.
// Missing file returns (ContinuationConfig{}, false, nil).
func LoadContinuationConfig(home string) (ContinuationConfig, bool, error) {
	data, err := retReadBounded(ContinuationConfigPath(home), contConfigLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return ContinuationConfig{}, false, nil
	}
	if err != nil {
		return ContinuationConfig{}, false, err
	}
	cfg, err := contDecodeConfig(data)
	if err != nil {
		return ContinuationConfig{}, false, err
	}
	if err := cfg.validate(); err != nil {
		return ContinuationConfig{}, false, err
	}
	return cfg, true, nil
}

func contWalkJSONObject(dec *json.Decoder, handle func(key string) error) error {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("not a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		if seen[key] {
			return fmt.Errorf("key %q twice", key)
		}
		seen[key] = true
		if err := handle(key); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

func contDecodeVal[T any](dec *json.Decoder, dst *T, key, kind string) error {
	var v *T
	if err := dec.Decode(&v); err != nil || v == nil {
		return fmt.Errorf("key %q must be a %s", key, kind)
	}
	*dst = *v
	return nil
}

func contDecodeConfig(data []byte) (ContinuationConfig, error) {
	cfg := DefaultContinuationConfig()
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := contWalkJSONObject(dec, func(key string) error {
		return contDecodeConfigKey(dec, &cfg, key)
	}); err != nil {
		return ContinuationConfig{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ContinuationConfig{}, errors.New("more after the JSON value")
	}
	return cfg, nil
}

func contDecodeConfigKey(dec *json.Decoder, cfg *ContinuationConfig, key string) error {
	bools := map[string]*bool{
		"enabled": &cfg.Enabled, "kill_switch": &cfg.KillSwitch,
		"on_pre_compact": &cfg.OnPreCompact, "on_phase_boundary": &cfg.OnPhaseBoundary,
		"archive_parent": &cfg.ArchiveParent,
	}
	if dst, ok := bools[key]; ok {
		return contDecodeVal(dec, dst, key, "bool")
	}
	strs := map[string]*string{
		"model_policy": &cfg.ModelPolicy, "default_model": &cfg.DefaultModel, "default_role": &cfg.DefaultRole,
	}
	if dst, ok := strs[key]; ok {
		return contDecodeVal(dec, dst, key, "string")
	}
	switch key {
	case "max_hops":
		return contDecodeVal(dec, &cfg.MaxHops, key, "integer")
	case "projects":
		var err error
		cfg.Projects, err = contDecodeProjects(dec)
		return err
	default:
		return fmt.Errorf("unknown key %q", key)
	}
}

func contDecodeProjects(dec *json.Decoder) (map[string]ContinuationProjectConfig, error) {
	out := map[string]ContinuationProjectConfig{}
	if err := contWalkJSONObject(dec, func(projKey string) error {
		var pc ContinuationProjectConfig
		if err := contWalkJSONObject(dec, func(key string) error {
			return contDecodeProjectKey(dec, &pc, key)
		}); err != nil {
			return fmt.Errorf("project %q: %w", projKey, err)
		}
		out[projKey] = pc
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func contDecodeProjectKey(dec *json.Decoder, pc *ContinuationProjectConfig, key string) error {
	bools := map[string]**bool{
		"enabled": &pc.Enabled, "on_pre_compact": &pc.OnPreCompact,
		"on_phase_boundary": &pc.OnPhaseBoundary, "archive_parent": &pc.ArchiveParent,
	}
	if dst, ok := bools[key]; ok {
		return retDecodeBool(dec, dst, key)
	}
	if key == "max_hops" {
		return retDecodeInt(dec, &pc.MaxHops, key)
	}
	return fmt.Errorf("unknown key %q", key)
}

// SaveContinuationConfig validates and writes continuation.json atomically at mode 0600.
func SaveContinuationConfig(home string, cfg ContinuationConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(ContinuationConfigPath(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := retCheckDir(dir); err != nil {
		return err
	}
	return retWriteAtomic(ContinuationConfigPath(home), append(data, '\n'))
}

func contHasSentinel(home, projectRoot string) (global, project bool) {
	if home != "" {
		_, err := os.Lstat(ContinuationGlobalSentinelPath(home))
		global = err == nil || !errors.Is(err, fs.ErrNotExist)
	}
	if strings.TrimSpace(projectRoot) != "" {
		_, err := os.Lstat(ContinuationProjectSentinelPath(projectRoot))
		project = err == nil || !errors.Is(err, fs.ErrNotExist)
	}
	return global, project
}

func contLookupProject(projects map[string]ContinuationProjectConfig, projectRoot string) (ContinuationProjectConfig, bool) {
	if len(projects) == 0 || strings.TrimSpace(projectRoot) == "" {
		return ContinuationProjectConfig{}, false
	}
	canon := CanonicalProjectRoot(projectRoot)
	if pc, ok := projects[canon]; ok {
		return pc, true
	}
	pc, ok := projects[filepath.Clean(projectRoot)]
	return pc, ok
}

// ResolveContinuationPolicy resolves the effective continuation policy using strict
// precedence: sentinel > kill_switch > project > global > default.
func ResolveContinuationPolicy(home, projectRoot string, cfg ContinuationConfig, cfgFound bool) EffectiveContinuationPolicy {
	base := DefaultContinuationConfig()
	if cfgFound {
		base = cfg
	}
	pol := contBasePolicy(base)
	proj, projFound := contLookupProject(base.Projects, projectRoot)
	if projFound {
		contSetVal(proj.MaxHops, &pol.MaxHops)
		contSetVal(proj.OnPreCompact, &pol.OnPreCompact)
		contSetVal(proj.OnPhaseBoundary, &pol.OnPhaseBoundary)
		contSetVal(proj.ArchiveParent, &pol.ArchiveParent)
	}
	gSent, pSent := contHasSentinel(home, projectRoot)
	switch {
	case gSent || pSent:
		pol.Enabled, pol.Source = false, "sentinel"
	case base.KillSwitch:
		pol.Enabled, pol.Source = false, "kill_switch"
	case cfgFound && projFound && proj.Enabled != nil:
		pol.Enabled, pol.Source = *proj.Enabled, "project"
	case cfgFound:
		pol.Enabled, pol.Source = base.Enabled, "global"
	default:
		pol.Enabled, pol.Source = false, "default"
	}
	return pol
}

func contBasePolicy(base ContinuationConfig) EffectiveContinuationPolicy {
	pol := EffectiveContinuationPolicy{
		MaxHops: base.MaxHops, OnPreCompact: base.OnPreCompact, OnPhaseBoundary: base.OnPhaseBoundary,
		ArchiveParent: base.ArchiveParent, ModelPolicy: base.ModelPolicy, DefaultModel: base.DefaultModel,
		DefaultRole: base.DefaultRole,
	}
	if pol.MaxHops == 0 {
		pol.MaxHops = DefaultContinuationMaxHops
	}
	if pol.ModelPolicy == "" {
		pol.ModelPolicy = DefaultContinuationModelPolicy
	}
	if pol.DefaultRole == "" {
		pol.DefaultRole = DefaultContinuationRole
	}
	return pol
}

// ContinuationEnabledForProject is a < 1 ms fail-open read helper for hooks.
// Corrupt or symlinked config files fail open as disabled.
func ContinuationEnabledForProject(home, projectRoot string) (EffectiveContinuationPolicy, bool) {
	if gSent, pSent := contHasSentinel(home, projectRoot); gSent || pSent {
		return ResolveContinuationPolicy(home, projectRoot, DefaultContinuationConfig(), false), false
	}
	cfg, found, err := LoadContinuationConfig(home)
	if err != nil {
		return ResolveContinuationPolicy(home, projectRoot, DefaultContinuationConfig(), false), false
	}
	pol := ResolveContinuationPolicy(home, projectRoot, cfg, found)
	return pol, pol.Enabled
}

// ContinuationOn enables continuation globally or for one project, clearing kill_switch.
func ContinuationOn(home string, o ContinuationOnOptions) (ContinuationConfig, string, error) {
	if !o.Global && (o.ModelPolicy != "" || o.DefaultModel != "" || o.DefaultRole != "") {
		return ContinuationConfig{}, "", errors.New("model_policy, default_model, and default_role require --global")
	}
	cfg := contLoadOrDefault(home)
	cfg.KillSwitch = false
	scopeDesc, err := contApplyOnScope(&cfg, o)
	if err != nil {
		return ContinuationConfig{}, "", err
	}
	return contSaveOrDryRun(home, cfg, "on", scopeDesc, o.DryRun)
}

func contApplyOnScope(cfg *ContinuationConfig, o ContinuationOnOptions) (string, error) {
	if o.Global {
		cfg.Enabled = true
		contSetVal(o.MaxHops, &cfg.MaxHops)
		contSetVal(o.OnPreCompact, &cfg.OnPreCompact)
		contSetVal(o.OnPhaseBoundary, &cfg.OnPhaseBoundary)
		contSetVal(o.ArchiveParent, &cfg.ArchiveParent)
		contSetStr(o.ModelPolicy, &cfg.ModelPolicy)
		contSetStr(o.DefaultModel, &cfg.DefaultModel)
		contSetStr(o.DefaultRole, &cfg.DefaultRole)
		return "global", nil
	}
	canon := CanonicalProjectRoot(o.ProjectRoot)
	if canon == "" {
		return "", errors.New("project root is required for project-scoped continuation on")
	}
	p, enabled := contProjectEntry(cfg, canon), true
	p.Enabled = &enabled
	contCopyPtr(o.MaxHops, &p.MaxHops)
	contCopyPtr(o.OnPreCompact, &p.OnPreCompact)
	contCopyPtr(o.OnPhaseBoundary, &p.OnPhaseBoundary)
	contCopyPtr(o.ArchiveParent, &p.ArchiveParent)
	cfg.Projects[canon] = p
	return "project " + canon, nil
}

// ContinuationOff disables continuation globally (kill switch by default) or for one project.
func ContinuationOff(home string, o ContinuationOffOptions) (ContinuationConfig, string, error) {
	cfg := contLoadOrDefault(home)
	scopeDesc := "global kill switch"
	if o.Project && !o.Global {
		canon := CanonicalProjectRoot(o.ProjectRoot)
		if canon == "" {
			return ContinuationConfig{}, "", errors.New("project root is required for project-scoped continuation off")
		}
		p, disabled := contProjectEntry(&cfg, canon), false
		p.Enabled, scopeDesc = &disabled, "project "+canon
		cfg.Projects[canon] = p
	} else {
		cfg.Enabled, cfg.KillSwitch = false, true
		for k, p := range cfg.Projects {
			if p.Enabled != nil && *p.Enabled {
				p.Enabled = nil
				cfg.Projects[k] = p
			}
		}
	}
	return contSaveOrDryRun(home, cfg, "off", scopeDesc, o.DryRun)
}

func contProjectEntry(cfg *ContinuationConfig, canon string) ContinuationProjectConfig {
	if cfg.Projects == nil {
		cfg.Projects = map[string]ContinuationProjectConfig{}
	}
	return cfg.Projects[canon]
}

func contLoadOrDefault(home string) ContinuationConfig {
	if prev, found, err := LoadContinuationConfig(home); err == nil && found {
		return prev
	}
	return DefaultContinuationConfig()
}

func contSaveOrDryRun(home string, cfg ContinuationConfig, action, scope string, dryRun bool) (ContinuationConfig, string, error) {
	if err := cfg.validate(); err != nil {
		return ContinuationConfig{}, "", err
	}
	if dryRun {
		return cfg, fmt.Sprintf("[dry-run] would turn continuation %s (%s)", action, scope), nil
	}
	if err := SaveContinuationConfig(home, cfg); err != nil {
		return ContinuationConfig{}, "", err
	}
	return cfg, fmt.Sprintf("continuation %s (%s)", action, scope), nil
}

func contSetStr(src string, dst *string) {
	if src != "" {
		*dst = src
	}
}
func contSetVal[T any](src *T, dst *T) {
	if src != nil {
		*dst = *src
	}
}
func contCopyPtr[T any](src *T, dst **T) {
	if src != nil {
		v := *src
		*dst = &v
	}
}

// ContinuationStatus inspects continuation.json and sentinels and formats a human report.
func ContinuationStatus(home, projectRoot string) (ContinuationStatusReport, string, error) {
	gSent, pSent := contHasSentinel(home, projectRoot)
	rep := ContinuationStatusReport{
		ConfigPath: ContinuationConfigPath(home), GlobalSentinel: gSent,
		ProjectSentinel: pSent, ProjectRoot: CanonicalProjectRoot(projectRoot),
	}
	cfg, found, err := LoadContinuationConfig(home)
	if err != nil {
		rep.ConfigErr = retOneLine(err.Error())
		rep.Effective = ResolveContinuationPolicy(home, projectRoot, DefaultContinuationConfig(), false)
		return rep, "continue: config: " + rep.ConfigErr + "; run fyr continue off or on", err
	}
	if !found {
		cfg = DefaultContinuationConfig()
	}
	rep.ConfigFound, rep.Config = found, cfg
	rep.Effective = ResolveContinuationPolicy(home, projectRoot, cfg, found)
	return rep, contFormatStatus(rep), nil
}

func contFormatStatus(rep ContinuationStatusReport) string {
	stateWord := "off"
	if rep.Effective.Enabled {
		stateWord = "on"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "continue: %s (source=%s)\n  config:   %s\n  policy:   max_hops=%d pre_compact=%t phase_boundary=%t archive_parent=%t\n  model:    policy=%s role=%s",
		stateWord, rep.Effective.Source, rep.ConfigPath,
		rep.Effective.MaxHops, rep.Effective.OnPreCompact, rep.Effective.OnPhaseBoundary, rep.Effective.ArchiveParent,
		rep.Effective.ModelPolicy, rep.Effective.DefaultRole)
	if rep.Effective.DefaultModel != "" {
		fmt.Fprintf(&b, " default=%s", rep.Effective.DefaultModel)
	}
	if rep.GlobalSentinel || rep.ProjectSentinel {
		fmt.Fprintf(&b, "\n  sentinel: global=%t project=%t", rep.GlobalSentinel, rep.ProjectSentinel)
	}
	return b.String()
}

// ContinuationStatusLine returns a compact single-line summary for `fyr status`.
func ContinuationStatusLine(home, projectRoot string) string {
	if gSent, pSent := contHasSentinel(home, projectRoot); gSent || pSent {
		return "off (sentinel)"
	}
	cfg, found, err := LoadContinuationConfig(home)
	if err != nil {
		return "config error (run fyr continue off or on)"
	}
	pol := ResolveContinuationPolicy(home, projectRoot, cfg, found)
	if pol.Enabled {
		return fmt.Sprintf("on (%s, max_hops=%d, model=%s)", pol.Source, pol.MaxHops, pol.ModelPolicy)
	}
	if pol.Source == "kill_switch" {
		return "off (kill switch)"
	}
	if pol.Source == "project" {
		return "off (project)"
	}
	return "off"
}
