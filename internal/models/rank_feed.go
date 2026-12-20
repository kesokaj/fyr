package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

const (
	rankMaxRedirects = 3
	rankMaxErrBytes  = 240
)

// RankFeedOptions configures HTTP fetching, cache TTL, clock seams, and offline mode.
type RankFeedOptions struct {
	BaseURL    string
	HTTPClient *http.Client
	Now        func() time.Time
	TTL        time.Duration
	Force      bool
	Offline    bool
	UserAgent  string
}

type rankComparisonRow struct {
	ID                string   `json:"id"`
	ModelID           string   `json:"modelId"`
	CreatorID         string   `json:"creatorId"`
	HostingProviderID string   `json:"hostingProviderId"`
	Provider          string   `json:"provider"`
	Input             *float64 `json:"input"`
	Output            *float64 `json:"output"`
	Speed             *float64 `json:"speed"`
	Latency           *float64 `json:"latency"`
	Context           *int64   `json:"context"`
	MaxOutput         *int64   `json:"maxOutput"`
	Cutoff            string   `json:"cutoff"`
}

type rankIndexResponse struct {
	Version      string               `json:"version"`
	CalculatedAt string               `json:"calculatedAt"`
	Scores       []rankIndexScore     `json:"scores"`
	Components   []RankIndexComponent `json:"components"`
}

type rankIndexScore struct {
	ModelID  string   `json:"modelId"`
	Score    *float64 `json:"score"`
	Rank     *int     `json:"rank"`
	Coverage *int     `json:"coverage"`
	Status   string   `json:"status"`
}

// RefreshRankFeedIfDue refreshes <home>/.config/fyr/models-rank-cache.json when
// due or forced, failing open to preserve existing cached models on any error.
func RefreshRankFeedIfDue(ctx context.Context, home string, opts RankFeedOptions) (RankCache, bool, error) {
	existing, ok, _ := LoadRankCache(home)
	if opts.Offline || os.Getenv(EnvOffline) == "1" {
		return existing, false, nil
	}
	now := modelsNow(opts.Now).UTC()
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultRankFeedTTL
	}
	if !opts.Force && !RankFeedDue(existing, ok, now, ttl) {
		return existing, false, nil
	}
	nowStr := now.Format(time.RFC3339)
	updated, err := fetchAndMergeRankFeed(ctx, existing, opts, nowStr)
	if err != nil {
		failed := recordRankFailure(existing, opts.BaseURL, nowStr, err)
		if strings.TrimSpace(home) != "" {
			_ = SaveRankCache(home, failed)
		}
		return failed, true, err
	}
	if strings.TrimSpace(home) != "" {
		if serr := SaveRankCache(home, updated); serr != nil {
			return updated, true, serr
		}
	}
	return updated, true, nil
}

func recordRankFailure(existing RankCache, rawBase, nowStr string, err error) RankCache {
	existing.LastAttemptedAt = nowStr
	existing.LastError = sanitizeRankErr(err)
	if existing.SchemaVersion == 0 {
		existing.SchemaVersion = rankCacheSchemaVersion
	}
	if existing.Source == "" {
		existing.Source = sanitizeRankBaseSource(rawBase)
	}
	return existing
}

func sanitizeRankBaseSource(raw string) string {
	effective := nonEmpty(strings.TrimSpace(raw), DefaultRankBaseURL)
	u, err := url.Parse(effective)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return DefaultRankBaseURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return DefaultRankBaseURL
	}
	return nonEmpty(rankPrintable(scheme+"://"+u.Host), DefaultRankBaseURL)
}

