# Teacher — ONEX AI Supervisor

`teacher` is a standalone PowerShell tool that supervises an ONEX (PentAGI) scan
phase-by-phase, judges its behavior with an independent NVIDIA NIM judge model, and
self-heals ONEX via `fcc-claude` whenever a phase is rated BAD.

**Teacher never modifies ONEX's source code directly** — it only describes what went
wrong to `fcc-claude` and lets Claude make the actual code changes.

---

## File Layout

```
teacher/
  teacher.ps1                       ← main entry point
  config.json                       ← created on first run (contains NIM key — gitignored)
  state.json                        ← checkpoint: current phase, retry count, history (gitignored)
  .gitignore                        ← excludes config.json, state.json, logs/
  known-targets/
    testasp.vulnweb.com.json        ← ground-truth for the Acunetix test site
  lib/
    onex-control.ps1                ← start/stop/watch ONEX via its real REST API
    judge.ps1                       ← calls NIM API with phase transcript, returns GOOD/BAD
    fcc-bridge.ps1                  ← ensures fcc-server is running, calls fcc-claude
    fix-prompt-builder.ps1          ← builds a detailed, file-aware fix prompt
  logs/
    session-<timestamp>.log         ← per-session log (gitignored)
    fix-prompt-<timestamp>.txt      ← fix prompts sent to fcc-claude
    fix-output-<timestamp>.txt      ← fcc-claude responses
```

---

## Prerequisites

| Requirement | Notes |
|---|---|
| **Docker Desktop** | ONEX (PentAGI) compose stack must be startable |
| **NVIDIA NIM API key** | Teacher's own key — get free at https://build.nvidia.com/ |
| **ONEX API token** | Create in ONEX Settings → API Tokens (skip if AUTH_DISABLED=true) |
| **fcc-server** + **fcc-claude** | Must be on PATH |
| **PowerShell 7+** | Recommended for `SkipCertificateCheck` support |

---

## Quick Start

```powershell
cd teacher
powershell -ExecutionPolicy Bypass -File teacher.ps1
```

**First run:** Teacher prompts for:
1. Your dedicated NIM API key (stored in `config.json`)
2. Your ONEX API token (stored in `config.json`)
3. The ONEX provider name to use (e.g. `nvidia`, `openai`)

**Subsequent runs:** reads `config.json` and `state.json` automatically.

```powershell
# Default target (press Enter):
# → http://testasp.vulnweb.com/

# Custom target:
# → https://your-target.example.com/
```

---

## How It Works

```
teacher.ps1
  │
  ├── creates flow via POST /api/v1/flows/
  │
  ├── polls /api/v1/flows/{id}/agentlogs/ every 8s
  │      until phase completion is detected or timeout
  │
  ├── sends transcript to NIM judge model
  │
  ├── GOOD → advance to next phase
  │
  └── BAD  → stop ONEX (PUT /flows/{id} action=stop)
           → build fix prompt (with suspected file content)
           → invoke fcc-claude
           → rebuild ONEX if .go/.ts files changed
           → retry same phase (up to max_retries_per_phase)
```

### ONEX API Endpoints Used

| Action | Method | Path |
|---|---|---|
| Create flow / start scan | POST | `/api/v1/flows/` |
| Stop a flow | PUT | `/api/v1/flows/{id}` body: `{"action":"stop"}` |
| Get flow status | GET | `/api/v1/flows/{id}` |
| Get agent logs | GET | `/api/v1/flows/{id}/agentlogs/?page=1&page_size=200` |
| Get LLM messages | GET | `/api/v1/flows/{id}/msglogs/?page=1&page_size=100` |

The ONEX server runs on `https://localhost:8443` with a self-signed cert (TLS verification
is skipped in onex-control.ps1).

---

## Checkpoint / Resume

Kill the script at any time with **Ctrl+C**. Restart it and it will detect `state.json`
and offer to resume from the last phase. Say `Y` to resume, `N` to start fresh.

---

## Config Reference (`config.json`)

```json
{
  "nim_api_key":           "nvapi-...",
  "nim_base_url":          "https://integrate.api.nvidia.com/v1",
  "judge_model":           "nvidia/llama-3.3-nemotron-super-49b-v1",
  "onex_base_url":         "https://localhost:8443/api/v1",
  "onex_api_token":        "pat_...",
  "onex_provider":         "nvidia",
  "onex_repo_path":        "C:\\...\\ONEX2-main",
  "fcc_server_check_cmd":  "fcc-server",
  "fcc_claude_cmd":        "fcc-claude",
  "max_retries_per_phase": 3
}
```

Delete `config.json` to re-run first-time setup.

---

## Adding a New Known Target

Create `known-targets/<hostname>.json`:

```json
{
  "target": "http://example.com/",
  "expected_findings": [
    {
      "class": "sqli",
      "location": "search.php",
      "parameter": "q",
      "technique": "UNION-based SQL injection",
      "min_confidence": 70
    }
  ],
  "phase_expectations": {
    "recon": "Must discover at least 5 endpoints...",
    "surface_mapping": "...",
    "hypothesis": "...",
    "exploitation": "...",
    "reporting": "...",
    "final": "..."
  }
}
```

If no known-target file exists for the supplied URL, Teacher falls back to judging
**process quality only** (no hallucinations, no looping, real tool usage).

---

## Design Principles

- **ONEX stays general-purpose.** All target-specific knowledge (what vulnerabilities to find,
  where they are) lives in `teacher/known-targets/`. Teacher uses that knowledge only to
  evaluate ONEX's output — it never injects it into ONEX's prompts or code.
- **Fix prompts are general.** `fix-prompt-builder.ps1` explicitly instructs fcc-claude not
  to hardcode anything about a specific target.
- **Teacher is fully separate.** This directory is never bundled into the ONEX Docker image.
