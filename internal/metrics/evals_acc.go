package metrics

import "time"

// rowAcc gathers one line of the view: its trials' counts, then the steps
// of their main sessions.
type rowAcc struct {
	n, c, errors int
	last         int64
	runs         []string // the counted trials' runs
	unclaimed    []string // the sessions counted as trials of their own
	seen         map[string]bool
	kind         string // the newest counted trial's; trials come oldest first
	expect       ExpectMatch

	sessions, durN               int
	turns, tools, errs, retries  int64
	in, out, cache, peaks, durMs int64
	activeMs                     int64
	seqs                         [][]string
}

func (a *rowAcc) count(t evalTrial) {
	switch t.status {
	case "pass":
		a.n++
		a.c++
	case "fail":
		a.n++
	case "error":
		a.errors++
	}
	a.last = max(a.last, t.start)
	if t.sessionID != "" {
		a.unclaimed = append(a.unclaimed, t.sessionID)
	} else {
		a.runs = append(a.runs, t.run)
		a.kind = t.kind
	}
}

type evalSessionPick struct {
	id         string
	child      bool
	start, end int64
}

type evalSessionGroup struct {
	a     *rowAcc
	picks []evalSessionPick
}

// addSessions walks the sessions of the lines' trials, grouped by non-empty
// run (falling back to session id) so parent, parented children, and
// run_workflow children roll up into 1 trial session count with summed tokens.
func (s *Store) addSessions(lines map[rowKey]*rowAcc) error {
	groups, err := s.loadEvalSessionGroups(lines)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if err := s.applyEvalSessionGroup(g); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) loadEvalSessionGroups(lines map[rowKey]*rowAcc) ([]*evalSessionGroup, error) {
	byRun, byID := indexLineLookups(lines)
	rows, err := s.db.Query(`SELECT id, COALESCE(run, ''), COALESCE(NULLIF(run, ''), id),
		COALESCE(parent_id, ''), COALESCE(agent_type, ''), COALESCE(started_at, 0), COALESCE(ended_at, 0)
		FROM sessions WHERE substr(label, 1, length(?)) = ? ORDER BY started_at, id`, evalPrefix, evalPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type groupKey struct {
		a   *rowAcc
		key string
	}
	byGroup := map[groupKey]*evalSessionGroup{}
	var groups []*evalSessionGroup
	for rows.Next() {
		var id, run, gkey, parentID, agentType string
		var start, end int64
		if err := rows.Scan(&id, &run, &gkey, &parentID, &agentType, &start, &end); err != nil {
			return nil, err
		}
		a := matchSessionAcc(byID, byRun, id, run)
		if a == nil {
			continue
		}
		gk := groupKey{a: a, key: gkey}
		g := byGroup[gk]
		if g == nil {
			g = &evalSessionGroup{a: a}
			byGroup[gk] = g
			groups = append(groups, g)
		}
		g.picks = append(g.picks, evalSessionPick{
			id: id, child: parentID != "" || agentType != "", start: start, end: end,
		})
	}
	return groups, rows.Err()
}

func indexLineLookups(lines map[rowKey]*rowAcc) (byRun, byID map[string]*rowAcc) {
	byRun, byID = map[string]*rowAcc{}, map[string]*rowAcc{}
	for _, a := range lines {
		for _, r := range a.runs {
			byRun[r] = a
		}
		for _, id := range a.unclaimed {
			byID[id] = a
		}
	}
	return byRun, byID
}

func matchSessionAcc(byID, byRun map[string]*rowAcc, id, run string) *rowAcc {
	if a := byID[id]; a != nil {
		return a
	}
	if run != "" {
		return byRun[run]
	}
	return nil
}

func (s *Store) applyEvalSessionGroup(g *evalSessionGroup) error {
	g.a.sessions++
	var st evalSessionState
	var durMs int64
	var hasDur, hasMain bool
	for _, p := range g.picks {
		steps, err := s.stepsOf(p.id)
		if err != nil {
			return err
		}
		if p.child {
			g.a.addChildTokens(steps)
			continue
		}
		hasMain = true
		if p.end > p.start && p.start > 0 {
			durMs += p.end - p.start
			hasDur = true
		}
		st.last, st.lastHash = 0, ""
		for _, step := range steps {
			g.a.addStep(&st, step)
		}
	}
	if hasDur {
		g.a.durMs += durMs
		g.a.durN++
	}
	g.a.peaks += st.peak
	if hasMain {
		g.a.seqs = append(g.a.seqs, st.seq)
	}
	return nil
}

func (a *rowAcc) addChildTokens(steps []stp) {
	for _, step := range steps {
		if a.isReplayedStep(step) {
			continue
		}
		a.in += step.In
		a.out += step.Out
		a.cache += step.CR + step.CW
	}
}

// evalSessionState tracks per-trial step state for main sessions in a group:
// a user step is a turn, a tool step with a tool a call, a Bash call whose
// command hash repeats the last one a retry, a gap under activeGap active
// time; a step replayed from another session of the row is counted once.
type evalSessionState struct {
	last, peak int64
	lastHash   string
	seq        []string
}

func (a *rowAcc) addStep(s *evalSessionState, st stp) {
	if a.isReplayedStep(st) {
		return
	}
	a.addActiveTime(s, st.TS)
	a.in += st.In
	a.out += st.Out
	a.cache += st.CR + st.CW
	s.peak = max(s.peak, st.Ctx)
	if st.Kind == "user" {
		a.turns++
		return
	}
	if st.Kind == "tool" && st.Tool != "" {
		a.addToolStep(s, st)
	}
}

func (a *rowAcc) isReplayedStep(st stp) bool {
	if st.Kind != "tool" && st.Kind != "assistant" && st.Kind != "generation" {
		return false
	}
	if a.seen[st.Ext] {
		return true
	}
	a.seen[st.Ext] = true
	return false
}

func (a *rowAcc) addActiveTime(s *evalSessionState, ts int64) {
	if ts <= 0 {
		return
	}
	if s.last > 0 && ts-s.last < activeGap.Milliseconds() {
		a.activeMs += ts - s.last
	}
	s.last = ts
}

func (a *rowAcc) addToolStep(s *evalSessionState, st stp) {
	a.tools++
	s.seq = append(s.seq, st.Tool)
	if st.IsErr && !st.Denied {
		a.errs++
	}
	if st.Tool != "Bash" {
		s.lastHash = ""
		return
	}
	if st.Hash != "" && st.Hash == s.lastHash {
		a.retries++
	}
	s.lastHash = st.Hash
}

// row is the line's numbers: absent where the line has none to give.
func (a *rowAcc) row(k rowKey, flags []string) EvalRow {
	r := EvalRow{Row: rowName(k.label), Version: k.version, Kind: a.kind, N: a.n, C: a.c, Errors: a.errors, Flags: flags,
		Last: time.UnixMilli(a.last).UTC().Format("2006-01-02")}
	if r.Flags == nil {
		r.Flags = []string{}
	}
	if r.Kind == "" {
		r.Kind = kindCapability
	}
	if a.expect.N > 0 {
		r.Expect = &a.expect
	}
	if v, ok := PassAtK(a.n, a.c, 1); ok {
		r.PassAt1 = ptr(round4(v))
	}
	if v, ok := PassPowK(a.n, a.c, 3); ok {
		r.PassPow3 = ptr(round4(v))
	}
	if a.n > 0 {
		lo, hi := Wilson(a.n, a.c, 1.96)
		r.Wilson95 = &[2]float64{round4(lo), round4(hi)}
	}
	if 0 < a.c && a.c < a.n {
		r.Flip = 1
	}
	if a.sessions > 0 {
		r.Means = a.means()
	}
	return r
}

func (a *rowAcc) means() *EvalMeans {
	n := float64(a.sessions)
	m := &EvalMeans{Sessions: a.sessions,
		Turns: round4(float64(a.turns) / n), ToolCalls: round4(float64(a.tools) / n),
		TokensIn: round4(float64(a.in) / n), TokensOut: round4(float64(a.out) / n), TokensCache: round4(float64(a.cache) / n),
		ActiveSeconds: round4(float64(a.activeMs) / 1000 / n), Retries: round4(float64(a.retries) / n),
		PeakContext: round4(float64(a.peaks) / n)}
	if a.durN > 0 {
		m.SessionSeconds = ptr(round4(float64(a.durMs) / 1000 / float64(a.durN)))
	}
	if a.tools > 0 {
		m.ToolErrorRate = ptr(round4(float64(a.errs) / float64(a.tools)))
	}
	return m
}

// suiteOf is the suite over the view's rows with a graded trial, each
// indicator row left out of its numbers and in its own rate.
func suiteOf(rows []EvalRow, lines map[rowKey]*rowAcc, keys []rowKey) EvalSuite {
	var su EvalSuite
	var ps []float64
	simSum := 0.0
	for i, r := range rows {
		if r.Kind == kindIndicator {
			continue
		}
		su.Errors += r.Errors
		if r.N > 0 {
			su.Rows++
			su.Trials += r.N
			ps = append(ps, float64(r.C)/float64(r.N))
		}
		if seqs := lines[keys[i]].seqs; len(seqs) >= 2 {
			simSum += pairwise(seqs)
			su.SimilarityOfRows++
		}
	}
	if len(ps) > 0 {
		mean, lo, hi := rateOver(ps)
		su.PassRate = ptr(round4(mean))
		su.Wilson95 = &[2]float64{round4(lo), round4(hi)}
		su.COut = ptr(round4(OutcomeConsistency(ps)))
	}
	if su.SimilarityOfRows > 0 {
		su.Similarity = ptr(round4(simSum / float64(su.SimilarityOfRows)))
	}
	su.Regression, su.Adversarial, su.Indicator = kindRate(rows, kindRegression), kindRate(rows, kindAdversarial), kindRate(rows, kindIndicator)
	return su
}

// rateOver is the mean of ps (one or more) with its Wilson 95 % interval
// over them.
func rateOver(ps []float64) (mean, lo, hi float64) {
	for _, p := range ps {
		mean += p
	}
	mean /= float64(len(ps))
	lo, hi = WilsonRate(len(ps), mean, 1.96)
	return mean, lo, hi
}

// kindRate is the rate of kind's rows with a graded trial, nil with none.
func kindRate(rows []EvalRow, kind string) *KindRate {
	var ps []float64
	trials := 0
	for _, r := range rows {
		if r.Kind == kind && r.N > 0 {
			ps = append(ps, float64(r.C)/float64(r.N))
			trials += r.N
		}
	}
	if len(ps) == 0 {
		return nil
	}
	mean, lo, hi := rateOver(ps)
	return &KindRate{Rows: len(ps), Trials: trials, PassRate: round4(mean), Wilson95: [2]float64{round4(lo), round4(hi)}}
}

// pairwise is the mean SeqSimilarity over every pair of seqs (two or more).
func pairwise(seqs [][]string) float64 {
	sum, pairs := 0.0, 0
	for i := range seqs {
		for j := i + 1; j < len(seqs); j++ {
			sum += SeqSimilarity(seqs[i], seqs[j])
			pairs++
		}
	}
	return sum / float64(pairs)
}

func ptr[T any](v T) *T { return &v }
