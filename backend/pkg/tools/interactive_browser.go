package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"pentagi/pkg/flowbrowser"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/observability/langfuse"

	"github.com/sirupsen/logrus"
)

// interactiveBrowser implements the Tool interface for the 6 Playwright-backed
// browser action tools: navigate, screenshot, click, type, upload, evaluate.
type interactiveBrowser struct {
	client    *flowbrowser.Client
	flowID    int64
	taskID    *int64
	subtaskID *int64
	dataDir   string
	scp       ScreenshotProvider
}

// NewInteractiveBrowserTool creates a new interactive browser tool backed by a
// running Playwright server.  playwrightURL is the base URL of the server
// (from config.PlaywrightServerURL).
func NewInteractiveBrowserTool(
	flowID int64,
	taskID, subtaskID *int64,
	dataDir, playwrightURL string,
	scp ScreenshotProvider,
) Tool {
	return newInteractiveBrowser(flowID, taskID, subtaskID, dataDir, playwrightURL, scp)
}

// newInteractiveBrowser builds the concrete *interactiveBrowser so that other
// tools in this package (e.g. browser_act_loop) can reuse its primitives and
// screenshot-gallery persistence without going through the Tool interface.
func newInteractiveBrowser(
	flowID int64,
	taskID, subtaskID *int64,
	dataDir, playwrightURL string,
	scp ScreenshotProvider,
) *interactiveBrowser {
	return &interactiveBrowser{
		client:    flowbrowser.NewClient(playwrightURL),
		flowID:    flowID,
		taskID:    taskID,
		subtaskID: subtaskID,
		dataDir:   dataDir,
		scp:       scp,
	}
}

func (ib *interactiveBrowser) IsAvailable() bool {
	return ib.client != nil && ib.client.IsConfigured()
}

// handleScreenshot persists the base64 screenshot data and registers it with
// the ScreenshotProvider (so it appears in the gallery).
func (ib *interactiveBrowser) handleScreenshot(ctx context.Context, base64Data, url string) string {
	if base64Data == "" {
		return ""
	}

	rawPNG, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return ""
	}

	flowDirName := fmt.Sprintf("flow-%d", ib.flowID)
	screenshotDir := filepath.Join(ib.dataDir, "screenshots", flowDirName)
	if err := os.MkdirAll(screenshotDir, os.ModePerm); err != nil {
		return ""
	}

	screenshotName := fmt.Sprintf("ibrowser-%d.png", time.Now().UnixMilli())
	fpath := filepath.Join(screenshotDir, screenshotName)
	if err := os.WriteFile(fpath, rawPNG, 0644); err != nil {
		return ""
	}

	if ib.scp != nil {
		_, _ = ib.scp.PutScreenshot(ctx, screenshotName, url, ib.taskID, ib.subtaskID)
	}

	return screenshotName
}

// wrapResult formats the tool output string and handles logging.
func (ib *interactiveBrowser) wrapResult(
	ctx context.Context,
	toolName string,
	pr *flowbrowser.Response,
	err error,
) (string, error) {
	ctx, observation := obs.Observer.NewObservation(ctx)
	if err != nil {
		observation.Event(
			langfuse.WithEventName("interactive browser tool error"),
			langfuse.WithEventInput(map[string]any{"tool": toolName}),
			langfuse.WithEventStatus(err.Error()),
			langfuse.WithEventLevel(langfuse.ObservationLevelWarning),
		)
		logrus.WithContext(ctx).WithError(err).
			WithField("tool", toolName).
			Error("interactive browser call failed")
		return fmt.Sprintf("browser tool '%s' error: %v", toolName, err), nil
	}

	if !pr.Success {
		return fmt.Sprintf("browser tool '%s' failed: %s", toolName, pr.Error), nil
	}

	var out string
	switch {
	case pr.URL != "" && pr.Title != "":
		out = fmt.Sprintf("OK — URL: %s | Title: %s", pr.URL, pr.Title)
	case pr.URL != "":
		out = fmt.Sprintf("OK — URL: %s", pr.URL)
	case pr.Result != "":
		out = fmt.Sprintf("OK — Result: %s", pr.Result)
	case pr.Cursor != nil:
		out = fmt.Sprintf("OK — Cursor moved to (%d, %d)", pr.Cursor.X, pr.Cursor.Y)
	default:
		out = "OK"
	}

	if pr.Screenshot != "" {
		url := pr.URL
		if url == "" && ib.client != nil {
			url = "flow-session://" + strconv.FormatInt(ib.flowID, 10)
		}
		screenName := ib.handleScreenshot(ctx, pr.Screenshot, url)
		if screenName != "" {
			out += fmt.Sprintf("\nScreenshot saved: %s", screenName)
		}
	}

	_ = observation
	return out, nil
}

