package auto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

type convCacheKey struct {
	sinceNano, cutoffNano int64
	hasSince, hasCutoff   bool
}

func makeConvCacheKey(since, cutoff time.Time) convCacheKey {
	return convCacheKey{
		sinceNano:  since.UnixNano(),
		cutoffNano: cutoff.UnixNano(),
		hasSince:   !since.IsZero(),
		hasCutoff:  !cutoff.IsZero(),
	}
}

type projectPassCache struct {
	root          string
	cutoff        time.Time
	hasCutoff     bool
	convs         map[convCacheKey][]convSource
	digests       map[string]SessionDigest
	digestBuilds  int
	metricsOpened bool
	metricsStore  *metrics.Store
	metricsTmp    string
	summaryLoaded bool
	summary       *metrics.Summary
	propsLoaded   bool
	props         []brain.Record
	propsErr      error
}

// beginProjectPass installs a per-project sweep cache so task selection and
// learning-input construction share one cutoff, conversation slice,
// SessionDigest map, metrics.Snapshot, and open-proposals query.
func (r *run) beginProjectPass(root string) func() {
	r.sweepCache = &projectPassCache{
		root:    root,
		convs:   map[convCacheKey][]convSource{},
		digests: map[string]SessionDigest{},
	}
	return func() {
		r.finishPassMetrics()
		r.sweepCache = nil
	}
}

// finishPassMetrics closes and deletes the cached metrics snapshot tempdir so
// nothing stays open across a 30-minute worker run.
func (r *run) finishPassMetrics() {
	if r.sweepCache == nil {
		return
	}
	if r.sweepCache.metricsStore != nil {
		_ = r.sweepCache.metricsStore.Close()
		r.sweepCache.metricsStore = nil
	}
	if r.sweepCache.metricsTmp != "" {
		_ = os.RemoveAll(r.sweepCache.metricsTmp)
		r.sweepCache.metricsTmp = ""
	}
}

func (r *run) sweepConversationCutoff() time.Time {
	if r.sweepCache == nil {
		return r.conversationCutoff()
	}
	if !r.sweepCache.hasCutoff {
		r.sweepCache.cutoff = r.conversationCutoff()
		r.sweepCache.hasCutoff = true
	}
	return r.sweepCache.cutoff
}

func (r *run) sweepOpenProposals() ([]brain.Record, error) {
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	if r.sweepCache == nil {
		return brain.List(g, brain.ListFilter{Kind: "proposal", Open: true})
	}
	if !r.sweepCache.propsLoaded {
		r.sweepCache.props, r.sweepCache.propsErr = brain.List(g, brain.ListFilter{Kind: "proposal", Open: true})
		r.sweepCache.propsLoaded = true
	}
	return r.sweepCache.props, r.sweepCache.propsErr
}

func (r *run) openMetricsSnapshot() (*metrics.Store, string, error) {
	mp := metrics.Path(r.o.Home)
	if _, err := os.Lstat(mp); err != nil {
		return nil, "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(mp), "auto-metrics-")
	if err != nil {
		return nil, "", err
	}
	s, err := metrics.Snapshot(mp, tmp)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, "", err
	}
	return s, tmp, nil
}

func (r *run) sweepMetricsSnapshot() (*metrics.Store, func()) {
	if r.sweepCache == nil {
		s, tmp, err := r.openMetricsSnapshot()
		if err != nil {
			return nil, func() {}
		}
		return s, func() {
			_ = s.Close()
			_ = os.RemoveAll(tmp)
		}
	}
	if !r.sweepCache.metricsOpened {
		r.sweepCache.metricsOpened = true
		if s, tmp, err := r.openMetricsSnapshot(); err == nil {
			r.sweepCache.metricsStore = s
			r.sweepCache.metricsTmp = tmp
		}
	}
	return r.sweepCache.metricsStore, func() {}
}

func isSendMessageTool(name string) bool {
	return strings.EqualFold(name, "send_message") || strings.HasSuffix(strings.ToLower(name), ":send_message")
}

func extractCallTools(raw any) []pendingToolCall {
	tcs, ok := raw.([]any)
	if !ok {
		return nil
	}
	var tools []pendingToolCall
	for _, rawTC := range tcs {
		tm, ok := rawTC.(map[string]any)
		if !ok {
			continue
		}
		name := firstString(tm, "name", "tool")
		if name == "" {
			continue
		}
		tc := pendingToolCall{name: name, cmd: extractToolCallCommand(tm)}
		if isSendMessageTool(name) {
			tc.msg = extractSendMessage(tm)
		}
		tools = append(tools, tc)
	}
	return tools
}

func extractToolCallCommand(m map[string]any) string {
	return extractFieldFromMap(m, 0, "CommandLine", "command_line", "command", "cmd")
}

func extractSendMessage(m map[string]any) string {
	return extractFieldFromMap(m, 0, "Message", "message")
}

func extractFieldFromMap(m map[string]any, depth int, keys ...string) string {
	if depth > 4 || len(m) == 0 {
		return ""
	}
	if val := firstString(m, keys...); val != "" {
		return val
	}
	for _, k := range []string{"args", "arguments", "input", "function"} {
		if val := extractFieldFromValue(m[k], depth+1, keys...); val != "" {
			return val
		}
	}
	return ""
}

func extractFieldFromValue(v any, depth int, keys ...string) string {
	switch x := v.(type) {
	case map[string]any:
		return extractFieldFromMap(x, depth, keys...)
	case string:
		var sub map[string]any
		if strings.HasPrefix(strings.TrimSpace(x), "{") && json.Unmarshal([]byte(x), &sub) == nil {
			return extractFieldFromMap(sub, depth, keys...)
		}
	}
	return ""
}

func summarizeSendMessage(raw string) string {
	redacted := redact.Redact(raw)
	var parts []string
	walkDigestLines(redacted, func(sub string) {
		s := oneLine(sub)
		if s == "" || isNoiseMetadataLine(strings.ToLower(s)) {
			return
		}
		parts = append(parts, s)
	})
	if len(parts) == 0 {
		return ""
	}
	return trail.TruncateUTF8(strings.Join(parts, " ; "), 400)
}

func redactStepContent(st transcriptStep, line string) string {
	if st.rawJSON {
		return redact.RedactJSONL(line)
	}
	return redact.Redact(st.content)
}

func isStructuredEmptyStep(m map[string]any, st transcriptStep) bool {
	if isAssistantRole(st.role) || len(st.callTools) > 0 || st.stepMsg != "" {
		return true
	}
	if st.stepTool != "" && !isToolResultRole(st.role) && st.status != "ERROR" {
		return true
	}
	for _, k := range []string{"thinking", "thought", "content"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func isSkippedStepRole(role string) bool {
	return strings.EqualFold(role, "SYSTEM_MESSAGE") || strings.EqualFold(role, "system") || strings.EqualFold(role, "THINKING") || strings.EqualFold(role, "THOUGHT")
}

func isUserRole(role string) bool {
	return strings.EqualFold(role, "user") || strings.EqualFold(role, "USER_INPUT")
}

func isPlannerRole(role string) bool {
	return strings.EqualFold(role, "PLANNER_RESPONSE") || strings.EqualFold(role, "assistant")
}

func isToolResultRole(role string) bool {
	return strings.EqualFold(role, "GENERIC") || strings.EqualFold(role, "tool") || strings.EqualFold(role, "tool_result")
}

func isToolExecutionError(content string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(content)), "encountered error in tool execution:")
}
