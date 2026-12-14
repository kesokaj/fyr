package gate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

// ErrSpawnModelMissing is returned when no explicit or catalog model can be
// resolved for auto-handoff spawning (never silently falling back to "flash").
var ErrSpawnModelMissing = errors.New("model unavailable")

func spawnResolveModel(ctx context.Context, home, repoRoot, convID string, pol conversations.EffectiveContinuationPolicy, opts SpawnOptions) (string, string, error) {
	if explicit := strings.TrimSpace(opts.Model); explicit != "" {
		return explicit, "flag", nil
	}
	lastModel := spawnReadLastModel(repoRoot, convID, opts)
	if roleFlag := strings.TrimSpace(opts.Role); roleFlag != "" {
		return spawnPickModelForRole(ctx, home, roleFlag, lastModel, "role:"+roleFlag, opts)
	}
	defaultRole := strings.TrimSpace(pol.DefaultRole)
	if defaultRole == "" {
		defaultRole = conversations.DefaultContinuationRole
	}
	switch strings.ToLower(strings.TrimSpace(pol.ModelPolicy)) {
	case "", "inherit":
		if lastModel != "" && !spawnHasControlChar(lastModel) {
			return lastModel, "inherit", nil
		}
		return spawnPickModelForRole(ctx, home, defaultRole, "", "pick:"+defaultRole, opts)
	case "pick":
		return spawnPickModelForRole(ctx, home, defaultRole, lastModel, "pick:"+defaultRole, opts)
	case "explicit":
		if dm := strings.TrimSpace(pol.DefaultModel); dm != "" && !spawnHasControlChar(dm) {
			return dm, "default_model", nil
		}
		return "", "", fmt.Errorf("%w: model_policy=explicit requires --model or default_model", ErrSpawnModelMissing)
	default:
		return "", "", fmt.Errorf("%w: unknown model_policy %q", ErrSpawnModelMissing, pol.ModelPolicy)
	}
}

func spawnReadLastModel(repoRoot, convID string, opts SpawnOptions) string {
	fn := opts.SessionLastModel
	if fn == nil {
		fn = search.SessionLastModel
	}
	return strings.TrimSpace(fn(repoRoot, convID))
}

func spawnPickModelForRole(ctx context.Context, home, role, callerModel, source string, opts SpawnOptions) (string, string, error) {
	if opts.ModelPicker != nil {
		return spawnPickCustomModel(ctx, home, role, callerModel, source, opts)
	}
	cat, found, err := models.LoadCatalog(home)
	if err != nil {
		return "", "", fmt.Errorf("%w: load catalog: %v", ErrSpawnModelMissing, err)
	}
	if !found || len(cat.Entries) == 0 {
		return "", "", fmt.Errorf("%w: no cached model catalog (run `fyr models --refresh`)", ErrSpawnModelMissing)
	}
	pol, _, err := models.LoadPolicy(home)
	if err != nil {
		return "", "", fmt.Errorf("%w: load model policy: %v", ErrSpawnModelMissing, err)
	}
	pick, _, err := models.PickRoleFromCatalogForHome(ctx, cat, models.PickRoleOptions{
		Home:         home,
		ForceRefresh: false,
		CallerModel:  callerModel,
		Policy:       &pol,
	}, role, "")
	picked := strings.TrimSpace(pick.Model)
	if err != nil {
		return "", "", fmt.Errorf("%w: pick role %q: %v", ErrSpawnModelMissing, role, err)
	}
	if picked == "" {
		return "", "", fmt.Errorf("%w: pick role %q: empty model id", ErrSpawnModelMissing, role)
	}
	if spawnHasControlChar(picked) {
		return "", "", fmt.Errorf("%w: picked model for role %q contains control characters", ErrSpawnModelMissing, role)
	}
	return picked, source, nil
}

func spawnPickCustomModel(ctx context.Context, home, role, callerModel, source string, opts SpawnOptions) (string, string, error) {
	m, src, err := opts.ModelPicker(ctx, home, role, callerModel)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrSpawnModelMissing, err)
	}
	m = strings.TrimSpace(m)
	if m == "" {
		return "", "", fmt.Errorf("%w: empty model id", ErrSpawnModelMissing)
	}
	if spawnHasControlChar(m) {
		return "", "", fmt.Errorf("%w: picked model contains control characters", ErrSpawnModelMissing)
	}
	if src == "" {
		src = source
	}
	return m, src, nil
}
