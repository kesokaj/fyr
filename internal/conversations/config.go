// Package conversations implements automatic two-stage retention of stale
// Antigravity conversations via the loopback ConversationService API (ADR-538).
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
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// Default retention thresholds and bounds for retention.json.
const (
	DefaultArchiveAfter   = "2d"
	DefaultDeleteAfter    = "14d"
	DefaultHookInterval   = "1h"
	DefaultAutoMaxArchive = 25
	DefaultAutoMaxDelete  = 25

	retConfigLimit = 4 << 10
	retMinArchive  = time.Hour
	retMaxArchive  = 365 * 24 * time.Hour
	retMaxDelete   = 3650 * 24 * time.Hour
	retMinHookInt  = 15 * time.Minute
	retMaxHookInt  = 7 * 24 * time.Hour
	retMinAutoCap  = 1
	retMaxAutoCap  = 500
)

// Config is retention.json: operator switch, retention windows, and hook caps.
type Config struct {
	Enabled        bool   `json:"enabled"`
	ArchiveAfter   string `json:"archive_after"`
	DeleteAfter    string `json:"delete_after"`
	HookInterval   string `json:"hook_interval"`
	AutoMaxArchive int    `json:"auto_max_archive"`
	AutoMaxDelete  int    `json:"auto_max_delete"`
}

// DefaultConfig returns the default disabled retention configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:        false,
		ArchiveAfter:   DefaultArchiveAfter,
		DeleteAfter:    DefaultDeleteAfter,
		HookInterval:   DefaultHookInterval,
		AutoMaxArchive: DefaultAutoMaxArchive,
		AutoMaxDelete:  DefaultAutoMaxDelete,
	}
}

// ConfigPath returns <home>/.config/fyr/retention.json.
func ConfigPath(home string) string {
	return filepath.Join(home, harness.StateDir, "retention.json")
}

// Dir returns <home>/.config/fyr/retention.
func Dir(home string) string {
	return filepath.Join(home, harness.StateDir, "retention")
}

