# teacher.ps1 - AI supervisor for ONEX (PentAGI)
# Usage: powershell -ExecutionPolicy Bypass -File teacher.ps1
#
# What this does:
#   1. First-run: prompts for a dedicated NVIDIA NIM API key + optional ONEX API token
#   2. Prompts for a target URL (defaults to http://testasp.vulnweb.com/)
#   3. Starts ONEX's scan by creating a flow via the REST API
#   4. After each phase, sends a transcript to the NIM judge model
#   5. If judge says BAD: stops ONEX, calls fcc-claude with a targeted fix prompt, restarts
#   6. If judge says GOOD: advances to the next phase
#   7. Checkpoints state.json so Ctrl+C + restart resumes from where it left off
#
# Prerequisites:
#   - Docker Desktop running with ONEX (PentAGI) compose stack
#   - NVIDIA NIM API key (separate from ONEX's own key - used only by Teacher)
#   - fcc-server + fcc-claude installed and on PATH
#   - PowerShell 7+ recommended (for SkipCertificateCheck support)

param([string]$Target)
Set-StrictMode -Off
$ErrorActionPreference = "Continue"

$ScriptDir  = $PSScriptRoot
$ConfigPath = Join-Path $ScriptDir "config.json"
$StatePath  = Join-Path $ScriptDir "state.json"
$LogsDir    = Join-Path $ScriptDir "logs"

if (-not (Test-Path $LogsDir)) {
    New-Item -ItemType Directory -Path $LogsDir | Out-Null
}
$SessionLog = Join-Path $LogsDir "session-$(Get-Date -Format 'yyyyMMdd-HHmmss').log"

# ============================================================
# Logging helper
# ============================================================
function Write-Log {
    param([string]$Message, [string]$Level = "INFO")
    $line = "$(Get-Date -Format 'yyyy-MM-dd HH:mm:ss') [$Level] $Message"
    Write-Host $line
    Add-Content -Path $SessionLog -Value $line
}

# ============================================================
# FIRST-TIME SETUP
# ============================================================
if (-not (Test-Path $ConfigPath)) {
    Write-Log "First-time setup - configuring Teacher." "SETUP"
    Write-Host ""
    Write-Host "=== TEACHER FIRST-TIME SETUP ==="
    Write-Host ""
    Write-Host "Teacher needs its OWN NVIDIA NIM API key (separate from ONEX's key)."
    Write-Host "Get one free at: https://build.nvidia.com/"
    Write-Host ""
    $nimKey = Read-Host "Enter Teacher's dedicated NVIDIA NIM API key"
    if ([string]::IsNullOrWhiteSpace($nimKey)) {
        Write-Log "No NIM API key provided. Aborting." "ERROR"
        exit 1
    }

    Write-Host ""
    Write-Host "Teacher needs an ONEX API token to call the PentAGI REST API."
    Write-Host "Create one in ONEX's web UI: Settings -> API Tokens -> New Token"
    Write-Host "(Leave blank to skip - Teacher will try without auth, only works if AUTH_DISABLED=true)"
    $onexToken = Read-Host "Enter ONEX API token (or press Enter to skip)"

    Write-Host ""
    Write-Host "ONEX provider name to use when creating flows (e.g. nvidia_nim, openai, anthropic)."
    $onexProvider = Read-Host "Enter provider name (press Enter for 'nvidia_nim')"
    if ([string]::IsNullOrWhiteSpace($onexProvider)) { $onexProvider = "nvidia_nim" }

    $configObj = [ordered]@{
        nim_api_key           = $nimKey
        nim_base_url          = "https://integrate.api.nvidia.com/v1"
        judge_model           = "nvidia/llama-3.3-nemotron-super-49b-v1"
        onex_base_url         = "https://localhost:8443/api/v1"
        onex_api_token        = $onexToken
        onex_provider         = $onexProvider
        onex_repo_path        = (Resolve-Path (Join-Path $ScriptDir "..")).Path
        fcc_server_check_cmd  = "fcc-server"
        fcc_claude_cmd        = "fcc-claude"
        max_retries_per_phase = 3
    }
    $configObj | ConvertTo-Json -Depth 5 | Set-Content -Path $ConfigPath -Encoding UTF8
    Write-Log "Config saved to $ConfigPath" "SETUP"
    Write-Host ""
}

$config = Get-Content $ConfigPath -Raw | ConvertFrom-Json
Write-Log "Config loaded from $ConfigPath"

# ============================================================
# TARGET SELECTION
# ============================================================
Write-Host ""
Write-Host "=== TARGET SELECTION ==="
if ([string]::IsNullOrWhiteSpace($Target)) {
    $Target = Read-Host "Enter target URL (press Enter for default: http://testasp.vulnweb.com/)"
    if ([string]::IsNullOrWhiteSpace($Target)) {
        $Target = "http://testasp.vulnweb.com/"
    }
}
Write-Log "Target: $Target"

