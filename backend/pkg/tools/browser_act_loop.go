package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"pentagi/pkg/flowbrowser"

	"github.com/sirupsen/logrus"
)

const (
	// browserActLoopMaxSteps is the hard cap on see-act-see iterations regardless
	// of any max_steps the caller requests.
	browserActLoopMaxSteps = 25

	// browserActLoopVisionOption selects the model slot used for the per-step
	// vision call. The pentester slot is the model already running the subtask.
	browserActLoopVisionOption = "pentester"
)

// BrowserActionEmitter is implemented by the ScreenshotProvider owner (the flow
// screenshot worker, which holds a subscription publisher) so the act-loop can
// push a live browser_action event to the UI BEFORE each action executes,
// letting the Live Browser panel telegraph the cursor move then the click.
// It is optional: the loop type-asserts the ScreenshotProvider onto it.
type BrowserActionEmitter interface {
	EmitBrowserAction(ctx context.Context, actionType string, x, y int, text string)
}

// browserActLoop implements the browser_act_loop tool: a vision-grounded
// see-act-see loop that drives the Playwright browser toward a natural-language
// goal, deciding the single next action from a screenshot at each step.
type browserActLoop struct {
	ib         *interactiveBrowser
	vision     VisionCaller
	emitter    BrowserActionEmitter
	optionType string
	flowID     int64
	taskID     *int64
	subtaskID  *int64
}

// NewBrowserActLoopTool builds the browser_act_loop tool. It reuses an
// *interactiveBrowser for the underlying browser primitives and screenshot
// gallery persistence. vision is required; without it the tool reports
// unavailable.
func NewBrowserActLoopTool(
	flowID int64,
	taskID, subtaskID *int64,
	dataDir, playwrightURL string,
	scp ScreenshotProvider,
	vision VisionCaller,
) Tool {
	emitter, _ := scp.(BrowserActionEmitter)
	return &browserActLoop{
		ib:         newInteractiveBrowser(flowID, taskID, subtaskID, dataDir, playwrightURL, scp),
		vision:     vision,
		emitter:    emitter,
		optionType: browserActLoopVisionOption,
		flowID:     flowID,
		taskID:     taskID,
		subtaskID:  subtaskID,
	}
}

func (b *browserActLoop) IsAvailable() bool {
	return b.ib != nil && b.ib.IsAvailable() && b.vision != nil
}

