package auto

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
)

// All dreaming classes render valid Kickoff templates.
func TestTasksKickoffTemplates(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		class      string
		entries    []string
		id         string
		count      int
		wantFiles  string
		wantSubstr string
	}{
		{ClassMemoryConsolidation, nil, "", 12, "Files:\n", "12 memory record(s)"},
		{ClassRetroLite, nil, "", 3, "Files:\n", "3 redacted conversation(s) using ONLY the redacted learning input and SessionDigest"},
		{ClassMemoryCandidates, nil, "", 3, "Files:\n", "3 redacted conversation(s) using ONLY the redacted learning input and SessionDigest"},
		{ClassDistill, []string{".agents/skills/auto-distilled/"}, "", 4, "Files: .agents/skills/auto-distilled/\n", "4 sessions"},
		{ClassMissingSkill, nil, "PROPOSAL-2026-11-01-1000-missing-skill", 1, "Files:\n", "skills.sh"},
		{ClassHarnessEdit, []string{"skills/foo/"}, "PROPOSAL-2026-11-01-1000-harness", 1, "Files: skills/foo/\n", "Apply the queued harness proposal"},
	}

	for _, tc := range cases {
		task, err := prepareTask(tc.class, tc.entries, tc.id, tc.count)
		if err != nil {
			t.Fatalf("prepareTask(%s): %v", tc.class, err)
		}
		k, err := buildKickoff(now, task)
		if err != nil {
			t.Fatalf("buildKickoff(%s): %v", tc.class, err)
		}
		if !strings.Contains(k.Text, tc.wantFiles) {
			t.Errorf("%s Kickoff missing %q:\n%s", tc.class, tc.wantFiles, k.Text)
		}
		if !strings.Contains(k.Text, tc.wantSubstr) {
			t.Errorf("%s Kickoff missing %q:\n%s", tc.class, tc.wantSubstr, k.Text)
		}
		if !strings.Contains(k.Text, ".agents/scratch/agents/auto-drafts.jsonl") {
			t.Errorf("%s Kickoff missing drafts path:\n%s", tc.class, k.Text)
		}
	}
}

