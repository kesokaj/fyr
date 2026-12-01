package conversations

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeClient struct {
	top       []Conversation
	children  map[string][]Conversation
	byID      map[string]Conversation
	archived  []string
	deleted   []string
	listErr   error
	archiveEr map[string]error
	deleteEr  map[string]error
}

func (f *fakeClient) List(_ context.Context, req ListRequest) (ListResponse, error) {
	if f.listErr != nil {
		return ListResponse{}, f.listErr
	}
	if req.ParentConversationID != nil {
		return ListResponse{Conversations: f.children[*req.ParentConversationID]}, nil
	}
	return ListResponse{Conversations: f.top}, nil
}

func (f *fakeClient) Get(_ context.Context, id string) (Conversation, error) {
	if c, ok := f.byID[id]; ok {
		return c, nil
	}
	return Conversation{}, ErrNotFound
}

func (f *fakeClient) Archive(_ context.Context, id string) error {
	if err := f.archiveEr[id]; err != nil {
		return err
	}
	f.archived = append(f.archived, id)
	return nil
}

func (f *fakeClient) Delete(_ context.Context, id string) error {
	if err := f.deleteEr[id]; err != nil {
		return err
	}
	f.deleted = append(f.deleted, id)
	return nil
}

type fakeStore struct {
	autoOn  bool
	autoErr error
	roots   map[string]struct {
		root      string
		exists    bool
		ephemeral bool
	}
	ingested map[string]time.Time
	dreamWM  map[string]time.Time
	retroWM  map[string]struct {
		retro   time.Time
		pending bool
		mem     time.Time
	}
	orphans     []string
	ingestCalls int
	ingestErr   error
	afterIngest map[string]time.Time
}

func (s *fakeStore) AutoEnabled(string) (bool, error) { return s.autoOn, s.autoErr }
func (s *fakeStore) WorkspaceRoot(_, id string) (string, bool, bool, error) {
	r := s.roots[id]
	return r.root, r.exists, r.ephemeral, nil
}
func (s *fakeStore) IngestedThrough(_, id string) (time.Time, error) {
	return s.ingested[id], nil
}
func (s *fakeStore) DreamWatermark(_, root string) (time.Time, error) {
	return s.dreamWM[root], nil
}
func (s *fakeStore) AutoRetroWatermark(_, root string) (time.Time, bool, time.Time, error) {
	r := s.retroWM[root]
	return r.retro, r.pending, r.mem, nil
}
func (s *fakeStore) OrphanChildren(_ string, _ time.Time) ([]string, error) {
	return s.orphans, nil
}
func (s *fakeStore) RunIngest(string) error {
	s.ingestCalls++
	if s.ingestErr != nil {
		return s.ingestErr
	}
	for k, v := range s.afterIngest {
		if s.ingested == nil {
			s.ingested = map[string]time.Time{}
		}
		s.ingested[k] = v
	}
	return nil
}

func makeConv(id, proj string, updated time.Time, archived bool) Conversation {
	return Conversation{
		ID:          id,
		Metadata:    Metadata{ProjectID: proj, CreateTime: updated.Add(-time.Hour).Format(time.RFC3339)},
		Annotations: Annotations{Archived: archived},
		State:       ConvState{RunState: "RUN_STATE_IDLE", UpdateTime: updated.Format(time.RFC3339)},
	}
}