// visionAction is the JSON contract returned by the vision model each step.
type visionAction struct {
	Action string `json:"action"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

const browserActLoopSystemPrompt = `You are driving a Chromium browser to accomplish a goal, one action at a time.
You are given a screenshot of the CURRENT page (viewport 1280x720), the goal, and the history of actions already taken.
Decide the SINGLE next browser action and respond with ONLY a JSON object, no prose, no markdown fences:
{"action":"click|type|scroll|navigate|done","x":<int>,"y":<int>,"text":"<string>","reason":"<short why>"}
Rules:
- "click": set x,y to the pixel center of the target element you can see in the screenshot.
- "type": set text to the string to type into the currently focused/last-clicked field. Click the field first in a prior step.
- "scroll": set text to "down" or "up" (default "down") to reveal off-screen content.
- "navigate": set text to an absolute URL to load.
- "done": the goal is achieved; set reason to a one-line summary of the outcome.
Only emit "done" when the goal is genuinely complete. Prefer concrete progress every step.`

func (b *browserActLoop) Handle(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if !b.IsAvailable() {
		return "", fmt.Errorf("browser_act_loop is not available (PLAYWRIGHT_SERVER_URL not set or vision model unavailable)")
	}

	logger := logrus.WithContext(ctx).WithFields(enrichLogrusFields(b.flowID, b.taskID, b.subtaskID, logrus.Fields{
		"tool": name,
		"args": string(args),
	}))

	var a BrowserActLoopAction
	if err := decodeLooseJSONObject(args, &a); err != nil {
		logger.WithError(err).Error("failed to parse browser_act_loop args")
		return "", fmt.Errorf("failed to parse browser_act_loop args: %w", err)
	}
	if strings.TrimSpace(a.Goal) == "" {
		return "browser_act_loop: 'goal' is required (describe what to accomplish in the browser)", nil
	}

	maxSteps := a.MaxSteps
	if maxSteps <= 0 || maxSteps > browserActLoopMaxSteps {
		maxSteps = browserActLoopMaxSteps
	}

	sessionID := b.ib.sessionID()
	initialURL, hasInitialURL := flowbrowser.ResolveInitialURL(a.Goal)
	var (
		history     []string
		lastURL     string
		lastTitle   string
		lastScreen  string
		finalReason string
		completed   bool
	)

	if hasInitialURL {
		nav, err := b.ib.client.DoAction(ctx, sessionID, http.MethodPost, "navigate", map[string]string{"url": initialURL})
		if err != nil {
			history = append(history, fmt.Sprintf("initial navigate to %s failed: %v", initialURL, err))
		} else {
			if nav.URL != "" {
				lastURL = nav.URL
			}
			if nav.Title != "" {
				lastTitle = nav.Title
			}
			if nav.Screenshot != "" {
				if persisted := b.ib.handleScreenshot(ctx, nav.Screenshot, lastURL); persisted != "" {
					lastScreen = persisted
				}
			}
			history = append(history, fmt.Sprintf("initial navigate to %s -> %s", initialURL, browserActLoopResponseStatus(nav)))
		}
	}

	if hasInitialURL && isDeterministicMappingGoal(a.Goal) {
		return b.deterministicFallback(ctx, sessionID, a.Goal, initialURL, hasInitialURL, lastURL, lastTitle, lastScreen, history), nil
	}

	for step := 1; step <= maxSteps; step++ {
		// (a) See — capture the current page.
		shot, err := b.ib.client.DoAction(ctx, sessionID, http.MethodGet, "screenshot", nil)
		if err != nil {
			history = append(history, fmt.Sprintf("step %d: screenshot failed: %v", step, err))
			logger.WithError(err).Warn("browser_act_loop screenshot failed; stopping")
			break
		}
		if shot.URL != "" {
			lastURL = shot.URL
		}
		if shot.Title != "" {
			lastTitle = shot.Title
		}
		if shot.Screenshot != "" {
			if persisted := b.ib.handleScreenshot(ctx, shot.Screenshot, lastURL); persisted != "" {
				lastScreen = persisted
			}
		}

		// (b) Think — ask the vision model for the next action.
		userPrompt := b.buildUserPrompt(a.Goal, lastURL, lastTitle, history)
		raw, err := b.vision.CallVision(ctx, b.optionType, browserActLoopSystemPrompt, userPrompt, shot.Screenshot)
		if err != nil {
			history = append(history, fmt.Sprintf("step %d: vision call failed: %v", step, err))
			logger.WithError(err).Warn("browser_act_loop vision call failed; stopping")
			return b.deterministicFallback(ctx, sessionID, a.Goal, initialURL, hasInitialURL, lastURL, lastTitle, lastScreen, history), nil
		}

		act, perr := parseVisionAction(raw)
		if perr != nil {
			history = append(history, fmt.Sprintf("step %d: could not parse model action (%v): %q", step, perr, truncate(raw, 200)))
			logger.WithError(perr).WithField("raw", truncate(raw, 500)).Warn("browser_act_loop unparsable action; stopping")
			break
		}

		action := strings.ToLower(strings.TrimSpace(act.Action))
		if action == "done" {
			completed = true
			finalReason = strings.TrimSpace(act.Reason)
			history = append(history, fmt.Sprintf("step %d: done — %s", step, finalReason))
			break
		}

		// (d) Emit the action to the Live Browser panel BEFORE executing it,
		// so the UI can animate the cursor to the target then perform it.
		if b.emitter != nil {
			b.emitter.EmitBrowserAction(ctx, action, act.X, act.Y, act.Text)
		}

		// (c) Act — execute via the underlying Playwright primitives.
		status := b.execute(ctx, sessionID, action, act)
		reason := strings.TrimSpace(act.Reason)
		if reason != "" {
			history = append(history, fmt.Sprintf("step %d: %s (%s) -> %s", step, action, reason, status))
		} else {
			history = append(history, fmt.Sprintf("step %d: %s -> %s", step, action, status))
		}
	}

	return b.summary(a.Goal, completed, finalReason, lastURL, lastTitle, lastScreen, history), nil
}

func (b *browserActLoop) deterministicFallback(
	ctx context.Context,
	sessionID, goal, initialURL string,
	hasInitialURL bool,
	lastURL, lastTitle, lastScreen string,
	history []string,
) string {
	if !hasInitialURL && (strings.TrimSpace(lastURL) == "" || lastURL == "about:blank") {
		history = append(history, "deterministic fallback skipped: no URL found in goal and browser is still at about:blank")
		return b.summary(goal, false, "", lastURL, lastTitle, lastScreen, history)
	}

	if (strings.TrimSpace(lastURL) == "" || lastURL == "about:blank") && hasInitialURL {
		nav, err := b.ib.client.DoAction(ctx, sessionID, http.MethodPost, "navigate", map[string]string{"url": initialURL})
		if err != nil {
			history = append(history, fmt.Sprintf("deterministic fallback navigate to %s failed: %v", initialURL, err))
			return b.summary(goal, false, "", lastURL, lastTitle, lastScreen, history)
		}
		if nav.URL != "" {
			lastURL = nav.URL
		}
		if nav.Title != "" {
			lastTitle = nav.Title
		}
		if nav.Screenshot != "" {
			if persisted := b.ib.handleScreenshot(ctx, nav.Screenshot, lastURL); persisted != "" {
				lastScreen = persisted
			}
		}
		history = append(history, fmt.Sprintf("deterministic fallback navigate to %s -> %s", initialURL, browserActLoopResponseStatus(nav)))
	}

	const surfaceScript = `() => {
  const abs = (value) => {
    try { return new URL(value, document.baseURI).href; } catch (_) { return value || ""; }
  };
  const attr = (el, name) => el.getAttribute(name) || "";
  const text = (el) => (el.innerText || el.textContent || "").replace(/\s+/g, " ").trim().slice(0, 120);
  return {
    url: location.href,
    title: document.title,
    links: Array.from(document.querySelectorAll("a[href]")).slice(0, 80).map((a) => ({
      text: text(a),
      href: abs(attr(a, "href"))
    })),
    forms: Array.from(document.querySelectorAll("form")).slice(0, 30).map((form) => ({
      method: (attr(form, "method") || "GET").toUpperCase(),
      action: abs(attr(form, "action") || location.href),
      inputs: Array.from(form.querySelectorAll("input, textarea, select, button")).slice(0, 60).map((input) => ({
        tag: input.tagName.toLowerCase(),
        type: attr(input, "type") || input.tagName.toLowerCase(),
        name: attr(input, "name"),
        id: attr(input, "id"),
        value: attr(input, "value"),
        placeholder: attr(input, "placeholder")
      }))
    })),
    inputs: Array.from(document.querySelectorAll("input, textarea, select")).slice(0, 80).map((input) => ({
      tag: input.tagName.toLowerCase(),
      type: attr(input, "type") || input.tagName.toLowerCase(),
      name: attr(input, "name"),
      id: attr(input, "id"),
      placeholder: attr(input, "placeholder")
    }))
  };
}`

	evalResp, err := b.ib.client.DoAction(ctx, sessionID, http.MethodPost, "evaluate", map[string]string{"expression": surfaceScript})
	if err != nil {
		history = append(history, fmt.Sprintf("deterministic fallback DOM extraction failed: %v", err))
		return b.summary(goal, false, "", lastURL, lastTitle, lastScreen, history)
	}
	if !evalResp.Success {
		history = append(history, fmt.Sprintf("deterministic fallback DOM extraction failed: %s", evalResp.Error))
		return b.summary(goal, false, "", lastURL, lastTitle, lastScreen, history)
	}
	if evalResp.URL != "" {
		lastURL = evalResp.URL
	}
	if evalResp.Title != "" {
		lastTitle = evalResp.Title
	}
	if evalResp.Result != "" {
		history = append(history, fmt.Sprintf("deterministic fallback DOM surface: %s", truncate(evalResp.Result, 4000)))
	}

	shot, err := b.ib.client.DoAction(ctx, sessionID, http.MethodGet, "screenshot", nil)
	if err == nil && shot != nil {
		if shot.URL != "" {
			lastURL = shot.URL
		}
		if shot.Title != "" {
			lastTitle = shot.Title
		}
		if shot.Screenshot != "" {
			if persisted := b.ib.handleScreenshot(ctx, shot.Screenshot, lastURL); persisted != "" {
				lastScreen = persisted
			}
		}
	}

	reason := "vision model unavailable; collected deterministic DOM surface instead"
	return b.summary(goal, true, reason, lastURL, lastTitle, lastScreen, history)
}

func isDeterministicMappingGoal(goal string) bool {
	lower := strings.ToLower(goal)
	mappingSignals := []string{"map", "crawl", "accessible pages", "forms", "endpoints", "input vectors", "dom inspection"}
	for _, signal := range mappingSignals {
		if strings.Contains(lower, signal) {
			return true
		}
	}
	return false
}

func browserActLoopResponseStatus(pr *flowbrowser.Response) string {
	if pr == nil {
		return "no response"
	}
	if !pr.Success {
		if pr.Error != "" {
			return "failed: " + pr.Error
		}
		return "failed"
	}
	if pr.URL != "" && pr.Title != "" {
		return fmt.Sprintf("ok (%s | %s)", pr.URL, pr.Title)
	}
	if pr.URL != "" {
		return "ok (" + pr.URL + ")"
	}
	return "ok"
}

// execute dispatches a single decided action to the browser and returns a short
// status string for the transcript. It never returns an error: failures are
// recorded so the loop can continue or wind down gracefully.
func (b *browserActLoop) execute(ctx context.Context, sessionID, action string, act visionAction) string {
	var (
		body   any
		method = http.MethodPost
		path   string
	)

	switch action {
	case "click":
		path = "click"
		body = map[string]any{"x": act.X, "y": act.Y}
	case "type":
		if strings.TrimSpace(act.Text) == "" {
			return "skipped (empty text)"
		}
		path = "type"
		body = map[string]string{"text": act.Text}
	case "navigate":
		if strings.TrimSpace(act.Text) == "" {
			return "skipped (empty url)"
		}
		path = "navigate"
		body = map[string]string{"url": act.Text}
	case "scroll":
		path = "scroll"
		dir := strings.ToLower(strings.TrimSpace(act.Text))
		if dir == "" {
			dir = "down"
		}
		body = map[string]any{"direction": dir}
	default:
		return fmt.Sprintf("unknown action %q", action)
	}

	pr, err := b.ib.client.DoAction(ctx, sessionID, method, path, body)
	if err != nil {
		return fmt.Sprintf("error: %v", err)
	}
	if pr != nil && !pr.Success && pr.Error != "" {
		return fmt.Sprintf("failed: %s", pr.Error)
	}
	if action == "click" {
		return fmt.Sprintf("ok (%d,%d)", act.X, act.Y)
	}
	return "ok"
}

func (b *browserActLoop) buildUserPrompt(goal, url, title string, history []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "GOAL: %s\n", goal)
	fmt.Fprintf(&sb, "CURRENT URL: %s\n", orPlaceholder(url, "about:blank"))
	if title != "" {
		fmt.Fprintf(&sb, "PAGE TITLE: %s\n", title)
	}
	if len(history) == 0 {
		sb.WriteString("ACTIONS SO FAR: none yet — this is the first step.\n")
	} else {
		sb.WriteString("ACTIONS SO FAR:\n")
		// Keep the transcript bounded; the most recent actions matter most.
		start := 0
		if len(history) > 12 {
			start = len(history) - 12
		}
		for _, h := range history[start:] {
			fmt.Fprintf(&sb, "- %s\n", h)
		}
	}
	sb.WriteString("\nLook at the screenshot and decide the single next action as JSON.")
	return sb.String()
}

func (b *browserActLoop) summary(goal string, completed bool, finalReason, url, title, screen string, history []string) string {
	var sb strings.Builder
	if completed {
		fmt.Fprintf(&sb, "browser_act_loop completed the goal: %s\n", goal)
		if finalReason != "" {
			fmt.Fprintf(&sb, "Outcome: %s\n", finalReason)
		}
	} else {
		fmt.Fprintf(&sb, "browser_act_loop stopped before signalling done for goal: %s\n", goal)
	}
	fmt.Fprintf(&sb, "Actions taken: %d\n", len(history))
	fmt.Fprintf(&sb, "Final URL: %s\n", orPlaceholder(url, "about:blank"))
	if title != "" {
		fmt.Fprintf(&sb, "Final page title: %s\n", title)
	}
	if screen != "" {
		fmt.Fprintf(&sb, "Final screenshot saved: %s\n", screen)
	}
	sb.WriteString("\nAction log:\n")
	for _, h := range history {
		fmt.Fprintf(&sb, "%s\n", h)
	}
	return sb.String()
}

// parseVisionAction extracts the JSON action object from the model's reply,
// tolerating surrounding prose or markdown fences.
func parseVisionAction(raw string) (visionAction, error) {
	var act visionAction
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return act, fmt.Errorf("empty model reply")
	}

	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start == -1 || end == -1 || end <= start {
		return act, fmt.Errorf("no JSON object found")
	}
	candidate := trimmed[start : end+1]

	if err := decodeLooseJSONObject(json.RawMessage(candidate), &act); err != nil {
		return act, err
	}
	if strings.TrimSpace(act.Action) == "" {
		return act, fmt.Errorf("missing 'action' field")
	}
	return act, nil
}

func orPlaceholder(s, placeholder string) string {
	if strings.TrimSpace(s) == "" {
		return placeholder
	}
	return s
}
