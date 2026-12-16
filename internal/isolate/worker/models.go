package worker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/kesokaj/fyr/internal/models"
)

// checkModels is refusal 21: when the run names a model, in a
// Kickoff's Model: line or --model, every one must be allowed by
// models-policy.json (EvaluateModel in ModeHeadless) and listed by the host's
// agy models. A failed call, corrupt policy, or empty list refuses too: fail
// closed (D103 item 3, ADR-006). An unpinned run still loads models-policy.json
// and fails closed (ErrPolicyBlocked) when pol.RestrictsModels() is true;
// otherwise it makes no agy call.
func checkModels(ctx context.Context, o *Options, ks []Kickoff) error {
	pol, hasPol, err := models.LoadPolicy(o.Home)
	if err != nil {
		return fmt.Errorf("the model check: load models policy: %w", err)
	}
	if !hasNamedModel(o, ks) {
		if hasPol && pol.RestrictsModels() {
			return fmt.Errorf("the model check: %w: unpinned worker run is forbidden under restrictive models-policy.json; set Model: or --model to an allowed concrete model", models.ErrPolicyBlocked)
		}
		return nil
	}
	agy, err := exec.LookPath("agy")
	if err != nil {
		return errors.New("the model check runs the host's agy: agy not found on PATH")
	}
	ids, err := models.ListModels(ctx, agy)
	if err != nil {
		return fmt.Errorf("the model check: agy models: %v", err)
	}
	if len(ids) == 0 {
		return errors.New("the model check: agy models listed no model")
	}
	listed := make(map[string]bool, len(ids))
	for _, id := range ids {
		listed[id] = true
	}
	if err := resolveAutoModelsWithPolicy(o, ks, listed, ids, pol); err != nil {
		return err
	}
	return validateListedModelsWithPolicy(o, ks, listed, ids, pol)
}

func hasNamedModel(o *Options, ks []Kickoff) bool {
	if o.Model != "" {
		return true
	}
	for _, k := range ks {
		if k.Model != "" || k.JudgeModel != "" {
			return true
		}
	}
	return false
}

func validateListedModels(o *Options, ks []Kickoff, listed map[string]bool, ids []string) error {
	pol, _, err := models.LoadPolicy(o.Home)
	if err != nil {
		return fmt.Errorf("the model check: load models policy: %w", err)
	}
	return validateListedModelsWithPolicy(o, ks, listed, ids, pol)
}

func validateListedModelsWithPolicy(o *Options, ks []Kickoff, listed map[string]bool, ids []string, pol models.Policy) error {
	if pol.RestrictsModels() {
		if err := requirePinnedWorkerModels(o, ks); err != nil {
			return err
		}
	}
	all := strings.Join(ids, ", ")
	for _, k := range ks {
		if err := validateWorkerModel("the Kickoff "+k.Path+" names the model "+k.Model, k.Model, listed, all, pol); err != nil {
			return err
		}
		if err := validateWorkerModel("the Kickoff "+k.Path+" names the judge model "+k.JudgeModel, k.JudgeModel, listed, all, pol); err != nil {
			return err
		}
	}
	return validateWorkerModel("--model "+o.Model, o.Model, listed, all, pol)
}

func requirePinnedWorkerModels(o *Options, ks []Kickoff) error {
	if strings.TrimSpace(o.Model) != "" {
		return nil
	}
	if len(ks) == 0 {
		return fmt.Errorf("the model check: %w: unpinned worker run is forbidden under restrictive models-policy.json; set Model: or --model to an allowed concrete model", models.ErrPolicyBlocked)
	}
	for _, k := range ks {
		if strings.TrimSpace(k.Model) == "" {
			return fmt.Errorf("the model check: %w: Kickoff %s has no pinned Model: and --model is empty under restrictive models-policy.json; set Model: or --model to an allowed concrete model", models.ErrPolicyBlocked, k.Path)
		}
	}
	return nil
}

