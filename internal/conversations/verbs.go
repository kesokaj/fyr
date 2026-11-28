package conversations

import "fmt"

// OnOptions holds optional flag overrides for `fyr conversations on`.
type OnOptions struct {
	ArchiveAfter string
	DeleteAfter  string
	HookInterval string
	MaxArchive   int
	MaxDelete    int
	DryRun       bool
}

// On enables automatic conversation retention, merging overrides onto existing
// valid config when already enabled, validating all fields, and saving atomically
// unless DryRun is set.
func On(home string, o OnOptions) (Config, string, error) {
	cfg := DefaultConfig()
	if prev, found, err := LoadConfig(home); err == nil && found && prev.Enabled {
		cfg = prev
	}
	retMergeOnOptions(&cfg, o)
	cfg.Enabled = true
	if err := cfg.validate(); err != nil {
		return Config{}, "", err
	}
	desc := fmt.Sprintf("archive after %s, delete after %s, hook interval %s (caps %d/%d)",
		cfg.ArchiveAfter, cfg.DeleteAfter, cfg.HookInterval, cfg.AutoMaxArchive, cfg.AutoMaxDelete)
	if o.DryRun {
		return cfg, "[dry-run] would turn conversations retention on: " + desc, nil
	}
	if err := SaveConfig(home, cfg); err != nil {
		return Config{}, "", err
	}
	return cfg, "conversations retention on: " + desc, nil
}

func retMergeOnOptions(cfg *Config, o OnOptions) {
	if o.ArchiveAfter != "" {
		cfg.ArchiveAfter = o.ArchiveAfter
	}
	if o.DeleteAfter != "" {
		cfg.DeleteAfter = o.DeleteAfter
	}
	if o.HookInterval != "" {
		cfg.HookInterval = o.HookInterval
	}
	if o.MaxArchive != 0 {
		cfg.AutoMaxArchive = o.MaxArchive
	}
	if o.MaxDelete != 0 {
		cfg.AutoMaxDelete = o.MaxDelete
	}
}

// Off is the kill switch: needs no lock, ignores corrupt or symlinked
// retention.json, and writes Enabled=false atomically unless dryRun is set.
func Off(home string, dryRun bool) (Config, string, error) {
	cfg := DefaultConfig()
	if prev, found, err := LoadConfig(home); err == nil && found {
		cfg = prev
	}
	cfg.Enabled = false
	if dryRun {
		return cfg, "[dry-run] would turn conversations retention off", nil
	}
	if err := SaveConfig(home, cfg); err != nil {
		return Config{}, "", err
	}
	return cfg, "conversations retention off", nil
}
