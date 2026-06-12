package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type dastProbeTool struct {
	client *http.Client
}

func NewDASTProbeTool(timeout time.Duration) Tool {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &dastProbeTool{
		client: &http.Client{Timeout: timeout},
	}
}

func (t *dastProbeTool) IsAvailable() bool {
	return t.client != nil
}

func (t *dastProbeTool) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != DASTProbeToolName {
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	var action DASTProbeAction
	if err := json.Unmarshal(args, &action); err != nil {
		return "", fmt.Errorf("failed to unmarshal dast probe action: %w", err)
	}

	result := t.runProbe(ctx, action)
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (t *dastProbeTool) runProbe(ctx context.Context, action DASTProbeAction) *DASTProbeResult {
	switch action.ProbeType {
	case "wordpress_rest", "wordpress_xmlrpc", "wordpress_author_enum", "wordpress_admin_access", "wordpress_debug_log", "wordpress_readme", "wordpress_license":
		return t.simpleFetchProbe(ctx, action)
	case "reflected_xss":
		return t.reflectedXSSProbe(ctx, action)
	case "open_redirect":
		return t.openRedirectProbe(ctx, action)
	case "sqli_boolean":
		return t.simpleFetchProbe(ctx, action)
	default:
		return &DASTProbeResult{
			ProbeType:  action.ProbeType,
			TargetURL:  action.TargetURL,
			Parameter:  action.Parameter,
			Status:     "inconclusive",
			Confidence: 10,
			Error:      "probe type not implemented yet",
		}
	}
}

func (t *dastProbeTool) simpleFetchProbe(ctx context.Context, action DASTProbeAction) *DASTProbeResult {
	req, err := http.NewRequestWithContext(ctx, defaultValue(strings.ToUpper(action.Method), http.MethodGet), action.TargetURL, nil)
	if err != nil {
		return &DASTProbeResult{ProbeType: action.ProbeType, TargetURL: action.TargetURL, Status: "error", Confidence: 0, Error: err.Error()}
	}
	req.Header.Set("User-Agent", "ONEX-Mythos/1.0")

	resp, err := t.client.Do(req)
	if err != nil {
		return &DASTProbeResult{ProbeType: action.ProbeType, TargetURL: action.TargetURL, Status: "error", Confidence: 0, Error: err.Error()}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	return &DASTProbeResult{
		ProbeType:      action.ProbeType,
		TargetURL:      action.TargetURL,
		Parameter:      action.Parameter,
		Status:         "success",
		ResponseCode:   resp.StatusCode,
		ResponseLength: len(body),
		Evidence:       strings.TrimSpace(string(body)),
		Confidence:     probeConfidence(resp.StatusCode),
	}
}

func (t *dastProbeTool) reflectedXSSProbe(ctx context.Context, action DASTProbeAction) *DASTProbeResult {
	testPayload := defaultValue(action.PayloadVariant, "<onex-xss-canary>")
	target, err := url.Parse(action.TargetURL)
	if err != nil {
		return &DASTProbeResult{ProbeType: action.ProbeType, TargetURL: action.TargetURL, Status: "error", Error: err.Error()}
	}
	query := target.Query()
	query.Set(action.Parameter, testPayload)
	target.RawQuery = query.Encode()

	resp := t.simpleFetchProbe(ctx, DASTProbeAction{
		ProbeType: action.ProbeType,
		TargetURL: target.String(),
		Method:    http.MethodGet,
		Parameter: action.Parameter,
	})
	if strings.Contains(resp.Evidence, testPayload) {
		resp.Status = "success"
		resp.Confidence = 85
		resp.Evidence = "payload reflected in response body"
	} else {
		resp.Status = "inconclusive"
		resp.Confidence = 30
		resp.Evidence = "payload not reflected"
	}
	return resp
}

func (t *dastProbeTool) openRedirectProbe(ctx context.Context, action DASTProbeAction) *DASTProbeResult {
	testURL := "https://example.org/onex-canary"
	target, err := url.Parse(action.TargetURL)
	if err != nil {
		return &DASTProbeResult{ProbeType: action.ProbeType, TargetURL: action.TargetURL, Status: "error", Error: err.Error()}
	}
	query := target.Query()
	query.Set(action.Parameter, testURL)
	target.RawQuery = query.Encode()

	client := *t.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return &DASTProbeResult{ProbeType: action.ProbeType, TargetURL: action.TargetURL, Status: "error", Error: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return &DASTProbeResult{ProbeType: action.ProbeType, TargetURL: action.TargetURL, Status: "error", Error: err.Error()}
	}
	defer resp.Body.Close()

	location := resp.Header.Get("Location")
	status := "inconclusive"
	confidence := 25
	evidence := location
	if strings.Contains(location, testURL) && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		status = "success"
		confidence = 90
		evidence = "external redirect reflected in Location header"
	}

	return &DASTProbeResult{
		ProbeType:    action.ProbeType,
		TargetURL:    target.String(),
		Parameter:    action.Parameter,
		Status:       status,
		ResponseCode: resp.StatusCode,
		Evidence:     evidence,
		Confidence:   confidence,
	}
}

func probeConfidence(status int) int {
	switch {
	case status >= 200 && status < 300:
		return 70
	case status >= 300 && status < 400:
		return 60
	default:
		return 40
	}
}
