package auto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

// workerTimeout is the 30-minute per-worker budget (R3 3.2b, D1 row 7).
const workerTimeout = 30 * time.Minute

// chooseRunner resolves the worker runner through isolate.ChooseRunner with
// --runner auto, failing closed if no isolated runner is available (PRD R8,
// R10; ADR-522). It sets wo.Runner and wo.RunnerReason (D2, D17).
func chooseRunner(wo *isolate.WorkerOptions, isolateAvail func() error) (runner, why string, err error) {
	wo.Runner = isolate.RunnerAuto
	runner, why, err = isolate.ChooseRunner(isolate.RunnerAuto, isolateAvail)
	if err != nil {
		wo.Runner, wo.RunnerReason = "", ""
		return "", "", err
	}
	wo.Runner, wo.RunnerReason = runner, why
	return runner, why, nil
}

// withRunner ends a worker's report line with the runner and why: last,
// because a refusal can carry the image's build line and a project's line
// is cut at lineLimit, so the verdict and the branch come first (BUG-506).
// Every line that names the runner is built here (sweep_line_test.go).
func withRunner(line, runnerWhy string) string { return line + "; runner " + runnerWhy }

// runSelectedModelTask files any rubric ask and runs at most one worker for
// the pre-selected model task (allowing DraftsOnly tasks on dirty, non-git, or
// globalWorkspace roots while enforcing clean git checkouts for non-DraftsOnly
// tasks).
func (r *run) runSelectedModelTask(root string, p *Project, t *Task, stopMsg string) (string, []Finding) {
	if r.workerRan {
		return "worker already ran in this sweep", nil
	}
	if cd := r.cooldownStopFor(r.targetModelFor(t), r.usageText, r.usageErr); cd != "" {
		return cd, nil
	}
	if t == nil {
		return stopMsg, nil
	}
	if !t.DraftsOnly {
		if why := workerCheckoutStop(root); why != "" {
			return "worker skipped: " + why, nil
		}
	}
	var extra []Finding
	var askID string
	if len(t.Denied) > 0 {
		id, f := r.fileAsk(root, *t)
		askID = id
		extra = append(extra, f)
	}
	if !t.DraftsOnly && len(t.Kept) == 0 {
		p.LastClass = t.Class
		return fmt.Sprintf("ask %s (%s needs rubric-denied %s)", askID, t.Class, strings.Join(t.Denied, ", ")), extra
	}
	v, wf := r.execWorker(root, p, *t)
	return v, append(extra, wf...)
}

func (r *run) targetModelFor(t *Task) string {
	if t != nil {
		return r.pickWorkerModel(*t)
	}
	return r.pickWorkerModel(Task{})
}

func workerCheckoutStop(root string) string {
	if root == "" || root == globalWorkspace {
		return "global workspace has no git checkout"
	}
	if _, _, err := trail.Roots(root); err != nil {
		if errors.Is(err, trail.ErrNotCheckout) {
			return "not a git checkout"
		}
		return oneLine(err.Error())
	}
	if why := gateClean(root); why != "" {
		return strings.TrimPrefix(why, "G8 clean: ")
	}
	return ""
}

func (r *run) fileAsk(root string, t Task) (string, Finding) {
	denied := strings.Join(t.Denied, ", ")
	body := fmt.Sprintf("# auto ask: %s in %s\n\nClass `%s` needed rubric-denied target(s): `%s`.\n",
		t.Class, oneLine(filepath.Base(root)), t.Class, oneLine(denied))
	id, created, err := r.upsertProposal(proposalSpec{
		Project:    root,
		Title:      fmt.Sprintf("auto ask: %s in %s (%s)", t.Class, oneLine(filepath.Base(root)), oneLine(denied)),
		Body:       body,
		UpdateBody: fmt.Sprintf("Class `%s` again requested rubric-denied target(s): `%s`.", t.Class, oneLine(denied)),
		CustomKey:  rubricAskKey(root, t.Class, denied),
	})
	if err != nil {
		r.failed = true
		return "failed", Finding{"ask", "failed", t.Class, oneLine(err.Error())}
	}
	if created {
		r.st.OpenAsks++
	}
	return id, Finding{"ask", t.Class, denied, "queued proposal " + id + " (rubric-denied)"}
}

