package conversations

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPruneForceRootResolutionAndDeleteDisabled(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("force bypasses readiness but keeps safety and resolves current root", func(t *testing.T) {
		t.Parallel()
		cLatest := makeConv("p-latest", "p", now, false)
		cRoot := makeConv("root-1", "p", d20, true)
		cSibling := makeConv("sib-1", "p", d20, true)
		cSibling.Metadata.RootConversationID = "root-1"
		cPinned := makeConv("pin-1", "p", d20, true)
		cPinned.Annotations.Pinned = true
		cDel := makeConv("del-1", "p", d20, true)

		curChild := makeConv("cur-child", "p", now, false)
		curChild.Metadata.RootConversationID = "root-1"

		cli := &fakeClient{
			top:  []Conversation{cLatest, cRoot, cSibling, cPinned, cDel},
			byID: map[string]Conversation{"cur-child": curChild},
		}
		st := &fakeStore{autoOn: true} // zero watermarks; Force must bypass
		sum, err := Prune(context.Background(), PruneOptions{
			Home:          t.TempDir(),
			Client:        cli,
			Store:         st,
			Now:           func() time.Time { return now },
			CurrentConvID: "cur-child",
			Force:         true,
		})
		if err != nil {
			t.Fatalf("Prune(force): %v", err)
		}
		if sum.Deleted != 1 || sum.Protected["current-session"] != 2 || sum.Protected["pinned"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("delete_after 0 disables stage 2 and orphans", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.DeleteAfter = "0"
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		cli := &fakeClient{
			top: []Conversation{
				makeConv("new", "p", now, false),
				makeConv("arch", "p", d20, false),
				makeConv("already-arch", "p", d20, true),
			},
			byID: map[string]Conversation{"orph": makeConv("orph", "p", d20, true)},
		}
		st := &fakeStore{
			autoOn:   false,
			ingested: map[string]time.Time{"already-arch": now, "orph": now},
			orphans:  []string{"orph"},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   home,
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune(delete=0): %v", err)
		}
		if sum.Archived != 1 || sum.Deleted != 0 || sum.OrphansDeleted != 0 {
			t.Fatalf("sum = %+v, want archived=1 deleted=0 orphans=0", sum)
		}
	})
}

func TestPruneLimitErrorsFallbackGroupAndHookThrottle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("manual limit caps total mutations across stages", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", d3, false),
			makeConv("a2", "p", d3.Add(-time.Hour), false),
			makeConv("d1", "p", d20, true),
		}}
		st := &fakeStore{autoOn: false, ingested: map[string]time.Time{"d1": now}}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
			Limit:  2,
		})
		if err != nil {
			t.Fatalf("Prune(limit=2): %v", err)
		}
		if sum.Archived != 2 || sum.Deleted != 0 || sum.Deferred["cap-reached"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("per-ID API error continues remaining IDs and persists LastError", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cli := &fakeClient{
			top: []Conversation{
				makeConv("new", "p", now, false),
				makeConv("a-bad", "p", d3.Add(-time.Hour), false),
				makeConv("a-good", "p", d3, false),
			},
			archiveEr: map[string]error{"a-bad": errors.New("HTTP 500")},
		}
		st := &fakeStore{autoOn: false}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   home,
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err == nil {
			t.Fatal("expected error when archive fails for one ID")
		}
		if sum.Archived != 1 || len(sum.Errors) != 1 {
			t.Fatalf("sum = %+v, want archived=1 errors=1", sum)
		}
		saved, found, serr := LoadState(home)
		if serr != nil || !found || saved.LastError == "" {
			t.Fatalf("state = (%+v, %v, %v)", saved, found, serr)
		}
	})

	t.Run("empty projectId falls back to workspace root and ephemeral skips dream", func(t *testing.T) {
		t.Parallel()
		c1 := makeConv("c1", "", d3, false)
		c2 := makeConv("c2", "", d3, false)
		c2.Metadata.CreateTime = d3.Add(-2 * time.Hour).Format(time.RFC3339)
		c1.Metadata.CreateTime = d3.Add(-time.Hour).Format(time.RFC3339)

		cli := &fakeClient{top: []Conversation{c1, c2}}
		st := &fakeStore{
			autoOn: true,
			roots: map[string]struct {
				root      string
				exists    bool
				ephemeral bool
			}{
				"c1": {"/tmp/ephemeral", true, true},
				"c2": {"/tmp/ephemeral", true, true},
			},
			ingested: map[string]time.Time{"c1": now, "c2": now},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune(ephemeral): %v", err)
		}
		if sum.Archived != 1 || len(cli.archived) != 1 || cli.archived[0] != "c2" {
			t.Fatalf("sum=%+v archived=%v, want c2 archived and c1 kept by createTime tie-break", sum, cli.archived)
		}
	})

	t.Run("from-hook disabled and throttled return zero without calling client", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sum, err := Prune(context.Background(), PruneOptions{Home: home, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || sum.Scanned != 0 {
			t.Fatalf("Prune(from-hook missing) = (%+v, %v)", sum, err)
		}
		cfg := DefaultConfig()
		cfg.Enabled = true
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		if err := SaveState(home, State{LastPrune: now.Add(-10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		sum, err = Prune(context.Background(), PruneOptions{Home: home, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || sum.Scanned != 0 {
			t.Fatalf("Prune(from-hook throttled) = (%+v, %v)", sum, err)
		}
	})
}

func TestPruneReviewRegressions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("sub-ms updateTime matches millisecond ingest watermark", func(t *testing.T) {
		t.Parallel()
		ut := d20.Add(123*time.Millisecond + 456*time.Microsecond + 789*time.Nanosecond)
		cDel := makeConv("d-nano", "p", ut, true)
		cDel.State.UpdateTime = ut.Format(time.RFC3339Nano)
		cli := &fakeClient{top: []Conversation{makeConv("new", "p", now, false), cDel}}
		st := &fakeStore{
			autoOn:   false,
			ingested: map[string]time.Time{"d-nano": ut.Truncate(time.Millisecond)},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil || sum.Deleted != 1 || sum.Deferred["awaiting-ingest"] != 0 {
			t.Fatalf("sum = (%+v, %v), want deleted=1", sum, err)
		}
	})

	t.Run("invalid ID cannot steal latest-in-project protection", func(t *testing.T) {
		t.Parallel()
		badNewest := makeConv("../escape", "p", now, false)
		realLatest := makeConv("valid-latest", "p", d3, false)
		older := makeConv("valid-older", "p", d3.Add(-time.Hour), false)
		cli := &fakeClient{top: []Conversation{badNewest, realLatest, older}}
		st := &fakeStore{autoOn: false}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if sum.Archived != 1 || len(cli.archived) != 1 || cli.archived[0] != "valid-older" {
			t.Fatalf("sum=%+v archived=%v, want only valid-older archived (valid-latest protected)", sum, cli.archived)
		}
		if sum.Protected["invalid-id"] != 1 || sum.Protected["latest-in-project"] != 1 {
			t.Fatalf("protected = %+v", sum.Protected)
		}
	})

	t.Run("list error and corrupt auto config preserve prior LastPrune and LastSummary", func(t *testing.T) {
		t.Parallel()
		prevTime := now.Add(-2 * time.Hour)
		prevSummary := PruneSummary{Scanned: 9, Archived: 3, Deleted: 1}
		for _, tc := range []struct {
			name string
			cli  *fakeClient
			st   *fakeStore
		}{
			{
				name: "listFailed",
				cli:  &fakeClient{listErr: errors.New("connection refused")},
				st:   &fakeStore{},
			},
			{
				name: "abortedCorrupt",
				cli:  &fakeClient{top: []Conversation{makeConv("new", "p", now, false), makeConv("old", "p", d3, false)}},
				st:   &fakeStore{autoErr: errors.New("corrupt auto.json")},
			},
		} {
			home := t.TempDir()
			if err := SaveState(home, State{LastAttempt: prevTime, LastPrune: prevTime, LastSummary: prevSummary}); err != nil {
				t.Fatal(err)
			}
			_, err := Prune(context.Background(), PruneOptions{
				Home: home, Client: tc.cli, Store: tc.st, Now: func() time.Time { return now },
			})
			if err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
			got, found, serr := LoadState(home)
			if serr != nil || !found {
				t.Fatalf("%s: LoadState = (%+v, %v, %v)", tc.name, got, found, serr)
			}
			if !got.LastAttempt.Equal(now) || got.LastError == "" {
				t.Errorf("%s: LastAttempt=%v LastError=%q", tc.name, got.LastAttempt, got.LastError)
			}
			if !got.LastPrune.Equal(prevTime) || got.LastSummary.Archived != 3 || got.LastSummary.Deleted != 1 {
				t.Errorf("%s: prior LastPrune/LastSummary overwritten: %+v", tc.name, got)
			}
		}
	})
}