// ParseSpan parses "0", whole days up to "3650d", or a non-negative Go duration.
func ParseSpan(s string) (time.Duration, error) {
	if s == "0" {
		return 0, nil
	}
	if digits, ok := strings.CutSuffix(s, "d"); ok {
		if !retAllDigits(digits) {
			return 0, fmt.Errorf("duration %q", s)
		}
		n, err := strconv.Atoi(digits)
		if err != nil || n < 0 || n > 3650 {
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

func retAllDigits(s string) bool {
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

func retWithin(name, s string, low, high time.Duration, say string) error {
	d, err := ParseSpan(s)
	if err != nil || d < low || d > high {
		return fmt.Errorf("%s %q: want %s", name, s, say)
	}
	return nil
}

// ValidArchiveAfter checks archive_after is within 1h..365d.
func ValidArchiveAfter(s string) error {
	return retWithin("archive_after", s, retMinArchive, retMaxArchive, "1h to 365d")
}

// ValidDeleteAfter checks delete_after is "0" (disabled) or archive_after..3650d.
func ValidDeleteAfter(deleteStr, archiveStr string) error {
	if deleteStr == "0" {
		return nil
	}
	if err := ValidArchiveAfter(archiveStr); err != nil {
		return err
	}
	archDur, _ := ParseSpan(archiveStr)
	d, err := ParseSpan(deleteStr)
	if err != nil || d < archDur || d > retMaxDelete {
		return fmt.Errorf("delete_after %q: want 0 or %s to 3650d", deleteStr, archiveStr)
	}
	return nil
}

// ValidHookInterval checks hook_interval is within 15m..7d.
func ValidHookInterval(s string) error {
	return retWithin("hook_interval", s, retMinHookInt, retMaxHookInt, "15m to 7d")
}

// ValidAutoCap checks an automatic per-run cap is within 1..500.
func ValidAutoCap(name string, n int) error {
	if n < retMinAutoCap || n > retMaxAutoCap {
		return fmt.Errorf("%s %d: want %d to %d", name, n, retMinAutoCap, retMaxAutoCap)
	}
	return nil
}

func (c Config) validate() error {
	if err := ValidArchiveAfter(c.ArchiveAfter); err != nil {
		return err
	}
	if err := ValidDeleteAfter(c.DeleteAfter, c.ArchiveAfter); err != nil {
		return err
	}
	if err := ValidHookInterval(c.HookInterval); err != nil {
		return err
	}
	if err := ValidAutoCap("auto_max_archive", c.AutoMaxArchive); err != nil {
		return err
	}
	return ValidAutoCap("auto_max_delete", c.AutoMaxDelete)
}

func retReadBounded(path string, limit int64) ([]byte, error) {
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

// LoadConfig reads retention.json strictly, refusing symlinks, oversized files,
// duplicate/unknown keys, null values, missing enabled, trailing tokens, and
// out-of-range fields. Missing file returns (Config{}, false, nil).
func LoadConfig(home string) (Config, bool, error) {
	data, err := retReadBounded(ConfigPath(home), retConfigLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	raw, err := retDecodeConfig(data)
	if err != nil {
		return Config{}, false, err
	}
	if raw.Enabled == nil {
		return Config{}, false, errors.New("a key is missing: want enabled")
	}
	c := retApplyRawConfig(raw)
	if err := c.validate(); err != nil {
		return Config{}, false, err
	}
	return c, true, nil
}

type retRawConfig struct {
	Enabled        *bool
	ArchiveAfter   *string
	DeleteAfter    *string
	HookInterval   *string
	AutoMaxArchive *int
	AutoMaxDelete  *int
}

func retApplyRawConfig(raw retRawConfig) Config {
	c := DefaultConfig()
	c.Enabled = *raw.Enabled
	if raw.ArchiveAfter != nil {
		c.ArchiveAfter = *raw.ArchiveAfter
	}
	if raw.DeleteAfter != nil {
		c.DeleteAfter = *raw.DeleteAfter
	}
	if raw.HookInterval != nil {
		c.HookInterval = *raw.HookInterval
	}
	if raw.AutoMaxArchive != nil {
		c.AutoMaxArchive = *raw.AutoMaxArchive
	}
	if raw.AutoMaxDelete != nil {
		c.AutoMaxDelete = *raw.AutoMaxDelete
	}
	return c
}

func retDecodeConfig(data []byte) (retRawConfig, error) {
	var raw retRawConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return raw, errors.New("not a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return raw, err
		}
		key, _ := tok.(string)
		if seen[key] {
			return raw, fmt.Errorf("key %q twice", key)
		}
		seen[key] = true
		if err := retDecodeConfigKey(dec, &raw, key); err != nil {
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

func retDecodeConfigKey(dec *json.Decoder, raw *retRawConfig, key string) error {
	switch key {
	case "enabled":
		return retDecodeBool(dec, &raw.Enabled, key)
	case "archive_after":
		return retDecodeString(dec, &raw.ArchiveAfter, key)
	case "delete_after":
		return retDecodeString(dec, &raw.DeleteAfter, key)
	case "hook_interval":
		return retDecodeString(dec, &raw.HookInterval, key)
	case "auto_max_archive":
		return retDecodeInt(dec, &raw.AutoMaxArchive, key)
	case "auto_max_delete":
		return retDecodeInt(dec, &raw.AutoMaxDelete, key)
	default:
		return fmt.Errorf("unknown key %q", key)
	}
}

func retDecodeBool(dec *json.Decoder, dst **bool, key string) error {
	var v *bool
	if err := dec.Decode(&v); err != nil || v == nil {
		return fmt.Errorf("key %q must be a bool", key)
	}
	*dst = v
	return nil
}

func retDecodeString(dec *json.Decoder, dst **string, key string) error {
	var v *string
	if err := dec.Decode(&v); err != nil || v == nil {
		return fmt.Errorf("key %q must be a string", key)
	}
	*dst = v
	return nil
}

func retDecodeInt(dec *json.Decoder, dst **int, key string) error {
	var v *int
	if err := dec.Decode(&v); err != nil || v == nil {
		return fmt.Errorf("key %q must be an integer", key)
	}
	*dst = v
	return nil
}

// SaveConfig validates and writes retention.json atomically at mode 0600,
// replacing any symlink at the target path.
func SaveConfig(home string, cfg Config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(ConfigPath(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := retCheckDir(dir); err != nil {
		return err
	}
	return retWriteAtomic(ConfigPath(home), append(data, '\n'))
}