func fetchAndMergeRankFeed(ctx context.Context, existing RankCache, opts RankFeedOptions, nowStr string) (RankCache, error) {
	baseURL, baseStr, allowLoopbackHTTP, err := parseRankBaseURL(opts.BaseURL)
	if err != nil {
		return RankCache{}, err
	}
	client := buildRankHTTPClient(baseURL, allowLoopbackHTTP, opts.HTTPClient)
	ua := nonEmpty(strings.TrimSpace(rankPrintable(opts.UserAgent)), "fyr")

	cachedETag := ""
	if existing.ETag != "" && len(existing.Models) > 0 {
		cachedETag = existing.ETag
	}
	etag, unchanged, err := fetchRankChanges(ctx, client, baseStr+"/api/changes?limit=1", ua, cachedETag)
	if err != nil {
		return RankCache{}, err
	}
	if unchanged {
		existing.SchemaVersion = rankCacheSchemaVersion
		existing.Source = nonEmpty(existing.Source, baseStr)
		existing.LastCheckedAt = nowStr
		existing.LastAttemptedAt = nowStr
		existing.LastError = ""
		return existing, nil
	}
	var comp struct {
		Models []rankComparisonRow `json:"models"`
	}
	if err := fetchRankJSON(ctx, client, baseStr+"/api/models/comparison", ua, "/api/models/comparison", &comp); err != nil {
		return RankCache{}, err
	}
	var idx rankIndexResponse
	if err := fetchRankJSON(ctx, client, baseStr+"/api/rank-index", ua, "/api/rank-index", &idx); err != nil {
		return RankCache{}, err
	}
	return buildMergedRankCache(baseStr, etag, nowStr, comp.Models, idx), nil
}

func parseRankBaseURL(raw string) (*url.URL, string, bool, error) {
	custom := strings.TrimSpace(raw)
	effective := nonEmpty(custom, DefaultRankBaseURL)
	u, err := url.Parse(effective)
	if err != nil {
		return nil, "", false, errors.New("invalid rank base URL")
	}
	if u.User != nil {
		return nil, "", false, errors.New("invalid rank base URL: userinfo not allowed")
	}
	if u.Host == "" || u.Opaque != "" {
		return nil, "", false, errors.New("invalid rank base URL: missing host")
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, "", false, errors.New("invalid rank base URL: path, query, and fragment not allowed")
	}
	scheme := strings.ToLower(u.Scheme)
	allowLoopbackHTTP := custom != "" && scheme == "http" && isLoopbackHost(u.Hostname())
	if scheme != "https" && !allowLoopbackHTTP {
		return nil, "", false, fmt.Errorf("disallowed rank base URL scheme %q", u.Scheme)
	}
	return u, scheme + "://" + u.Host, allowLoopbackHTTP, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func buildRankHTTPClient(base *url.URL, allowLoopbackHTTP bool, custom *http.Client) *http.Client {
	c := http.Client{Timeout: RankFeedHTTPTimeout}
	if custom != nil {
		c = *custom
		if c.Timeout <= 0 {
			c.Timeout = RankFeedHTTPTimeout
		}
	}
	origCheck := c.CheckRedirect
	safeCheck := rankCheckRedirect(base, allowLoopbackHTTP)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := safeCheck(req, via); err != nil {
			return err
		}
		if origCheck != nil {
			return origCheck(req, via)
		}
		return nil
	}
	return &c
}

func rankCheckRedirect(base *url.URL, allowLoopbackHTTP bool) func(*http.Request, []*http.Request) error {
	wantHostPort := canonicalHostPort(base)
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > rankMaxRedirects {
			return fmt.Errorf("rank feed exceeded %d redirects", rankMaxRedirects)
		}
		return validateRankRedirectURL(req.URL, wantHostPort, allowLoopbackHTTP)
	}
}

func validateRankRedirectURL(u *url.URL, wantHostPort string, allowLoopbackHTTP bool) error {
	if u.User != nil {
		return errors.New("rank feed redirect with userinfo not allowed")
	}
	if u.Opaque != "" {
		return errors.New("rank feed redirect to opaque URL not allowed")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowLoopbackHTTP && scheme == "http") {
		return fmt.Errorf("rank feed redirect to disallowed scheme %q", u.Scheme)
	}
	if canonicalHostPort(u) != wantHostPort {
		return fmt.Errorf("rank feed redirect to disallowed host %q", u.Host)
	}
	escaped := u.EscapedPath()
	if u.RawPath != "" || strings.ContainsAny(escaped, "%\\") || strings.ContainsAny(u.Path, "%\\") {
		return errors.New("rank feed redirect with encoded path not allowed")
	}
	cleanPath := path.Clean("/" + strings.ToLower(escaped))
	if cleanPath == "/api/subscriptions" || strings.HasPrefix(cleanPath, "/api/subscriptions/") {
		return errors.New("rank feed redirect to forbidden subscriptions endpoint")
	}
	if !isAllowedRankFeedPath(cleanPath) {
		return fmt.Errorf("rank feed redirect to disallowed path %q", cleanPath)
	}
	return nil
}

