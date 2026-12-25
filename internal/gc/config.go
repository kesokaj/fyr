// Package gc implements fail-closed garbage collection configuration, locks,
// portable directory/file labeling, and symlink/TOCTOU/PID safety guards.
package gc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// Default gc.json configuration values, validation bounds, and producer TTLs.
const (
	DefaultEnabled      = true
	DefaultHookInterval = "24h"
	DefaultGraceWindow  = "15m"
	DefaultKeepEvalRuns = 3

	TTLSandbox       = "24h"
	TTLWorkerSandbox = "168h"
	TTLRelease       = "24h"
	TTLDraft         = "7d"
	TTLEval          = "7d"
	TTLPrepareSelf   = "1h"
	TTLTmp           = "1h"

	EnvNoAutoGC    = "FYR_NO_AUTO_GC"
	KillSwitchFile = "no-gc"
	ConfigFile     = "gc.json"

	gcConfigLimit     = 4 << 10
	gcMinHookInterval = 15 * time.Minute
	gcMaxHookInterval = 7 * 24 * time.Hour
	gcMinGraceWindow  = time.Minute
	gcMaxGraceWindow  = 24 * time.Hour
	gcMinKeepEvalRuns = 0
	gcMaxKeepEvalRuns = 50
	gcMaxSpanDays     = 3650
)

// Config is <StateDir>/gc.json: auto-GC switch, throttle, grace, and eval retention.
type Config struct {
	Enabled      bool     `json:"enabled"`
	HookInterval string   `json:"hook_interval"`
	GraceWindow  string   `json:"grace_window"`
	KeepEvalRuns int      `json:"keep_eval_runs"`
	EvalHomes    []string `json:"eval_homes,omitempty"`
}

// DefaultConfig returns the default enabled auto-GC configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:      DefaultEnabled,
		HookInterval: DefaultHookInterval,
		GraceWindow:  DefaultGraceWindow,
		KeepEvalRuns: DefaultKeepEvalRuns,
	}
}

// ConfigPath returns <home>/<StateDir>/gc.json.
func ConfigPath(home string) string {
	return filepath.Join(home, harness.StateDir, ConfigFile)
}

// Dir returns <home>/<StateDir>/gc.
func Dir(home string) string {
	return filepath.Join(home, harness.StateDir, "gc")
}

// GlobalKillSwitchPath returns <home>/<StateDir>/no-gc.
func GlobalKillSwitchPath(home string) string {
	return filepath.Join(home, harness.StateDir, KillSwitchFile)
}

// ProjectKillSwitchPath returns <repoRoot>/.agents/scratch/no-gc.
func ProjectKillSwitchPath(repoRoot string) string {
	return filepath.Join(repoRoot, ".agents", "scratch", KillSwitchFile)
}

// KillSwitchActive reports whether any auto-GC kill switch is active.
func KillSwitchActive(home, repoRoot string) bool {
	return KillSwitchReason(home, repoRoot) != ""
}

// KillSwitchReason returns which kill switch disabled auto-GC, or "" when inactive.
func KillSwitchReason(home, repoRoot string) string {
	if os.Getenv(EnvNoAutoGC) == "1" {
		return EnvNoAutoGC + "=1"
	}
	if strings.TrimSpace(home) != "" {
		if err := gcCheckStateDirsIfExist(home); err != nil {
			return fmt.Sprintf("state dir check: %v", err)
		}
		if gcPathExistsOrErr(GlobalKillSwitchPath(home)) {
			return "global no-gc"
		}
	}
	if strings.TrimSpace(repoRoot) != "" {
		if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
			return fmt.Sprintf("scratch check: %v", err)
		}
		if gcPathExistsOrErr(ProjectKillSwitchPath(repoRoot)) {
			return "project no-gc"
		}
	}
	return ""
}