func TestPruneSafetyAndGroupingMatrix(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	cLatest := makeConv("p1-latest", "proj1", d3, false)
	cArchive := makeConv("p1-old", "proj1", d3.Add(-time.Hour), false)
	cDelete := makeConv("p1-del", "proj1", d20, true)
	cRunning := makeConv("p1-run", "proj1", d20, false)
	cRunning.State.RunState = "RUN_STATE_RUNNING"
	cCurrent := makeConv("p1-cur", "proj1", d20, false)
	cPinned := makeConv("p1-pin", "proj1", d20, true)
	cPinned.Annotations.Pinned = true
	cStarred := makeConv("p1-star", "proj1", d20, true)
	cStarred.Annotations.Starred = true
	cKeep := makeConv("p1-keep", "proj1", d20, false)
	cKeep.Annotations.Tags = []string{"Keep"}
	cNoPrune := makeConv("p1-noprune", "proj1", d20, true)
	cNoPrune.Metadata.Tags = []string{"NO-PRUNE"}
	cBadTS := makeConv("p1-badts", "proj1", now.Add(time.Hour), false)
	cStage1First := makeConv("p1-old-unarch", "proj1", d20, false)

	cli := &fakeClient{
		top: []Conversation{
			cLatest, cArchive, cDelete, cRunning, cCurrent,
			cPinned, cStarred, cKeep, cNoPrune, cBadTS, cStage1First,
		},
	}
	st := &fakeStore{
		autoOn:   false,
		ingested: map[string]time.Time{"p1-del": now},
	}

	home := t.TempDir()
	sum, err := Prune(context.Background(), PruneOptions{
		Home:          home,
		Client:        cli,
		Store:         st,
		Now:           func() time.Time { return now },
		CurrentConvID: "p1-cur",
	})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if sum.Archived != 2 || sum.Deleted != 1 {
		t.Fatalf("sum = %+v, want archived=2 deleted=1", sum)
	}
	if sum.Protected["latest-in-project"] != 1 || sum.Protected["running"] != 1 ||
		sum.Protected["current-session"] != 1 || sum.Protected["pinned"] != 1 ||
		sum.Protected["starred"] != 1 || sum.Protected["keep-tag"] != 2 ||
		sum.Protected["invalid-timestamp"] != 1 {
		t.Fatalf("unexpected protected map: %+v", sum.Protected)
	}
}

func TestPruneReadinessMatrix(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("auto on present workspace requires ingest dream and retro", func(t *testing.T) {
		t.Parallel()
		cNew := makeConv("new", "p", now, false)
		cArchWaitDream := makeConv("a-dream", "p", d3, false)
		cDelWaitRetro := makeConv("d-retro", "p", d20, true)
		cDelWaitMem := makeConv("d-mem", "p2", d20, true)
		cNew2 := makeConv("new2", "p2", now, false)
		cGoneOK := makeConv("gone-ok", "p3", d20, true)
		cNew3 := makeConv("new3", "p3", now, false)

		cli := &fakeClient{top: []Conversation{cNew, cArchWaitDream, cDelWaitRetro, cDelWaitMem, cNew2, cGoneOK, cNew3}}
		st := &fakeStore{
			autoOn: true,
			roots: map[string]struct {
				root      string
				exists    bool
				ephemeral bool
			}{
				"a-dream": {"/ws/p", true, false},
				"d-retro": {"/ws/p", true, false},
				"d-mem":   {"/ws/p2", true, false},
				"gone-ok": {"/ws/gone", false, false},
			},
			ingested: map[string]time.Time{"a-dream": now, "d-retro": now, "d-mem": now, "gone-ok": now},
			dreamWM:  map[string]time.Time{"/ws/p": d20, "/ws/p2": now},
			retroWM: map[string]struct {
				retro   time.Time
				pending bool
				mem     time.Time
			}{
				"/ws/p":  {retro: d20.Add(-time.Hour)},
				"/ws/p2": {retro: now, pending: true, mem: d20.Add(-time.Hour)},
			},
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
		if sum.Archived != 0 || sum.Deleted != 1 {
			t.Fatalf("sum = %+v, want archived=0 deleted=1 (gone-ok)", sum)
		}
		if sum.Deferred["awaiting-dream"] != 1 || sum.Deferred["awaiting-retro-lite"] != 2 {
			t.Fatalf("deferred = %+v", sum.Deferred)
		}
	})

	t.Run("auto off triggers RunIngest once for stage 2", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("d1", "p", d20, true),
			makeConv("d2", "p", d20.Add(-time.Hour), true),
		}}
		st := &fakeStore{
			autoOn:      false,
			ingested:    map[string]time.Time{},
			afterIngest: map[string]time.Time{"d1": now, "d2": now},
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
		if st.ingestCalls != 1 || sum.Deleted != 2 {
			t.Fatalf("ingestCalls=%d sum=%+v, want 1 and deleted=2", st.ingestCalls, sum)
		}
	})

	t.Run("auto config corrupt defers all with zero mutations", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", d3, false),
			makeConv("d1", "p", d20, true),
		}}
		st := &fakeStore{autoErr: errors.New("corrupt auto.json")}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err == nil {
			t.Fatal("expected error on auto config corrupt")
		}
		if sum.Archived != 0 || sum.Deleted != 0 || sum.Deferred["auto-config-corrupt"] != 2 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("ingest failure defers stage 2 but allows stage 1", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", d3, false),
			makeConv("d1", "p", d20, true),
		}}
		st := &fakeStore{autoOn: false, ingestErr: errors.New("db locked")}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err == nil {
			t.Fatal("expected error when RunIngest fails")
		}
		if sum.Archived != 1 || sum.Deleted != 0 || sum.Deferred["awaiting-ingest"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})
}

