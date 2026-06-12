# ONEX2

ONEX2 is a self-hosted autonomous red team console for controlled security testing.  
This repo contains the current ONEX Mythos stack: a Go backend, a React frontend, Docker-based execution, and a web-pentest workflow that combines planning, evidence capture, validation, and reporting.

## What It Does

- Runs AI-guided security workflows inside isolated Docker containers
- Manages long-lived flows, tasks, subtasks, and execution logs
- Supports autonomous web testing with ONEX Mythos tools such as:
  - `http_extract`
  - `attack_surface_map`
  - `hypothesis_board`
  - `dast_probe`
  - `evidence_record`
  - `finding_submit`
  - `report_gate`
- Provides a React UI plus GraphQL/API access for operating scans, reviewing terminal output, and reading reports
- Persists execution state, findings, and artifacts in the backend data layer

## Repository Layout

- `backend/` Go API, flow controller, provider integrations, prompt rendering, tool runtime
- `frontend/` React UI for operations, reports, providers, and settings
- `docker/` container build/runtime assets
- `docs/` architecture and feature notes
- `scripts/` local helper scripts
- `examples/` example prompts, reports, and proposals

## Core Architecture

ONEX2 is built around a persistent execution model:

- `Flow` is the top-level engagement
- `Task` is a user objective inside a flow
- `Subtask` is an executable step generated and refined during the run
- specialist agents and tools operate inside a controlled runtime

The ONEX Mythos layer shifts the workflow toward structured web pentesting:

1. Fetch and normalize live HTTP content
2. Build an attack-surface map
3. Track hypotheses and testing state
4. Run controlled active validation
5. Record evidence separately from claims
6. Gate findings and report output through validation-aware tooling

## Tech Stack

- Backend: Go
- Frontend: React + TypeScript + Vite
- API layer: GraphQL + HTTP
- Runtime isolation: Docker
- Data/observability integrations: PostgreSQL, Langfuse, Graphiti, Grafana-compatible tooling

## Quick Start

### Prerequisites

- Docker and Docker Compose
- Go
- Node.js and pnpm
- API credentials for whichever LLM providers you plan to use

### Run with Docker Compose

```bash
docker compose up --build
```

### Local Development

Backend:

```bash
cd backend
go run .
```

Frontend:

```bash
cd frontend
pnpm install
pnpm dev
```

## Notes

- This repository is intentionally published without local workspace junk such as `shannon/`, archives, logs, generated node dependencies, and backend runtime data.
- ONEX2 is for authorized testing environments only.
- Provider support remains configurable in the backend; this repo focuses on the project architecture and current ONEX Mythos workflow.

## License

See [LICENSE](LICENSE).
