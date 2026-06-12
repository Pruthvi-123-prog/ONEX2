package flowbrowser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"pentagi/pkg/database"
)

var (
	ErrUnavailable = errors.New("playwright server not configured")

	embeddedURLPattern          = regexp.MustCompile(`https?://[^\s<>"']+`)
	normalizedTargetOriginRegex = regexp.MustCompile(`(?im)normalized target:\s*origin=([^\s,]+)`)
	bareWebTargetPattern        = regexp.MustCompile(`^(?i)(?:https?://)?(?:localhost|[a-z0-9][a-z0-9.-]*\.[a-z]{2,}|(?:\d{1,3}\.){3}\d{1,3})(?::\d+)?(?:[/?#][^\s]*)?$`)
)

type Cursor struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type Response struct {
	Success      bool    `json:"success"`
	Connected    bool    `json:"connected"`
	Bootstrapped bool    `json:"bootstrapped"`
	URL          string  `json:"url,omitempty"`
	Title        string  `json:"title,omitempty"`
	Screenshot   string  `json:"screenshot,omitempty"`
	Filename     string  `json:"filename,omitempty"`
	Result       string  `json:"result,omitempty"`
	Error        string  `json:"error,omitempty"`
	LastError    string  `json:"lastError,omitempty"`
	Cursor       *Cursor `json:"cursor,omitempty"`
}

type ViewState struct {
	Success      bool    `json:"success"`
	Connected    bool    `json:"connected"`
	Bootstrapped bool    `json:"bootstrapped"`
	Eligible     bool    `json:"eligible"`
	URL          string  `json:"url,omitempty"`
	Title        string  `json:"title,omitempty"`
	Screenshot   string  `json:"screenshot,omitempty"`
	Filename     string  `json:"filename,omitempty"`
	Result       string  `json:"result,omitempty"`
	Error        string  `json:"error,omitempty"`
	Cursor       *Cursor `json:"cursor,omitempty"`
}

type TaskReader interface {
	GetFlowTasks(ctx context.Context, flowID int64) ([]database.Task, error)
}

type Service interface {
	EnsureSession(ctx context.Context, flowID int64, inputOverride *string) (*ViewState, error)
	GetScreenshot(ctx context.Context, flowID int64) (*ViewState, error)
	GetState(ctx context.Context, flowID int64) (*ViewState, error)
	CloseSession(ctx context.Context, flowID int64) error
}

type Client struct {
	baseURL    string
	httpClient *http.Client
}

type service struct {
	client *Client
	tasks  TaskReader
}

func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

func NewService(tasks TaskReader, playwrightServerURL string) Service {
	return &service{
		client: NewClient(playwrightServerURL),
		tasks:  tasks,
	}
}

func (c *Client) IsConfigured() bool {
	return c != nil && c.baseURL != ""
}

func (c *Client) InitSession(ctx context.Context, sessionID, initialURL string) (*Response, error) {
	body := map[string]string{}
	if initialURL != "" {
		body["url"] = initialURL
	}

	return c.DoAction(ctx, sessionID, http.MethodPost, "init", body)
}

func (c *Client) GetSessionState(ctx context.Context, sessionID string) (*Response, error) {
	return c.DoAction(ctx, sessionID, http.MethodGet, "state", nil)
}

func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	resp, err := c.DoAction(ctx, sessionID, http.MethodDelete, "", nil)
	if err != nil {
		return err
	}
	if resp != nil && !resp.Success && resp.Error != "" {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) DoAction(
	ctx context.Context,
	sessionID, method, action string,
	body any,
) (*Response, error) {
	if !c.IsConfigured() {
		return nil, ErrUnavailable
	}

	action = strings.TrimPrefix(strings.TrimSpace(action), "/")
	endpoint := fmt.Sprintf("%s/session/%s", c.baseURL, neturl.PathEscape(sessionID))
	if action != "" {
		endpoint += "/" + action
	}

	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal browser request body: %w", err)
		}
		reqBody = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to build browser request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("playwright server unreachable at %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read browser response: %w", err)
	}

	var payload Response
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("failed to parse browser response: %w", err)
	}

	if resp.StatusCode >= http.StatusBadRequest {
		if payload.Error != "" {
			return &payload, fmt.Errorf("playwright server returned HTTP %d: %s", resp.StatusCode, payload.Error)
		}
		return &payload, fmt.Errorf("playwright server returned HTTP %d", resp.StatusCode)
	}

	return &payload, nil
}

