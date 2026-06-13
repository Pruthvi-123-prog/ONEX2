# PROJECT_STATE

Living record of the ONEX AGI upgrade. Updated after each task.

---

## PHASE 1 — Vision-Grounded Browser Loop

### Task 1.1 — Document the browser tool + add scroll primitive ✅

**Browser tooling inventory (backend/pkg/tools/):**

There are **two** browser tools, plus an external Playwright server.

1. **`browser` (scraper-based)** — `browser.go`, type `browser`, registered name `browser`.
   Exported constructor: `NewBrowserTool(flowID int64, taskID, subtaskID *int64, dataDir, scPrvURL, scPubURL string, scp ScreenshotProvider) Tool`.
   Actions (via `Browser.Action`): `markdown`, `html`, `links`. Talks to an HTTP scraper
   (`SCRAPER_PRIVATE_URL` / `SCRAPER_PUBLIC_URL`). Captures a screenshot per call through
   `/screenshot` (returns PNG **bytes**, saved to disk as `screenshot-<unix>.png`). This is a
   single navigate-and-read tool — no interactivity.

2. **`interactiveBrowser` (Playwright-backed)** — `interactive_browser.go`, type `interactiveBrowser`.
   Exported constructor: `NewInteractiveBrowserTool(flowID int64, taskID, subtaskID *int64, dataDir, playwrightURL string, scp ScreenshotProvider) Tool`.
   Wraps `flowbrowser.Client` (`backend/pkg/flowbrowser/service.go`), an HTTP client to the
   in-repo Playwright server (`docker/playwright-server/server.js`, `PLAYWRIGHT_SERVER_URL`).
   Registered tools: `browser_navigate`, `browser_screenshot`, `browser_click`, `browser_type`,
   `browser_upload`, `browser_evaluate`.

   - **Screenshot capture: PRESENT.** Every Playwright action returns a base64 PNG in
     `flowbrowser.Response.Screenshot`; `interactiveBrowser.handleScreenshot` decodes it,
     writes `ibrowser-<unixmilli>.png`, and registers it with the `ScreenshotProvider` gallery.
     → **No new screenshot code was needed.**
   - **click(x,y):** PRESENT — `browser_click` accepts `{selector}` or `{x,y}` →
     server `page.mouse.click(x,y)`. Cursor position tracked server-side (`cursorX/cursorY`).
   - **type(text):** PRESENT — `browser_type` `{text, selector?}`.
   - **navigate / evaluate / upload / hover / press:** PRESENT (server.js).
   - **scroll(direction): WAS MISSING.** → **Added.**

**Change made:** Added `POST /session/:id/scroll` to `docker/playwright-server/server.js`
(`page.mouse.wheel`). Accepts `{dy?, dx?, direction?}` where `direction ∈ up|down|top|bottom`;
returns the standard payload + fresh screenshot. Exposed as an **internal loop action only**
(driven by `browser_act_loop` via `flowbrowser.Client.DoAction`), not a separately registered
agent tool, to avoid bloating the function list.

**Library note:** ONEX does **not** vendor a Go browser lib (no playwright-go/chromedp/rod in
`backend/go.mod`). Browser automation is an external Node Playwright service; primitives are
added there, in JS.

### Task 1.2 — browser_act_loop tool + vision wiring ✅

**New tool `browser_act_loop`** (`backend/pkg/tools/browser_act_loop.go`). Input: a natural-language
`goal` (+ optional `max_steps`, default/hard-max 25). Loop per step: capture screenshot via the
Playwright client → persist to the gallery (reusing `interactiveBrowser.handleScreenshot`) →
ask the vision model for the single next action as JSON `{action,x,y,text,reason}` →
**emit a browser_action event (Task 1.4) BEFORE executing** → execute via the existing browser
primitives (`click`/`type`/`scroll`/`navigate`) → record a transcript line. Breaks on `done`,
on an unparsable/failed vision call (graceful), or at `max_steps`. Returns a full action
transcript + final URL/title/screenshot. JSON parsing reuses `decodeLooseJSONObject` and tolerates
prose-wrapped replies.

**Vision plumbing (import-cycle-safe):**
- `tools.VisionCaller` interface (`backend/pkg/tools/vision.go`) —
  `CallVision(ctx, optionType, systemPrompt, userPrompt, imageBase64) (string, error)`.
  `optionType` is a plain string (no pconfig import in tools).
- Implemented by `flowProvider.CallVision` (`backend/pkg/providers/provider.go`): builds a
  `[]llms.MessageContent` with a system text part + a human part containing the user text and an
  `llms.ImageURLPart("data:image/png;base64,"+img)` (the **data: URI is load-bearing** for
  vision), defaults to `OptionsTypePentester`, calls `CallEx`, returns joined choice content.
- Threaded via a new `Vision VisionCaller` field on `AssistantExecutorConfig`,
  `InstallerExecutorConfig`, `CoderExecutorConfig`, `PentesterExecutorConfig` (`tools.go`),
  populated with `fp` / `&ap.fp` at the config build sites (`performers.go`, `assistant.go`).
  The tool is registered alongside the interactive browser tools at all 4 executor build sites;
  `NewInteractiveBrowserTool` was refactored to expose an unexported `newInteractiveBrowser`
  returning the concrete type for reuse.