func validateWorkerModel(label, model string, listed map[string]bool, all string, pol models.Policy) error {
	if model == "" {
		return nil
	}
	if dec := pol.EvaluateModel(model, models.ModeHeadless); !dec.Allowed {
		return fmt.Errorf("%s: %w", label, dec.Err())
	}
	if !listed[model] {
		if strings.HasPrefix(label, "--model ") {
			return fmt.Errorf("%s: agy models does not list it: %s", label, all)
		}
		return fmt.Errorf("%s, which agy models does not list: %s", label, all)
	}
	return nil
}

// resolveAutoModels resolves Kickoffs with Model: "auto" (or empty when
// default/auto-pick applies) and Judge-Model: "auto" before preflight model
// verification, and rejects interactive-only orchestrator IDs in headless work.
func resolveAutoModels(o *Options, ks []Kickoff, listed map[string]bool, ids []string) error {
	pol, _, err := models.LoadPolicy(o.Home)
	if err != nil {
		return fmt.Errorf("the model check: load models policy: %w", err)
	}
	return resolveAutoModelsWithPolicy(o, ks, listed, ids, pol)
}

func resolveAutoModelsWithPolicy(o *Options, ks []Kickoff, listed map[string]bool, ids []string, pol models.Policy) error {
	wantAuto := strings.EqualFold(strings.TrimSpace(o.Model), "auto")
	for i := range ks {
		if err := resolveKickoffAutoModel(o.Home, &ks[i], wantAuto, listed, ids, pol); err != nil {
			return err
		}
	}
	return resolveOptionAutoModel(o, ks, listed, ids, pol)
}

func resolveKickoffAutoModel(home string, k *Kickoff, wantAuto bool, listed map[string]bool, ids []string, pol models.Policy) error {
	if models.IsInteractiveOnlyID(k.Model) {
		return fmtErrInteractiveModel(k.Path, k.Model)
	}
	if models.IsInteractiveOnlyID(k.JudgeModel) {
		return fmtErrInteractiveModel(k.Path, k.JudgeModel)
	}
	if strings.EqualFold(strings.TrimSpace(k.Model), "auto") || (wantAuto && k.Model == "") {
		picked, _, err := models.PickAutoModelForScope(home, k.Files, k.Text, listed, ids)
		if err != nil {
			return err
		}
		if dec := pol.EvaluateModel(picked, models.ModeHeadless); !dec.Allowed {
			return fmt.Errorf("the Kickoff %s auto-picked model %s: %w", k.Path, picked, dec.Err())
		}
		k.Model = picked
	}
	if strings.EqualFold(strings.TrimSpace(k.JudgeModel), "auto") {
		k.JudgeModel = "" // let runJudge pick cross-family dynamically
	}
	return nil
}

func resolveOptionAutoModel(o *Options, ks []Kickoff, listed map[string]bool, ids []string, pol models.Policy) error {
	if models.IsInteractiveOnlyID(o.Model) {
		return fmtErrInteractiveModel("--model", o.Model)
	}
	if !strings.EqualFold(strings.TrimSpace(o.Model), "auto") {
		return nil
	}
	var sample Kickoff
	if len(ks) > 0 {
		sample = ks[0]
	}
	picked, _, err := models.PickAutoModelForScope(o.Home, sample.Files, sample.Text, listed, ids)
	if err != nil {
		return err
	}
	if dec := pol.EvaluateModel(picked, models.ModeHeadless); !dec.Allowed {
		return fmt.Errorf("--model auto picked %s: %w", picked, dec.Err())
	}
	o.Model = picked
	return nil
}

func fmtErrInteractiveModel(where, model string) error {
	if where == "--model" {
		return fmt.Errorf("%w: --model %s: interactive orchestrator cannot run headless; use --model auto or a concrete builder model", models.ErrPolicyBlocked, model)
	}
	return fmt.Errorf("%w: the Kickoff %s names %s, which is an interactive orchestrator and cannot run headless; use Model: auto or a concrete builder model", models.ErrPolicyBlocked, where, model)
}
