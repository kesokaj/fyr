package eval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
)

// TestEvalModelPlumbing verifies that Options.Model is threaded through newRow
// into the sandbox isolate.Config so agy receives --model and FYR_EVAL_MODEL on
// every session when set, and neither when unset (even if set on the host).
func TestEvalModelPlumbing(t *testing.T) {
	cases := []struct {
		name  string
		model string
	}{
		{name: "explicit model", model: "gemini-3-pro"},
		{name: "unset model keeps default", model: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(isolate.EvalModelEnv, "leaked-host-model")
			r := newRig(t)
			o := r.opts()
			o.Model = tc.model
			row := Row{ID: "m", Prompt: "turn 1", Prompt2: "turn 2", Check: "true", Grants: "named"}
			res, err := Run(t.Context(), o, []Row{row})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			r.clean(res)
			wantVerdict(t, one(t, res), StatusPass)
			if got := strings.TrimSpace(r.read("agy.n")); got != "2" {
				t.Fatalf("agy ran %q sessions, want 2", got)
			}
			for session := 1; session <= 2; session++ {
				raw := r.read(fmt.Sprintf("agy.args.%d", session))
				args := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
				assertModelArg(t, session, args, tc.model)
				env := envMap(r.read(fmt.Sprintf("agy.env.%d", session)))
				gotEnv, present := env[isolate.EvalModelEnv]
				if tc.model == "" {
					if present {
						t.Errorf("session %d: %s=%q present when model unset", session, isolate.EvalModelEnv, gotEnv)
					}
				} else if !present || gotEnv != tc.model {
					t.Errorf("session %d: %s = (%q, %v), want (%q, true)", session, isolate.EvalModelEnv, gotEnv, present, tc.model)
				}
			}
		})
	}
}

func TestEvalModelValidationRefusesInvalidAndInteractiveOnly(t *testing.T) {
	for _, bad := range []string{"bad;model", "-leading", "gemini-pro-orchestrator"} {
		t.Run(bad, func(t *testing.T) {
			r := newRig(t)
			o := r.opts()
			o.Model = bad
			row := named("m", "hi", "true")
			if _, err := Run(t.Context(), o, []Row{row}); err == nil {
				t.Fatalf("Run(Model=%q) succeeded, want validation refusal", bad)
			}
			if n := strings.TrimSpace(r.read("agy.n")); n != "" {
				t.Errorf("agy ran %q times for refused model %q", n, bad)
			}
		})
	}
}

func TestEvalUnpinnedModelFailsClosedUnderRestrictiveOrCorruptPolicy(t *testing.T) {
	t.Run("restrictive policy rejects omitted model", func(t *testing.T) {
		r := newRig(t)
		pol := models.DefaultPolicy()
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(r.home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		o := r.opts()
		o.Model = ""
		if _, err := Run(t.Context(), o, []Row{named("m", "hi", "true")}); !errors.Is(err, models.ErrPolicyBlocked) {
			t.Fatalf("Run(empty model, restrictive policy) = %v, want ErrPolicyBlocked", err)
		}
		if n := strings.TrimSpace(r.read("agy.n")); n != "" {
			t.Errorf("agy ran %q times for refused unpinned run", n)
		}
		// Must-pass: explicit allowed model succeeds.
		o.Model = "gemini-4-carbon-high"
		res, err := Run(t.Context(), o, []Row{named("m", "hi", "true")})
		if err != nil {
			t.Fatalf("Run(allowed model, restrictive policy) = %v, want nil", err)
		}
		r.clean(res)
	})

	t.Run("corrupt policy rejects omitted model", func(t *testing.T) {
		r := newRig(t)
		if err := os.MkdirAll(filepath.Join(r.home, harness.StateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.home, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		o := r.opts()
		o.Model = ""
		if _, err := Run(t.Context(), o, []Row{named("m", "hi", "true")}); err == nil {
			t.Fatal("Run(empty model, corrupt policy) = nil, want error")
		}
	})
}

func assertModelArg(t *testing.T, session int, args []string, want string) {
	t.Helper()
	var got []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--model" {
			if i+1 >= len(args) {
				t.Fatalf("session %d: dangling --model flag in argv %q", session, args)
			}
			got = append(got, args[i+1])
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--model=") {
			got = append(got, strings.TrimPrefix(args[i], "--model="))
		}
	}
	if want == "" {
		if len(got) != 0 {
			t.Errorf("session %d: unexpected --model %q in argv %q", session, got, args)
		}
		return
	}
	if len(got) != 1 || got[0] != want {
		t.Errorf("session %d: --model values = %q, want [%q] (argv=%q)", session, got, want, args)
	}
}
