package auto

import (
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
)

func TestAutoDiagnosticObsoleteBugDoesNotSuppressSignal(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := idleProject(t)
	now := runAt
	seedAutoKneeMetrics(t, home, root, now)

	r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
	var p Project
	task := r.pickProjectTask(root, &p, nil)
	if task == nil {
		t.Fatal("expected initial RetroLite task for diagnostic signal")
	}
	sigID := assertAutoDiagnosticLearningInput(t, r, root, &p, *task, home)

	// Add an obsolete bug citing sigID; it must NOT suppress the diagnostic trigger.
	po := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
	if _, err := brain.Add(po, brain.AddInput{
		Kind:   "bug",
		Title:  "Obsolete knee bug",
		Status: "obsolete",
		Body:   strings.NewReader("Signal: " + sigID + "\n"),
	}); err != nil {
		t.Fatalf("brain.Add obsolete bug: %v", err)
	}
	var p2 Project
	if got := r.pickProjectTask(root, &p2, nil); got == nil {
		t.Fatalf("obsolete bug citing %s erroneously suppressed diagnostic signal", sigID)
	}
}
