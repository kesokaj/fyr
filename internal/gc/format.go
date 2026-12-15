package gc

import (
	"fmt"
	"strings"
	"time"
)

// FormatReport renders a human-readable summary of a Run or dry-run report.
func FormatReport(rep Report) string {
	var b strings.Builder
	gcWriteReportHeader(&b, rep)
	gcWriteReportItems(&b, rep.Items)
	gcWriteReportDBs(&b, rep.DBReports)
	gcWriteUnlabeled(&b, rep.Unlabeled, rep.UnlabeledBytes)
	gcWriteErrors(&b, rep.Errors)
	return strings.TrimRight(b.String(), "\n")
}

func gcWriteReportHeader(b *strings.Builder, rep Report) {
	if rep.Skipped {
		fmt.Fprintf(b, "gc: skipped (%s)\n", gcSanitizeASCII(rep.SkipReason))
		return
	}
	verb := "done"
	reclaimWord := "reclaimed"
	if rep.DryRun {
		verb = "dry-run"
		reclaimWord = "would reclaim"
	}
	fmt.Fprintf(b, "gc: %s (files=%d dirs=%d stripped=%d kept=%d pruned_manifest=%d %s=%s)\n",
		verb, rep.DeletedFiles, rep.DeletedDirs, rep.StrippedEntries,
		rep.KeptEntries, rep.PrunedManifest, reclaimWord, gcHumanBytes(rep.ReclaimedBytes))
	if rep.ProjectSkipped {
		fmt.Fprintf(b, "  project: skipped (%s)\n", gcSanitizeASCII(rep.ProjectSkipReason))
	}
}

func gcWriteReportItems(b *strings.Builder, items []SweepItem) {
	for _, it := range items {
		fmt.Fprintf(b, "  [%s] %s: %s (%s, %s)\n",
			gcSanitizeASCII(it.Scope), gcSanitizeASCII(it.Action), gcSanitizeASCII(it.Path),
			gcSanitizeASCII(it.Producer), gcHumanBytes(it.Bytes))
	}
}

func gcWriteReportDBs(b *strings.Builder, dbs []DBCompactReport) {
	for _, db := range dbs {
		p := gcSanitizeASCII(db.Path)
		if db.Error != "" {
			fmt.Fprintf(b, "  [db] error %s: %s\n", p, gcSanitizeASCII(db.Error))
			continue
		}
		if db.Skipped {
			fmt.Fprintf(b, "  [db] %s: %s (%s)\n", p, gcSanitizeASCII(db.SkipReason), gcHumanBytes(db.BeforeBytes))
			continue
		}
		fmt.Fprintf(b, "  [db] %s: %s -> %s (reclaimed %s)\n",
			p, gcHumanBytes(db.BeforeBytes), gcHumanBytes(db.AfterBytes), gcHumanBytes(db.ReclaimedBytes))
	}
}

// FormatStatus renders a human-readable summary of StatusReport.
func FormatStatus(rep StatusReport) string {
	var b strings.Builder
	gcWriteStatusHeader(&b, rep)
	fmt.Fprintf(&b, "  config:      %s (hook_interval=%s grace_window=%s keep_eval_runs=%d)\n",
		gcSanitizeASCII(rep.ConfigPath), gcSanitizeASCII(rep.Config.HookInterval),
		gcSanitizeASCII(rep.Config.GraceWindow), rep.Config.KeepEvalRuns)
	gcWriteStatusState(&b, rep)
	gcWriteScopeFootprint(&b, "project", rep.Project)
	if rep.ProjectSkipped {
		fmt.Fprintf(&b, "  project:     skipped (%s)\n", gcSanitizeASCII(rep.ProjectSkipReason))
	}
	gcWriteScopeFootprint(&b, "eval", rep.Eval)
	if len(rep.EvalRoots) > 0 {
		cleanRoots := make([]string, len(rep.EvalRoots))
		for i, r := range rep.EvalRoots {
			cleanRoots[i] = gcSanitizeASCII(r)
		}
		fmt.Fprintf(&b, "  eval roots:  %s\n", strings.Join(cleanRoots, ", "))
	}
	gcWriteScopeFootprint(&b, "tmp", rep.Tmp)
	fmt.Fprintf(&b, "  db:          %s\n", gcHumanBytes(rep.DBBytes))
	fmt.Fprintf(&b, "  total:       %s labeled (%s reclaimable), %s unlabeled\n",
		gcHumanBytes(rep.TotalLabeled), gcHumanBytes(rep.TotalReclaim), gcHumanBytes(rep.TotalUnlabeled))
	gcWriteUnlabeled(&b, rep.UnlabeledItems, rep.TotalUnlabeled)
	gcWriteErrors(&b, rep.Errors)
	return strings.TrimRight(b.String(), "\n")
}

