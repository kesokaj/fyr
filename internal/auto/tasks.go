package auto

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	memoryConsolidationThreshold = 10
	distillRepeatThreshold       = 3
	learningInputCap             = 48 << 10
	brainTranscriptMaxBytes      = 256 << 10
)

var distillSlugRe = regexp.MustCompile(`[^a-z0-9-]+`)

// pickProjectTask selects the highest-priority due class for root after
// rotating p.LastClass to the end (§ Task classes).
func (r *run) pickProjectTask(root string, p *Project, findings []Finding) *Task {
	for _, c := range rotatedClasses(r.isHarnessCheckout(root), p.LastClass) {
		if t := r.triggerProjectClass(root, p, c.Name, findings); t != nil {
			return t
		}
	}
	return nil
}

func (r *run) triggerProjectClass(root string, p *Project, class string, _ []Finding) *Task {
	switch class {
	case ClassMemoryConsolidation:
		if n := r.countMemoriesSince(root, p.LastMemoryConsolidation); n >= memoryConsolidationThreshold {
			return preparedTask(ClassMemoryConsolidation, nil, "", n)
		}
	case ClassRetroLite:
		if convs := r.conversationsSince(root, p.LastRetroLite); len(convs) > 0 {
			return preparedTask(ClassRetroLite, nil, "", len(convs))
		}
		if sigs := r.unaddressedDiagnosticSignals(root); len(sigs) > 0 {
			return preparedTask(ClassRetroLite, nil, "", len(sigs))
		}
	case ClassMemoryCandidates:
		if p.PendingMemoryCandidates > 0 {
			if convs := r.conversationsSince(root, p.LastMemoryCandidates); len(convs) > 0 {
				return preparedTask(ClassMemoryCandidates, nil, "", len(convs))
			}
		}
	case ClassDistill:
		if slug, n := r.repeatedVerbSequence(root); n >= distillRepeatThreshold && slug != "" {
			if r.isHarnessCheckout(root) {
				t := preparedTask(ClassDistill, []string{"skills/auto-distilled-" + slug + "/"}, "", n)
				if t != nil {
					t.Outcome = OutcomeEvalGate
				}
				return t
			}
			return preparedTask(ClassDistill, []string{".agents/skills/auto-distilled-" + slug + "/"}, "", n)
		}
	case ClassMissingSkill:
		if id, n := r.missingSkillProposal(root); id != "" {
			return preparedTask(ClassMissingSkill, nil, id, n)
		}
	case ClassHarnessEdit:
		return r.triggerHarnessEdit(root)
	}
	return nil
}

func (r *run) countMemoriesSince(root string, since time.Time) int {
	global := root == "" || root == globalWorkspace
	dirArg := root
	if global {
		dirArg = ""
	}
	recs, err := brain.List(brain.Options{Home: r.o.Home, Dir: dirArg, Global: global, Now: r.o.Now}, brain.ListFilter{Kind: "memory"})
	if err != nil {
		return 0
	}
	n := 0
	for _, rec := range recs {
		if rec.Status != "closed" {
			continue
		}
		if since.IsZero() {
			n++
			continue
		}
		if t, err := time.Parse(time.RFC3339, rec.Updated); err == nil && t.After(since) {
			n++
		}
	}
	return n
}

type convSource struct {
	label, text string
}

func (r *run) conversationCutoff() time.Time {
	if r.cfg.ConversationIdle == "" {
		return time.Time{}
	}
	idle, err := span(r.cfg.ConversationIdle)
	if err != nil || idle <= 0 {
		return time.Time{}
	}
	return r.o.now().Add(-idle)
}

func (r *run) conversationsSince(root string, since time.Time) []convSource {
	return r.conversationsSinceCutoff(root, since, r.sweepConversationCutoff())
}

func (r *run) conversationsSinceCutoff(root string, since, cutoff time.Time) []convSource {
	if r.sweepCache != nil && r.sweepCache.root == root {
		ck := makeConvCacheKey(since, cutoff)
		if cached, ok := r.sweepCache.convs[ck]; ok {
			return slices.Clone(cached)
		}
	}
	var out []convSource
	homes := []string{r.o.realHome()}
	if r.o.Home != "" && r.o.Home != homes[0] {
		homes = append(homes, r.o.Home)
	}
	seen := map[string]bool{}
	for _, h := range homes {
		if h == "" {
			continue
		}
		out = r.appendHomeConversations(out, seen, h, root, since, cutoff)
	}
	if r.sweepCache != nil && r.sweepCache.root == root {
		r.sweepCache.convs[makeConvCacheKey(since, cutoff)] = slices.Clone(out)
	}
	return out
}