func isAllowedRankFeedPath(cleanPath string) bool {
	switch cleanPath {
	case "/api/changes", "/api/models/comparison", "/api/rank-index":
		return true
	default:
		return false
	}
}

func canonicalHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

func doRankGet(ctx context.Context, client *http.Client, endpoint, ua, ifNoneMatch string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	return client.Do(req)
}

func fetchRankChanges(ctx context.Context, client *http.Client, endpoint, ua, cachedETag string) (etag string, unchanged bool, err error) {
	resp, err := doRankGet(ctx, client, endpoint, ua, cachedETag)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && cachedETag != "" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return cachedETag, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("rank /api/changes status %d", resp.StatusCode)
	}
	body, err := readBoundedBody(resp.Body)
	if err != nil {
		return "", false, fmt.Errorf("rank /api/changes: %w", err)
	}
	var payload struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", false, fmt.Errorf("rank /api/changes json: %w", err)
	}
	etag = rankBoundETag(resp.Header.Get("ETag"))
	if etag != "" && cachedETag != "" && etag == cachedETag {
		return etag, true, nil
	}
	return etag, false, nil
}

func fetchRankJSON(ctx context.Context, client *http.Client, endpoint, ua, label string, dst any) error {
	resp, err := doRankGet(ctx, client, endpoint, ua, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("rank %s status %d", label, resp.StatusCode)
	}
	body, err := readBoundedBody(resp.Body)
	if err != nil {
		return fmt.Errorf("rank %s: %w", label, err)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("rank %s json: %w", label, err)
	}
	return nil
}

func readBoundedBody(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, RankFeedMaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > RankFeedMaxBodyBytes {
		return nil, fmt.Errorf("response body exceeds %d bytes", RankFeedMaxBodyBytes)
	}
	return data, nil
}

func buildMergedRankCache(baseStr, etag, nowStr string, compRows []rankComparisonRow, idx rankIndexResponse) RankCache {
	bestRows := dedupeComparisonRows(compRows)
	modelsMap := make(map[string]RankModelSnapshot, len(bestRows))
	for key, row := range bestRows {
		modelsMap[key] = snapshotFromComparisonRow(key, row)
	}
	version := rankSafeToken(idx.Version, rankMaxVersionBytes)
	applyRankIndexScores(modelsMap, idx.Scores)
	applyRankIndexComponents(modelsMap, idx.Components, version)
	return RankCache{
		SchemaVersion:         rankCacheSchemaVersion,
		Source:                rankBoundString(baseStr, rankMaxSourceBytes),
		ETag:                  rankBoundETag(etag),
		LastCheckedAt:         nowStr,
		LastAttemptedAt:       nowStr,
		RankIndexVersion:      version,
		RankIndexCalculatedAt: rankBoundString(idx.CalculatedAt, rankMaxShortFieldBytes),
		Models:                modelsMap,
	}
}

func applyRankIndexScores(modelsMap map[string]RankModelSnapshot, scores []rankIndexScore) {
	for _, sc := range scores {
		key := normalizeRankModelKey(sc.ModelID)
		if key == "" {
			continue
		}
		snap := modelsMap[key]
		if snap.ModelID == "" {
			snap.ModelID = key
		}
		if validNonNegFloat(sc.Score) {
			v := *sc.Score
			snap.IndexScore = &v
		}
		if sc.Rank != nil && *sc.Rank > 0 {
			snap.IndexRank = *sc.Rank
		}
		if sc.Coverage != nil && *sc.Coverage >= 0 {
			snap.IndexCoverage = *sc.Coverage
		}
		snap.IndexStatus = rankBoundString(sc.Status, rankMaxShortFieldBytes)
		modelsMap[key] = snap
	}
}

