package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/kesokaj/fyr/internal/models"
)

const (
	retDefaultTimeout = 15 * time.Second
	retMaxRespBytes   = 4 << 20
	retMaxListPages   = 100
	retCSRFHeader     = "x-antigravity-csrf-token"
	retServicePath    = "/product.v1.ConversationService/"
)

// Client sentinel errors.
var (
	ErrNonLoopback    = errors.New("non-loopback ANTIGRAVITY_LS_ADDRESS refused")
	ErrNotFound       = errors.New("conversation not found")
	ErrInvalidID      = errors.New("invalid conversation ID")
	ErrSandboxBlocked = errors.New("loopback ConversationService blocked by sandbox or unreachable")
)

// Conversation is the wire shape returned by ConversationService.
type Conversation struct {
	ID          string      `json:"id"`
	Metadata    Metadata    `json:"metadata"`
	Annotations Annotations `json:"annotations"`
	State       ConvState   `json:"state"`
}

// Metadata holds immutable conversation metadata from ConversationService.
type Metadata struct {
	CreateTime           string   `json:"createTime,omitempty"`
	ProjectID            string   `json:"projectId,omitempty"`
	EnvironmentID        string   `json:"environmentId,omitempty"`
	ParentConversationID string   `json:"parentConversationId,omitempty"`
	RootConversationID   string   `json:"rootConversationId,omitempty"`
	Tags                 []string `json:"tags,omitempty"`
}

// Annotations holds mutable user annotations from ConversationService.
type Annotations struct {
	Title               string   `json:"title,omitempty"`
	Tags                []string `json:"tags,omitempty"`
	Archived            bool     `json:"archived,omitempty"`
	Pinned              bool     `json:"pinned,omitempty"`
	Starred             bool     `json:"starred,omitempty"`
	ConversationGroupID string   `json:"conversationGroupId,omitempty"`
}

// ConvState holds lifecycle and timing state from ConversationService.
type ConvState struct {
	Summary    string `json:"summary,omitempty"`
	RunState   string `json:"runState,omitempty"`
	UpdateTime string `json:"updateTime,omitempty"`
}

// ListRequest is the JSON request body for ListConversations.
type ListRequest struct {
	PageSize             int      `json:"pageSize,omitempty"`
	Cursor               string   `json:"pageToken,omitempty"`
	ProjectID            string   `json:"projectId,omitempty"`
	ParentConversationID *string  `json:"parentConversationId,omitempty"`
	Tags                 []string `json:"tags,omitempty"`
	IncludeArchived      bool     `json:"includeArchived,omitempty"`
}

// ListResponse is the JSON response body for ListConversations.
type ListResponse struct {
	Conversations []Conversation `json:"conversations"`
	NextCursor    string         `json:"nextPageToken,omitempty"`
}

// CreatePromptItem is one text entry in a CreateConversation prompt payload.
type CreatePromptItem struct {
	Text string `json:"text"`
}

// CreateRequest is the JSON request body for CreateConversation.
type CreateRequest struct {
	ProjectID     string             `json:"projectId,omitempty"`
	EnvironmentID string             `json:"environmentId,omitempty"`
	Title         string             `json:"title,omitempty"`
	Tags          []string           `json:"tags,omitempty"`
	Model         string             `json:"model,omitempty"`
	Prompt        []CreatePromptItem `json:"prompt,omitempty"`
}

// CreateResponse is the JSON response body for CreateConversation.
type CreateResponse struct {
	Conversation Conversation `json:"conversation"`
}