func (r *run) appendHomeConversations(out []convSource, seen map[string]bool, h, root string, since, cutoff time.Time) []convSource {
	ports := r.o.resolvedPorts()
	if ports.ReadAgyConversations != nil {
		if agy, err := ports.ReadAgyConversations(h, root, since, cutoff); err == nil {
			out = appendAgyConversations(out, seen, agy)
			if hasConversationSummariesDB(h) {
				return out
			}
		}
	}
	return appendDirConversations(out, seen, h, root, since, cutoff)
}

func appendAgyConversations(out []convSource, seen map[string]bool, agy []AgyConversation) []convSource {
	for _, a := range agy {
		if !seen[a.ID] && strings.TrimSpace(a.Text) != "" && !isSelfReferentialLog(a.Text) {
			redacted := redact.Redact(a.Text)
			if dream.IsCanarySmokeTranscript(redacted) {
				continue
			}
			seen[a.ID] = true
			out = append(out, convSource{label: "antigravity " + a.ID, text: redacted})
		}
	}
	return out
}

func hasConversationSummariesDB(home string) bool {
	info, err := os.Lstat(filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db"))
	return err == nil && info.Mode().IsRegular()
}

func isSelfReferentialLog(raw string) bool {
	return strings.Contains(raw, "This is a Kickoff written by fyr auto.") ||
		strings.Contains(raw, "You are the dreamer of a coding-agent harness")
}

func appendDirConversations(out []convSource, seen map[string]bool, home, root string, since, cutoff time.Time) []convSource {
	brainRoot, ok := openNoSymlinkSubroot(home, ".gemini", "antigravity-cli", "brain")
	if !ok {
		return out
	}
	defer brainRoot.Close()
	d, err := brainRoot.Open(".")
	if err != nil {
		return out
	}
	names, err := d.Readdirnames(-1)
	_ = d.Close()
	if err != nil {
		return out
	}
	slices.Sort(names)
	for _, convID := range names {
		if seen[convID] || convID == "" || convID == "." || convID == ".." {
			continue
		}
		raw, ok := readBrainTranscriptForRoot(brainRoot, home, convID, root, since, cutoff)
		if ok && !isSelfReferentialLog(raw) {
			redacted := redact.RedactJSONL(raw)
			if dream.IsCanarySmokeTranscript(redacted) {
				continue
			}
			seen[convID] = true
			out = append(out, convSource{label: convID, text: redacted})
		}
	}
	return out
}

func readBrainTranscriptForRoot(brainRoot *os.Root, home, convID, root string, since, cutoff time.Time) (string, bool) {
	if root == "" {
		return "", false
	}
	cur, ok := stepAutoRootDir(brainRoot, convID)
	if !ok {
		return "", false
	}
	for _, seg := range []string{".system_generated", "logs"} {
		next, ok := stepAutoRootDir(cur, seg)
		_ = cur.Close()
		if !ok {
			return "", false
		}
		cur = next
	}
	defer cur.Close()
	f, err := cur.OpenFile("transcript.jsonl", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || (!since.IsZero() && !info.ModTime().After(since)) || (!cutoff.IsZero() && info.ModTime().After(cutoff)) {
		return "", false
	}
	s, err := readBoundedTranscriptFile(f, brainTranscriptMaxBytes)
	if err != nil {
		return "", false
	}
	return s, transcriptMatchesRootForHome(s, root, home)
}

func transcriptMatchesRootForHome(text, root, home string) bool {
	if h := strings.TrimSpace(home); filepath.IsAbs(h) {
		home = filepath.Clean(h)
	} else {
		home = ""
	}
	if primary := extractWorkspaceFromLines(text, true, home); primary != "" {
		if isHomeWorkspacePath(primary, home) {
			return transcriptHomeTargetsMatchRoot(text, root, home)
		}
		return workspaceMatchesRoot(primary, root)
	}
	return textMentionsPath(text, root)
}

func isHomeWorkspacePath(ws, home string) bool {
	if ws == "~" {
		return true
	}
	cleanWS := canonicalWorkspacePath(ws)
	return home != "" && cleanWS != "" && cleanWS == canonicalWorkspacePath(home)
}

func extractWorkspaceFromLines(text string, parseJSON bool, home string) string {
	expectBullet := false
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			expectBullet = false
			continue
		}
		if p, next := extractWorkspaceLineStep(line, parseJSON, expectBullet, home); p != "" {
			return p
		} else {
			expectBullet = next
		}
	}
	return ""
}