func (ib *interactiveBrowser) sessionID() string {
	return strconv.FormatInt(ib.flowID, 10)
}

// Handle dispatches browser tool calls by name.
func (ib *interactiveBrowser) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if !ib.IsAvailable() {
		return "", fmt.Errorf("interactive browser is not available (PLAYWRIGHT_SERVER_URL not set)")
	}

	logrus.WithContext(ctx).WithFields(enrichLogrusFields(ib.flowID, ib.taskID, ib.subtaskID, logrus.Fields{
		"tool": name,
		"args": string(args),
	})).Debug("interactive browser tool call")

	switch name {
	case BrowserNavigateToolName:
		return ib.handleNavigate(ctx, args)
	case BrowserScreenshotToolName:
		return ib.handleScreenshotTool(ctx, args)
	case BrowserClickToolName:
		return ib.handleClick(ctx, args)
	case BrowserTypeToolName:
		return ib.handleType(ctx, args)
	case BrowserUploadToolName:
		return ib.handleUpload(ctx, args)
	case BrowserEvaluateToolName:
		return ib.handleEvaluate(ctx, args)
	default:
		return "", fmt.Errorf("unknown interactive browser tool: %s", name)
	}
}

// ── Individual action handlers ────────────────────────────────────────────────

func (ib *interactiveBrowser) handleNavigate(ctx context.Context, raw json.RawMessage) (string, error) {
	var a BrowserInteractiveNavigateAction
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("failed to parse browser_navigate args: %w", err)
	}
	pr, err := ib.client.DoAction(ctx, ib.sessionID(), http.MethodPost, "navigate", map[string]string{"url": a.URL})
	return ib.wrapResult(ctx, BrowserNavigateToolName, pr, err)
}

func (ib *interactiveBrowser) handleScreenshotTool(ctx context.Context, _ json.RawMessage) (string, error) {
	pr, err := ib.client.DoAction(ctx, ib.sessionID(), http.MethodGet, "screenshot", nil)
	return ib.wrapResult(ctx, BrowserScreenshotToolName, pr, err)
}

func (ib *interactiveBrowser) handleClick(ctx context.Context, raw json.RawMessage) (string, error) {
	var a BrowserInteractiveClickAction
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("failed to parse browser_click args: %w", err)
	}

	body := map[string]any{}
	if a.Selector != "" {
		body["selector"] = a.Selector
	}
	if a.X != 0 {
		body["x"] = a.X
	}
	if a.Y != 0 {
		body["y"] = a.Y
	}

	pr, err := ib.client.DoAction(ctx, ib.sessionID(), http.MethodPost, "click", body)
	return ib.wrapResult(ctx, BrowserClickToolName, pr, err)
}

func (ib *interactiveBrowser) handleType(ctx context.Context, raw json.RawMessage) (string, error) {
	var a BrowserInteractiveTypeAction
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("failed to parse browser_type args: %w", err)
	}

	body := map[string]any{"text": a.Text}
	if a.Selector != "" {
		body["selector"] = a.Selector
	}

	pr, err := ib.client.DoAction(ctx, ib.sessionID(), http.MethodPost, "type", body)
	return ib.wrapResult(ctx, BrowserTypeToolName, pr, err)
}

func (ib *interactiveBrowser) handleUpload(ctx context.Context, raw json.RawMessage) (string, error) {
	var a BrowserInteractiveUploadAction
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("failed to parse browser_upload args: %w", err)
	}

	body := map[string]any{"filePath": a.FilePath}
	if a.Selector != "" {
		body["selector"] = a.Selector
	}

	pr, err := ib.client.DoAction(ctx, ib.sessionID(), http.MethodPost, "upload", body)
	return ib.wrapResult(ctx, BrowserUploadToolName, pr, err)
}

func (ib *interactiveBrowser) handleEvaluate(ctx context.Context, raw json.RawMessage) (string, error) {
	var a BrowserInteractiveEvaluateAction
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("failed to parse browser_evaluate args: %w", err)
	}

	pr, err := ib.client.DoAction(
		ctx,
		ib.sessionID(),
		http.MethodPost,
		"evaluate",
		map[string]string{"expression": a.Expression},
	)
	return ib.wrapResult(ctx, BrowserEvaluateToolName, pr, err)
}
