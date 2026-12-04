// Package auto is `fyr auto`, R3's second timer exception: a switch the
// operator turns, an hourly run that does nothing unless it is on, and from
// later phases the gates, checks and workers `SPEC-fyr-auto` describes.
package auto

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

	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// Default conversation staleness cutoff, pause window bounds, and max auto.json size.
const (
	defaultConversationIdle = "1h"

	// DefaultPauseDuration is the default window for `fyr auto pause` (24h).
	DefaultPauseDuration = 24 * time.Hour
	minPauseDuration     = 15 * time.Minute
	maxPauseDuration     = 30 * 24 * time.Hour

	// configLimit is far above any config: a larger file is not one.
	configLimit = 4 << 10
)

// Config is auto.json: a global binary on/off switch, conversation_idle, and
// optional paused_until RFC 3339 UTC deadline.
type Config struct {
	Enabled          bool   `json:"enabled"`
	ConversationIdle string `json:"conversation_idle"`
	PausedUntil      string `json:"paused_until,omitempty"`
}

func defaults() Config {
	return Config{ConversationIdle: defaultConversationIdle}
}

// ConfigPath is the operator's switch. It sits beside auto/ and not inside
// it: check c skips by top-level name, so inside it would go unwatched (D6).
func ConfigPath(home string) string {
	return isolate.Root(home, "auto.json")
}

