package dream

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

type plannedDraft struct {
	dst  string
	body []byte
}

type draftPlan struct {
	items []plannedDraft
	lines []string
}

// writeCounts stores validated proposals, ratings, and draft skills (in order:
// planDrafts -> propose -> WriteRatings -> commitDrafts) so drafts and ratings
// only persist after propose() succeeds. Returns non-draft-wrapper proposals
// and validated session ratings written.
func (o Options) writeCounts(conf string, c Collected, r response, cli string, t0 time.Time) (int, int, error) {
	if o.hooks != nil && strings.TrimSpace(o.Home) != "" && hooksForHome(o.Home) != o.hooks {
		defer registerHomeHooks(o.Home, o.hooks)()
	}
	day := t0.Format("2006-01-02")
	plan, err := o.planDrafts(filepath.Join(conf, "proposals", "dream"), c.Name, day, r.Skills)
	if err != nil {
		return 0, 0, err
	}
	ratings := o.validRatings(c, r.Ratings, t0)
	head := o.header(c, cli, day)
	ps := o.buildProposals(head, r.Proposals, ratings)
	wrapperTitle := "Dream, harness — draft skills for " + c.Name
	hasWrapper := len(plan.lines) > 0
	if hasWrapper {
		ps = append(ps, brain.Proposal{Title: wrapperTitle, Body: head + strings.Join(plan.lines, "\n") + "\n"})
	}
	proj := c.Root
	ps, err = dedupeProposals(o.Home, proj, ps)
	if err != nil {
		return 0, 0, err
	}
	nProps := len(ps)
	if hasWrapper && nProps > 0 && ps[nProps-1].Title == wrapperTitle {
		nProps--
	}
	var ids []string
	if len(ps) > 0 {
		ids, err = o.proposeForHome()(o.Home, proj, ps, t0)
		if err != nil {
			return 0, 0, err
		}
	}
	if err := o.persistRatings(c.Root, ratings); err != nil {
		return 0, 0, err
	}
	if err := commitDrafts(plan); err != nil {
		return 0, 0, err
	}
	if len(ps) > 0 && !o.DryRun {
		o.syncDreamTodoAndLog(conf, proj, ps, ids, t0)
	}
	return nProps, len(ratings), nil
}

type dreamSyncBatch struct {
	root       string
	firstID    string
	firstTitle string
	count      int
}

func (o Options) syncDreamTodoAndLog(conf, proj string, ps []brain.Proposal, ids []string, t0 time.Time) {
	batches := o.dreamSyncBatches(proj, ps, ids)
	if len(batches) == 0 {
		return
	}
	logf := func(string) {}
	if conf != "" {
		logf = logger(filepath.Join(conf, "dream.log"), o.Now)
	}
	for _, b := range batches {
		var entry *trail.LogEntry
		if b.firstID != "" {
			entry = &trail.LogEntry{
				Date:    t0.Format("2006-01-02"),
				Time:    t0.Format("15:04"),
				Tag:     "dream",
				Summary: dreamSyncLogSummary(b.firstTitle, b.count),
				ID:      b.firstID,
			}
		}
		res, err := SyncCleanMainTodoAndLog(o.Home, b.root, t0, entry)
		dreamSyncLogOutcome(logf, o.Home, b.root, res, err)
	}
}

func (o Options) dreamSyncBatches(proj string, ps []brain.Proposal, ids []string) []*dreamSyncBatch {
	var batches []*dreamSyncBatch
	for i, p := range ps {
		root := o.dreamSyncTargetRoot(proj, p)
		if root == "" {
			continue
		}
		id := ""
		if i < len(ids) {
			id = ids[i]
		}
		batches = appendDreamSyncBatch(batches, root, id, p.Title)
	}
	return batches
}

func (o Options) dreamSyncTargetRoot(proj string, p brain.Proposal) string {
	meta := parseProposalMeta(p.Title, p.Body)
	if meta.target == "harness" {
		if o.HarnessRepo != "" {
			if filepath.IsAbs(o.HarnessRepo) {
				return o.HarnessRepo
			}
			return ""
		}
		if proj != "" && proj != search.GlobalWorkspace && filepath.IsAbs(proj) && !(o.Home != "" && trail.SameDir(proj, o.Home)) && trail.HasHarnessTree(proj) {
			return proj
		}
		return ""
	}
	if proj == "" || proj == search.GlobalWorkspace || !filepath.IsAbs(proj) || (o.Home != "" && trail.SameDir(proj, o.Home)) {
		return ""
	}
	return proj
}

func appendDreamSyncBatch(batches []*dreamSyncBatch, root, id, title string) []*dreamSyncBatch {
	for _, b := range batches {
		if b.root == root || trail.SameDir(b.root, root) {
			b.count++
			if b.firstID == "" && id != "" {
				b.firstID = id
				b.firstTitle = title
			}
			return batches
		}
	}
	return append(batches, &dreamSyncBatch{root: root, firstID: id, firstTitle: title, count: 1})
}

func dreamSyncLogSummary(firstTitle string, count int) string {
	short := dreamDedupeStripPrefix(firstTitle)
	if short == "" {
		short = strings.TrimSpace(firstTitle)
	}
	if count <= 1 {
		return "queued " + short
	}
	return fmt.Sprintf("queued %d proposals (%s)", count, short)
}

func dreamSyncLogOutcome(logf func(string), home, root string, res TodoLogSyncResult, err error) {
	if err != nil {
		logf(root + " todo-sync error: " + scrub(err.Error(), home))
		return
	}
	if res.Committed {
		logf(root + " todo-sync committed DREAM/TODO")
		return
	}
	if res.Skipped != "" && res.Skipped != "no TODO.md" && res.Skipped != "not a git checkout" && res.Skipped != "no checkout" {
		logf(root + " todo-sync skipped: " + res.Skipped)
	}
}