func (r *run) execWorker(root string, p *Project, t Task) (string, []Finding) {
	r.workerRan, r.projectWorkerRan = true, true
	cfgBefore, cfgErr := readBounded(ConfigPath(r.o.Home), configLimit)
	stateHash, err := r.recordWorkerStart()
	if err != nil {
		r.failed = true
		return "worker state error: " + oneLine(err.Error()), []Finding{{"worker", "failed", t.Class, oneLine(err.Error())}}
	}
	t.Root = root
	k, err := writeKickoffWith(r.o.resolvedPorts(), r.o.Home, r.o.now(), t)
	if err != nil {
		r.failed = true
		return "worker kickoff error: " + oneLine(err.Error()), []Finding{{"worker", "failed", t.Class, oneLine(err.Error())}}
	}
	r.kickoffBytes = len(k.Text)
	wo := r.workOptions(root, t)
	_, runnerWhy, err := chooseRunner(&wo, r.o.IsolateAvailable)
	if err != nil {
		r.failed = true
		return "worker runner error: " + oneLine(err.Error()), []Finding{{"worker", "failed", t.Class, oneLine(err.Error())}}
	}
	learningCutoff, err := r.prepareLearningWorker(root, p, t, k.Path)
	r.finishPassMetrics()
	if err != nil {
		r.failed = true
		return "worker input error: " + oneLine(err.Error()), []Finding{{"worker", "failed", t.Class, oneLine(err.Error())}}
	}
	defer cleanLearningInput(root)
	var snapBefore checkoutSnapshot
	var snapErr error
	if !t.DraftsOnly {
		snapBefore, snapErr = takeCheckoutSnapshot(root)
	}
	sig, stop := signal.NotifyContext(r.context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	resList, runErr := r.o.workRun()(sig, wo, k.Path)
	var res isolate.WorkerResult
	if len(resList) > 0 {
		res = resList[0]
	}
	return r.finishWorker(sig, root, p, t, k, wo.Runner, runnerWhy, wo.Model, cfgBefore, cfgErr, stateHash, snapBefore, snapErr, res, runErr, learningCutoff)
}

func (r *run) recordWorkerStart() (string, error) {
	now := r.o.now()
	if today := now.Format("2006-01-02"); r.st.Date < today {
		r.st.Date, r.st.ModelRuns = today, 0
	}
	r.st.ModelRuns++
	r.st.LastModelRun = now
	if err := saveState(r.o.Home, r.st); err != nil {
		return "", err
	}
	return fileSHA256(filepath.Join(dir(r.o.Home), "runs.json"))
}

func (r *run) workOptions(root string, t Task) isolate.WorkerOptions {
	return isolate.WorkerOptions{
		Root:           root,
		Home:           r.o.Home,
		RealHome:       r.o.realHome(),
		Self:           r.o.self(),
		Repo:           r.o.Repo,
		Timeout:        workerTimeout,
		Model:          r.pickWorkerModel(t),
		DraftsOnly:     t.DraftsOnly,
		MaxWorkers:     1,
		Out:            io.Discard,
		Now:            r.o.Now,
		Auto:           true,
		Capsule:        r.o.resolvedPorts().capsuleDeps("", "work-kickoff"),
		TestRO:         r.o.TestRO,
		TestRW:         r.o.TestRW,
		TestUnconfined: r.o.TestUnconfined,
	}
}

func (r *run) pickWorkerModel(_ Task) string {
	return r.o.resolvedPorts().pickModel(r.o.Home, "mechanical", "flash")
}

func (r *run) finishWorker(ctx context.Context, root string, p *Project, t Task, k Kickoff, runner, runnerWhy, workerModel string, cfgBefore []byte, cfgErr error, stateHash string, snapBefore checkoutSnapshot, snapErr error, res isolate.WorkerResult, runErr error, learningCutoff time.Time) (string, []Finding) {
	defer r.cleanWorkerDrafts(root, res.DraftsDir)
	if err := verifyAutoDirs(r.o.Home); err != nil {
		r.failed, r.halted = true, true
		msg := withRunner("FAIL ("+oneLine(err.Error())+"); branch "+k.Branch+" kept", runnerWhy)
		return msg, []Finding{{"worker", t.Class, k.Branch, msg}}
	}
	if slices.Contains(res.Reasons, isolate.ReasonRealConfig) {
		return r.handleConfigTamper(k.Branch, runnerWhy)
	}
	tampered, updatedCfg := configTampered(r.o.Home, cfgBefore, cfgErr)
	if tampered {
		return r.handleConfigTamper(k.Branch, runnerWhy)
	}
	if updatedCfg != nil {
		r.cfg = *updatedCfg
	}
	if gotHash, err := fileSHA256(filepath.Join(dir(r.o.Home), "runs.json")); err != nil || gotHash != stateHash {
		return r.handleStateTamper(t.Class, k.Branch, runnerWhy)
	}
	if runErr != nil || res.Verdict != "PASS" {
		return r.handleWorkerFailure(t.Class, k.Branch, runnerWhy, res, runErr)
	}
	draftFindings, manifest, stats, err := r.collectAutoDrafts(root, k.Name, t.Class, res)
	if err != nil {
		r.failed = true
		msg := withRunner(fmt.Sprintf("FAIL (drafts: %s); branch %s kept", oneLine(err.Error()), k.Branch), runnerWhy)
		return msg, []Finding{{"worker", t.Class, k.Branch, msg}}
	}
	r.cleanWorkerDrafts(root, res.DraftsDir)
	if t.DraftsOnly && stats.invalid > 0 && stats.valid == 0 {
		r.failed = true
		msg := withRunner(fmt.Sprintf("FAIL (all %d drafts invalid); branch %s kept", stats.invalid, k.Branch), runnerWhy)
		return msg, append(draftFindings, Finding{"worker", t.Class, k.Branch, msg})
	}
	p.LastClass = t.Class
	r.recordLearningProgress(p, t, learningCutoff)
	v, bf := r.finishPassBranch(ctx, root, t, k, runner, runnerWhy, snapBefore, snapErr, res, manifest, workerModel)
	return v, append(draftFindings, bf...)
}

func (r *run) handleStateTamper(class, branch, runnerWhy string) (string, []Finding) {
	detail := "runs.json changed during the run"
	if err := saveState(r.o.Home, r.st); err != nil {
		detail += "; warning: could not restore state: " + oneLine(err.Error())
	}
	r.failed = true
	msg := withRunner("FAIL ("+detail+"); branch "+branch+" kept", runnerWhy)
	return msg, []Finding{{"worker", class, branch, msg}}
}

func (r *run) handleWorkerFailure(class, branch, runnerWhy string, res isolate.WorkerResult, runErr error) (string, []Finding) {
	r.failed = true
	if slices.Contains(res.Reasons, isolate.ReasonLeadChanged) {
		return r.checkoutMovedFail(runnerWhy, class, branch)
	}
	why := strings.Join(res.Reasons, "; ")
	if runErr != nil {
		why = oneLine(runErr.Error())
	}
	msg := withRunner(fmt.Sprintf("FAIL (%s); branch %s kept", why, branch), runnerWhy)
	fs := []Finding{{"worker", class, branch, msg}}
	if slices.Contains(res.Reasons, isolate.ReasonCredentials) {
		fs = append(fs, credFailureFindings(branch, res.Notes)...)
	}
	return msg, fs
}

const (
	credNoteMarker    = isolate.ReasonCredentials + " (BUG-160): "
	credDetailMaxByte = 320
	credItemMaxByte   = 160
)

func credFailureFindings(branch string, notes []string) []Finding {
	var out []Finding
	for _, note := range notes {
		clean := oneLine(note)
		idx := strings.Index(clean, credNoteMarker)
		if idx < 0 {
			continue
		}
		detail := trimUTF8(redactCredNote(clean[idx:]), credDetailMaxByte)
		out = append(out, Finding{"worker", "credentials", branch, detail})
	}
	return out
}

func redactCredNote(clean string) string {
	prefix := credNoteMarker[:len(credNoteMarker)-2]
	rest := strings.TrimSpace(clean[len(credNoteMarker):])
	if rest == "" {
		return prefix
	}
	parts := strings.Split(rest, "), ")
	for i, part := range parts {
		if i < len(parts)-1 {
			part += ")"
		}
		red := redact.Redact(strings.TrimSpace(part))
		parts[i] = trimUTF8(red, credItemMaxByte)
	}
	joined := prefix + ": " + strings.Join(parts, ", ")
	if redact.Redact(joined) != joined {
		return prefix + ": [redacted by fyr]"
	}
	return joined
}

func trimUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	limit := max(0, maxBytes-3)
	for len(s) > limit {
		_, size := utf8.DecodeLastRuneInString(s)
		if size <= 0 {
			break
		}
		s = s[:len(s)-size]
	}
	return s + "..."
}

