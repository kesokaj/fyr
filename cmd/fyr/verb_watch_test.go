package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/state"
	"github.com/kesokaj/fyr/internal/watch"
	"github.com/kesokaj/fyr/internal/webpreview"
	_ "modernc.org/sqlite"
)

func TestVerbWatch(t *testing.T) {
	t.Parallel()
	repo := initCLITestRepo(t)
	home := t.TempDir()
	withOpsTestOverride(t, home, opsTestOverride{
		watchProcLister: func() ([]watch.ProcInfo, error) { return nil, nil },
	})
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o755); err != nil {
		t.Fatalf("mkdir agyDir: %v", err)
	}

	if _, _, code := runCLIWithErr("watch", "--home", home, "--dir", repo); code != 2 {
		t.Fatalf("missing --check: code=%d, want 2", code)
	}
	if _, _, code := runCLIWithErr("watch", "--home", home, "--dir", repo, "--check", "--idle-sec", "-1"); code != 2 {
		t.Fatalf("negative --idle-sec: code=%d, want 2", code)
	}

	t.Run("real_home_refusal", func(t *testing.T) {
		var guardOut bytes.Buffer
		err := run([]string{"watch", "--check", "--dir", repo}, &guardOut)
		if exitOf(err) != 2 || !strings.Contains(guardOut.String(), "BUG-507") {
			t.Fatalf("real-home guard failed: code=%d out=%q err=%v", exitOf(err), guardOut.String(), err)
		}
	})

	outStr, errStr, code := runCLIWithErr("watch", "--home", home, "--dir", repo, "--check")
	if code != 0 || !strings.Contains(outStr, "watch: ok (") {
		t.Fatalf("healthy watch failed: code=%d out=%q err=%q", code, outStr, errStr)
	}

	artPath := filepath.Join(repo, ".agents", "scratch", "agents", "reviewer.md")
	writeCLITestFile(t, artPath, "# Review\n## Status: IN PROGRESS\n")
	old := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(artPath, old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	outStr, errStr, code = runCLIWithErr("watch", "--home", home, "--dir", repo, "--check", "--idle-sec", "1", "--json")
	if code != 1 {
		t.Fatalf("stale artifact: code=%d out=%q err=%q, want 1", code, outStr, errStr)
	}
	var rep watch.Report
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil {
		t.Fatalf("unmarshal watch report %q: %v", outStr, err)
	}
	if rep.OK || len(rep.Findings) == 0 || rep.Findings[0].Kind != "STUCK_NO_PROGRESS" {
		t.Fatalf("unexpected stale report: %+v", rep)
	}
	_ = os.Remove(artPath)

	db, err := sql.Open("sqlite", search.DSN(filepath.Join(agyDir, "conversation_summaries.db")))
	if err != nil {
		t.Fatalf("open summary db: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE conversation_summaries (conversation_id text, last_modified_time datetime NOT NULL, workspace_uris text NOT NULL, agent_name text NOT NULL DEFAULT '', parent_conversation_id text NOT NULL DEFAULT '')`)
	if err == nil {
		mod := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
		_, err = db.Exec(`INSERT INTO conversation_summaries VALUES ('parent-1', ?, ?, '', ''), ('child-1', ?, ?, 'reviewer', 'parent-1')`, mod, `["file://`+repo+`"]`, mod, `["file://`+repo+`"]`)
	}
	_ = db.Close()
	if err != nil {
		t.Fatalf("seed summaries: %v", err)
	}
	trPath := filepath.Join(agyDir, "brain", "child-1", ".system_generated", "logs", "transcript.jsonl")
	writeCLITestFile(t, trPath, "{\"content\":\"Continue?\"}\n")
	_ = os.Chtimes(trPath, time.Now().Add(-5*time.Minute), time.Now().Add(-5*time.Minute))

	outStr, errStr, code = runCLIWithErr("watch", "--home", home, "--dir", repo, "--check", "--conv", "parent-1")
	if code != 1 || !strings.Contains(outStr, "[INTERACTIVE_WAIT]") || !strings.Contains(outStr, "child-1") {
		t.Fatalf("conv child check: code=%d out=%q err=%q", code, outStr, errStr)
	}
}

func withReportTestOverride(t *testing.T, home string, ov reportTestOverride) {
	t.Helper()
	key := cliHomeKey(home)
	if key == "" {
		return
	}
	prev, hadPrev := reportTestHomes.Load(key)
	reportTestHomes.Store(key, ov)
	t.Cleanup(func() {
		if hadPrev {
			reportTestHomes.Store(key, prev)
		} else {
			reportTestHomes.Delete(key)
		}
	})
}

func withOpsTestOverride(t *testing.T, home string, ov opsTestOverride) {
	t.Helper()
	key := cliHomeKey(home)
	if key == "" {
		return
	}
	prev, hadPrev := opsTestHomes.Load(key)
	opsTestHomes.Store(key, ov)
	t.Cleanup(func() {
		if hadPrev {
			opsTestHomes.Store(key, prev)
		} else {
			opsTestHomes.Delete(key)
		}
	})
}

func sameFuncPtr(a, b any) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if !va.IsValid() || !vb.IsValid() || va.IsNil() || vb.IsNil() {
		return (!va.IsValid() || va.IsNil()) && (!vb.IsValid() || vb.IsNil())
	}
	return va.Pointer() == vb.Pointer()
}

func assertReportOpsSeamFallback(t *testing.T) {
	t.Helper()
	unsetHome := t.TempDir()
	for _, h := range []string{"", unsetHome} {
		if !sameFuncPtr(reportServeWebPreview(h), serveWebPreview) {
			t.Errorf("reportServeWebPreview(%q) did not fall back to serveWebPreview", h)
		}
		if !sameFuncPtr(opsWatchProcLister(h), watchProcLister) {
			t.Errorf("opsWatchProcLister(%q) did not fall back to watchProcLister", h)
		}
		if got := opsRankFeedBaseURL(h); got != modelsRankFeedBaseURL {
			t.Errorf("opsRankFeedBaseURL(%q) = %q, want %q", h, got, modelsRankFeedBaseURL)
		}
		if got := opsRankFeedHTTPClient(h); got != modelsRankFeedHTTPClient {
			t.Errorf("opsRankFeedHTTPClient(%q) did not fall back", h)
		}
		if !sameFuncPtr(opsRankFeedNow(h), modelsRankFeedNow) {
			t.Errorf("opsRankFeedNow(%q) did not fall back", h)
		}
		if got := opsRankFeedTTL(h); got != modelsRankFeedTTL {
			t.Errorf("opsRankFeedTTL(%q) = %v, want %v", h, got, modelsRankFeedTTL)
		}
		if got := modelsStderr(h); got != stderr {
			t.Errorf("modelsStderr(%q) did not fall back to stderr", h)
		}
	}
}

func assertReportOpsSeamNormalization(t *testing.T) {
	t.Helper()
	normHome := t.TempDir()
	key := cliHomeKey(normHome + string(filepath.Separator) + ".")
	wantServe := func(context.Context, map[string]webpreview.Asset, webpreview.Options) error { return nil }
	wantLister := func() ([]watch.ProcInfo, error) { return nil, nil }
	reportTestHomes.Store(key, reportTestOverride{serveWebPreview: wantServe})
	opsTestHomes.Store(key, opsTestOverride{
		watchProcLister: wantLister,
		rankFeedBaseURL: "http://127.0.0.1:9999",
		rankFeedTTL:     3 * time.Hour,
	})
	if !sameFuncPtr(reportServeWebPreview(normHome), wantServe) {
		reportTestHomes.Delete(key)
		opsTestHomes.Delete(key)
		t.Fatal("normalized reportTestHomes lookup failed")
	}
	if !sameFuncPtr(opsWatchProcLister(normHome), wantLister) || opsRankFeedBaseURL(normHome) != "http://127.0.0.1:9999" || opsRankFeedTTL(normHome) != 3*time.Hour {
		reportTestHomes.Delete(key)
		opsTestHomes.Delete(key)
		t.Fatal("normalized opsTestHomes lookup failed")
	}
	reportTestHomes.Delete(key)
	opsTestHomes.Delete(key)
	if !sameFuncPtr(reportServeWebPreview(normHome), serveWebPreview) {
		t.Fatal("reportServeWebPreview did not fall back after delete")
	}
	if !sameFuncPtr(opsWatchProcLister(normHome), watchProcLister) || opsRankFeedBaseURL(normHome) != modelsRankFeedBaseURL {
		t.Fatal("opsTestHomes did not fall back after delete")
	}
}

func runReportOpsSeamWebAndOps(id int, home, repo string, errBuf *bytes.Buffer, errCh chan<- string) {
	var seenReport, seenGraph bool
	reportKey := cliHomeKey(home)
	reportTestHomes.Store(reportKey, reportTestOverride{
		serveWebPreview: func(_ context.Context, assets map[string]webpreview.Asset, opts webpreview.Options) error {
			if opts.Err != errBuf {
				errCh <- fmt.Sprintf("worker %d: webpreview opts.Err mismatch", id)
			}
			if _, ok := assets["/report.json"]; ok {
				seenReport = true
			}
			if _, ok := assets["/graph.json"]; ok {
				seenGraph = true
			}
			return nil
		},
	})
	defer reportTestHomes.Delete(reportKey)

	var listerCalled bool
	wantURL := fmt.Sprintf("http://127.0.0.1:%d", 20000+id)
	wantClient := &http.Client{Timeout: time.Duration(id+1) * time.Second}
	wantNow := time.Date(2026, 12, 20, id, 0, 0, 0, time.UTC)
	wantTTL := time.Duration(id+2) * time.Hour
	opsTestHomes.Store(reportKey, opsTestOverride{
		watchProcLister: func() ([]watch.ProcInfo, error) {
			listerCalled = true
			return nil, nil
		},
		rankFeedBaseURL:    wantURL,
		rankFeedHTTPClient: wantClient,
		rankFeedNow:        func() time.Time { return wantNow },
		rankFeedTTL:        wantTTL,
	})
	defer opsTestHomes.Delete(reportKey)

	var out bytes.Buffer
	if err := run([]string{"report", "--global", "--web", "--no-ingest", "--listen", "127.0.0.1:0", "--home", home}, &out); err != nil || !seenReport {
		errCh <- fmt.Sprintf("worker %d: report --web err=%v seenReport=%v out=%q", id, err, seenReport, out.String())
	}
	out.Reset()
	if err := run([]string{"graph", "-C", repo, "--web", "--listen", "127.0.0.1:0", "--home", home}, &out); err != nil || !seenGraph {
		errCh <- fmt.Sprintf("worker %d: graph --web err=%v seenGraph=%v out=%q", id, err, seenGraph, out.String())
	}
	out.Reset()
	if err := run([]string{"watch", "--check", "--home", home, "--dir", repo}, &out); err != nil || !listerCalled {
		errCh <- fmt.Sprintf("worker %d: watch --check err=%v listerCalled=%v out=%q", id, err, listerCalled, out.String())
	}

	wantVer := fmt.Sprintf("v9.9.%d", id)
	wantOffline := id%2 == 1
	rfOpts := modelsRankFeedOpts(home, true, false)
	if rfOpts.BaseURL != wantURL || rfOpts.HTTPClient != wantClient || rfOpts.TTL != wantTTL || rfOpts.UserAgent != "fyr/"+wantVer || rfOpts.Offline != wantOffline {
		errCh <- fmt.Sprintf("worker %d: modelsRankFeedOpts mismatch: %+v", id, rfOpts)
	}
	if gotNow := modelsRankFeedCurrentTime(home); !gotNow.Equal(wantNow) {
		errCh <- fmt.Sprintf("worker %d: rankFeedNow=%v want %v", id, gotNow, wantNow)
	}
	if allowed := modelsRankFeedAllowed(home, false, nil); allowed == wantOffline {
		errCh <- fmt.Sprintf("worker %d: modelsRankFeedAllowed=%v want %v", id, allowed, !wantOffline)
	}
}

func runReportOpsSeamWorker(id int, home, repo string, errCh chan<- string) {
	wantVer := fmt.Sprintf("v9.9.%d", id)
	wantRunID := fmt.Sprintf("seam-run-%d", id)
	offlineVal := ""
	if id%2 == 1 {
		offlineVal = "1"
	}
	var errBuf bytes.Buffer
	payloadBytes, err := json.Marshal(metrics.OrchestrationRunRow{
		ID: wantRunID, TS: "2026-12-20T10:00:00Z", Kind: "swarm",
		ProjectRoot: repo, Status: "ok", Units: 1, Passed: 1, Failed: 0,
	})
	if err != nil {
		errCh <- fmt.Sprintf("worker %d: marshal run row: %v", id, err)
		return
	}
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.stderr = &errBuf
		ov.stdin = bytes.NewReader(payloadBytes)
		ov.version = wantVer
		ov.env = map[string]string{models.EnvOffline: offlineVal}
	})
	defer restore()

	if got := modelsStderr(home); got != &errBuf {
		errCh <- fmt.Sprintf("worker %d: modelsStderr did not use cliStderr", id)
	}
	var chkBuf bytes.Buffer
	if err := writeCheckJSONForHome(&chkBuf, home, check.Report{}); err != nil || !strings.Contains(chkBuf.String(), `"`+wantVer+`"`) {
		errCh <- fmt.Sprintf("worker %d: writeCheckJSONForHome err=%v out=%q", id, err, chkBuf.String())
	}
	var recOut bytes.Buffer
	if err := run([]string{"metrics", "record-run", "--json-in", "--json", "--home", home}, &recOut); err != nil || !strings.Contains(recOut.String(), wantRunID) {
		errCh <- fmt.Sprintf("worker %d: metrics record-run err=%v out=%q", id, err, recOut.String())
	}
	runReportOpsSeamWebAndOps(id, home, repo, &errBuf, errCh)

	zipPath := filepath.Join(home, "export.zip")
	var expOut bytes.Buffer
	if err := run([]string{"state", "export", "--home", home, "--dir", repo, "--out", zipPath, "--json"}, &expOut); err != nil {
		errCh <- fmt.Sprintf("worker %d: state export err=%v out=%q", id, err, expOut.String())
		return
	}
	var expRes state.ExportResult
	if err := json.Unmarshal(expOut.Bytes(), &expRes); err != nil || expRes.Manifest.FyrVersion != wantVer {
		errCh <- fmt.Sprintf("worker %d: state export version=%q want %q (err=%v)", id, expRes.Manifest.FyrVersion, wantVer, err)
	}
}