func (o Options) planDrafts(dir, name, day string, skills []draft) (draftPlan, error) {
	var plan draftPlan
	reserved := map[string]bool{}
	safeName := safeFileName(name)
	for _, d := range skills {
		if !skillName.MatchString(d.Name) {
			plan.lines = append(plan.lines, fmt.Sprintf("Draft skill %q dropped: not a kebab-case name", o.line(d.Name)))
			continue
		}
		dst, err := uniqueFree(filepath.Join(dir, "drafts"), day+"-"+safeName+"-"+d.Name, "", reserved)
		if err != nil {
			return draftPlan{}, err
		}
		reserved[dst] = true
		desc, _ := json.Marshal(o.clean(d.Description))
		body := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", d.Name, desc, strings.TrimSpace(o.clean(d.Body)))
		plan.items = append(plan.items, plannedDraft{dst: dst, body: []byte(body)})
		plan.lines = append(plan.lines, "Draft skill: "+filepath.Join(dir, "drafts", filepath.Base(dst), "SKILL.md"))
	}
	return plan, nil
}

func commitDrafts(plan draftPlan) error {
	for _, it := range plan.items {
		if err := os.MkdirAll(it.dst, 0o700); err != nil {
			return err
		}
		if err := harness.WriteAtomic(filepath.Join(it.dst, "SKILL.md"), it.body, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (o Options) validProposal(p proposal) (proposal, bool) {
	kind := strings.ToLower(o.line(p.Kind))
	switch kind {
	case "rule", "skill", "procedure", "memory":
	default:
		return proposal{}, false
	}
	title := o.line(p.Title)
	text := strings.TrimSpace(o.clean(p.Text))
	if title == "" || text == "" {
		return proposal{}, false
	}
	target := "project"
	if strings.ToLower(o.line(p.Target)) == "harness" {
		target = "harness"
	}
	return proposal{
		Title: title, Kind: kind, Target: target, File: p.File, Text: text, Evidence: p.Evidence,
		SignalID:          cleanSignalID(o.line(p.SignalID)),
		ReportDate:        cleanReportDate(o.line(p.ReportDate)),
		ActionScope:       cleanActionScope(o.line(p.ActionScope)),
		RecommendedAction: o.line(p.RecommendedAction),
	}, true
}

func cleanSignalID(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "sig:") || len(s) < 5 || len(s) > 96 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != ':' && c != '_' && c != '-' {
			return ""
		}
	}
	return s
}

func (o Options) buildProposals(head string, props []proposal, ratings []metrics.SessionRating) []brain.Proposal {
	var ps []brain.Proposal
	var validProps []proposal
	for _, raw := range props {
		p, ok := o.validProposal(raw)
		if !ok {
			continue
		}
		validProps = append(validProps, p)
		// The target leads the title, so /retro tells a project's proposals
		// from the harness's without opening each (security review of the
		// dream over records, finding 3).
		ps = append(ps, brain.Proposal{Title: "Dream, " + p.Target + " — " + p.Title, Body: head + o.section(p)})
	}
	sessionsByTarget := targetSessionCounts(ratings)
	for _, rt := range ratings {
		if !needsSkillProposal(rt) || explicitProposalsCiteSession(validProps, rt.SessionID) {
			continue
		}
		target := resolvedSkillTarget(rt.TargetSkill)
		if prop, ok := o.ratingProposal(head, rt, sessionsByTarget[target]); ok {
			ps = append(ps, prop)
		}
	}
	return ps
}

// propose is brain.ProposeAll; a test replaces it.
var propose = brain.ProposeAll

func (o Options) proposeForHome() func(string, string, []brain.Proposal, time.Time) ([]string, error) {
	if o.hooks != nil {
		return o.hooks.proposeFn()
	}
	return hooksForHome(o.Home).proposeFn()
}

// header is what every proposal of one project's dream carries: where it came
// from and what the model read.
func (o Options) header(c Collected, cli, day string) string {
	counts := map[string]int{}
	for _, in := range c.Inputs {
		counts[in.Kind]++
	}
	var inputs []string
	for _, k := range promptOrder {
		inputs = append(inputs, fmt.Sprintf("%s %d", k, counts[k]))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Dream of %s, %s, by %s with no tool granted, from redacted inputs: %s.\n", o.line(c.Root), day, cli, strings.Join(inputs, ", "))
	if line := FormatLeftOutHeader(c.Dropped, o.line); line != "" {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

func (o Options) clean(s string) string { return scrub(s, o.Home) }

// indent prefixes every line of s with four spaces.
func indent(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	return "    " + strings.ReplaceAll(s, "\n", "\n    ")
}

// line is a one-line field: scrubbed, and its line breaks folded, so a model's
// title can never open a second **Status:** line or a fake section in the
// Status-driven queue (security review 2026-09-30).
func (o Options) line(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ").Replace(o.clean(s))), " ")
}

// unique is dir/base+ext, or with -2, -3 … when that exists.
func unique(dir, base, ext string) (string, error) {
	return uniqueFree(dir, base, ext, nil)
}

func uniqueFree(dir, base, ext string, reserved map[string]bool) (string, error) {
	for n := 1; n < 1000; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		p := filepath.Join(dir, name+ext)
		_, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			if !reserved[p] {
				return p, nil
			}
			continue
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for %s in %s", base, dir)
}