func extractWorkspaceLineStep(line string, parseJSON, expectBullet bool, home string) (string, bool) {
	if expectBullet {
		if rest, ok := strings.CutPrefix(line, "-"); ok {
			if p := parseTranscriptWorkspaceToken(rest, home); p != "" {
				return p, false
			}
		}
	}
	if parseJSON && strings.HasPrefix(line, "{") {
		return extractWorkspaceFromJSONLine(line, home), false
	}
	return extractPlainWorkspaceLine(line, home)
}

func extractWorkspaceFromJSONLine(line, home string) string {
	var obj map[string]any
	if json.Unmarshal([]byte(line), &obj) != nil {
		return ""
	}
	if p := findJSONWorkspaceInMap(obj, 0, home); p != "" {
		return p
	}
	return extractWorkspaceFromJSONStrings(obj, home)
}

func findJSONWorkspacePath(v any, depth int, home string) string {
	if depth > 6 {
		return ""
	}
	if m, ok := v.(map[string]any); ok {
		return findJSONWorkspaceInMap(m, depth, home)
	}
	list, _ := v.([]any)
	for _, elem := range list {
		if p := findJSONWorkspacePath(elem, depth+1, home); p != "" {
			return p
		}
	}
	return ""
}

func findJSONWorkspaceInMap(m map[string]any, depth int, home string) string {
	for _, k := range []string{"workspace_paths", "workspacePaths"} {
		if p := firstWorkspacePathFromJSON(m[k], home); p != "" {
			return p
		}
	}
	for _, k := range []string{"metadata", "context", "session", "payload", "data", "args"} {
		if p := findJSONWorkspacePath(m[k], depth+1, home); p != "" {
			return p
		}
	}
	return ""
}

func firstWorkspacePathFromJSON(raw any, home string) string {
	if s, ok := raw.(string); ok {
		return parseTranscriptWorkspaceToken(s, home)
	}
	list, _ := raw.([]any)
	for _, elem := range list {
		if s, ok := elem.(string); ok {
			if p := parseTranscriptWorkspaceToken(s, home); p != "" {
				return p
			}
		}
	}
	return ""
}

func extractWorkspaceFromJSONStrings(obj map[string]any, home string) string {
	for _, k := range []string{"content", "text", "prompt", "msg", "system", "system_prompt"} {
		if s, ok := obj[k].(string); ok {
			if p := extractWorkspaceFromLines(s, false, home); p != "" {
				return p
			}
		}
	}
	if msg, ok := obj["message"].(map[string]any); ok {
		return extractWorkspaceFromJSONStrings(msg, home)
	}
	return ""
}

func extractPlainWorkspaceLine(line, home string) (string, bool) {
	if rest, ok := recordFieldVal(line, "active workspaces:"); ok {
		p := parseTranscriptWorkspaceToken(rest, home)
		return p, p == ""
	}
	if rest, ok := recordFieldVal(line, "command working directory:"); ok {
		return parseTranscriptWorkspaceToken(rest, home), false
	}
	if rest, ok := recordFieldVal(line, "project:"); ok {
		return parseExplicitTargetPath(rest, home), false
	}
	return "", false
}