func TestReportOpsHomeOverrideParallelSeam(t *testing.T) {
	t.Parallel()
	assertReportOpsSeamFallback(t)
	assertReportOpsSeamNormalization(t)

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan string, workers*6)
	for i := range workers {
		home := t.TempDir()
		repo := initCLITestRepo(t)
		writeCLITestFile(t, filepath.Join(repo, "app.go"), "package main\nfunc Hello() {}\n")
		runGitCLI(t, repo, "add", "app.go")
		runGitCLI(t, repo, "commit", "-q", "-m", "add app")
		if s, err := metrics.Open(metrics.Path(home)); err != nil {
			t.Fatal(err)
		} else {
			_ = s.Close()
		}
		wg.Add(1)
		go func(id int, home, repo string) {
			defer wg.Done()
			<-start
			runReportOpsSeamWorker(id, home, repo, errCh)
		}(i, home, repo)
	}
	close(start)
	go func() {
		wg.Wait()
		close(errCh)
	}()
	for msg := range errCh {
		t.Error(msg)
	}
}

func TestVerbWatchTestNoSecretAssignmentNeedle(t *testing.T) {
	t.Parallel()
	// Regression guard: compact JSON triggers redact.FirstNeedle's
	// secret-assignment detector in fyr gate [secrets], whereas verb_watch_test.go must stay clean.
	badShape := strings.Join([]string{`{"units":1,"`, "pass", `ed":1,"failed":0}`}, "")
	if cls, hit := redact.FirstNeedle(badShape); !hit || cls != "secret assignment" {
		t.Fatalf("FirstNeedle(badShape) = (%q, %v), want (\"secret assignment\", true)", cls, hit)
	}
	raw, err := os.ReadFile("verb_watch_test.go")
	if err != nil {
		t.Fatalf("read verb_watch_test.go: %v", err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if cls, hit := redact.FirstNeedle(line); hit {
			t.Errorf("verb_watch_test.go:%d matched secret needle %q", i+1, cls)
		}
	}
}
