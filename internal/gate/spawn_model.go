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
	modelPol, _, err := models.LoadPolicy(home)
	if err != nil {
		return "", "", fmt.Errorf("%w: load model policy: %v", ErrSpawnModelMissing, err)
	}
	if strings.TrimSpace(opts.Model) != "" || spawnHasControlChar(opts.Model) {
		id, err := spawnRequireAllowedModel(home, modelPol, "--model", opts.Model)
		if err != nil {
			return "", "", err
		}
		return id, "flag", nil
	}
	lastModel := spawnReadLastModel(repoRoot, convID, opts)
	if roleFlag := strings.TrimSpace(opts.Role); roleFlag != "" {
		return spawnPickModelForRole(ctx, home, modelPol, roleFlag, lastModel, "role:"+roleFlag, opts)
	}
	return spawnResolveModelByPolicy(ctx, home, pol, modelPol, lastModel, opts)
}

func spawnResolveModelByPolicy(ctx context.Context, home string, pol conversations.EffectiveContinuationPolicy, modelPol models.Policy, lastModel string, opts SpawnOptions) (string, string, error) {
	defaultRole := strings.TrimSpace(pol.DefaultRole)
	if defaultRole == "" {
		defaultRole = conversations.DefaultContinuationRole
	}
	switch strings.ToLower(strings.TrimSpace(pol.ModelPolicy)) {
	case "", "inherit":
		id, dec, err := spawnResolveHeadlessModel(home, modelPol, lastModel)
		if err != nil {
			return "", "", fmt.Errorf("%w: inherit: %w", ErrSpawnModelMissing, err)
		}
		if dec.Allowed {
			return id, "inherit", nil
		}
		return spawnPickModelForRole(ctx, home, modelPol, defaultRole, "", "pick:"+defaultRole, opts)
	case "pick":
		return spawnPickModelForRole(ctx, home, modelPol, defaultRole, lastModel, "pick:"+defaultRole, opts)
	case "explicit":
		if strings.TrimSpace(pol.DefaultModel) != "" || spawnHasControlChar(pol.DefaultModel) {
			id, err := spawnRequireAllowedModel(home, modelPol, "default_model", pol.DefaultModel)
			if err != nil {
				return "", "", err
			}
			return id, "default_model", nil
		}
		return "", "", fmt.Errorf("%w: model_policy=explicit requires --model or default_model", ErrSpawnModelMissing)
	default:
		return "", "", fmt.Errorf("%w: unknown model_policy %q", ErrSpawnModelMissing, pol.ModelPolicy)
	}
}

func spawnResolveHeadlessModel(home string, modelPol models.Policy, raw string) (string, models.ModelPolicyDecision, error) {
	if spawnHasControlChar(raw) || models.HasUnsafePolicyRune(raw) {
		return "", modelPol.EvaluateModel(raw, models.ModeHeadless), nil
	}
	id := strings.TrimSpace(raw)
	if id != "" && strings.TrimSpace(home) != "" {
		cat, ok, err := models.LoadCatalog(home)
		if err != nil {
			return "", models.ModelPolicyDecision{}, fmt.Errorf("load model catalog: %w", err)
		}
		if ok {
			id = models.ResolveCatalogModelID(cat, id)
		}
	}
	dec := modelPol.EvaluateModel(id, models.ModeHeadless)
	if !dec.Allowed {
		return id, dec, nil
	}
	if !models.ModelIDRe.MatchString(id) {
		return "", models.ModelPolicyDecision{
			Model:  id,
			Rule:   "invalid_model",
			Reason: fmt.Sprintf("model ID %q does not match valid model ID format", id),
		}, nil
	}
	return id, dec, nil
}

func spawnEvalHeadlessModel(home string, modelPol models.Policy, raw string) (string, models.ModelPolicyDecision) {
	id, dec, err := spawnResolveHeadlessModel(home, modelPol, raw)
	if err != nil {
		return "", models.ModelPolicyDecision{
			Model:  "",
			Rule:   "catalog_error",
			Reason: err.Error(),
		}
	}
	return id, dec
}

func spawnRequireAllowedModel(home string, modelPol models.Policy, label, raw string) (string, error) {
	if spawnHasControlChar(raw) {
		return "", fmt.Errorf("%w: %s: model contains control characters", ErrSpawnModelMissing, label)
	}
	id, dec, err := spawnResolveHeadlessModel(home, modelPol, raw)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrSpawnModelMissing, label, err)
	}
	if !dec.Allowed {
		return "", fmt.Errorf("%w: %s %q: %w", ErrSpawnModelMissing, label, strings.TrimSpace(raw), dec.Err())
	}
	return id, nil
}

func spawnReadLastModel(repoRoot, convID string, opts SpawnOptions) string {
	fn := opts.SessionLastModel
	if fn == nil {
		fn = search.SessionLastModel
	}
	return strings.TrimSpace(fn(repoRoot, convID))
}

func spawnPickModelForRole(ctx context.Context, home string, modelPol models.Policy, role, callerModel, source string, opts SpawnOptions) (string, string, error) {
	if opts.ModelPicker != nil {
		return spawnPickCustomModel(ctx, home, modelPol, role, callerModel, source, opts)
	}
	cat, found, err := models.LoadCatalog(home)
	if err != nil {
		return "", "", fmt.Errorf("%w: load catalog: %v", ErrSpawnModelMissing, err)
	}
	if !found || len(cat.Entries) == 0 {
		return "", "", fmt.Errorf("%w: no cached model catalog (run `fyr models --refresh`)", ErrSpawnModelMissing)
	}
	pick, _, err := models.PickRoleFromCatalogForHome(ctx, cat, models.PickRoleOptions{
		Home:         home,
		ForceRefresh: false,
		CallerModel:  callerModel,
		Policy:       &modelPol,
	}, role, "")
	picked := strings.TrimSpace(pick.Model)
	if err != nil {
		return "", "", fmt.Errorf("%w: pick role %q: %v", ErrSpawnModelMissing, role, err)
	}
	if picked == "" {
		return "", "", fmt.Errorf("%w: pick role %q: empty model id", ErrSpawnModelMissing, role)
	}
	if spawnHasControlChar(pick.Model) {
		return "", "", fmt.Errorf("%w: picked model for role %q contains control characters", ErrSpawnModelMissing, role)
	}
	if !models.ModelIDRe.MatchString(picked) {
		return "", "", fmt.Errorf("%w: picked model %q for role %q is invalid", ErrSpawnModelMissing, picked, role)
	}
	return picked, source, nil
}

func spawnPickCustomModel(ctx context.Context, home string, modelPol models.Policy, role, callerModel, source string, opts SpawnOptions) (string, string, error) {
	m, src, err := opts.ModelPicker(ctx, home, role, callerModel)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrSpawnModelMissing, err)
	}
	if strings.TrimSpace(m) == "" {
		return "", "", fmt.Errorf("%w: empty model id", ErrSpawnModelMissing)
	}
	id, err := spawnRequireAllowedModel(home, modelPol, "picked model", m)
	if err != nil {
		return "", "", err
	}
	if src == "" {
		src = source
	}
	return id, src, nil
}