# ============================================================
# LOAD KNOWN-TARGET DATA
# ============================================================
$knownTargetFile = $null
try {
    $hostPart        = ([Uri]$target).Host
    $knownTargetFile = Join-Path $ScriptDir "known-targets\$hostPart.json"
} catch {
    Write-Log "Could not parse target URI: $_" "WARN"
}

$knownData = $null
if ($knownTargetFile -and (Test-Path $knownTargetFile)) {
    $knownData = Get-Content $knownTargetFile -Raw | ConvertFrom-Json
    Write-Log "Known target loaded from $knownTargetFile - ground-truth validation ENABLED."
} else {
    Write-Log "Unknown target - falling back to process-quality judging only."
}

# ============================================================
# LOAD OR INITIALIZE STATE (checkpoint)
# ============================================================
if (Test-Path $StatePath) {
    $state = Get-Content $StatePath -Raw | ConvertFrom-Json
    # Convert PSCustomObject arrays back to proper arrays
    if ($state.history -isnot [array]) { $state.history = @() }
    Write-Log "Resuming from checkpoint - phase: $($state.phase), retries: $($state.retry_count)"
    Write-Host ""
    $resume = Read-Host "Resume from checkpoint (phase=$($state.phase), retry=$($state.retry_count))? [Y/n]"
    if ($resume -match '^[Nn]') {
        $state = $null
    }
}

if (-not $state) {
    $state = [PSCustomObject]@{
        target      = $Target
        phase       = "recon"
        retry_count = 0
        history     = @()
        flow_id     = $null
        started_at  = (Get-Date -Format "o")
    }
    Write-Log "Starting fresh scan."
}

# ============================================================
# LOAD LIB MODULES
# ============================================================
. "$ScriptDir\lib\onex-control.ps1"
. "$ScriptDir\lib\judge.ps1"
. "$ScriptDir\lib\fcc-bridge.ps1"
. "$ScriptDir\lib\fix-prompt-builder.ps1"

Init-OnexControl -Config $config

# ============================================================
# PHASE DEFINITIONS
# ============================================================
# NOTE: ONEX (PentAGI) does not have discrete named phases in its API.
# The "phases" here are logical milestones Teacher monitors by watching
# the agentlog content. The heuristic phase-completion detection is in
# onex-control.ps1::Wait-ForPhaseCompletion.
# Adjust phase timeouts below to match your target's complexity.
$phases = @("recon", "surface_mapping", "hypothesis", "exploitation", "reporting")
$phaseTimeouts = @{
    recon           = 600   # 10 min
    surface_mapping = 480   # 8 min
    hypothesis      = 360   # 6 min
    exploitation    = 900   # 15 min
    reporting       = 300   # 5 min
}

$maxRetries = if ($config.max_retries_per_phase) { [int]$config.max_retries_per_phase } else { 3 }

# ============================================================
# SAVE STATE HELPER
# ============================================================
function Save-State {
    $state | ConvertTo-Json -Depth 10 | Set-Content -Path $StatePath -Encoding UTF8
}

# ============================================================
# MAIN SUPERVISION LOOP
# ============================================================
Write-Log "=== TEACHER MAIN LOOP STARTING ==="
Write-Log "Phases: $($phases -join ' -> ')"
Write-Log "Max retries per phase: $maxRetries"