func makeEmptyUpdateConv(id, proj string, created time.Time, archived bool) Conversation {
	return Conversation{
		ID:          id,
		Metadata:    Metadata{ProjectID: proj, CreateTime: created.UTC().Format(time.RFC3339Nano)},
		Annotations: Annotations{Archived: archived},
		State:       ConvState{RunState: "RUN_STATE_IDLE"},
	}
}

func TestPruneEmptyUpdateTimePrePartitionRefresh(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d2p5 := now.Add(-60*time.Hour + 250*time.Millisecond)
	d3 := now.Add(-72*time.Hour + 500*time.Millisecond)
	d4 := now.Add(-96*time.Hour + 100*time.Millisecond)
	d5 := now.Add(-120*time.Hour + 100*time.Millisecond)
	d16 := now.Add(-16*24*time.Hour + 250*time.Millisecond)
	d19 := now.Add(-19*24*time.Hour + 500*time.Millisecond)
	d20 := now.Add(-20*24*time.Hour + 100*time.Millisecond)
	d22 := now.Add(-22*24*time.Hour + 100*time.Millisecond)
	d25 := now.Add(-25*24*time.Hour + 100*time.Millisecond)

	makeMSConv := func(id, proj string, updated time.Time, archived bool) Conversation {
		c := makeConv(id, proj, updated, archived)
		c.Metadata.CreateTime = updated.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
		c.State.UpdateTime = updated.UTC().Format(time.RFC3339Nano)
		return c
	}
	makeReadyStore := func(autoOn bool, ingested, afterIngest map[string]time.Time) *fakeStore {
		return &fakeStore{
			autoOn:      autoOn,
			ingested:    ingested,
			afterIngest: afterIngest,
			roots: map[string]struct {
				root      string
				exists    bool
				ephemeral bool
			}{
				"conv-a": {"/ws/proj1", true, false},
				"conv-b": {"/ws/proj1", true, false},
			},
			dreamWM: map[string]time.Time{"/ws/proj1": now},
			retroWM: map[string]struct {
				retro   time.Time
				pending bool
				mem     time.Time
			}{"/ws/proj1": {retro: now}},
		}
	}

	t.Run("stage1 refresh promotes empty-updateTime B past A as latest-in-project", func(t *testing.T) {
		t.Parallel()
		for _, autoOn := range []bool{false, true} {
			name := map[bool]string{false: "auto-off", true: "auto-on"}[autoOn]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cli := &fakeClient{top: []Conversation{
					makeMSConv("conv-a", "proj1", d3, false),
					makeEmptyUpdateConv("conv-b", "proj1", d5, false),
				}}
				st := makeReadyStore(autoOn,
					map[string]time.Time{"conv-a": d3, "conv-b": d5},
					map[string]time.Time{"conv-b": d2p5},
				)
				sum, err := Prune(context.Background(), PruneOptions{
					Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
				})
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if st.ingestCalls != 1 || sum.Protected["latest-in-project"] != 1 || sum.Archived != 1 {
					t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=1 latest=1 archived=1", st.ingestCalls, sum)
				}
				if len(cli.archived) != 1 || cli.archived[0] != "conv-a" {
					t.Fatalf("archived = %v, want [conv-a] (conv-b must be protected)", cli.archived)
				}
			})
		}
	})

	t.Run("stage2 refresh promotes empty-updateTime B past A and prevents delete", func(t *testing.T) {
		t.Parallel()
		for _, autoOn := range []bool{false, true} {
			name := map[bool]string{false: "auto-off", true: "auto-on"}[autoOn]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				cli := &fakeClient{top: []Conversation{
					makeMSConv("conv-a", "proj1", d19, true),
					makeEmptyUpdateConv("conv-b", "proj1", d25, true),
				}}
				st := makeReadyStore(autoOn,
					map[string]time.Time{"conv-a": d19, "conv-b": d22},
					map[string]time.Time{"conv-b": d16},
				)
				sum, err := Prune(context.Background(), PruneOptions{
					Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
				})
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if st.ingestCalls != 1 || sum.Protected["latest-in-project"] != 1 || sum.Deleted != 1 {
					t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=1 latest=1 deleted=1", st.ingestCalls, sum)
				}
				if len(cli.deleted) != 1 || cli.deleted[0] != "conv-a" {
					t.Fatalf("deleted = %v, want [conv-a] (conv-b must be protected)", cli.deleted)
				}
			})
		}
	})

	t.Run("RunIngest called at most once across pre-partition stage1 stage2 and orphans", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{
			top: []Conversation{
				makeMSConv("conv-a", "proj1", d3, false),
				makeEmptyUpdateConv("conv-b", "proj1", d5, false),
				makeEmptyUpdateConv("conv-c", "proj1", d20, true),
				makeMSConv("conv-d", "proj1", d20, true),
			},
			byID: map[string]Conversation{"orph-o": makeEmptyUpdateConv("orph-o", "proj1", d20, true)},
		}
		st := &fakeStore{
			autoOn:      false,
			ingested:    map[string]time.Time{"conv-b": d5},
			afterIngest: map[string]time.Time{"conv-b": d2p5, "conv-c": d20, "conv-d": d20, "orph-o": d20},
			orphans:     []string{"orph-o"},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v (sum=%+v)", err, sum)
		}
		if st.ingestCalls != 1 {
			t.Fatalf("ingestCalls = %d, want 1", st.ingestCalls)
		}
		if sum.Protected["latest-in-project"] != 1 || sum.Archived != 1 || sum.Deleted != 2 || sum.OrphansDeleted != 1 {
			t.Fatalf("sum = %+v, want latest=1 archived=1 deleted=2 orphans=1", sum)
		}
		if len(cli.archived) != 1 || cli.archived[0] != "conv-a" {
			t.Fatalf("archived = %v, want [conv-a] (conv-b must be protected)", cli.archived)
		}
	})

	t.Run("dry-run and force skip RunIngest while from-hook refreshes", func(t *testing.T) {
		t.Parallel()
		convA := makeMSConv("conv-a", "proj1", d3, false)
		convB := makeEmptyUpdateConv("conv-b", "proj1", d5, false)

		for _, tc := range []struct {
			name            string
			dryRun          bool
			force           bool
			fromHook        bool
			wantIngestCalls int
			wantArchivedID  string
		}{
			{name: "dry-run skips RunIngest", dryRun: true, wantIngestCalls: 0},
			{name: "force without from-hook skips RunIngest", force: true, wantIngestCalls: 0, wantArchivedID: "conv-b"},
			{name: "from-hook refreshes and protects B", fromHook: true, wantIngestCalls: 1, wantArchivedID: "conv-a"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				if tc.fromHook {
					cfg := DefaultConfig()
					cfg.Enabled = true
					if err := SaveConfig(home, cfg); err != nil {
						t.Fatal(err)
					}
				}
				cli := &fakeClient{top: []Conversation{convA, convB}}
				st := &fakeStore{
					autoOn:      false,
					ingested:    map[string]time.Time{"conv-b": d5},
					afterIngest: map[string]time.Time{"conv-b": d2p5},
				}
				sum, err := Prune(context.Background(), PruneOptions{
					Home: home, Client: cli, Store: st, Now: func() time.Time { return now },
					DryRun: tc.dryRun, Force: tc.force, FromHook: tc.fromHook,
				})
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if st.ingestCalls != tc.wantIngestCalls {
					t.Fatalf("ingestCalls = %d, want %d", st.ingestCalls, tc.wantIngestCalls)
				}
				if tc.dryRun {
					if len(cli.archived) != 0 || len(cli.deleted) != 0 {
						t.Fatalf("dry-run mutated: archived=%v deleted=%v", cli.archived, cli.deleted)
					}
					return
				}
				if len(cli.archived) != 1 || cli.archived[0] != tc.wantArchivedID {
					t.Fatalf("archived = %v, want [%s]", cli.archived, tc.wantArchivedID)
				}
			})
		}
	})

	t.Run("failed RunIngest defers empty-updateTime candidates cleanly without double-calling", func(t *testing.T) {
		t.Parallel()
		t.Run("stage1 defers empty-updateTime B and archives non-empty C", func(t *testing.T) {
			t.Parallel()
			cli := &fakeClient{top: []Conversation{
				makeMSConv("conv-a", "proj1", d3, false),
				makeMSConv("conv-c", "proj1", d4, false),
				makeEmptyUpdateConv("conv-b", "proj1", d5, false),
			}}
			st := &fakeStore{
				autoOn:    false,
				ingested:  map[string]time.Time{"conv-b": d5},
				ingestErr: errors.New("db locked"),
			}
			sum, err := Prune(context.Background(), PruneOptions{
				Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
			})
			if err == nil {
				t.Fatal("expected error when RunIngest fails")
			}
			if st.ingestCalls != 1 || sum.Deferred["awaiting-ingest"] != 1 || sum.Protected["latest-in-project"] != 1 {
				t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=1 awaiting-ingest=1 latest=1", st.ingestCalls, sum)
			}
			if len(cli.archived) != 1 || cli.archived[0] != "conv-c" {
				t.Fatalf("archived = %v, want [conv-c]", cli.archived)
			}
		})

		t.Run("stage2 defers empty-updateTime B with zero deletes", func(t *testing.T) {
			t.Parallel()
			cli := &fakeClient{top: []Conversation{
				makeMSConv("conv-a", "proj1", d19, true),
				makeEmptyUpdateConv("conv-b", "proj1", d25, true),
			}}
			st := &fakeStore{
				autoOn:    false,
				ingested:  map[string]time.Time{"conv-a": d19, "conv-b": d22},
				ingestErr: errors.New("db locked"),
			}
			sum, err := Prune(context.Background(), PruneOptions{
				Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
			})
			if err == nil {
				t.Fatal("expected error when RunIngest fails")
			}
			if st.ingestCalls != 1 || sum.Deferred["awaiting-ingest"] != 1 || sum.Protected["latest-in-project"] != 1 || sum.Deleted != 0 {
				t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=1 awaiting-ingest=1 latest=1 deleted=0", st.ingestCalls, sum)
			}
		})
	})

	t.Run("corrupt auto config and invalid empty-updateTime conversations skip RunIngest", func(t *testing.T) {
		t.Parallel()
		t.Run("corrupt auto config aborts before RunIngest", func(t *testing.T) {
			t.Parallel()
			cli := &fakeClient{top: []Conversation{
				makeMSConv("conv-a", "proj1", d3, false),
				makeEmptyUpdateConv("conv-b", "proj1", d5, false),
			}}
			st := &fakeStore{autoErr: errors.New("corrupt auto.json")}
			sum, err := Prune(context.Background(), PruneOptions{
				Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
			})
			if err == nil {
				t.Fatal("expected error on corrupt auto config")
			}
			if st.ingestCalls != 0 || sum.Deferred["auto-config-corrupt"] != 1 || sum.Archived != 0 || sum.Deleted != 0 {
				t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=0 auto-config-corrupt=1 and zero mutations", st.ingestCalls, sum)
			}
		})

		t.Run("invalid ID or invalid createTime does not trigger RunIngest", func(t *testing.T) {
			t.Parallel()
			badID := makeEmptyUpdateConv("../escape", "proj1", d5, false)
			badCT := Conversation{
				ID:       "bad-ct",
				Metadata: Metadata{ProjectID: "proj1", CreateTime: "not-a-time"},
				State:    ConvState{RunState: "RUN_STATE_IDLE"},
			}
			cli := &fakeClient{top: []Conversation{makeMSConv("conv-a", "proj1", d3, false), badID, badCT}}
			st := &fakeStore{autoOn: false}
			sum, err := Prune(context.Background(), PruneOptions{
				Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
			})
			if err != nil {
				t.Fatalf("Prune: %v (sum=%+v)", err, sum)
			}
			if st.ingestCalls != 0 {
				t.Fatalf("ingestCalls = %d, want 0 for invalid empty-updateTime conversations", st.ingestCalls)
			}
		})

		t.Run("fresh empty-updateTime without stale empty candidates skips pre-partition RunIngest", func(t *testing.T) {
			t.Parallel()
			fresh := now.Add(-1 * time.Hour)
			cli := &fakeClient{top: []Conversation{
				makeEmptyUpdateConv("conv-new", "proj1", fresh, false),
			}}
			st := &fakeStore{autoOn: false, ingestErr: errors.New("should not run")}
			sum, err := Prune(context.Background(), PruneOptions{
				Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
			})
			if err != nil {
				t.Fatalf("Prune: %v (sum=%+v)", err, sum)
			}
			if st.ingestCalls != 0 || sum.Protected["latest-in-project"] != 1 {
				t.Fatalf("ingestCalls=%d sum=%+v, want 0 ingest calls and fresh conv protected", st.ingestCalls, sum)
			}
		})
	})
}