func readBoundedTranscriptFile(f *os.File, maxBytes int64) (string, error) {
	if maxBytes <= 0 {
		return "", nil
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() <= maxBytes {
		b, err := io.ReadAll(io.LimitReader(f, maxBytes))
		return string(b), err
	}
	const markerReserve = 64
	if maxBytes <= markerReserve*2 {
		b, err := io.ReadAll(io.LimitReader(f, maxBytes))
		return trimTranscriptHead(string(b)), err
	}
	headBudget := (maxBytes - markerReserve) / 2
	tailBudget := maxBytes - markerReserve - headBudget
	headRaw, err := io.ReadAll(io.LimitReader(f, headBudget))
	if err != nil {
		return "", err
	}
	tailStart := max(int64(len(headRaw)), info.Size()-tailBudget)
	seekSkipped := tailStart > int64(len(headRaw))
	if _, err := f.Seek(tailStart, io.SeekStart); err != nil {
		return "", err
	}
	tailRaw, err := io.ReadAll(io.LimitReader(f, tailBudget))
	if err != nil {
		return "", err
	}
	return formatBoundedHeadTail(string(headRaw), string(tailRaw), info.Size(), seekSkipped), nil
}

func formatBoundedHeadTail(headRaw, tailRaw string, totalSize int64, seekSkipped bool) string {
	head := strings.TrimRight(trimTranscriptHead(headRaw), "\n")
	tail := strings.TrimLeft(trimTranscriptTail(tailRaw, seekSkipped), "\n")
	dropped := totalSize - int64(len(head)) - int64(len(tail))
	if dropped <= 0 {
		if head != "" && tail != "" {
			return head + "\n" + tail
		}
		return head + tail
	}
	if tail == "" {
		return fmt.Sprintf("%s\n[... truncated %d bytes ...]", head, dropped)
	}
	return fmt.Sprintf("%s\n[... truncated %d bytes ...]\n%s", head, dropped, tail)
}

func trimTranscriptHead(raw string) string {
	s := raw
	limit := max(0, len(s)-utf8.UTFMax)
	for i := len(s) - 1; i >= limit; i-- {
		if utf8.RuneStart(s[i]) {
			if r, size := utf8.DecodeRuneInString(s[i:]); r == utf8.RuneError && size == 1 {
				s = s[:i]
			}
			break
		}
	}
	if nl := strings.LastIndexByte(s, '\n'); nl >= len(s)/2 {
		s = s[:nl]
	}
	return s
}

func trimTranscriptTail(raw string, seekSkipped bool) string {
	s := raw
	if seekSkipped {
		nl := strings.IndexByte(s, '\n')
		if nl < 0 {
			return ""
		}
		s = s[nl+1:]
	}
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func textMentionsPath(text, root string) bool {
	clean := filepath.Clean(root)
	if clean != "/" {
		clean = strings.TrimRight(clean, "/")
	}
	if clean == "" {
		return false
	}
	for start := 0; start < len(text); {
		idx := strings.Index(text[start:], clean)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(clean)
		if pathBoundaryBefore(text, pos) && pathBoundaryAfter(text, end, clean) {
			return true
		}
		start = pos + 1
	}
	return false
}

func pathBoundaryBefore(s string, pos int) bool {
	if pos == 0 {
		return true
	}
	b := s[pos-1]
	if b == '/' {
		return pos >= 3 && s[pos-3:pos] == "://"
	}
	return !isPathWordByte(b)
}

func pathBoundaryAfter(s string, end int, clean string) bool {
	if end == len(s) {
		return true
	}
	b := s[end]
	return b == '/' || clean == "/" || !isPathWordByte(b)
}

func isPathWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '.' || b == '-'
}

func (r *run) repeatedVerbSequence(root string) (string, int) {
	bySess, order := r.readSessionVerbs(root)
	counts := map[string]int{}
	bestSeq, bestN := "", 0
	for _, sid := range order {
		vs := bySess[sid]
		if len(vs) < 2 {
			continue
		}
		seq := strings.Join(vs, ",")
		counts[seq]++
		if counts[seq] > bestN {
			bestSeq, bestN = seq, counts[seq]
		}
	}
	if bestN < distillRepeatThreshold {
		return "", 0
	}
	slug := strings.Trim(distillSlugRe.ReplaceAllString(strings.ToLower(bestSeq), "-"), "-")
	if len(slug) > 24 {
		slug = strings.TrimRight(slug[:24], "-")
	}
	if slug == "" {
		slug = "workflow"
	}
	skillPath := filepath.Join(root, ".agents", "skills", "auto-distilled-"+slug, "SKILL.md")
	if r.isHarnessCheckout(root) {
		skillPath = filepath.Join(root, "skills", "auto-distilled-"+slug, "SKILL.md")
	}
	if _, err := os.Stat(skillPath); err == nil {
		return "", 0
	}
	return slug, bestN
}

func (r *run) readSessionVerbs(root string) (map[string][]string, []string) {
	s, closeSnap := r.sweepMetricsSnapshot()
	if s == nil {
		return nil, nil
	}
	defer closeSnap()
	bySess, order, err := s.ProjectVerbs(root, 100)
	if err != nil {
		return nil, nil
	}
	return bySess, order
}

func (r *run) missingSkillProposal(root string) (string, int) {
	root, ok := autoUsableProjectPath(root)
	if !ok {
		return "", 0
	}
	recs, err := r.sweepOpenProposals()
	if err != nil {
		return "", 0
	}
	var ids []string
	for _, rec := range recs {
		proj, ok := autoUsableProjectPath(rec.Project)
		if !ok || !trail.SameDir(proj, root) {
			continue
		}
		lowTitle := strings.ToLower(rec.Title)
		lowBody := strings.ToLower(rec.Body)
		if strings.Contains(lowTitle, "missing skill") || strings.Contains(lowBody, "missing-skill:") {
			ids = append(ids, rec.ID)
		}
	}
	if len(ids) == 0 {
		return "", 0
	}
	return ids[0], len(ids)
}