func applyRankIndexComponents(modelsMap map[string]RankModelSnapshot, components []RankIndexComponent, version string) {
	compsByModel := make(map[string][]RankIndexComponent)
	for _, c := range components {
		if key := normalizeRankModelKey(c.ModelID); key != "" {
			compsByModel[key] = append(compsByModel[key], c)
		}
	}
	for key, comps := range compsByModel {
		snap := modelsMap[key]
		if snap.ModelID == "" {
			snap.ModelID = key
		}
		prior, count, src := ComputeCodingPrior(comps, version)
		snap.CodingPrior = prior
		snap.CodingComponentCount = count
		snap.CodingPriorSource = src
		modelsMap[key] = snap
	}
}

func dedupeComparisonRows(rows []rankComparisonRow) map[string]rankComparisonRow {
	best := make(map[string]rankComparisonRow, len(rows))
	for _, row := range rows {
		key := normalizeRankModelKey(row.ModelID)
		if key == "" {
			continue
		}
		if prev, ok := best[key]; !ok || betterComparisonRow(row, prev) {
			best[key] = row
		}
	}
	return best
}

func betterComparisonRow(a, b rankComparisonRow) bool {
	if aSelf, bSelf := rowIsSelfHosted(a), rowIsSelfHosted(b); aSelf != bSelf {
		return aSelf
	}
	if aPriced, bPriced := validRankPrice(a.Input) && validRankPrice(a.Output), validRankPrice(b.Input) && validRankPrice(b.Output); aPriced != bPriced {
		return aPriced
	}
	if aSpeed, bSpeed := a.Speed != nil && validRankTPS(*a.Speed), b.Speed != nil && validRankTPS(*b.Speed); aSpeed != bSpeed {
		return aSpeed
	}
	if aCtx, bCtx := a.Context != nil && validRankContextWindow(*a.Context), b.Context != nil && validRankContextWindow(*b.Context); aCtx != bCtx {
		return aCtx
	}
	aTie := nonEmpty(strings.TrimSpace(a.ID), nonEmpty(strings.TrimSpace(a.HostingProviderID), strings.TrimSpace(a.Provider)))
	bTie := nonEmpty(strings.TrimSpace(b.ID), nonEmpty(strings.TrimSpace(b.HostingProviderID), strings.TrimSpace(b.Provider)))
	if aTie != bTie {
		return aTie < bTie
	}
	if a.HostingProviderID != b.HostingProviderID {
		return a.HostingProviderID < b.HostingProviderID
	}
	return a.Provider < b.Provider
}

func rowIsSelfHosted(r rankComparisonRow) bool {
	h := strings.TrimSpace(r.HostingProviderID)
	return h != "" && strings.EqualFold(h, strings.TrimSpace(r.CreatorID))
}

func snapshotFromComparisonRow(key string, row rankComparisonRow) RankModelSnapshot {
	snap := RankModelSnapshot{
		ModelID:           key,
		CreatorID:         row.CreatorID,
		HostingProviderID: row.HostingProviderID,
		Provider:          row.Provider,
		KnowledgeCutoff:   row.Cutoff,
	}
	if validRankPrice(row.Input) {
		v := *row.Input
		snap.InputPricePer1M = &v
	}
	if validRankPrice(row.Output) {
		v := *row.Output
		snap.OutputPricePer1M = &v
	}
	if row.Speed != nil && validRankTPS(*row.Speed) {
		snap.TokensPerSec = *row.Speed
	}
	if row.Latency != nil && validRankLatency(*row.Latency) {
		snap.LatencySeconds = *row.Latency
	}
	if row.Context != nil && validRankContextWindow(*row.Context) {
		snap.ContextWindow = *row.Context
	}
	if row.MaxOutput != nil && *row.MaxOutput > 0 && *row.MaxOutput <= overridesMaxContextWindow {
		snap.MaxOutputTokens = *row.MaxOutput
	}
	sanitizeRankSnapshot(&snap)
	return snap
}

func normalizeRankModelKey(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || len(trimmed) > rankMaxModelIDBytes {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(rankPrintable(trimmed)))
}

func sanitizeRankErr(err error) string {
	if err == nil {
		return ""
	}
	clean := strings.Join(strings.Fields(rankPrintable(err.Error())), " ")
	return trail.TruncateUTF8(clean, rankMaxErrBytes)
}
