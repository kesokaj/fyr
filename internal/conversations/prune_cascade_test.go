package conversations

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPruneCascadeOrphansCapsDryRunAndFlags(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("child cascade active child protection and orphans", func(t *testing.T) {
		t.Parallel()
		pOK := makeConv("parent-ok", "p", d20, true)
		pAct := makeConv("parent-act", "p", d20.Add(-time.Hour), true)
		childIdle := makeConv("child-1", "p", d20, true)
		childIdle.Metadata.ParentConversationID = "parent-ok"
		childRun := makeConv("child-run", "p", d20, false)
		childRun.State.RunState = "RUN_STATE_RUNNING"
		orphan := makeConv("orphan-1", "p", d20, true)

		cli := &fakeClient{
			top: []Conversation{makeConv("new", "p", now, false), pOK, pAct},
			children: map[string][]Conversation{
				"parent-ok":  {childIdle},
				"parent-act": {childRun},
			},
			byID: map[string]Conversation{"orphan-1": orphan},
		}
		st := &fakeStore{
			autoOn:   false,
			ingested: map[string]time.Time{"parent-ok": now, "parent-act": now, "orphan-1": now},
			orphans:  []string{"orphan-1", "gone-orphan"},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if sum.Deleted != 1 || sum.ChildrenDeleted != 1 || sum.OrphansDeleted != 1 || sum.Protected["active-child"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("dry-run cascade counts children without deleting", func(t *testing.T) {
		t.Parallel()
		pOK := makeConv("parent-ok", "p", d20, true)
		childIdle := makeConv("child-1", "p", d20, true)
		cli := &fakeClient{
			top:      []Conversation{makeConv("new", "p", now, false), pOK},
			children: map[string][]Conversation{"parent-ok": {childIdle}},
		}
		st := &fakeStore{autoOn: false, ingested: map[string]time.Time{"parent-ok": now}}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
			DryRun: true,
		})
		if err != nil {
			t.Fatalf("Prune(dry-run cascade): %v", err)
		}
		if sum.Deleted != 1 || sum.ChildrenDeleted != 1 || len(cli.deleted) != 0 {
			t.Fatalf("sum=%+v cli.deleted=%v", sum, cli.deleted)
		}
	})

	t.Run("from-hook with force refused", func(t *testing.T) {
		t.Parallel()
		_, err := Prune(context.Background(), PruneOptions{Home: t.TempDir(), FromHook: true, Force: true})
		if !errors.Is(err, ErrUsage) {
			t.Fatalf("err = %v, want ErrUsage", err)
		}
	})

	t.Run("from-hook caps and dry-run", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.AutoMaxArchive = 1
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", now.Add(-72*time.Hour), false),
			makeConv("a2", "p", now.Add(-96*time.Hour), false),
		}}
		st := &fakeStore{autoOn: false}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:     home,
			Client:   cli,
			Store:    st,
			Now:      func() time.Time { return now },
			FromHook: true,
			DryRun:   true,
		})
		if err != nil {
			t.Fatalf("Prune(dry-run): %v", err)
		}
		if sum.Archived != 1 || sum.Deferred["cap-reached"] != 1 || len(cli.archived) != 0 {
			t.Fatalf("sum=%+v cli.archived=%v", sum, cli.archived)
		}
		if _, found, _ := LoadState(home); found {
			t.Fatal("DryRun wrote state.json")
		}
	})

	t.Run("lock held returns ErrLockHeld", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		unlock, held, err := AcquireLock(home)
		if err != nil || held {
			t.Fatalf("AcquireLock: %v %v", held, err)
		}
		defer unlock()
		_, err = Prune(context.Background(), PruneOptions{
			Home:   home,
			Client: &fakeClient{},
			Store:  &fakeStore{},
			Now:    func() time.Time { return now },
		})
		if !errors.Is(err, ErrLockHeld) {
			t.Fatalf("err = %v, want ErrLockHeld", err)
		}
	})
}