func (s *service) EnsureSession(
	ctx context.Context,
	flowID int64,
	inputOverride *string,
) (*ViewState, error) {
	initialURL, eligible, err := s.resolveInitialURL(ctx, flowID, inputOverride)
	if err != nil {
		return nil, err
	}
	if !s.client.IsConfigured() {
		return unavailableState(eligible), ErrUnavailable
	}

	sessionID := strconv.FormatInt(flowID, 10)
	state, err := s.client.GetSessionState(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	needsInit := !state.Connected
	if !needsInit && eligible && (!state.Bootstrapped || state.URL == "" || state.URL == "about:blank") {
		needsInit = true
	}

	if needsInit {
		state, err = s.client.InitSession(ctx, sessionID, initialURL)
		if err != nil {
			return nil, err
		}
	}

	return toViewState(state, eligible), nil
}

func (s *service) GetState(
	ctx context.Context,
	flowID int64,
) (*ViewState, error) {
	_, eligible, err := s.resolveInitialURL(ctx, flowID, nil)
	if err != nil {
		return nil, err
	}
	if !s.client.IsConfigured() {
		return unavailableState(eligible), ErrUnavailable
	}

	state, err := s.client.GetSessionState(ctx, strconv.FormatInt(flowID, 10))
	if err != nil {
		return nil, err
	}

	return toViewState(state, eligible), nil
}

func (s *service) GetScreenshot(
	ctx context.Context,
	flowID int64,
) (*ViewState, error) {
	_, eligible, err := s.resolveInitialURL(ctx, flowID, nil)
	if err != nil {
		return nil, err
	}
	if !s.client.IsConfigured() {
		return unavailableState(eligible), ErrUnavailable
	}

	state, err := s.client.DoAction(ctx, strconv.FormatInt(flowID, 10), http.MethodGet, "screenshot", nil)
	if err != nil {
		return nil, err
	}

	return toViewState(state, eligible), nil
}

func (s *service) CloseSession(ctx context.Context, flowID int64) error {
	if !s.client.IsConfigured() {
		return ErrUnavailable
	}

	return s.client.CloseSession(ctx, strconv.FormatInt(flowID, 10))
}

func (s *service) resolveInitialURL(
	ctx context.Context,
	flowID int64,
	inputOverride *string,
) (string, bool, error) {
	if inputOverride != nil {
		targetURL, eligible := ResolveInitialURL(*inputOverride)
		return targetURL, eligible, nil
	}

	if s.tasks == nil {
		return "", false, nil
	}

	tasks, err := s.tasks.GetFlowTasks(ctx, flowID)
	if err != nil {
		return "", false, fmt.Errorf("failed to resolve flow browser target from tasks: %w", err)
	}

	targetURL, eligible := ResolveInitialURLFromTasks(tasks)
	return targetURL, eligible, nil
}

func ResolveInitialURL(input string) (string, bool) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", false
	}

	if match := normalizedTargetOriginRegex.FindStringSubmatch(trimmed); len(match) == 2 {
		return normalizeResolvedURL(match[1])
	}

	if match := embeddedURLPattern.FindString(trimmed); match != "" {
		return normalizeResolvedURL(match)
	}

	if bareWebTargetPattern.MatchString(trimmed) {
		return normalizeResolvedURL(trimmed)
	}

	return "", false
}

func ResolveInitialURLFromTasks(tasks []database.Task) (string, bool) {
	for i := len(tasks) - 1; i >= 0; i-- {
		if tasks[i].Status == database.TaskStatusFinished || tasks[i].Status == database.TaskStatusFailed {
			continue
		}

		if targetURL, eligible := ResolveInitialURL(tasks[i].Input); eligible {
			return targetURL, true
		}
	}

	return "", false
}

func normalizeResolvedURL(candidate string) (string, bool) {
	candidate = strings.TrimSpace(candidate)
	candidate = strings.TrimRight(candidate, ".,);]")
	if candidate == "" {
		return "", false
	}

	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}

	parsed, err := neturl.Parse(candidate)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}

	return parsed.String(), true
}

func toViewState(resp *Response, eligible bool) *ViewState {
	if resp == nil {
		return &ViewState{
			Eligible: eligible,
			Success:  false,
		}
	}

	errMsg := resp.Error
	if errMsg == "" {
		errMsg = resp.LastError
	}

	return &ViewState{
		Success:      resp.Success,
		Connected:    resp.Connected,
		Bootstrapped: resp.Bootstrapped,
		Eligible:     eligible,
		URL:          resp.URL,
		Title:        resp.Title,
		Screenshot:   resp.Screenshot,
		Filename:     resp.Filename,
		Result:       resp.Result,
		Error:        errMsg,
		Cursor:       resp.Cursor,
	}
}

func unavailableState(eligible bool) *ViewState {
	return &ViewState{
		Success:  false,
		Eligible: eligible,
		Error:    ErrUnavailable.Error(),
	}
}

func regexpMustCompile(expr string) *regexp.Regexp {
	return regexp.MustCompile(expr)
}