- Registry: `BrowserActLoopToolName = "browser_act_loop"`, `EnvironmentToolType` mapping,
  `registryDefinitions` entry, `getMessageType → MsglogTypeBrowser`, arg struct
  `BrowserActLoopAction` in `args.go`.

Vision is model-dependent and there is no capability flag; a non-multimodal model errors and the
loop records the failure and winds down rather than crashing. **`tools` + `providers` build clean;
full backend `go build ./...` green.**

### Task 1.3 — pentester.tmpl mandatory loop section ✅

Added a `## BROWSER-DRIVEN SUBTASKS — MANDATORY LOOP` section to
`backend/pkg/templates/prompts/pentester.tmpl` (top of the tools section). Mandates `browser_act_loop`
over single `browser_navigate` for any interactive UI subtask, requires ≥10 logged actions (continue
exploring related functionality otherwise), and references the live action feed. Uses literal tool
names (the pentester template's variable allow-list does not expose browser tool-name vars, and the
file already references tools as literals). No new template variables → no plumbing change.
Pre-existing template test failures (`TestQuestionTaskPlannerPrompt`, question templates) are
unrelated and reproduce with this change stashed.

### Task 1.4 — browser_action GraphQL subscription + Live Browser sync ✅

**Key design decisions (locked with user):**
- Task 1.4 transport: **GraphQL subscription** `browserActionAdded(flowId)` (the Live Browser
  panel previously used REST polling only; we added a real-time subscription and wired it in).
- Vision model slot: **`OptionsTypePentester`** (same model running the subtask; degrades
  gracefully if non-multimodal).

**Backend (GraphQL subscription):**
- Schema (`backend/pkg/graph/schema.graphqls`): new `type BrowserAction { flowId, type, x, y,
  text, timestamp }` + `browserActionAdded(flowId: ID!): BrowserAction!` on `Subscription`.
  Regenerated with gqlgen → `model.BrowserAction` + resolver stub.
- Pub/sub (`backend/pkg/graph/subscriptions/`): added `browserActionAdded` channel,
  `FlowSubscriber.BrowserActionAdded` (subscriber.go) and `FlowPublisher.BrowserActionAdded(ctx,
  actionType, x, y, text)` (publisher.go builds the `model.BrowserAction` with `time.Now()`).
- Resolver (`schema.resolvers.go`): implemented `BrowserActionAdded` mirroring `ScreenshotAdded`
  (same `screenshots.subscribe` permission gate).
- Emitter bridge: `flowScreenshotWorker.EmitBrowserAction` (`backend/pkg/controller/screenshot.go`)
  calls the publisher; it already holds a `FlowPublisher`. The act-loop reaches it via a
  type-assertion of its `ScreenshotProvider` onto `tools.BrowserActionEmitter`
  (`browser_act_loop.go`), emitting **before** each action executes — no constructor changes.

**Frontend:**
- Added the `browserActionAdded` subscription operation to `frontend/graphql-schema.graphql` and
  ran `pnpm run graphql:generate` → `useBrowserActionAddedSubscription` in `src/graphql/types.ts`.
- `LiveBrowserView` (`src/features/flows/screenshots/live-browser-view.tsx`) now subscribes
  (skipped when the pane is inactive); each action sets a live cursor target (animated ahead of
  the next screenshot poll for `click`) and a small live-action badge ("click (x, y)",
  `type "…"`, `scroll down`, `navigate …`). State resets on flow change.
- Updated `live-browser-view.test.tsx` to wrap the render in Apollo's `MockedProvider` (the
  subscription hook needs an Apollo client in context). `flow-screenshots.test.tsx` mocks the
  component and is unaffected.

---

## Verification (all green)
- `node --check docker/playwright-server/server.js` — OK
- `go build ./...` (full backend) — OK
- `go test ./pkg/tools/... ./pkg/graph/... ./pkg/controller/...` — OK (tools suite ~42s)
- `npx tsc --noEmit` — no new type errors
- `pnpm vitest run live-browser-view.test.tsx flow-screenshots.test.tsx` — pass
- Pre-existing, unrelated failures left as-is: `pkg/templates` `TestQuestionTaskPlannerPrompt`
  + question templates (reproduce with our changes stashed); strict eslint
  `react-hooks/set-state-in-effect` debt already present in `live-browser-view.tsx` baseline.

## Notes / follow-ups for later phases
- Vision capability is not introspectable (no model flag); the loop relies on runtime error
  handling. A future enhancement could add a `Multimodal` flag to the model metadata
  (`provider.go` only tracks web-search/web-fetch today).
- `browser_scroll` is intentionally an internal loop action (server.js `/scroll` + act-loop),
  not a separately registered agent tool.
- The act-loop persists each step's screenshot to the flow gallery (evidence); up to 25 per call.
