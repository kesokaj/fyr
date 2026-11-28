package conversations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSpanAndValidators(t *testing.T) {
	t.Parallel()

	goodSpans := map[string]time.Duration{
		"0":     0,
		"15m":   15 * time.Minute,
		"1h":    time.Hour,
		"2d":    48 * time.Hour,
		"14d":   14 * 24 * time.Hour,
		"365d":  365 * 24 * time.Hour,
		"3650d": 3650 * 24 * time.Hour,
	}
	for in, want := range goodSpans {
		got, err := ParseSpan(in)
		if err != nil || got != want {
			t.Errorf("ParseSpan(%q) = (%v, %v), want (%v, nil)", in, got, err, want)
		}
	}

	for _, bad := range []string{"", "-1d", "+2d", "3651d", "abc", "-5m", "1.5d"} {
		if _, err := ParseSpan(bad); err == nil {
			t.Errorf("ParseSpan(%q) succeeded, want error", bad)
		}
	}

	if err := ValidArchiveAfter("1h"); err != nil {
		t.Errorf("ValidArchiveAfter(1h) = %v", err)
	}
	if err := ValidArchiveAfter("365d"); err != nil {
		t.Errorf("ValidArchiveAfter(365d) = %v", err)
	}
	for _, bad := range []string{"59m", "366d", "0", "-1h"} {
		if err := ValidArchiveAfter(bad); err == nil {
			t.Errorf("ValidArchiveAfter(%q) succeeded, want error", bad)
		}
	}

	for _, ok := range []string{"0", "2d", "14d", "3650d"} {
		if err := ValidDeleteAfter(ok, "2d"); err != nil {
			t.Errorf("ValidDeleteAfter(%q, 2d) = %v", ok, err)
		}
	}
	for _, bad := range []string{"1d", "47h", "3651d", "0d", "bad"} {
		if err := ValidDeleteAfter(bad, "2d"); err == nil {
			t.Errorf("ValidDeleteAfter(%q, 2d) succeeded, want error", bad)
		}
	}

	for _, ok := range []string{"15m", "1h", "7d"} {
		if err := ValidHookInterval(ok); err != nil {
			t.Errorf("ValidHookInterval(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"14m", "8d", "0"} {
		if err := ValidHookInterval(bad); err == nil {
			t.Errorf("ValidHookInterval(%q) succeeded, want error", bad)
		}
	}

	if err := ValidAutoCap("auto_max_archive", 1); err != nil {
		t.Errorf("ValidAutoCap(1) = %v", err)
	}
	if err := ValidAutoCap("auto_max_archive", 500); err != nil {
		t.Errorf("ValidAutoCap(500) = %v", err)
	}
	for _, bad := range []int{0, -1, 501} {
		if err := ValidAutoCap("auto_max_archive", bad); err == nil {
			t.Errorf("ValidAutoCap(%d) succeeded, want error", bad)
		}
	}
}

func TestConfigLoadSaveStrict(t *testing.T) {
	t.Parallel()

	t.Run("missing returns not found", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cfg, found, err := LoadConfig(home)
		if err != nil || found || cfg != (Config{}) {
			t.Fatalf("LoadConfig(missing) = (%+v, %v, %v)", cfg, found, err)
		}
	})

	t.Run("roundtrip and mode 0600", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		want := DefaultConfig()
		want.Enabled = true
		want.ArchiveAfter = "3d"
		want.DeleteAfter = "30d"
		want.AutoMaxArchive = 10
		if err := SaveConfig(home, want); err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}
		info, err := os.Lstat(ConfigPath(home))
		if err != nil {
			t.Fatalf("Lstat: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("perm = %o, want 0600", info.Mode().Perm())
		}
		got, found, err := LoadConfig(home)
		if err != nil || !found || got != want {
			t.Fatalf("LoadConfig = (%+v, %v, %v), want (%+v, true, nil)", got, found, err, want)
		}
	})

	t.Run("rejects malformed json cases", func(t *testing.T) {
		t.Parallel()
		badCases := []struct {
			name string
			body string
		}{
			{"duplicate key", `{"enabled":true,"enabled":false}`},
			{"unknown key", `{"enabled":true,"extra":1}`},
			{"missing enabled", `{"archive_after":"2d"}`},
			{"null enabled", `{"enabled":null}`},
			{"null string", `{"enabled":true,"archive_after":null}`},
			{"null int", `{"enabled":true,"auto_max_archive":null}`},
			{"float int", `{"enabled":true,"auto_max_archive":1.5}`},
			{"trailing token", `{"enabled":true}{}`},
			{"not object", `[]`},
			{"out of range archive", `{"enabled":true,"archive_after":"10m"}`},
			{"delete below archive", `{"enabled":true,"archive_after":"5d","delete_after":"3d"}`},
			{"bad hook interval", `{"enabled":true,"hook_interval":"5m"}`},
			{"cap zero", `{"enabled":true,"auto_max_delete":0}`},
			{"oversized", `{"enabled":true,"archive_after":"` + strings.Repeat("a", 5000) + `"}`},
		}
		for _, tc := range badCases {
			home := t.TempDir()
			p := ConfigPath(home)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := LoadConfig(home); err == nil {
				t.Errorf("%s: LoadConfig succeeded, want error", tc.name)
			}
		}
	})

	t.Run("refuses symlink on load and replaces on save", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		p := ConfigPath(home)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(home, "target.json")
		if err := os.WriteFile(target, []byte(`{"enabled":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadConfig(home); err == nil {
			t.Fatal("LoadConfig(symlink) succeeded, want error")
		}
		cfg := DefaultConfig()
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatalf("SaveConfig(over symlink): %v", err)
		}
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Fatal("SaveConfig did not replace symlink")
		}
	})

	t.Run("refuses symlinked parent state dir on save", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		target := filepath.Join(home, "elsewhere")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		parent := filepath.Dir(ConfigPath(home))
		if err := os.MkdirAll(filepath.Dir(parent), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, parent); err != nil {
			t.Fatal(err)
		}
		if err := SaveConfig(home, DefaultConfig()); err == nil {
			t.Fatal("SaveConfig(symlink parent dir) succeeded, want error")
		}
	})
}
