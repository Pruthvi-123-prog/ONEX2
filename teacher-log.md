# ONEX Teacher Iteration Log

Target: http://testasp.vulnweb.com/

## 2026-06-13

- Started by reading repo layout, README files, compose configuration, prompt templates, and the `teacher` supervisor harness.
- Existing workspace is dirty with many modified/untracked ONEX files; new work will stay scoped and will not revert prior changes.
- Found the intended local stack entry points:
  - `docker compose up --build` from repo root for full container stack.
  - `scripts/run-onex-local.ps1` for local backend/frontend with Docker runtime services.
  - `teacher/teacher.ps1` for phase-by-phase API-driven scan supervision.
- Found a likely teacher harness bug before runtime: `teacher/lib/onex-control.ps1` resolves the compose path from `teacher/lib` to `teacher`, not to the repo root. This would make automatic `docker compose up` and fallback stop/rebuild run from the wrong directory.
- Fixed `teacher/lib/onex-control.ps1` to resolve the repo root as `..\..` from `teacher/lib`.
- Started `docker compose up -d`; runtime services came up, but `pentagi` restarted with `Unable to load config: env: parse error on field "Debug" of type "bool": strconv.ParseBool: parsing "WARN": invalid syntax`.
- Suspected cause: host/session `DEBUG=WARN` is inherited by compose while ONEX expects `DEBUG` to be `true` or `false`.
- `/api/v1/info` became reachable after recreating `pentagi` with `DEBUG=false`, but `/api/v1/providers/` and `POST /api/v1/flows/` returned `AuthRequired`.
- Found `docker-compose.yml` did not pass `AUTH_DISABLED` into the `pentagi` service. Added `AUTH_DISABLED=${AUTH_DISABLED:-true}` to make the dev compose stack honor auth-disabled mode consistently.
- Even with `AUTH_DISABLED=true` present in the container environment, the published `vxcontrol/pentagi:latest` container continued returning `AuthRequired` for private REST routes. Decision: run the local backend from this checkout against the compose database/runtime so we verify the code being edited.
- Local backend compile failed in `backend/pkg/providers/nvidia/provider.go`: undefined `backoff` and `jitter` in the NVIDIA route retry loop.
- Fixed the NVIDIA route retry loop to use the existing `nvidiaKeyPool.backoffDelay` helper and to respect context cancellation while waiting.
- Local backend started on `http://127.0.0.1:18080` with `AUTH_DISABLED=true`, the compose Postgres database, Playwright server, and the teacher NVIDIA key.
- `/api/v1/providers/` on the local backend exposes provider name `nvidia_nim`; creating a flow with `provider=nvidia` failed with `provider 'nvidia' is not available in NVIDIA-only mode`.
- Updated `teacher/teacher.ps1` default provider from `nvidia` to `nvidia_nim`.
- Created flow `11` on the local backend for `http://testasp.vulnweb.com/`; status returned `running`.
- First log polling attempt failed because REST table endpoints require `type=page` and `pageSize`, while `teacher/lib/onex-control.ps1` used `page_size` and omitted `type`.
- Fixed teacher polling URLs for agentlogs/msglogs/summary to use `?type=page&page=1&pageSize=...`.
- Recon failed quality gate in flow `11`: `browser_act_loop` took one action, stayed at `about:blank`, and returned `vision call failed: ... is not a multimodal model`; the pentester then retried until `no NVIDIA route candidates available for executor`.
- Root cause: `browser_act_loop` treated non-multimodal vision failure as terminal even though `VisionCaller` explicitly says callers must degrade gracefully.
- Implemented deterministic fallback in `backend/pkg/tools/browser_act_loop.go`: extract URL from goal, navigate with Playwright, evaluate DOM links/forms/inputs, save a screenshot, and return an evidence-bearing transcript when vision is unavailable.
- Flow `12` confirmed initial fallback navigation worked, but because the tool still attempted a vision call first, NVIDIA marked text executor models as unavailable for the session after multimodal errors. The pentester then failed with `no NVIDIA route candidates available for executor`.
- Updated `browser_act_loop` again so mapping/crawl goals with a URL go straight to deterministic DOM mapping and skip the vision call entirely.
- Recreated compose runtime services (`pgvector`, `onex-runtime`, `playwright-server`) after they disappeared, then restarted the local backend. Health checks passed for `http://127.0.0.1:18080/api/v1/info` and `http://127.0.0.1:3001/health`.
- Created flow `13` to verify the no-vision mapping path. The run did not complete because `pgvector` disappeared again mid-flow; API requests failed with `dial tcp 127.0.0.1:5432: connectex: No connection could be made because the target machine actively refused it`.
- Current blocker: Docker compose services (`pgvector`, `playwright-server`, `onex-runtime`) are not staying present in this environment, while per-flow terminal containers remain. This prevents reliable end-to-end pipeline verification.
- Verification completed despite infra blocker:
  - `go test ./pkg/tools ./pkg/providers/nvidia` passed.
  - `go build ./cmd/pentagi/main.go` passed.
