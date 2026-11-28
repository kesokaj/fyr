package conversations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerbsOnOffStatus(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	if line := StatusLine(home); line != "off" {
		t.Fatalf("StatusLine(absent) = %q, want off", line)
	}

	cfg, msg, err := On(home, OnOptions{ArchiveAfter: "3d", DeleteAfter: "21d", DryRun: true})
	if err != nil || !cfg.Enabled || !strings.Contains(msg, "[dry-run]") {
		t.Fatalf("On(dry-run) = (%+v, %q, %v)", cfg, msg, err)
	}
	if _, found, _ := LoadConfig(home); found {
		t.Fatal("On(dry-run) wrote config")
	}

	cfg, _, err = On(home, OnOptions{ArchiveAfter: "3d", DeleteAfter: "21d", MaxArchive: 12})
	if err != nil || cfg.ArchiveAfter != "3d" || cfg.AutoMaxArchive != 12 {
		t.Fatalf("On = (%+v, %v)", cfg, err)
	}

	// Re-running On without flags preserves existing non-default settings.
	cfg2, _, err := On(home, OnOptions{HookInterval: "2h"})
	if err != nil || cfg2.ArchiveAfter != "3d" || cfg2.DeleteAfter != "21d" || cfg2.HookInterval != "2h" || cfg2.AutoMaxArchive != 12 {
		t.Fatalf("On(preserve) = (%+v, %v)", cfg2, err)
	}

	rep, text, err := Status(home)
	if err != nil || !rep.Enabled || !strings.Contains(text, "3d") {
		t.Fatalf("Status = (%+v, %q, %v)", rep, text, err)
	}
	if line := StatusLine(home); !strings.HasPrefix(line, "on ") {
		t.Fatalf("StatusLine(on) = %q", line)
	}

	// Off replaces corrupt/symlinked retention.json without needing a lock.
	p := ConfigPath(home)
	_ = os.Remove(p)
	target := filepath.Join(home, "bad.json")
	_ = os.WriteFile(target, []byte("{corrupt"), 0o600)
	_ = os.Symlink(target, p)
	if _, _, err := Status(home); err == nil {
		t.Fatal("Status(symlink) succeeded, want error")
	}
	if !strings.Contains(StatusLine(home), "config error") {
		t.Fatalf("StatusLine(symlink) = %q", StatusLine(home))
	}

	offCfg, _, err := Off(home, false)
	if err != nil || offCfg.Enabled {
		t.Fatalf("Off = (%+v, %v)", offCfg, err)
	}
	loaded, found, err := LoadConfig(home)
	if err != nil || !found || loaded.Enabled {
		t.Fatalf("LoadConfig after Off = (%+v, %v, %v)", loaded, found, err)
	}
}

func TestHookHelpers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()

	if _, ok := ShouldRunFromHook(home, now); ok {
		t.Fatal("ShouldRunFromHook(missing) = true, want false")
	}

	cfg := DefaultConfig()
	cfg.Enabled = true
	if err := SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}
	if got, ok := ShouldRunFromHook(home, now); !ok || !got.Enabled {
		t.Fatalf("ShouldRunFromHook(enabled) = (%+v, %v)", got, ok)
	}

	if err := StampAttempt(home, now.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, ok := ShouldRunFromHook(home, now); ok {
		t.Fatal("ShouldRunFromHook(within interval) = true, want false")
	}
	if _, ok := ShouldRunFromHook(home, now.Add(time.Hour)); !ok {
		t.Fatal("ShouldRunFromHook(after interval) = false, want true")
	}

	rows := []LocalConvSummary{
		{ID: "p1-new", ProjectID: "p1", UpdatedAt: now.Add(-72 * time.Hour)},
		{ID: "p1-arch", ProjectID: "p1", UpdatedAt: now.Add(-96 * time.Hour)},
		{ID: "p1-del", ProjectID: "p1", UpdatedAt: now.Add(-20 * 24 * time.Hour), Archived: true},
		{ID: "p1-pin", ProjectID: "p1", UpdatedAt: now.Add(-20 * 24 * time.Hour), Archived: true, Pinned: true},
		{ID: "p1-star", ProjectID: "p1", UpdatedAt: now.Add(-20 * 24 * time.Hour), Starred: true},
		{ID: "p1-keep", ProjectID: "p1", UpdatedAt: now.Add(-20 * 24 * time.Hour), KeepTag: true},
		{ID: "p1-future", ProjectID: "p1", UpdatedAt: now.Add(time.Hour)},
	}
	toArch, toDel := EvaluateLocalNotice(now, cfg, rows)
	if toArch != 1 || toDel != 1 {
		t.Fatalf("EvaluateLocalNotice = (%d, %d), want (1, 1)", toArch, toDel)
	}
}