while ($true) {
    $currentPhase = $state.phase

    if ($currentPhase -notin $phases) {
        Write-Log "Unknown phase '$currentPhase'. Resetting to 'recon'." "WARN"
        $state.phase = "recon"
        $currentPhase = "recon"
    }

    Write-Log ""
    Write-Log "===== PHASE: $currentPhase (retry $($state.retry_count)/$maxRetries) =====" "PHASE"

    # Guard: too many retries on one phase
    if ($state.retry_count -ge $maxRetries) {
        Write-Log "Phase '$currentPhase' has failed $($state.retry_count) times. Skipping to next phase to avoid infinite loop." "WARN"
        $state.history += [PSCustomObject]@{
            phase  = $currentPhase
            result = "SKIPPED_MAX_RETRIES"
            retry  = $state.retry_count
        }
        $state.retry_count = 0
        $nextIdx = [array]::IndexOf($phases, $currentPhase) + 1
        if ($nextIdx -ge $phases.Count) {
            Write-Log "All phases exhausted (with some forced skips). Performing final check." "WARN"
            break
        }
        $state.phase = $phases[$nextIdx]
        Save-State
        continue
    }

    # ---- START (or continue) the ONEX scan ----
    $apiFailed = $false
    try {
        $provider = if ($config.onex_provider) { $config.onex_provider } else { "nvidia_nim" }
        Start-OnexScan -Target $state.target -ResumeFromPhase $currentPhase -Provider $provider
    } catch {
        Write-Log "Failed to start ONEX scan: $_" "ERROR"
        $apiFailed = $true
    }

    if ($apiFailed) {
        $verdict = [PSCustomObject]@{
            status           = "BAD"
            reason           = "ONEX backend failed to start or API is unreachable. Error: $_"
            suspected_file   = $null
            rebuild_required = $true
        }
    } else {
        # ---- WATCH phase output ----
        $timeout    = if ($phaseTimeouts[$currentPhase]) { $phaseTimeouts[$currentPhase] } else { 600 }
        $transcript = Wait-ForPhaseCompletion -Phase $currentPhase -TimeoutSeconds $timeout

        if ($transcript.Count -eq 0) {
            Write-Log "No transcript collected for phase '$currentPhase'. Treating as BAD." "WARN"
            $transcript = @([PSCustomObject]@{ content = "No agent activity detected during phase '$currentPhase'." })
        }

        # ---- JUDGE the phase ----
        Write-Log "Sending transcript ($($transcript.Count) items) to judge..."
        $verdict = Invoke-Judge -Config $config -Phase $currentPhase -Transcript $transcript -KnownData $knownData
        Write-Log "Judge verdict: $($verdict.status) - $($verdict.reason)"
    }

    if ($verdict.status -eq "GOOD") {
        # ---- GOOD: advance to next phase ----
        $state.history += [PSCustomObject]@{
            phase  = $currentPhase
            result = "GOOD"
            retry  = $state.retry_count
        }
        $state.retry_count = 0

        $nextIdx = [array]::IndexOf($phases, $currentPhase) + 1

        if ($nextIdx -ge $phases.Count) {
            Write-Log "All phases passed. Running final validation..."
            break
        }

        $state.phase = $phases[$nextIdx]
        Write-Log "Advancing to phase: $($state.phase)"
        Save-State

    } else {
        # ---- BAD: stop ONEX, fix, restart ----
        $state.retry_count++
        Write-Log "BAD phase detected (retry $($state.retry_count)/$maxRetries). Stopping ONEX..." "WARN"
        Stop-OnexScan

        # Build fix prompt
        $onexRepoPath = if ($config.onex_repo_path) { $config.onex_repo_path } else {
            (Resolve-Path (Join-Path $ScriptDir "..")).Path
        }
        $fixPrompt = Build-FixPrompt `
            -Verdict      $verdict `
            -Phase        $currentPhase `
            -OnexRepoPath $onexRepoPath `
            -KnownData    $knownData

        Write-Log "Invoking fcc-claude with fix prompt..."
        $fixResult = Invoke-FccClaude -Config $config -Prompt $fixPrompt

        Write-Log "fcc-claude summary:`n$($fixResult.summary)"

        $state.history += [PSCustomObject]@{
            phase          = $currentPhase
            result         = "BAD"
            reason         = $verdict.reason
            suspected_file = $verdict.suspected_file
            fix_summary    = $fixResult.summary
            retry          = $state.retry_count
        }

        if ($fixResult.rebuild_required) {
            Write-Log "Rebuild required - rebuilding ONEX (docker compose down/build/up)..."
            Rebuild-Onex -OnexRepoPath $onexRepoPath
        } else {
            Write-Log "No rebuild needed - restarting scan from same phase."
            # Brief pause so any config file changes take effect
            Start-Sleep -Seconds 5
        }

        # state.phase stays the same - retry this phase
        Save-State
    }
}

# ============================================================
# FINAL VALIDATION
# ============================================================
Write-Log ""
Write-Log "===== FINAL VALIDATION =====" "PHASE"

$finalTranscript = @()
foreach ($entry in $state.history) {
    if ($entry.result -eq "GOOD") {
        $finalTranscript += [PSCustomObject]@{
            content = "Phase $($entry.phase): GOOD (retry $($entry.retry))"
        }
    } elseif ($entry.result -eq "BAD") {
        $finalTranscript += [PSCustomObject]@{
            content = "Phase $($entry.phase): BAD - $($entry.reason) - Fixed: $($entry.fix_summary)"
        }
    }
}

# Also grab the latest agentlog summary
$agentSummary = Get-OnexFlowSummary -Last 50
$finalTranscript += [PSCustomObject]@{ content = "Agent activity summary:`n$agentSummary" }

$finalVerdict = Invoke-Judge `
    -Config     $config `
    -Phase      "final" `
    -Transcript $finalTranscript `
    -KnownData  $knownData

Write-Log "Final judge verdict: $($finalVerdict.status) - $($finalVerdict.reason)"

if ($finalVerdict.status -eq "GOOD") {
    Write-Log "SUCCESS - ONEX completed a fully validated scan!" "SUCCESS"
} else {
    Write-Log "INCOMPLETE - Final report did not satisfy all quality gates: $($finalVerdict.reason)" "WARN"
    Write-Log "Check state.json and session log for details."
}

# ============================================================
# DONE
# ============================================================
$state.history += [PSCustomObject]@{
    phase  = "final"
    result = $finalVerdict.status
    reason = $finalVerdict.reason
}
Save-State

Write-Log ""
Write-Log "Session complete."
Write-Log "  State file  : $StatePath"
Write-Log "  Session log : $SessionLog"
Write-Log ""
Write-Log "Phase summary:"
foreach ($entry in $state.history) {
    $symbol = if ($entry.result -eq "GOOD" -or $entry.result -eq "SUCCESS") { "[OK]" } else { "[X]" }
    Write-Log "  $symbol $($entry.phase): $($entry.result)"
}