func gcWriteStatusHeader(b *strings.Builder, rep StatusReport) {
	switch {
	case rep.ConfigErr != "":
		fmt.Fprintf(b, "gc: config error (%s)\n", gcSanitizeASCII(rep.ConfigErr))
	case rep.KillSwitch != "":
		fmt.Fprintf(b, "gc: off (kill switch: %s)\n", gcSanitizeASCII(rep.KillSwitch))
	case rep.Enabled:
		b.WriteString("gc: on\n")
	default:
		b.WriteString("gc: off\n")
	}
}

func gcWriteStatusState(b *strings.Builder, rep StatusReport) {
	if rep.StateErr != "" {
		fmt.Fprintf(b, "  state error: %s\n", gcSanitizeASCII(rep.StateErr))
		return
	}
	if !rep.HasState || rep.State.LastRun.IsZero() {
		b.WriteString("  last run:    never\n")
		return
	}
	fmt.Fprintf(b, "  last run:    %s (deleted=%d reclaimed=%s)\n",
		rep.State.LastRun.UTC().Format(time.RFC3339), rep.State.LastDeletedCount, gcHumanBytes(rep.State.LastReclaimedBytes))
	if rep.State.LastError != "" {
		fmt.Fprintf(b, "  last error:  %s\n", gcSanitizeASCII(rep.State.LastError))
	}
}

func gcWriteScopeFootprint(b *strings.Builder, name string, fp ScopeFootprint) {
	fmt.Fprintf(b, "  %-12s %d labeled (%s), %d reclaimable (%s), %d pinned (%s), %d unlabeled (%s)\n",
		name+":", fp.LabeledCount, gcHumanBytes(fp.LabeledBytes),
		fp.ReclaimableCount, gcHumanBytes(fp.ReclaimableBytes),
		fp.PinnedCount, gcHumanBytes(fp.PinnedBytes),
		fp.UnlabeledCount, gcHumanBytes(fp.UnlabeledBytes))
}

// FormatAdopt renders a human-readable summary of an AdoptReport.
func FormatAdopt(rep AdoptReport) string {
	var b strings.Builder
	verb := "done"
	if rep.DryRun {
		verb = "dry-run"
	}
	fmt.Fprintf(&b, "gc adopt: %s (dirs=%d files=%d bytes=%s skipped=%d)\n",
		verb, rep.AdoptedDirs, rep.AdoptedFiles, gcHumanBytes(rep.AdoptedBytes), rep.Skipped)
	if rep.ProjectSkipped {
		fmt.Fprintf(&b, "  project: skipped (%s)\n", gcSanitizeASCII(rep.ProjectSkipReason))
	}
	for _, it := range rep.Items {
		fmt.Fprintf(&b, "  [%s] %s (%s, producer=%s, ttl=%s, %s)\n",
			gcSanitizeASCII(it.Scope), gcSanitizeASCII(it.Path), gcSanitizeASCII(it.Kind),
			gcSanitizeASCII(it.Producer), gcSanitizeASCII(it.TTL), gcHumanBytes(it.Bytes))
	}
	gcWriteErrors(&b, rep.Errors)
	return strings.TrimRight(b.String(), "\n")
}

func gcWriteUnlabeled(b *strings.Builder, items []UnlabeledEntry, totalBytes int64) {
	if len(items) == 0 && totalBytes == 0 {
		return
	}
	fmt.Fprintf(b, "  unlabeled:   %d items (%s, never auto-deleted; run fyr gc adopt or fyr gc mark)\n",
		len(items), gcHumanBytes(totalBytes))
	for _, u := range items {
		fmt.Fprintf(b, "    [%s] %s (%s)\n", gcSanitizeASCII(u.Scope), gcSanitizeASCII(u.Path), gcHumanBytes(u.Bytes))
	}
}

func gcWriteErrors(b *strings.Builder, errs []string) {
	for _, e := range errs {
		fmt.Fprintf(b, "  error:       %s\n", gcSanitizeASCII(e))
	}
}

func gcHumanBytes(n int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n < kib:
		return fmt.Sprintf("%d B", n)
	case n < mib:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(kib))
	case n < gib:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(mib))
	default:
		return fmt.Sprintf("%.2f GiB", float64(n)/float64(gib))
	}
}