func (r *run) recordLearningProgress(p *Project, t Task, cutoff time.Time) {
	mark := cutoff
	if mark.IsZero() {
		mark = r.o.now()
	}
	switch t.Class {
	case ClassMemoryConsolidation:
		p.LastMemoryConsolidation = r.o.now()
	case ClassRetroLite:
		p.LastRetroLite = mark
		p.PendingMemoryCandidates = t.Count
	case ClassMemoryCandidates:
		p.LastMemoryCandidates = mark
		p.PendingMemoryCandidates = 0
	}
}

func (r *run) finishPassBranch(ctx context.Context, root string, t Task, k Kickoff, runner, runnerWhy string, snapBefore checkoutSnapshot, snapErr error, res isolate.WorkerResult, manifest *simManifest, workerModel string) (string, []Finding) {
	if t.Outcome == OutcomeEvalGate {
		if !r.again(root) {
			msg := withRunner(fmt.Sprintf("stopped before eval gate (%s); branch %s kept", r.verdict, k.Branch), runnerWhy)
			return msg, []Finding{{"worker", t.Class, k.Branch, msg}}
		}
		return r.evalGateBranch(ctx, root, t, k, runner, runnerWhy, snapBefore, snapErr, res, manifest, workerModel)
	}
	msg := withRunner(fmt.Sprintf("PASS; branch %s kept", k.Branch), runnerWhy)
	return msg, []Finding{{"worker", t.Class, k.Branch, msg}}
}

// deleteBranch deletes a worker branch after an applied PASS, with hooks,
// replace refs, grafts, commit-graph and GPG signing off (§ The Kickoff and the branch).
func deleteBranch(root, branch string) error {
	_, err := applyGit(root, nil, "branch", "-D", "--", branch)
	return err
}