// Each of the seven learning classes triggers when its condition holds.
func TestTasksTriggers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

	t.Run("memory-consolidation", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		bo := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
		for i := 1; i <= 10; i++ {
			if _, err := brain.MemoryAdd(bo, brain.MemoryEntry{
				Type: "project", Name: fmt.Sprintf("mem-%02d", i), Description: "note",
			}, strings.NewReader("fact")); err != nil {
				t.Fatal(err)
			}
		}
		r := &run{o: Options{Home: home, Now: func() time.Time { return now }}, cfg: Config{}}
		var p Project
		task := r.pickProjectTask(root, &p, nil)
		if task == nil || task.Class != ClassMemoryConsolidation || task.Count != 10 {
			t.Fatalf("got task %+v, want memory-consolidation count 10", task)
		}
	})

	t.Run("retro-lite-then-memory-candidates", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		convDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "session-1", ".system_generated", "logs")
		if err := os.MkdirAll(convDir, 0o700); err != nil {
			t.Fatal(err)
		}
		convFile := filepath.Join(convDir, "transcript.jsonl")
		if err := os.WriteFile(convFile, []byte(`{"role":"user","content":"working in `+root+`"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
		var p Project
		task := r.pickProjectTask(root, &p, nil)
		if task == nil || task.Class != ClassRetroLite || task.Count != 1 {
			t.Fatalf("first run: got %+v, want retro-lite count 1", task)
		}
		// Simulate retro-lite completing: on the next run, memory-candidates triggers.
		p.LastClass = ClassRetroLite
		p.LastRetroLite = now
		p.PendingMemoryCandidates = 1
		task2 := r.pickProjectTask(root, &p, nil)
		if task2 == nil || task2.Class != ClassMemoryCandidates || task2.Count != 1 {
			t.Fatalf("run after retro-lite: got %+v, want memory-candidates count 1", task2)
		}
		// Without a matching conversation in window, memory-candidates does not trigger.
		if err := os.Chtimes(convFile, now, now); err != nil {
			t.Fatal(err)
		}
		p.LastMemoryCandidates = now.Add(time.Hour)
		if task3 := r.pickProjectTask(root, &p, nil); task3 != nil {
			t.Fatalf("empty conversations still triggered memory-candidates: %+v", task3)
		}
	})

	t.Run("missing-skill", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
		id, err := brain.Add(g, brain.AddInput{
			Kind:    "proposal",
			Title:   "Missing skill: openapi-lint",
			Project: root,
			Body:    strings.NewReader("missing-skill: openapi-lint\nNeed an OpenAPI linter skill."),
		})
		if err != nil {
			t.Fatal(err)
		}
		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
		var p Project
		task := r.pickProjectTask(root, &p, nil)
		if task == nil || task.Class != ClassMissingSkill || task.ID != id {
			t.Fatalf("got %+v, want missing-skill with ID %s", task, id)
		}
	})

	t.Run("distill", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		writeFakeMetricsDB(t, home, root, []string{"search,record", "search,record", "search,record"}, []int{0, 0, 0})
		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
		var p Project
		task := r.pickProjectTask(root, &p, nil)
		if task == nil || task.Class != ClassDistill || task.Count != 3 || len(task.Kept) != 1 || !strings.HasPrefix(task.Kept[0], ".agents/skills/auto-distilled-") {
			t.Fatalf("got %+v, want distill count 3", task)
		}
	})
}

func writeFakeMetricsDB(t *testing.T, home, root string, verbs []string, frictions []int) {
	t.Helper()
	mp := metrics.Path(home)
	s, err := metrics.Open(mp)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", search.DSN(mp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	start := time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC).UnixMilli()
	for i := range verbs {
		sid := fmt.Sprintf("sess-%d", i)
		if _, err := db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES(?, 'agy', ?, ?, ?)`,
			sid, root, start+int64(i*60000), start+int64((i+1)*60000)); err != nil {
			t.Fatal(err)
		}
		for n, v := range strings.Split(verbs[i], ",") {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			ext := fmt.Sprintf("step-v-%d", n)
			if _, err := db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES(?, ?, ?, 'tool', 'Bash')`,
				sid, ext, start+int64(n*1000)); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES(?, ?, ?, ?)`,
				sid, ext, n, v); err != nil {
				t.Fatal(err)
			}
		}
		for f := 0; f < frictions[i]; f++ {
			ext := fmt.Sprintf("step-f-%d", f)
			if _, err := db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool, denied) VALUES(?, ?, ?, 'tool', 'Bash', 1)`,
				sid, ext, start+int64(10000+f*1000)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Learning task inputs written to .agents/scratch/auto-input/context.md pass
// through the dream's redactor first (R8 8.3, D19 item 2) and are removed
// after the worker finishes.
func TestTasksRedactedLearningInput(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := initGitRepo(t)
	writeTree(t, root, ".gitignore", ".agents/scratch/\n")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

	tok := "ghp_" + strings.Repeat("Z", 36)
	bo := brain.Options{Home: home, Dir: root, Now: func() time.Time { return now }}
	if _, err := brain.MemoryAdd(bo, brain.MemoryEntry{
		Type: "project", Name: "has-secret", Description: "note with secret",
	}, strings.NewReader("never leak "+tok+" to the model")); err != nil {
		t.Fatal(err)
	}
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return now }}
	if _, err := brain.MemoryAdd(g, brain.MemoryEntry{
		Type: "feedback", Name: "global-rule", Description: "always vet",
	}, strings.NewReader("run go vet before commit")); err != nil {
		t.Fatal(err)
	}
	if _, err := brain.Add(g, brain.AddInput{
		Kind: "proposal", Title: "Proposal with secret", Project: root,
		Body: strings.NewReader("proposal token " + tok),
	}); err != nil {
		t.Fatal(err)
	}
	writeFakeMetricsDB(t, home, root, []string{"search,record"}, []int{1})
	convDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c1", ".system_generated", "logs")
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(convDir, "transcript.jsonl"), []byte(`{"project":"`+root+`","text":"token `+tok+`"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{}}
	var p Project
	task := Task{Class: ClassRetroLite, Outcome: OutcomeDrafts, DraftsOnly: true, Count: 1}
	if _, err := r.writeLearningInputPlan(root, &p, task, r.sweepConversationCutoff()); err != nil {
		t.Fatalf("writeLearningInputPlan: %v", err)
	}
	inPath := filepath.Join(root, ".agents", "scratch", "auto-input", "context.md")
	data, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", inPath, err)
	}
	if strings.Contains(string(data), tok) {
		t.Errorf("secret survived redaction in learning input:\n%s", string(data))
	}
	if !strings.Contains(string(data), "[redacted by fyr]") {
		t.Errorf("expected [redacted by fyr] in learning input:\n%s", string(data))
	}
	for _, want := range []string{"## Metric numbers", "## Trajectory digest", "## Global memory records", "MEMORY-global-rule", "kind ", "validity "} {
		if !strings.Contains(string(data), want) {
			t.Errorf("expected %q in learning input:\n%s", want, string(data))
		}
	}
	cleanLearningInput(root)
	if _, err := os.Stat(inPath); !os.IsNotExist(err) {
		t.Errorf("cleanLearningInput left %s", inPath)
	}
	k, err := writeKickoff(home, now, task)
	if err != nil {
		t.Fatalf("writeKickoff: %v", err)
	}
	cutoff, err := r.prepareLearningWorker(root, &p, task, k.Path)
	if err != nil {
		t.Fatalf("prepareLearningWorker: %v", err)
	}
	kData, err := os.ReadFile(k.Path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", k.Path, err)
	}
	if !strings.Contains(string(kData), "## Redacted learning input") || !strings.Contains(string(kData), "## Conversation c1") || !strings.Contains(string(kData), "=====") || strings.Contains(string(kData), tok) {
		t.Errorf("Kickoff missing fenced redacted conversation or leaked value:\n%s", string(kData))
	}
	// After retro-lite finishes and advances p.LastRetroLite, memory-candidates
	// on the next sweep still receives the conversation via p.LastMemoryCandidates.
	r.recordLearningProgress(&p, task, cutoff)
	mcTask := Task{Class: ClassMemoryCandidates, Outcome: OutcomeDrafts, DraftsOnly: true, Count: p.PendingMemoryCandidates}
	mcPlan, err := r.writeLearningInputPlan(root, &p, mcTask, r.sweepConversationCutoff())
	if err != nil {
		t.Fatalf("writeLearningInputPlan(memory-candidates): %v", err)
	}
	if !strings.Contains(mcPlan.payload, "## Conversation c1") {
		t.Errorf("memory-candidates after retro-lite lost conversation:\n%s", mcPlan.payload)
	}
	r.recordLearningProgress(&p, mcTask, cutoff)
	if p.PendingMemoryCandidates != 0 || p.LastMemoryCandidates.IsZero() {
		t.Errorf("after memory-candidates progress: %+v", p)
	}
	cleanLearningInput(root)
}

func TestDreamingOnlyClassSet(t *testing.T) {
	t.Parallel()

	want := map[string]bool{
		ClassMemoryConsolidation: true,
		ClassRetroLite:           true,
		ClassMemoryCandidates:    true,
		ClassDistill:             true,
		ClassMissingSkill:        true,
		ClassHarnessEdit:         true,
	}
	if len(classOrder) != len(want) {
		t.Fatalf("classOrder has %d classes, want %d: %+v", len(classOrder), len(want), classOrder)
	}
	for _, c := range classOrder {
		if !want[c.Name] {
			t.Errorf("unexpected class %q in classOrder", c.Name)
		}
		if c.Outcome == "applied" || c.Outcome == "eval" {
			t.Errorf("class %q has non-dreaming outcome %q", c.Name, c.Outcome)
		}
	}
	for _, removed := range []string{
		"spec-drift", "doc-drift", "onboarding",
		"context-adequacy", "scaffold-drift", "eval-rerun", "mini-audit",
	} {
		if _, ok := lookupClass(removed); ok {
			t.Errorf("deleted class %q still present in classOrder", removed)
		}
	}
}