func gcPathExistsOrErr(path string) bool {
	_, err := os.Lstat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

// ParseSpan parses "0", whole days such as "7d", or a non-negative Go duration.
func ParseSpan(s string) (time.Duration, error) {
	return gcParseSpan(s)
}

func gcParseSpan(s string) (time.Duration, error) {
	if s == "" || strings.HasPrefix(s, "+") || strings.TrimSpace(s) != s {
		return 0, fmt.Errorf("duration %q", s)
	}
	if s == "0" {
		return 0, nil
	}
	if digits, ok := strings.CutSuffix(s, "d"); ok {
		if !gcAllDigits(digits) {
			return 0, fmt.Errorf("duration %q", s)
		}
		n, err := strconv.Atoi(digits)
		if err != nil || n < 0 || n > gcMaxSpanDays {
			return 0, fmt.Errorf("duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("duration %q", s)
	}
	return d, nil
}

func gcAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func gcWithin(name, s string, low, high time.Duration, say string) error {
	d, err := gcParseSpan(s)
	if err != nil || d < low || d > high {
		return fmt.Errorf("%s %q: want %s", name, s, say)
	}
	return nil
}

// ValidHookInterval validates hook_interval is within 15m..7d.
func ValidHookInterval(s string) error {
	return gcWithin("hook_interval", s, gcMinHookInterval, gcMaxHookInterval, "15m to 7d")
}

// ValidGraceWindow validates grace_window is within 1m..24h.
func ValidGraceWindow(s string) error {
	return gcWithin("grace_window", s, gcMinGraceWindow, gcMaxGraceWindow, "1m to 24h")
}

// ValidKeepEvalRuns validates keep_eval_runs is within 0..50.
func ValidKeepEvalRuns(n int) error {
	if n < gcMinKeepEvalRuns || n > gcMaxKeepEvalRuns {
		return fmt.Errorf("keep_eval_runs %d: want %d to %d", n, gcMinKeepEvalRuns, gcMaxKeepEvalRuns)
	}
	return nil
}

func (c Config) validate() error {
	if err := ValidHookInterval(c.HookInterval); err != nil {
		return err
	}
	if err := ValidGraceWindow(c.GraceWindow); err != nil {
		return err
	}
	if err := ValidKeepEvalRuns(c.KeepEvalRuns); err != nil {
		return err
	}
	for _, h := range c.EvalHomes {
		if h == "" || strings.TrimSpace(h) != h || gcHasControlChar(h) || !filepath.IsAbs(h) {
			return fmt.Errorf("eval_homes entry %q must be an absolute path without leading/trailing whitespace or control characters", gcSanitizeASCII(h))
		}
	}
	return nil
}

// LoadConfig reads gc.json strictly, refusing symlinks, oversized files,
// duplicate/unknown keys, nulls, missing enabled, trailing tokens, and out-of-range fields.
func LoadConfig(home string) (Config, bool, error) {
	if strings.TrimSpace(home) == "" {
		return Config{}, false, errors.New("gc home required")
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		return Config{}, false, err
	}
	data, err := gcReadBounded(ConfigPath(home), gcConfigLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	c, err := gcDecodeConfig(data)
	if err != nil {
		return Config{}, false, err
	}
	if err := c.validate(); err != nil {
		return Config{}, false, err
	}
	return c, true, nil
}

func gcDecodeConfig(data []byte) (Config, error) {
	c := DefaultConfig()
	dec := json.NewDecoder(bytes.NewReader(data))
	seen, err := gcWalkJSONObject(dec, func(key string) error {
		return gcDecodeConfigKey(dec, &c, key)
	})
	if err != nil {
		return Config{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("more after the JSON value")
	}
	if !seen["enabled"] {
		return Config{}, errors.New("a key is missing: want enabled")
	}
	return c, nil
}

func gcDecodeConfigKey(dec *json.Decoder, c *Config, key string) error {
	switch key {
	case "enabled":
		return gcDecodeVal(dec, &c.Enabled, key, "bool")
	case "hook_interval":
		return gcDecodeVal(dec, &c.HookInterval, key, "string")
	case "grace_window":
		return gcDecodeVal(dec, &c.GraceWindow, key, "string")
	case "keep_eval_runs":
		return gcDecodeVal(dec, &c.KeepEvalRuns, key, "integer")
	case "eval_homes":
		vals, err := gcDecodeStringSlice(dec, key)
		c.EvalHomes = vals
		return err
	default:
		return fmt.Errorf("unknown key %q", key)
	}
}

// SaveConfig validates and writes gc.json atomically at mode 0600, refusing symlinks.
func SaveConfig(home string, cfg Config) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("gc home required")
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	if err := gcEnsureStateDir(home); err != nil {
		return err
	}
	return gcWriteJSONAtomic(ConfigPath(home), cfg, gcConfigLimit)
}

// CheckConfigWritePath verifies without writing that gc.json and its existing
// parent directories under home are safe to write (no symlinks or non-regular files).
func CheckConfigWritePath(home string) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("gc home required")
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		return err
	}
	return gcRefuseSymlinkOrNonRegular(ConfigPath(home))
}