// span parses a duration in Go's form, or whole days as `7d`, which Go's
// parser refuses and the flags' range names.
func span(s string) (time.Duration, error) {
	if digits, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(digits)
		if err != nil || n < 0 || n > 1000 {
			return 0, fmt.Errorf("duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

func within(name, s string, low, high time.Duration, say string) error {
	d, err := span(s)
	if err != nil || d < low || d > high {
		return fmt.Errorf("%s %q: want %s", name, s, say)
	}
	return nil
}

// ValidConversationIdle is the range of --conversation-idle (5m to 7d).
func ValidConversationIdle(s string) error {
	return within("conversation idle", s, 5*time.Minute, 7*24*time.Hour, "5m to 7d")
}

// ParsePauseDuration parses a `fyr auto pause` duration (default 24h when empty,
// allowed range 15m to 30d; supports Go durations and whole days like 7d).
func ParsePauseDuration(s string) (time.Duration, error) {
	if s == "" {
		return DefaultPauseDuration, nil
	}
	d, err := span(s)
	if err != nil || d < minPauseDuration || d > maxPauseDuration {
		return 0, fmt.Errorf("pause duration %q: want 15m to 30d", s)
	}
	return d, nil
}

func parsePausedUntil(s string) (time.Time, error) {
	if !strings.HasSuffix(s, "Z") {
		return time.Time{}, fmt.Errorf("paused_until %q: want RFC 3339 UTC (YYYY-MM-DDTHH:MM:SSZ)", s)
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UTC().Format(time.RFC3339) != s {
		return time.Time{}, fmt.Errorf("paused_until %q: want RFC 3339 UTC (YYYY-MM-DDTHH:MM:SSZ)", s)
	}
	return t.UTC(), nil
}

func (c Config) pausedUntilTime(now time.Time) (time.Time, bool) {
	if c.PausedUntil == "" {
		return time.Time{}, false
	}
	t, err := parsePausedUntil(c.PausedUntil)
	if err != nil || !now.Before(t) {
		return t, false
	}
	return t, true
}

// ConversationIdleDuration returns the configured conversation_idle duration,
// defaulting to 1h when absent or unreadable.
func ConversationIdleDuration(home string) time.Duration {
	if c, found, err := Load(home); err == nil && found {
		if d, err := span(c.ConversationIdle); err == nil && d > 0 {
			return d
		}
	}
	return time.Hour
}

func (c Config) validate() error {
	if err := ValidConversationIdle(c.ConversationIdle); err != nil {
		return err
	}
	if c.PausedUntil != "" {
		if _, err := parsePausedUntil(c.PausedUntil); err != nil {
			return err
		}
	}
	return nil
}

// readBounded reads a regular file through no link, at most limit bytes: a
// link, a fifo, a directory or anything longer is an error, and a missing
// file is fs.ErrNotExist. O_NONBLOCK keeps a fifo from hanging the timer.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := trail.OpenRegular(path)
	if errors.Is(err, trail.ErrStampSymlink) {
		return nil, fmt.Errorf("%s is a link", path)
	}
	if errors.Is(err, trail.ErrStampNotRegular) {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is over %d bytes", path, limit)
	}
	return data, nil
}

// parseConfigBytes strictly decodes and validates raw auto.json bytes.
func parseConfigBytes(data []byte) (Config, error) {
	raw, err := decodeConfig(data)
	if err != nil {
		return Config{}, err
	}
	if raw.Enabled == nil {
		return Config{}, errors.New("a key is missing: want enabled")
	}
	idle := defaultConversationIdle
	if raw.ConversationIdle != nil {
		idle = *raw.ConversationIdle
	}
	paused := ""
	if raw.PausedUntil != nil {
		if _, err := parsePausedUntil(*raw.PausedUntil); err != nil {
			return Config{}, err
		}
		paused = *raw.PausedUntil
	}
	c := Config{Enabled: *raw.Enabled, ConversationIdle: idle, PausedUntil: paused}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Load reads auto.json. found is false when there is none; any other
// problem is an error, and every caller fails closed on it. Hand-edited
// values get no more trust than the flags: an unknown key, a missing key, a
// second value or an out-of-range threshold is corrupt.
func Load(home string) (c Config, found bool, err error) {
	data, err := readBounded(ConfigPath(home), configLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	c, err = parseConfigBytes(data)
	if err != nil {
		return Config{}, false, err
	}
	return c, true, nil
}

// rawConfig holds pointers, so a null reads as missing or invalid.
type rawConfig struct {
	Enabled                                                     *bool
	ConversationIdle, PausedUntil, Level, ProjectIdle, UserIdle *string
}

func decodeConfigKey(dec *json.Decoder, raw *rawConfig, key string) error {
	var dst **string
	switch key {
	case "enabled":
		if err := dec.Decode(&raw.Enabled); err != nil || raw.Enabled == nil {
			return errors.New(`key "enabled" must be a bool`)
		}
		return nil
	case "conversation_idle":
		dst = &raw.ConversationIdle
	case "paused_until":
		dst = &raw.PausedUntil
	case "level":
		dst = &raw.Level
	case "project_idle":
		dst = &raw.ProjectIdle
	case "user_idle":
		dst = &raw.UserIdle
	default:
		return fmt.Errorf("unknown key %q", key)
	}
	var v *string
	if err := dec.Decode(&v); err != nil || v == nil {
		return fmt.Errorf("key %q must be a string", key)
	}
	*dst = v
	return nil
}

// decodeConfig reads one object key by key: encoding/json alone folds a key's
// case, lets a repeated key win, and leaves a stray closing bracket after the
// value for nobody to see, and each of those would be an `enabled` a reader of
// the file does not see.
func decodeConfig(data []byte) (rawConfig, error) {
	var raw rawConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return raw, errors.New("not a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return raw, err
		}
		key, _ := t.(string)
		if seen[key] {
			return raw, fmt.Errorf("key %q twice", key)
		}
		seen[key] = true
		if err := decodeConfigKey(dec, &raw, key); err != nil {
			return raw, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return raw, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return raw, errors.New("more after the JSON value")
	}
	return raw, nil
}

// save writes auto.json atomically at 0600. The rename replaces a link
// rather than following it, which is what lets `off` take one out.
func save(home string, c Config) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(isolate.Root(home, ""), 0o700); err != nil {
		return err
	}
	return writeAtomicFile(ConfigPath(home), append(data, '\n'))
}

// IsEphemeralPath reports whether raw names a refused system root, transient
// worktree, smoke test, eval/auto/dream sandbox, or scratch directory that
// must neither be registered for cross-project reads nor retained/swept as a
// workspace by fyr auto or fyr dream (ADR-532, ADR-534).
func IsEphemeralPath(raw string) bool {
	return dream.IsEphemeralPath(raw)
}

// filterSweepTargets removes ephemeral worktree/smoke/sandbox/scratch and
// refused system-root paths from a sweep's discovered targets so dead or
// transient directories are not swept or emitted as "skipped: gone" noise.
func filterSweepTargets(targets []dream.Target, homes ...string) (kept []dream.Target, skipped int) {
	kept = make([]dream.Target, 0, len(targets))
	for _, t := range targets {
		if dream.IsRefusedWorkspace(t.Root, homes...) {
			skipped++
			continue
		}
		kept = append(kept, t)
	}
	return kept, skipped
}

// unit is R3's single background timer: its own unit name, its own manager
// calls, and a lower priority than an operator's work (D14). Each hourly
// fyr auto run ingests metrics, runs plan-mode dream, and sweeps idle repos.
// launchd has no start timeout, so the 3 h limit holds on Linux only.
var unit = dream.Timer{
	Unit:             "fyr-auto",
	Plist:            "com.fyr.auto",
	Args:             []string{"auto", "run"},
	Description:      "fyr auto: the hourly idle-time run, while the operator has it on (R3)",
	TimerDescription: "Run fyr auto hourly",
	Timeout:          "3h",
	UnitLines:        []string{"ConditionACPower=true"},
	ServiceLines:     []string{"Nice=19", "IOSchedulingClass=idle"},
	TimerLines:       []string{"RandomizedDelaySec=10m"},
	PlistKeys: "  <key>ProcessType</key><string>Background</string>\n" +
		"  <key>LowPriorityIO</key><true/>\n" +
		"  <key>Nice</key><integer>15</integer>\n",
	InstallVerb: "fyr auto on",
	RemoveVerb:  "fyr auto off",
	RemoveHint:  "fyr auto off",
	StrictStop:  true,
}

// TimerInstalledHere reports whether this home holds auto's unit for goos.
func TimerInstalledHere(home, goos string) bool { return unit.InstalledHere(home, goos) }

// RemoveTimer removes auto's unit of this home and says whether there was one.
func RemoveTimer(home, goos string) (bool, error) { return unit.Remove(home, goos) }

// OtherSystemTimerFiles lists this home's units of the other operating
// system, which a removal here never touches.
func OtherSystemTimerFiles(home, goos string) []string { return unit.OtherSystemFiles(home, goos) }

// Enabled reports whether fyr auto is turned on in auto.json without creating
// or mutating the file. Corrupt configuration fails closed with an error.
func Enabled(home string) (bool, error) {
	cfg, found, err := Load(home)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	return cfg.Enabled, nil
}

// ProjectRetroWatermark returns the last retro-lite timestamp, whether pending
// memory candidates exist, and the last memory-candidates timestamp recorded
// for root in auto/runs.json. Missing state returns zero values; corrupt state
// fails closed with an error.
func ProjectRetroWatermark(home, root string) (retro time.Time, pendingMem bool, mem time.Time, err error) {
	st, found, err := loadState(home)
	if err != nil {
		return time.Time{}, false, time.Time{}, err
	}
	if !found {
		return time.Time{}, false, time.Time{}, nil
	}
	key := search.GlobalWorkspace
	if root != search.GlobalWorkspace {
		key = filepath.Clean(root)
	}
	p := st.Projects[key]
	return p.LastRetroLite, p.PendingMemoryCandidates > 0, p.LastMemoryCandidates, nil
}

// IsEphemeralOrRefused reports whether root is an ephemeral workspace or
// refused system root under home.
func IsEphemeralOrRefused(root, home string) bool {
	return dream.IsRefusedWorkspace(root, home)
}