func TestDistillRouting(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

	t.Run("harness-checkout-eval-gate", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		writeFakeMetricsDB(t, home, root, []string{"search,record", "search,record", "search,record"}, []int{0, 0, 0})
		r := &run{o: Options{Home: home, RealHome: home, Repo: root, Now: func() time.Time { return now }}, cfg: Config{}}
		var p Project
		task := r.triggerProjectClass(root, &p, ClassDistill, nil)
		if task == nil || task.Class != ClassDistill || task.Outcome != OutcomeEvalGate || len(task.Kept) != 1 || !strings.HasPrefix(task.Kept[0], "skills/auto-distilled-") {
			t.Fatalf("harness distill = %+v, want OutcomeEvalGate and skills/auto-distilled-*", task)
		}
	})

	t.Run("consumer-project-proposal", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		other := initGitRepo(t)
		writeFakeMetricsDB(t, home, root, []string{"search,record", "search,record", "search,record"}, []int{0, 0, 0})
		r := &run{o: Options{Home: home, RealHome: home, Repo: other, Now: func() time.Time { return now }}, cfg: Config{}}
		var p Project
		task := r.triggerProjectClass(root, &p, ClassDistill, nil)
		if task == nil || task.Class != ClassDistill || task.Outcome != OutcomeProposal || len(task.Kept) != 1 || !strings.HasPrefix(task.Kept[0], ".agents/skills/auto-distilled-") {
			t.Fatalf("consumer distill = %+v, want OutcomeProposal and .agents/skills/auto-distilled-*", task)
		}
	})
}

