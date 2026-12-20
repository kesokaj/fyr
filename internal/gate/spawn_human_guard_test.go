package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestSpawnHumanPlanAndDBErrorGuards(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)

	t.Run("top-level Decisions Open row blocks auto-spawn", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-decisions-open"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Decisions\n\n- **Open**: choose deployment region\n\n## Phases\n\n### Phase 1 (who: AI)\n- [ ] implement feature\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 1.")
		if !strings.Contains(got, "Open:") {
			t.Fatalf("guard = %q, want Open: block", got)
		}
	})

	t.Run("nested ### heading under ## Phase (who: user) preserves parent who: user", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-nested-h3"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phase 1 (who: AI)\n- [x] done\n\n## Phase 2 (who: user)\n\n### Tasks\n- [ ] approve production cutover\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 2.")
		if !strings.Contains(got, "who: user") {
			t.Fatalf("guard = %q, want who: user block", got)
		}
	})

	t.Run("nested ### heading after checked box under ## Phase (who: user) preserves parent guard", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-nested-h3-checked"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phase 1 (who: AI)\n- [x] done\n\n## Phase 2 (who: user)\n- [x] pre-check complete\n\n### Subtasks\n- [ ] approve production cutover\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 2.")
		if !strings.Contains(got, "who: user") {
			t.Fatalf("guard = %q, want who: user block", got)
		}
	})

	t.Run("nested ### heading after checked box under ## Phase with fenced /fyr-release preserves parent guard", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-nested-h3-release"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phase 2 — Release\n```bash\n/fyr-release v11.10.0\n```\n- [x] verify gate\n\n### Cutover\n- [ ] push release tag\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 2.")
		if !strings.Contains(got, "/fyr-release") {
			t.Fatalf("guard = %q, want /fyr-release block", got)
		}
	})

	t.Run("fenced /fyr-release inside next open phase blocks auto-spawn", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-fenced-rel"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phases\n\n### Phase 1 (who: AI)\n- [ ] cut release\n```bash\n/fyr-release v1.2.3\n```\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 1.")
		if !strings.Contains(got, "/fyr-release") {
			t.Fatalf("guard = %q, want /fyr-release block", got)
		}
	})

	t.Run("date-only PLAN ID without HHMM is matched and guarded", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-10-29-alpha-release"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phases\n\n### Phase 1 (who: user)\n- [ ] sign off\n")
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Continue "+id+" next phase.")
		if !strings.Contains(got, "who: user") {
			t.Fatalf("guard = %q, want date-only PLAN ID block", got)
		}
	})

	t.Run("Never clause inside who: AI phase does not false-positive", func(t *testing.T) {
		home := t.TempDir()
		id := "PLAN-2026-12-19-1200-ai-with-never"
		spawnTestAddPlan(t, home, repo, id, "Test plan", "## Phases\n\n### Phase 1 (who: AI)\nNever: run /fyr-release or touch a who: user box or Open: row.\n- [ ] run unit tests\n")
		if got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute "+id+" Phase 1."); got != "" {
			t.Fatalf("guard = %q, want empty (allowed)", got)
		}
	})

	t.Run("corrupt brain.db fails closed when kickoff references a PLAN ID", func(t *testing.T) {
		home := t.TempDir()
		dbPath := filepath.Join(home, filepath.FromSlash(harness.StateDir), "brain.db")
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, []byte("not-a-sqlite-database"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := spawnCheckHumanOrReleaseGuard(home, repo, "Execute PLAN-2026-12-19-1200-broken Phase 1.")
		if !strings.Contains(got, "cannot inspect referenced plan") {
			t.Fatalf("guard on corrupt brain.db = %q, want fail-closed error", got)
		}
	})
}