// Client talks to Antigravity's ConversationService.
type Client interface {
	List(ctx context.Context, req ListRequest) (ListResponse, error)
	Get(ctx context.Context, id string) (Conversation, error)
	Archive(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
}

// Creator is implemented by *HTTPClient alongside Client.
type Creator interface {
	Create(ctx context.Context, req CreateRequest) (Conversation, error)
	Archive(ctx context.Context, id string) error
}

// HTTPClient is a loopback-only Connect HTTP+JSON client for ConversationService.
type HTTPClient struct {
	baseURL string
	csrf    string
	http    *http.Client
}

type retIDReq struct {
	ID string `json:"conversationId"`
}

type retArchiveReq struct {
	ID          string          `json:"conversationId"`
	Annotations retArchiveAnnot `json:"annotations"`
}

type retArchiveAnnot struct {
	Archived bool `json:"archived"`
}

type retConnectErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidateLoopbackAddress allows only host:port on localhost, 127.0.0.1, or ::1.
func ValidateLoopbackAddress(addr string) (string, error) {
	if addr == "" || strings.Contains(addr, "://") || strings.ContainsAny(addr, " \t\r\n/?#@") {
		return "", ErrNonLoopback
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", ErrNonLoopback
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return "", ErrNonLoopback
	}
	low := strings.ToLower(host)
	if low != "localhost" && low != "127.0.0.1" && low != "::1" {
		return "", ErrNonLoopback
	}
	return net.JoinHostPort(low, port), nil
}

// ValidateConvID rejects empty, dot-segment, path-separator, whitespace, or
// control-character conversation IDs.
func ValidateConvID(id string) error {
	if id == "" || id == "." || id == ".." {
		return fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	for _, r := range id {
		if r == '/' || r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%w: %q", ErrInvalidID, retOneLine(id))
		}
	}
	return nil
}

func retRefuseRedirect(*http.Request, []*http.Request) error {
	return errors.New("redirects are refused")
}

var retLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

func retLoopbackDialContext(base func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil {
		base = (&net.Dialer{Timeout: retDefaultTimeout}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid dial address %q", ErrNonLoopback, addr)
		}
		ips, err := retResolveLoopbackIPs(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := base(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func retResolveLoopbackIPs(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsLoopback() {
			return nil, fmt.Errorf("%w: resolved %q to non-loopback IP %s", ErrNonLoopback, host, ip)
		}
		return []net.IP{ip}, nil
	}
	resolved, err := retLookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("%w: host %q resolved to no addresses", ErrNonLoopback, host)
	}
	ips := make([]net.IP, 0, len(resolved))
	for _, r := range resolved {
		if !r.IP.IsLoopback() {
			return nil, fmt.Errorf("%w: host %q resolved to non-loopback IP %s", ErrNonLoopback, host, r.IP)
		}
		ips = append(ips, r.IP)
	}
	return ips, nil
}

// NewHTTPClient validates addr as loopback and requires a non-empty csrf value
// free of control characters.
func NewHTTPClient(addr, csrf string, httpClient *http.Client) (*HTTPClient, error) {
	norm, err := ValidateLoopbackAddress(addr)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(csrf) == "" || retHasControlChar(csrf) {
		return nil, errors.New("invalid Antigravity CSRF header value")
	}
	var hc *http.Client
	if httpClient == nil {
		hc = &http.Client{
			Timeout: retDefaultTimeout,
			Transport: &http.Transport{
				Proxy:       nil,
				DialContext: retLoopbackDialContext(nil),
			},
			CheckRedirect: retRefuseRedirect,
		}
	} else {
		cloned := *httpClient
		cloned.CheckRedirect = retRefuseRedirect
		if cloned.Transport == nil {
			cloned.Transport = &http.Transport{
				Proxy:       nil,
				DialContext: retLoopbackDialContext(nil),
			}
		} else if t, ok := cloned.Transport.(*http.Transport); ok {
			t2 := t.Clone()
			t2.Proxy = nil
			t2.DialContext = retLoopbackDialContext(t2.DialContext)
			cloned.Transport = t2
		}
		hc = &cloned
	}
	return &HTTPClient{
		baseURL: "http://" + norm + retServicePath,
		csrf:    csrf,
		http:    hc,
	}, nil
}

// List calls ListConversations.
func (c *HTTPClient) List(ctx context.Context, req ListRequest) (ListResponse, error) {
	var out ListResponse
	if _, err := c.call(ctx, "ListConversations", req, &out); err != nil {
		return ListResponse{}, err
	}
	return out, nil
}

// Create calls CreateConversation after validating ProjectID, EnvironmentID, and Model.
func (c *HTTPClient) Create(ctx context.Context, req CreateRequest) (Conversation, error) {
	if err := validateCreateRequest(req); err != nil {
		return Conversation{}, err
	}
	var out CreateResponse
	if _, err := c.call(ctx, "CreateConversation", req, &out); err != nil {
		return Conversation{}, err
	}
	if err := ValidateConvID(out.Conversation.ID); err != nil {
		return Conversation{}, fmt.Errorf("CreateConversation: %w", err)
	}
	return out.Conversation, nil
}

func validateCreateRequest(req CreateRequest) error {
	if strings.TrimSpace(req.ProjectID) == "" {
		return errors.New("CreateConversation: projectId is required")
	}
	if strings.TrimSpace(req.Model) == "" {
		return errors.New("CreateConversation: model is required")
	}
	if retHasControlChar(req.ProjectID) {
		return errors.New("CreateConversation: projectId contains control characters")
	}
	if retHasControlChar(req.EnvironmentID) {
		return errors.New("CreateConversation: environmentId contains control characters")
	}
	if retHasControlChar(req.Model) {
		return errors.New("CreateConversation: model contains control characters")
	}
	if models.IsTierAlias(req.Model) {
		return fmt.Errorf("CreateConversation: bare tier alias %q is forbidden; use a concrete model ID", strings.TrimSpace(req.Model))
	}
	return nil
}

func retHasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// Get calls GetConversation and maps 404 or Connect not_found to ErrNotFound.
func (c *HTTPClient) Get(ctx context.Context, id string) (Conversation, error) {
	if err := ValidateConvID(id); err != nil {
		return Conversation{}, err
	}
	var out Conversation
	status, err := c.call(ctx, "GetConversation", retIDReq{ID: id}, &out)
	if err != nil {
		if status == http.StatusNotFound || errors.Is(err, ErrNotFound) {
			return Conversation{}, ErrNotFound
		}
		return Conversation{}, err
	}
	return out, nil
}

// Archive calls UpdateConversation setting annotations.archived to true.
func (c *HTTPClient) Archive(ctx context.Context, id string) error {
	if err := ValidateConvID(id); err != nil {
		return err
	}
	req := retArchiveReq{ID: id, Annotations: retArchiveAnnot{Archived: true}}
	_, err := c.call(ctx, "UpdateConversation", req, nil)
	return err
}

// Delete calls DeleteConversation, treating 404 or Connect not_found as nil.
func (c *HTTPClient) Delete(ctx context.Context, id string) error {
	if err := ValidateConvID(id); err != nil {
		return err
	}
	status, err := c.call(ctx, "DeleteConversation", retIDReq{ID: id}, nil)
	if err != nil && (status == http.StatusNotFound || errors.Is(err, ErrNotFound)) {
		return nil
	}
	return err
}

func (c *HTTPClient) call(ctx context.Context, method string, body any, out any) (int, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+method, bytes.NewReader(payload))
	if err != nil {
		return 0, c.scrubError(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set(retCSRFHeader, c.csrf)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, c.classifyTransportError(err)
	}
	defer resp.Body.Close()
	raw, err := retReadLimitedResp(resp.Body, retMaxRespBytes)
	if err != nil {
		return resp.StatusCode, c.scrubError(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, c.parseHTTPError(method, resp.StatusCode, raw)
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, c.scrubError(fmt.Errorf("%s: decode response: %v", method, err))
		}
	}
	return resp.StatusCode, nil
}

func retReadLimitedResp(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return data, nil
}

func (c *HTTPClient) parseHTTPError(method string, status int, raw []byte) error {
	var ce retConnectErr
	_ = json.Unmarshal(raw, &ce)
	if status == http.StatusNotFound || strings.EqualFold(ce.Code, "not_found") {
		return ErrNotFound
	}
	detail := strings.TrimSpace(ce.Message)
	if detail == "" {
		detail = strings.TrimSpace(string(raw))
	}
	detail = retShort(c.scrubText(detail))
	code := retShort(c.scrubText(ce.Code))
	if status == http.StatusForbidden || strings.Contains(strings.ToLower(detail), "not allowed for http") {
		if code != "" {
			return fmt.Errorf("%w: %s: HTTP %d (%s): %s", ErrSandboxBlocked, method, status, code, detail)
		}
		return fmt.Errorf("%w: %s: HTTP %d: %s", ErrSandboxBlocked, method, status, detail)
	}
	if code != "" {
		return fmt.Errorf("%s: HTTP %d (%s): %s", method, status, code, detail)
	}
	return fmt.Errorf("%s: HTTP %d: %s", method, status, detail)
}

type scrubbedSentinelError struct {
	sentinel error
	msg      string
}

func (e scrubbedSentinelError) Error() string { return e.msg }
func (e scrubbedSentinelError) Unwrap() error { return e.sentinel }

func (c *HTTPClient) classifyTransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNonLoopback) {
		msg := c.scrubText(err.Error())
		if strings.Contains(msg, ErrNonLoopback.Error()) {
			return scrubbedSentinelError{sentinel: ErrNonLoopback, msg: msg}
		}
		return fmt.Errorf("%w: %s", ErrNonLoopback, msg)
	}
	var opErr *net.OpError
	if errors.Is(err, syscall.ECONNREFUSED) || errors.As(err, &opErr) {
		return fmt.Errorf("%w: %s", ErrSandboxBlocked, c.scrubText(err.Error()))
	}
	return c.scrubError(err)
}

func (c *HTTPClient) scrubError(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(c.scrubText(err.Error()))
}

func (c *HTTPClient) scrubText(s string) string {
	if c.csrf == "" {
		return s
	}
	return strings.ReplaceAll(s, c.csrf, "[REDACTED]")
}

// ListAllPages paginates ListConversations up to a hard cap of 100 pages.
func ListAllPages(ctx context.Context, client Client, baseReq ListRequest) ([]Conversation, error) {
	req := baseReq
	if req.PageSize <= 0 {
		req.PageSize = 100
	}
	var all []Conversation
	for range retMaxListPages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err := client.List(ctx, req)
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Conversations...)
		if resp.NextCursor == "" {
			return all, nil
		}
		if resp.NextCursor == req.Cursor {
			return nil, fmt.Errorf("ListConversations: pagination cursor cycle (%q)", retShort(resp.NextCursor))
		}
		req.Cursor = resp.NextCursor
	}
	return nil, fmt.Errorf("ListConversations: exceeded %d pages without completing", retMaxListPages)
}
