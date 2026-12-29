package dream

import (
	"bufio"
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
)

// The arms of realRun and collectIn that their splits move into helpers,
// pinned before the splits (PLAN-2026-10-27-funclen Phase 7, D13). They use
// the package's existing test hooks (writeState, propose, forDream); no new
// one is added (D12).

func dreamLog(t *testing.T, f fixture) string {
	t.Helper()
	return read(t, filepath.Join(f.home, harness.StateDir, "dream.log"))
}

// A project whose checkout is gone, and one in use, are skipped and logged;
// with nothing dreamed, the run's own state write is the one that fails it.
func TestRunSkipsAndStateWriteAtFinish(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	gone := filepath.Join(t.TempDir(), "gone")
	o.Projects = func(string) ([]search.Project, error) {
		return []search.Project{{Root: gone, Name: "gone"}, project(f)}, nil
	}
	o.Active = func(string, search.Project, time.Time) string { return "a session open" }
	if err := Run(o); err != nil {
		t.Fatalf("run: %v", err)
	}
	log := dreamLog(t, f)
	for _, want := range []string{gone + " skip gone", f.root + " skip in use (a session open)"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}

	failHooks := *o.hooks
	failHooks.WriteState = func(string, []byte) error { return errors.New("disk full") }
	o.hooks = &failHooks
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Msg, "could not be saved") || !strings.Contains(ee.Msg, "disk full") {
		t.Fatalf("err = %v, want exit 2 naming the lost watermarks", err)
	}
}

// An answer the scanner or result parser cannot read fails with the reader's
// reason, not "invalid output".
func TestRunUnreadableAnswer(t *testing.T) {
	t.Parallel()
	// Direct oversize-line check exercises the exact 16 MiB scanner cap without
	// piping 17 MiB through /bin/sh and keepFailure redaction under -race.
	oversize := strings.Repeat("x", (16<<20)+1) + "\n"
	if got, err := answer(oversize); !errors.Is(err, bufio.ErrTooLong) || !strings.Contains(err.Error(), "output line too long or unreadable") || got != "" {
		t.Fatalf("answer(oversize) = (%q, %v), want output line too long or unreadable wrapping bufio.ErrTooLong", got, err)
	}
	if got, err := answer(agyResult(`{"proposals":[],"skills":[]}`, false)); err != nil || got != `{"proposals":[],"skills":[]}` {
		t.Fatalf("answer(valid) = (%q, %v), want empty JSON response with nil error", got, err)
	}

	// End-to-end Run check pins that an answer error logs its reason instead of
	// falling back to "invalid output".
	f := newFixture(t)
	scaffold(t, f)
	real := makeAgyLoginDir(t)
	bin, _ := makeFakeCLIBin(t, "agy", `{"event":"result","result":{"status":"ERROR","response":"x"}}`+"\n", 0)
	o := runOpts(f, &bytes.Buffer{})
	o.hooks = &dreamHooks{RealHome: real, LookPath: lookPathInDir(bin)}
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	log := dreamLog(t, f)
	if !strings.Contains(log, f.root+` fail CLI result status "ERROR"`) || strings.Contains(log, "invalid output") {
		t.Errorf("log:\n%s", log)
	}
}

// Proposals that cannot be stored fail the project, and its watermark stays.
// Stays serial in Phase 10A until Phase 10B wires Options.hooks.Propose in proposals_write.go.
func TestRunProposalWriteFails(t *testing.T) {
	f := newFixture(t)
	scaffold(t, f)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, canned, 0)
	old := propose
	propose = func(string, string, []brain.Proposal, time.Time) ([]string, error) {
		return nil, errors.New("store refused")
	}
	defer func() { propose = old }()
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if st, _ := readState(f.home); !st.Projects[f.root].IsZero() {
		t.Error("watermark advanced past unstored proposals")
	}
	if log := dreamLog(t, f); !strings.Contains(log, f.root+" fail ") || !strings.Contains(log, "store refused") {
		t.Errorf("log:\n%s", log)
	}
}

// A migrated project whose brain store cannot be read is an error naming
// the store. Stays serial in Phase 10A until Phase 10B wires Options.hooks.ForDream in collect.go/collect_sources.go.
func TestCollectBrainReadError(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.root, ".agents", "trail.jsonl"), "", fresh)
	old := forDream
	forDream = func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
		return brain.DreamInput{}, errors.New("locked")
	}
	defer func() { forDream = old }()
	_, err := collectIn(f.home, f.home, project(f), time.Time{}, now, maxPrompt)
	if err == nil || err.Error() != "reading the brain store: locked" {
		t.Errorf("err = %v", err)
	}
}

// Skills and the metrics summary never make a project changed; anything
// else after since does, and nothing blank is added.
func TestAdderChangedOnlyByNews(t *testing.T) {
	t.Parallel()

	since := now.Add(-time.Hour)
	c := &Collected{}
	add := c.adder(since)
	add(kindSkill, "skill", "s", now)
	add(kindMetrics, "metrics", "9", now)
	add(kindMemory, "memory/old.md", "m", since.Add(-time.Hour))
	add(kindMemory, "memory/blank.md", "  \n", now)
	if c.Changed || len(c.Inputs) != 3 {
		t.Fatalf("changed %v with %d inputs, want unchanged with 3", c.Changed, len(c.Inputs))
	}
	add(kindMemory, "memory/new.md", "m", now)
	if !c.Changed {
		t.Error("a memory after since did not mark the project changed")
	}
}
