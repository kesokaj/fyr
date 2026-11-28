package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
)

type convDreamCacheEntry struct {
	wm  time.Time
	err error
}

type convRetroCacheEntry struct {
	retro   time.Time
	pending bool
	mem     time.Time
	err     error
}

type convReadinessAdapter struct {
	ingestedLoaded bool
	ingestedMap    map[string]time.Time
	ingestedErr    error

	wsLoaded bool
	wsMap    map[string]search.WorkspaceRootInfo
	wsErr    error

	dreamCache map[string]convDreamCacheEntry
	retroCache map[string]convRetroCacheEntry
}

func newConvReadinessAdapter() *convReadinessAdapter {
	return &convReadinessAdapter{
		dreamCache: map[string]convDreamCacheEntry{},
		retroCache: map[string]convRetroCacheEntry{},
	}
}

func (a *convReadinessAdapter) AutoEnabled(home string) (bool, error) {
	return auto.Enabled(home)
}

func (a *convReadinessAdapter) WorkspaceRoot(home, id string) (string, bool, bool, error) {
	if !a.wsLoaded {
		a.wsMap, a.wsErr = search.LoadWorkspaceRootsMap(home)
		a.wsLoaded = true
	}
	if a.wsErr != nil {
		return "", false, false, a.wsErr
	}
	info := a.wsMap[id]
	return info.Root, info.Exists, auto.IsEphemeralOrRefused(info.Root, home), nil
}

func (a *convReadinessAdapter) IngestedThrough(home, id string) (time.Time, error) {
	if !a.ingestedLoaded {
		a.ingestedMap, a.ingestedErr = metrics.LoadIngestedMap(home)
		a.ingestedLoaded = true
	}
	if a.ingestedErr != nil {
		return time.Time{}, a.ingestedErr
	}
	return a.ingestedMap[id], nil
}

func (a *convReadinessAdapter) DreamWatermark(home, root string) (time.Time, error) {
	if entry, ok := a.dreamCache[root]; ok {
		return entry.wm, entry.err
	}
	wm, err := dream.ProjectWatermark(home, root)
	a.dreamCache[root] = convDreamCacheEntry{wm: wm, err: err}
	return wm, err
}

func (a *convReadinessAdapter) AutoRetroWatermark(home, root string) (time.Time, bool, time.Time, error) {
	if entry, ok := a.retroCache[root]; ok {
		return entry.retro, entry.pending, entry.mem, entry.err
	}
	retro, pending, mem, err := auto.ProjectRetroWatermark(home, root)
	a.retroCache[root] = convRetroCacheEntry{retro: retro, pending: pending, mem: mem, err: err}
	return retro, pending, mem, err
}

func (a *convReadinessAdapter) OrphanChildren(home string, olderThan time.Time) ([]string, error) {
	return search.ListOrphanChildConversations(home, olderThan)
}

func (a *convReadinessAdapter) RunIngest(home string) error {
	_, err := autoIngest(home)
	a.ingestedLoaded = false
	a.ingestedMap = nil
	a.ingestedErr = nil
	return err
}

func convDefaultSpawnDetachedPrune(home string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "conversations", "prune", "--from-hook", "--home", home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), harness.ChildEnv+"=1")
	return cmd.Start()
}

func sessionStartRetention(ctx context.Context, home string, now time.Time) string {
	if (ctx != nil && ctx.Err() != nil) || strings.TrimSpace(home) == "" {
		return ""
	}
	cfg, ok := conversations.ShouldRunFromHook(home, now)
	if !ok {
		return ""
	}
	addr, csrf := strings.TrimSpace(convEnv(convEnvLSAddr)), strings.TrimSpace(convEnv(convEnvLSCSRF))
	if _, err := conversations.ValidateLoopbackAddress(addr); err == nil && csrf != "" && !strings.ContainsAny(csrf, "\r\n") {
		unlock, held, lerr := conversations.AcquireLock(home)
		if lerr != nil || held {
			return ""
		}
		_ = conversations.StampAttempt(home, now)
		unlock()
		_ = convSpawnDetachedPrune(home)
		return ""
	}
	rows, err := search.ListLocalRetentionRowsCtx(ctx, home)
	if err != nil || len(rows) == 0 {
		return ""
	}
	items := make([]conversations.LocalConvSummary, len(rows))
	for i, r := range rows {
		items[i] = conversations.LocalConvSummary{
			ID: r.ID, ProjectID: r.ProjectID, WorkspaceRoot: r.WorkspaceRoot,
			UpdatedAt: r.UpdatedAt, Archived: r.Archived,
			Pinned: r.Pinned, Starred: r.Starred, KeepTag: r.KeepTag,
		}
	}
	if toArch, toDel := conversations.EvaluateLocalNotice(now, cfg, items); toArch > 0 || toDel > 0 {
		return fmt.Sprintf("%d to archive, %d to delete -> run fyr conversations prune", toArch, toDel)
	}
	return ""
}