func TestLearningInputHardeningAndCutoff(t *testing.T) {
	t.Parallel()

	t.Run("non-gitignored-skips-context-and-symlink-fails-closed", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return runAt }}, cfg: Config{}}
		task := Task{Class: ClassRetroLite, Outcome: OutcomeDrafts, DraftsOnly: true, Count: 1}
		if _, err := r.writeLearningInputPlan(root, &Project{}, task, r.sweepConversationCutoff()); err != nil {
			t.Fatalf("writeLearningInputPlan(non-ignored): %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, ".agents", "scratch", "auto-input", "context.md")); !os.IsNotExist(err) {
			t.Errorf("non-gitignored repo wrote context.md: err=%v", err)
		}
		writeTree(t, root, ".gitignore", ".agents/scratch/\n")
		if err := os.MkdirAll(filepath.Join(root, ".agents"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(root, ".agents", "scratch")); err != nil {
			t.Fatal(err)
		}
		if _, err := r.writeLearningInputPlan(root, &Project{}, task, r.sweepConversationCutoff()); err == nil {
			t.Errorf("expected symlinked .agents/scratch to fail closed")
		}
	})

	t.Run("redact-jsonl-utf8-longest-prefix-and-conv-reserve", func(t *testing.T) {
		t.Parallel()
		tok := "gh" + "p_" + strings.Repeat("Q", 36)
		escaped := marshalRedactedJSON(func() (any, error) {
			return map[string]string{"v": "x\u003d\"y\" " + tok}, nil
		})
		if strings.Contains(escaped, tok) {
			t.Errorf("marshalRedactedJSON leaked secret: %s", escaped)
		}
		realHome := "/home/op"
		scratchHome := "/home/op/scratch"
		scrubbed := scrubHomeAndRedact("path "+scratchHome+"/a and "+realHome+"/b "+strings.Repeat("é", 25000), realHome, scratchHome)
		if strings.Contains(scrubbed, "/scratch") || strings.ContainsRune(scrubbed, '\uFFFD') {
			t.Errorf("longest-prefix or UTF-8 truncation failed: containsScratch=%v", strings.Contains(scrubbed, "/scratch"))
		}
		home := t.TempDir()
		root := initGitRepo(t)
		writeTree(t, root, ".gitignore", ".agents/scratch/\n")
		bo := brain.Options{Home: home, Dir: root, Now: func() time.Time { return runAt }}
		for i := 0; i < 6; i++ {
			if _, err := brain.MemoryAdd(bo, brain.MemoryEntry{
				Type: "project", Name: fmt.Sprintf("huge-%d", i), Description: "fill non-conv budget",
			}, strings.NewReader(strings.Repeat("M", 8192))); err != nil {
				t.Fatal(err)
			}
		}
		convDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-keep", ".system_generated", "logs")
		if err := os.MkdirAll(convDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(convDir, "transcript.jsonl"), []byte(`{"cwd":"`+root+`","msg":"KEEP_CONVERSATION_MARKER"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return runAt }}, cfg: Config{}}
		task := Task{Class: ClassRetroLite, Outcome: OutcomeDrafts, DraftsOnly: true, Count: 1}
		got, err := r.writeLearningInputPlan(root, &Project{}, task, r.sweepConversationCutoff())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got.payload, "KEEP_CONVERSATION_MARKER") {
			t.Errorf("conversations starved despite 16 KiB reserve")
		}
		k, err := writeKickoff(home, runAt, task)
		if err != nil {
			t.Fatal(err)
		}
		if err := appendKickoffInput(k.Path, strings.Repeat("é", 40000)); err != nil {
			t.Fatal(err)
		}
		kBytes, err := os.ReadFile(k.Path)
		if err != nil {
			t.Fatal(err)
		}
		kStr := string(kBytes)
		if len(kBytes) > 60<<10 {
			t.Errorf("appendKickoffInput wrote %d bytes, want <= %d", len(kBytes), 60<<10)
		}
		if strings.ContainsRune(kStr, '\uFFFD') || strings.Count(kStr, "=====") < 2 {
			t.Errorf("appendKickoffInput broke UTF-8 or fence markers (count=%d)", strings.Count(kStr, "====="))
		}
	})

	t.Run("sibling-prefix-rejected-and-cutoff-captured-at-start", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := initGitRepo(t)
		sibling := root + "-sibling"
		tStart := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
		now := tStart
		conv1Dir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c-old", ".system_generated", "logs")
		conv2Dir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c-new", ".system_generated", "logs")
		sibDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c-sib", ".system_generated", "logs")
		for _, d := range []string{conv1Dir, conv2Dir, sibDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		f1 := filepath.Join(conv1Dir, "transcript.jsonl")
		f2 := filepath.Join(conv2Dir, "transcript.jsonl")
		fSib := filepath.Join(sibDir, "transcript.jsonl")
		_ = os.WriteFile(f1, []byte(`{"cwd":"`+root+`","n":1}`+"\n"), 0o600)
		_ = os.WriteFile(f2, []byte(`{"cwd":"`+root+`","n":2}`+"\n"), 0o600)
		_ = os.WriteFile(fSib, []byte(`{"cwd":"`+sibling+`"}`+"\n"), 0o600)
		_ = os.Chtimes(f1, tStart.Add(-90*time.Minute), tStart.Add(-90*time.Minute))
		// Modified at T_start - 50m: not yet idle (1h) when worker starts at T_start.
		_ = os.Chtimes(f2, tStart.Add(-50*time.Minute), tStart.Add(-50*time.Minute))
		_ = os.Chtimes(fSib, tStart.Add(-90*time.Minute), tStart.Add(-90*time.Minute))

		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return now }}, cfg: Config{ConversationIdle: "1h"}}
		var p Project
		task := Task{Class: ClassRetroLite, Outcome: OutcomeDrafts, DraftsOnly: true, Count: 1}
		cutoff, err := r.prepareLearningWorker(root, &p, task, "")
		if err != nil {
			t.Fatal(err)
		}
		// Advance clock 20 minutes during worker execution, then record progress.
		now = tStart.Add(20 * time.Minute)
		r.recordLearningProgress(&p, task, cutoff)
		convs := r.conversationsSince(root, p.LastRetroLite)
		if len(convs) != 1 || convs[0].label != "c-new" {
			t.Errorf("conversations after worker advance = %+v, want [c-new] only (no drop, no sibling)", convs)
		}
	})
}

func TestProjectPassCacheSharesAndCleans(t *testing.T) {
	t.Parallel()

	home, root := t.TempDir(), initGitRepo(t)
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt }}
	if _, err := brain.Add(g, brain.AddInput{Kind: "proposal", Status: "queued", Project: root, Title: "p1", Body: strings.NewReader("b")}); err != nil {
		t.Fatal(err)
	}
	convDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "c-pass", ".system_generated", "logs")
	_ = os.MkdirAll(convDir, 0o700)
	trPath := filepath.Join(convDir, "transcript.jsonl")
	_ = os.WriteFile(trPath, []byte(`{"cwd":"`+root+`"}`+"\n"), 0o600)
	_ = os.Chtimes(trPath, runAt.Add(-2*time.Hour), runAt.Add(-2*time.Hour))
	r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return runAt }}, cfg: Config{ConversationIdle: "1h"}}
	endPass := r.beginProjectPass(root)
	defer endPass()
	s1, c1 := r.sweepMetricsSnapshot()
	s2, c2 := r.sweepMetricsSnapshot()
	defer c1()
	defer c2()
	if tmps, _ := filepath.Glob(filepath.Join(filepath.Dir(metrics.Path(home)), "auto-metrics-*")); s1 == nil || s1 != s2 || len(tmps) != 1 {
		t.Fatalf("metrics snapshot s1=%v s2=%v tmps=%v", s1, s2, tmps)
	}
	convs1 := r.conversationsSince(root, time.Time{})
	_ = os.Remove(trPath)
	if convs2 := r.conversationsSince(root, time.Time{}); len(convs1) != 1 || len(convs2) != 1 {
		t.Fatalf("cached convs = %d / %d, want 1 / 1", len(convs1), len(convs2))
	}
	p1, err1 := r.sweepOpenProposals()
	_, _ = brain.Add(g, brain.AddInput{Kind: "proposal", Status: "queued", Project: root, Title: "p2", Body: strings.NewReader("b")})
	if p2, err2 := r.sweepOpenProposals(); err1 != nil || err2 != nil || len(p1) != 1 || len(p2) != 1 {
		t.Fatalf("cached proposals = (%d,%v) / (%d,%v)", len(p1), err1, len(p2), err2)
	}
	r.finishPassMetrics()
	if tmps, _ := filepath.Glob(filepath.Join(filepath.Dir(metrics.Path(home)), "auto-metrics-*")); len(tmps) != 0 {
		t.Fatalf("tempdirs left = %v", tmps)
	}
}

func TestTasksSelfReferentialLogFilterAndGlobalMemories(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	realHome := t.TempDir()
	root := t.TempDir()
	brainDir := filepath.Join(realHome, ".gemini", "antigravity-cli", "brain")
	writeConv := func(id, body string) {
		p := filepath.Join(brainDir, id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := runAt.Add(-2 * time.Hour)
		_ = os.Chtimes(p, ts, ts)
	}
	writeConv("conv-keep", `{"content":"`+root+` normal session conversation"}`)
	writeConv("conv-dream", `{"content":"`+root+` dreaming: skip me"}`)
	writeConv("conv-auto", `{"content":"`+root+` This is a Kickoff written by fyr auto."}`)
	writeConv("conv-capsule", `{"content":"`+root+` [FYR_WORKER_CAPSULE]"}`)
	writeConv("conv-dreamer", `{"content":"`+root+` You are the dreamer of a coding-agent harness"}`)

	g := brain.Options{Home: home, Global: true, Now: func() time.Time { return runAt }}
	if _, err := brain.Add(g, brain.AddInput{Kind: "memory", Status: "closed", Title: "global mem", Body: strings.NewReader("fact")}); err != nil {
		t.Fatal(err)
	}
	r := &run{o: Options{Home: home, RealHome: realHome, Now: func() time.Time { return runAt }}}
	convs := r.conversationsSince(root, time.Time{})
	if len(convs) != 3 {
		t.Fatalf("conversationsSince got %+v, want 3 retained conversations (conv-keep, conv-dream, conv-capsule)", convs)
	}
	gotLabels := map[string]bool{}
	for _, c := range convs {
		gotLabels[c.label] = true
	}
	for _, want := range []string{"conv-keep", "conv-dream", "conv-capsule"} {
		if !gotLabels[want] {
			t.Errorf("missing expected conversation %s in %+v", want, convs)
		}
	}
	for _, drop := range []string{"conv-auto", "conv-dreamer"} {
		if gotLabels[drop] {
			t.Errorf("self-referential conversation %s should have been dropped: %+v", drop, convs)
		}
	}
	if n := r.countMemoriesSince("__global__", time.Time{}); n != 1 {
		t.Fatalf("countMemoriesSince(__global__) = %d, want 1", n)
	}
}

func TestReadBoundedTranscriptAndMentionsRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	root := filepath.Join(dir, "repo")
	brainDir := filepath.Join(dir, "brain")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeConv := func(t *testing.T, convID, body string) string {
		t.Helper()
		p := filepath.Join(brainDir, convID, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	readConv := func(t *testing.T, convID, targetRoot string) (string, bool) {
		t.Helper()
		brainRoot, err := os.OpenRoot(brainDir)
		if err != nil {
			t.Fatalf("os.OpenRoot(%s): %v", brainDir, err)
		}
		defer brainRoot.Close()
		return readBrainTranscriptForRoot(brainRoot, dir, convID, targetRoot, time.Time{}, time.Time{})
	}

	t.Run("small_file_unchanged", func(t *testing.T) {
		t.Parallel()
		want := `{"type":"USER_INPUT","content":"inspect ` + root + `"}` + "\n" + `{"type":"PLANNER_RESPONSE","content":"done"}` + "\n"
		p := writeConv(t, "small", want)
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		got, err := readBoundedTranscriptFile(f, brainTranscriptMaxBytes)
		if err != nil {
			t.Fatalf("readBoundedTranscriptFile: %v", err)
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		if body, ok := readConv(t, "small", root); !ok || body != want {
			t.Fatalf("readBrainTranscriptForRoot(mention) = (%d bytes, %v), want true", len(body), ok)
		}
		if _, ok := readConv(t, "small", filepath.Join(dir, "other")); ok {
			t.Fatal("readBrainTranscriptForRoot(other) = true, want false")
		}
	})

	t.Run("oversized_preserves_head_and_tail_utf8", func(t *testing.T) {
		t.Parallel()
		padUnit := strings.Repeat("€", 40)
		headLine := `{"type":"USER_INPUT","content":"HEAD_ANCHOR"}` + "\n"
		tailOnlyRoot := filepath.Join(dir, "tail-only-repo")
		tailLine := `{"type":"PLANNER_RESPONSE","content":"TAIL_OUTCOME ` + tailOnlyRoot + `"}` + "\n"
		var big strings.Builder
		big.WriteString(headLine)
		for i := 0; big.Len() < 320<<10; i++ {
			fmt.Fprintf(&big, `{"idx":%d,"pad":"%s"}`+"\n", i, padUnit)
		}
		big.WriteString(tailLine)

		writeConv(t, "oversized-tail", big.String())
		got, ok := readConv(t, "oversized-tail", tailOnlyRoot)
		if !ok {
			t.Fatalf("readBrainTranscriptForRoot missed root in tail of %d-byte transcript", big.Len())
		}
		if int64(len(got)) > brainTranscriptMaxBytes {
			t.Fatalf("len(got) = %d > %d", len(got), brainTranscriptMaxBytes)
		}
		if !utf8.ValidString(got) {
			t.Fatal("truncated transcript contains invalid UTF-8")
		}
		for _, want := range []string{"HEAD_ANCHOR", "[... truncated ", "TAIL_OUTCOME"} {
			if !strings.Contains(got, want) {
				t.Errorf("oversized transcript missing %q", want)
			}
		}

		headOnly := strings.Replace(big.String(), "HEAD_ANCHOR", root, 1)
		headOnly = strings.Replace(headOnly, tailOnlyRoot, "other", 1)
		writeConv(t, "oversized-head", headOnly)
		if _, ok := readConv(t, "oversized-head", root); !ok {
			t.Fatal("readBrainTranscriptForRoot missed root in head of oversized transcript")
		}
		if _, ok := readConv(t, "oversized-head", filepath.Join(dir, "absent")); ok {
			t.Fatal("readBrainTranscriptForRoot(absent) = true, want false")
		}
	})

	t.Run("budget_and_single_line_edges", func(t *testing.T) {
		t.Parallel()
		giant := filepath.Join(dir, "giant-line.jsonl")
		content := "HEAD_" + strings.Repeat("€", 400) + "_TAIL"
		if err := os.WriteFile(giant, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name    string
			budget  int64
			wants   []string
			forbids []string
		}{
			{name: "zero_budget", budget: 0},
			{name: "tiny_budget", budget: 80, wants: []string{"HEAD_"}},
			{name: "head_tail_no_newline", budget: 300, wants: []string{"HEAD_", "[... truncated "}, forbids: []string{"_TAIL"}},
		} {
			f, err := os.Open(giant)
			if err != nil {
				t.Fatal(err)
			}
			got, err := readBoundedTranscriptFile(f, tc.budget)
			_ = f.Close()
			if err != nil {
				t.Fatalf("%s: err = %v", tc.name, err)
			}
			if int64(len(got)) > tc.budget {
				t.Fatalf("%s: len = %d > %d", tc.name, len(got), tc.budget)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("%s: invalid UTF-8", tc.name)
			}
			for _, w := range tc.wants {
				if !strings.Contains(got, w) {
					t.Errorf("%s: missing %q in %q", tc.name, w, got)
				}
			}
			for _, fbd := range tc.forbids {
				if strings.Contains(got, fbd) {
					t.Errorf("%s: unexpected headless suffix %q in %q", tc.name, fbd, got)
				}
			}
		}
	})

	t.Run("oversized_tail_drops_headless_line_for_redaction", func(t *testing.T) {
		t.Parallel()
		var big strings.Builder
		big.WriteString(`{"type":"USER_INPUT","content":"HEAD_ANCHOR"}` + "\n")
		pad := strings.Repeat("a", 64)
		for i := 0; big.Len() < 140<<10; i++ {
			fmt.Fprintf(&big, `{"idx":%d,"pad":"%s"}`+"\n", i, pad)
		}
		big.WriteString(`{"api_key":"FAKE_KEY_OPEN_1234567890","pad":"` + strings.Repeat("x", 150<<10) + `UNFRAMED_SECRET_TAIL_PAYLOAD"}` + "\n")
		big.WriteString(`{"type":"PLANNER_RESPONSE","content":"CLEAN_FINAL_LINE"}` + "\n")

		p := filepath.Join(dir, "headless-secret-tail.jsonl")
		if err := os.WriteFile(p, []byte(big.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		got, err := readBoundedTranscriptFile(f, brainTranscriptMaxBytes)
		_ = f.Close()
		if err != nil {
			t.Fatalf("readBoundedTranscriptFile: %v", err)
		}
		redacted := redact.RedactJSONL(got)
		for _, want := range []string{"HEAD_ANCHOR", "CLEAN_FINAL_LINE"} {
			if !strings.Contains(got, want) {
				t.Errorf("oversized transcript missing %q", want)
			}
		}
		for _, src := range []string{got, redacted} {
			if strings.Contains(src, "UNFRAMED_SECRET_TAIL_PAYLOAD") {
				t.Errorf("headless JSONL tail leaked UNFRAMED_SECRET_TAIL_PAYLOAD past truncation/redaction")
			}
		}
	})
}

func TestConversationsSinceScopesBySummariesDBAndPrimaryWorkspace(t *testing.T) {
	t.Parallel()

	writeBrainConv := func(t *testing.T, home, id, body string) {
		t.Helper()
		p := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := runAt.Add(-2 * time.Hour)
		_ = os.Chtimes(p, ts, ts)
	}

	t.Run("authoritative_summaries_db_skips_loose_brain_scraping", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		shellsRoot := initGitRepo(t)
		fyrRoot := initGitRepo(t)
		dbPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, []byte("placeholder-regular-db"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Loose brain/ transcript from fyr mentioning shellsRoot must NOT leak when DB read succeeds.
		writeBrainConv(t, home, "leaked-fyr-conv", `{"type":"USER_INPUT","content":"checking `+shellsRoot+` from `+fyrRoot+`"}`+"\n")

		r := &run{
			o: Options{
				Home:     home,
				RealHome: home,
				Now:      func() time.Time { return runAt },
				Ports: Ports{
					ReadAgyConversations: func(h, root string, since, cutoff time.Time) ([]AgyConversation, error) {
						return []AgyConversation{{ID: "db-shells-1", Text: "real shells session"}}, nil
					},
				},
			},
		}
		convs := r.conversationsSince(shellsRoot, time.Time{})
		if len(convs) != 1 || convs[0].label != "antigravity db-shells-1" {
			t.Fatalf("conversationsSince with authoritative DB = %+v, want only [antigravity db-shells-1]", convs)
		}

		// When authoritative DB returns 0 rows (err==nil), still skip loose brain/ scraping.
		rEmpty := &run{
			o: Options{
				Home:     home,
				RealHome: home,
				Now:      func() time.Time { return runAt },
				Ports: Ports{
					ReadAgyConversations: func(h, root string, since, cutoff time.Time) ([]AgyConversation, error) {
						return nil, nil
					},
				},
			},
		}
		if gotEmpty := rEmpty.conversationsSince(shellsRoot, time.Time{}); len(gotEmpty) != 0 {
			t.Fatalf("conversationsSince with empty authoritative DB = %+v, want empty", gotEmpty)
		}

		// When ReadAgyConversations fails (err != nil), fallback brain/ scraping still runs.
		rErr := &run{
			o: Options{
				Home:     home,
				RealHome: home,
				Now:      func() time.Time { return runAt },
				Ports: Ports{
					ReadAgyConversations: func(h, root string, since, cutoff time.Time) ([]AgyConversation, error) {
						return nil, os.ErrInvalid
					},
				},
			},
		}
		if gotFallback := rErr.conversationsSince(shellsRoot, time.Time{}); len(gotFallback) != 1 || gotFallback[0].label != "leaked-fyr-conv" {
			t.Fatalf("conversationsSince on DB error = %+v, want fallback [leaked-fyr-conv]", gotFallback)
		}
	})

	t.Run("fallback_primary_workspace_root_filters_cross_repo_leaks", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		shellsRoot := initGitRepo(t)
		fyrRoot := initGitRepo(t)
		subDir := filepath.Join(shellsRoot, "pkg", "sub")
		if err := os.MkdirAll(subDir, 0o700); err != nil {
			t.Fatal(err)
		}
		nestedRepo := initGitRepo(t)
		nestedInside := filepath.Join(shellsRoot, "nested-other")
		if err := os.Rename(nestedRepo, nestedInside); err != nil {
			t.Fatal(err)
		}

		// Must-fail: explicit primary workspace root belongs to another repo (or nested/sibling repo) even though shellsRoot is mentioned.
		writeBrainConv(t, home, "reject-active-ws", `{"type":"USER_INPUT","content":"Active Workspaces:\n- `+fyrRoot+`\nDiscussing `+shellsRoot+`"}`+"\n")
		writeBrainConv(t, home, "reject-cwd", "Command Working Directory: "+fyrRoot+"\nChecking "+shellsRoot+"\n")
		writeBrainConv(t, home, "reject-project", "Project: "+fyrRoot+"\nMentions "+shellsRoot+"\n")
		writeBrainConv(t, home, "reject-json-snake", `{"workspace_paths":["`+fyrRoot+`"],"content":"mentions `+shellsRoot+`"}`+"\n")
		writeBrainConv(t, home, "reject-json-camel", `{"workspacePaths":["file://`+fyrRoot+`"],"content":"mentions `+shellsRoot+`"}`+"\n")
		writeBrainConv(t, home, "reject-nested-git", "Active Workspaces:\n- "+nestedInside+"\nInside "+shellsRoot+"\n")
		writeBrainConv(t, home, "reject-sibling", "Active Workspaces:\n- "+shellsRoot+"-sibling\nMentions "+shellsRoot+"\n")

		// Must-pass: matching primary root, subdirectory inside checkout, or minimal fixture with no workspace header.
		writeBrainConv(t, home, "keep-active-ws", `{"type":"USER_INPUT","content":"Active Workspaces:\n- `+shellsRoot+`\nWork in repo"}`+"\n")
		writeBrainConv(t, home, "keep-subdir", "Command Working Directory: "+subDir+"\nWork in sub\n")
		writeBrainConv(t, home, "keep-project", "Project: "+shellsRoot+"\nFix bug\n")
		writeBrainConv(t, home, "keep-json-ws", `{"workspace_paths":["`+shellsRoot+`"],"content":"work"}`+"\n")
		writeBrainConv(t, home, "keep-minimal-no-header", `{"role":"user","content":"working in `+shellsRoot+`"}`+"\n")
		writeBrainConv(t, home, "keep-nonpath-project", "Project: this clone, current directory\nMentions "+shellsRoot+"\n")

		r := &run{o: Options{Home: home, RealHome: home, Now: func() time.Time { return runAt }}}
		convs := r.conversationsSince(shellsRoot, time.Time{})
		got := map[string]bool{}
		for _, c := range convs {
			got[c.label] = true
		}
		for _, want := range []string{
			"keep-active-ws", "keep-subdir", "keep-project", "keep-json-ws", "keep-minimal-no-header", "keep-nonpath-project",
		} {
			if !got[want] {
				t.Errorf("missing expected conversation %q; got=%v", want, got)
			}
		}
		for _, forbid := range []string{
			"reject-active-ws", "reject-cwd", "reject-project", "reject-json-snake", "reject-json-camel", "reject-nested-git", "reject-sibling",
		} {
			if got[forbid] {
				t.Errorf("cross-workspace conversation %q leaked into %s; got=%v", forbid, shellsRoot, got)
			}
		}
	})
}

func TestTranscriptMatchesRootHomeRemoteControl(t *testing.T) {
	realHome := t.TempDir()
	fyrRoot := filepath.Join(realHome, "workspace", "fyr")
	otherRoot := filepath.Join(realHome, "workspace", "other")
	spacedRoot := filepath.Join(realHome, "workspace", "my repo")
	myPrefixRoot := filepath.Join(realHome, "workspace", "my")
	dunderRoot := filepath.Join(realHome, "workspace", "my__repo")
	strippedDunderRoot := filepath.Join(realHome, "workspace", "myrepo")
	for _, d := range []string{fyrRoot, otherRoot, spacedRoot, myPrefixRoot, dunderRoot, strippedDunderRoot} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name      string
		text      string
		wantMatch []string
		wantDeny  []string
	}{
		{
			name:      "home_project_tilde_matches_fyr_only",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: ~/workspace/fyr\\nFix P11\"}\n", realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot, realHome},
		},
		{
			name:      "home_project_backtick_period_and_bold",
			text:      fmt.Sprintf("Active Workspaces:\n- %s/\nCommand Working Directory: %s\n\n- **Project:** `~/workspace/fyr`.\n", realHome, realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:      "home_active_workspaces_tilde_with_fyr_c_abs",
			text:      fmt.Sprintf("Active Workspaces:\n- ~\nRun fyr -C %s resume\nCasually mentions %s\n", fyrRoot, otherRoot),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:     "home_active_workspaces_tilde_casual_only_fails_closed",
			text:     fmt.Sprintf("Active Workspaces:\n- ~/\nCasually mentions %s\n", fyrRoot),
			wantDeny: []string{fyrRoot, otherRoot, realHome},
		},
		{
			name:      "home_fyr_c_quoted_spaced_path",
			text:      fmt.Sprintf("{\"workspacePaths\":[\"file://%s/\"],\"content\":\"Run `fyr -C %q status`.\"}\n", realHome, spacedRoot),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{fyrRoot, otherRoot},
		},
		{
			name:      "home_fyr_c_tilde_and_equals",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"role\":\"user\",\"content\":\"/usr/local/bin/fyr -C=~/workspace/fyr check\"}\n", realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:      "home_handoff_line_paired_with_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Resume HANDOFF-2026-12-21-abc via /fyr-handoff in ~/workspace/fyr.\"}\n", realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:      "home_handoff_quoted_spaced_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Resume HANDOFF-2026-12-21-abc (%q).\"}\n", realHome, spacedRoot),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{fyrRoot, otherRoot},
		},
		{
			name:      "home_handoff_backtick_tilde_spaced_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Resume HANDOFF-2026-12-21-abc (`~/workspace/my repo`).\"}\n", realHome),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{myPrefixRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_handoff_directly_quoted_abs_spaced_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":%q}\n", realHome, fmt.Sprintf("HANDOFF-2026-12-21-0100-x %q", spacedRoot)),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{myPrefixRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_handoff_directly_quoted_tilde_spaced_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"HANDOFF-2026-12-21-0100-x \\\"~/workspace/my repo\\\"\"}\n", realHome),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{myPrefixRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_handoff_directly_backticked_tilde_spaced_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"HANDOFF-2026-12-21-0100-x `~/workspace/my repo`\"}\n", realHome),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{myPrefixRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_handoff_backticked_id_and_backticked_spaced_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"`HANDOFF-2026-12-21-0100-x` `~/workspace/my repo`\"}\n", realHome),
			wantMatch: []string{spacedRoot},
			wantDeny:  []string{myPrefixRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_project_header_preserves_double_underscore_in_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: ~/workspace/my__repo\"}\n", realHome),
			wantMatch: []string{dunderRoot},
			wantDeny:  []string{strippedDunderRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_project_header_bold_label_preserves_double_underscore_in_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"- __Project:__ ~/workspace/my__repo\"}\n", realHome),
			wantMatch: []string{dunderRoot},
			wantDeny:  []string{strippedDunderRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_project_inline_bold_preserves_double_underscore_in_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Kickoff: Resume wave 2 (**Project:** ~/workspace/my__repo)\"}\n", realHome),
			wantMatch: []string{dunderRoot},
			wantDeny:  []string{strippedDunderRoot, fyrRoot, otherRoot},
		},
		{
			name:      "home_long_system_block_does_not_starve_user_input",
			text:      fmt.Sprintf("{\"type\":\"SYSTEM\",\"workspace_paths\":[%q],\"content\":%q}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: ~/workspace/fyr\"}\n", realHome, strings.Repeat("system line\n", 120)),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:      "home_nonpath_kickoff_prefix_falls_through_to_inline_project",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Kickoff: Resume wave 2 (Project: ~/workspace/fyr)\"}\n", realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:      "home_markdown_heading_target_repo_header",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"## Target repo: ~/workspace/fyr\"}\n", realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:     "home_handoff_without_paired_path_fails_closed",
			text:     fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Resume HANDOFF-2026-12-21-abc\\nCasually mentioning %s\"}\n", realHome, fyrRoot),
			wantDeny: []string{fyrRoot, otherRoot},
		},
		{
			name:     "home_no_explicit_target_fails_closed",
			text:     fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Looking at %s and %s\"}\n", realHome, fyrRoot, otherRoot),
			wantDeny: []string{fyrRoot, otherRoot, realHome},
		},
		{
			name: "home_targets_repo_a_casually_mentions_repo_b_and_later_tool_output",
			text: fmt.Sprintf(
				"{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: ~/workspace/fyr\\nCompare notes with %s\"}\n{\"type\":\"PLANNER_RESPONSE\",\"content\":\"Project: %s\"}\n{\"type\":\"TOOL_OUTPUT\",\"content\":\"fyr -C %s status\"}\n",
				realHome, otherRoot, otherRoot, otherRoot,
			),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:     "home_non_fyr_c_flags_rejected",
			text:     fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"notfyr -C %s\\nfyr -Config %s\"}\n", realHome, fyrRoot, fyrRoot),
			wantDeny: []string{fyrRoot, otherRoot},
		},
		{
			name:      "home_handoff_embedded_cr_with_path",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Resume HANDOFF-2026-12-21-0100-x progress\\r~/workspace/fyr\\r\"}\n", realHome),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:     "home_handoff_embedded_cr_without_path",
			text:     fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Resume HANDOFF-2026-12-21-0100-x progress\\rstatus\\r\"}\n", realHome),
			wantDeny: []string{fyrRoot, otherRoot},
		},
		{
			name:     "home_malformed_json_and_unclosed_quotes_safe",
			text:     fmt.Sprintf("{not json\n{\"workspace_paths\":[123,null,%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: \\\"\"}\n", realHome),
			wantDeny: []string{fyrRoot, otherRoot},
		},
		{
			name:      "non_home_normal_repo_still_matches_repo_only",
			text:      fmt.Sprintf("{\"workspace_paths\":[%q],\"content\":\"also mentions %s\"}\n", fyrRoot, otherRoot),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
		{
			name:      "no_workspace_header_fallback_preserved",
			text:      fmt.Sprintf("{\"role\":\"user\",\"content\":\"working in %s\"}\n", fyrRoot),
			wantMatch: []string{fyrRoot},
			wantDeny:  []string{otherRoot},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, root := range tc.wantMatch {
				if !transcriptMatchesRootForHome(tc.text, root, realHome) {
					t.Errorf("transcriptMatchesRootForHome(..., %q, %q) = false, want true", root, realHome)
				}
			}
			for _, root := range tc.wantDeny {
				if transcriptMatchesRootForHome(tc.text, root, realHome) {
					t.Errorf("transcriptMatchesRootForHome(..., %q, %q) = true, want false", root, realHome)
				}
			}
		})
	}

	t.Run("home_symlink_and_trailing_slash", func(t *testing.T) {
		t.Parallel()
		linkDir := t.TempDir()
		homeLink := filepath.Join(linkDir, "home-link")
		if err := os.Symlink(realHome, homeLink); err != nil {
			t.Fatal(err)
		}

		text := fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: ~/workspace/fyr/\"}\n", realHome+"/")
		if !transcriptMatchesRootForHome(text, fyrRoot, homeLink) {
			t.Errorf("symlinked $HOME transcript did not match %q", fyrRoot)
		}
		if transcriptMatchesRootForHome(text, otherRoot, homeLink) {
			t.Errorf("symlinked $HOME transcript unexpectedly matched sibling %q", otherRoot)
		}
	})

	t.Run("empty_home_fails_closed_safely", func(t *testing.T) {
		t.Parallel()
		tildeCasual := fmt.Sprintf("{\"workspace_paths\":[\"~\"],\"content\":\"mentions %s\"}\n", fyrRoot)
		if transcriptMatchesRootForHome(tildeCasual, fyrRoot, "") {
			t.Errorf("empty home with tilde workspace leaked casual mention of %q", fyrRoot)
		}

		tildeExplicit := fmt.Sprintf("{\"workspace_paths\":[\"~\"],\"content\":\"fyr -C %s status\"}\n", fyrRoot)
		if !transcriptMatchesRootForHome(tildeExplicit, fyrRoot, "") {
			t.Errorf("empty home with explicit absolute fyr -C did not match %q", fyrRoot)
		}
		if transcriptMatchesRootForHome(tildeExplicit, otherRoot, "") {
			t.Errorf("empty home with explicit absolute fyr -C matched sibling %q", otherRoot)
		}

		normal := fmt.Sprintf("{\"workspace_paths\":[%q],\"content\":\"ok\"}\n", fyrRoot)
		if !transcriptMatchesRootForHome(normal, fyrRoot, "") || transcriptMatchesRootForHome(normal, otherRoot, "") {
			t.Errorf("empty home broke normal non-home workspace matching")
		}
	})

	t.Run("conversations_since_uses_scanned_home_not_ambient_env", func(t *testing.T) {
		ambientHome := t.TempDir()
		scannedHome := t.TempDir()
		scannedFyr := filepath.Join(scannedHome, "workspace", "fyr")
		scannedOther := filepath.Join(scannedHome, "workspace", "other")
		ambientFyr := filepath.Join(ambientHome, "workspace", "fyr")
		for _, d := range []string{scannedFyr, scannedOther, ambientFyr} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("HOME", ambientHome)

		writeConv := func(id, body string) {
			p := filepath.Join(scannedHome, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			ts := runAt.Add(-2 * time.Hour)
			_ = os.Chtimes(p, ts, ts)
		}
		writeConv("scanned-target-fyr", fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Project: ~/workspace/fyr\"}\n", scannedHome))
		writeConv("scanned-casual-only", fmt.Sprintf("{\"workspace_paths\":[%q]}\n{\"type\":\"USER_INPUT\",\"content\":\"Mentions %s\"}\n", scannedHome, scannedFyr))

		r := &run{o: Options{Home: scannedHome, RealHome: scannedHome, Now: func() time.Time { return runAt }}}
		gotFyr := r.conversationsSince(scannedFyr, time.Time{})
		if len(gotFyr) != 1 || gotFyr[0].label != "scanned-target-fyr" {
			t.Fatalf("conversationsSince(scannedFyr) = %+v, want only [scanned-target-fyr]", gotFyr)
		}
		if gotOther := r.conversationsSince(scannedOther, time.Time{}); len(gotOther) != 0 {
			t.Fatalf("conversationsSince(scannedOther) = %+v, want empty", gotOther)
		}
		if gotAmbient := r.conversationsSince(ambientFyr, time.Time{}); len(gotAmbient) != 0 {
			t.Fatalf("conversationsSince(ambientFyr) = %+v, want empty (tilde must expand against scannedHome, not ambient HOME)", gotAmbient)
		}
	})
}
