# onex-control.ps1
# Controls the ONEX (PentAGI) backend via its real REST API.
#
# Actual API facts (from backend/pkg/server/router.go + services/flows.go):
#   Base URL  : https://localhost:8443/api/v1      (HTTPS, self-signed cert)
#   Create    : POST   /flows/          body: { input, provider }
#   Stop flow : PUT    /flows/{id}      body: { action: "stop" }
#   Get flow  : GET    /flows/{id}
#   Agentlogs : GET    /flows/{id}/agentlogs/
#   Msglogs   : GET    /flows/{id}/msglogs/
#   Auth      : Bearer token via Authorization header
#   Container : "pentagi" (main app), "onex-runtime" (pentest sandbox)
#
# Compatible with Windows PowerShell 5.1 AND PowerShell 7+.
# Self-signed cert bypass is handled via ICertificatePolicy (PS 5.1) or
# SkipCertificateCheck (PS 7+).

$script:CurrentFlowID = $null
$script:BaseURL       = "https://localhost:8443/api/v1"
$script:ApiToken      = $null
$script:PS7Plus       = ($PSVersionTable.PSVersion.Major -ge 6)

function Get-OnexRepoPath {
    return (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
}

# ---------------------------------------------------------------------------
# Install-TlsBypass
# PS 5.1: installs a permissive ICertificatePolicy to accept self-signed certs.
# PS 7+:  does nothing (SkipCertificateCheck on the call is sufficient).
# ---------------------------------------------------------------------------
function Install-TlsBypass {
    if ($script:PS7Plus) { return }

    # Only add the type once per session
    if (-not ([System.Management.Automation.PSTypeName]'TeacherTrustAllCerts').Type) {
        try {
            Add-Type -TypeDefinition @'
using System.Net;
using System.Security.Cryptography.X509Certificates;
public class TeacherTrustAllCerts : ICertificatePolicy {
    public bool CheckValidationResult(
        ServicePoint srvPoint, X509Certificate certificate,
        WebRequest request, int certificateProblem) { return true; }
}
'@ -ErrorAction Stop
        } catch {
            # Type may already exist from a previous dot-source in the same session
        }
    }

    try {
        [System.Net.ServicePointManager]::CertificatePolicy = New-Object TeacherTrustAllCerts
    } catch {}

    # Ensure TLS 1.2 is enabled (required for modern HTTPS)
    [System.Net.ServicePointManager]::SecurityProtocol = (
        [System.Net.SecurityProtocolType]::Tls12 -bor
        [System.Net.SecurityProtocolType]::Tls11
    )
    Write-Host "[ONEX-CONTROL] PS 5.1 TLS bypass installed (self-signed cert accepted)."
}

# ---------------------------------------------------------------------------
# Init-OnexControl
# Must be called once after $config is loaded.
# ---------------------------------------------------------------------------
function Init-OnexControl {
    param([Parameter(Mandatory)]$Config)

    Install-TlsBypass

    if ($Config.onex_api_token) {
        $script:ApiToken = $Config.onex_api_token
    }
    if ($Config.onex_base_url) {
        $script:BaseURL = $Config.onex_base_url.TrimEnd('/')
    }

    if (-not $script:ApiToken) {
        Write-Warning "[ONEX-CONTROL] No API token configured."
        Write-Warning "[ONEX-CONTROL] Either set AUTH_DISABLED=true in your ONEX .env,"
        Write-Warning "[ONEX-CONTROL] or create an API token in ONEX UI (Settings -> API Tokens)"
        Write-Warning "[ONEX-CONTROL] and add it as 'onex_api_token' in teacher/config.json."
    }

    Write-Host "[ONEX-CONTROL] Initialized. Base URL: $($script:BaseURL)"
    Write-Host "[ONEX-CONTROL] PowerShell version: $($PSVersionTable.PSVersion)"
    Write-Host "[ONEX-CONTROL] Auth token present: $([bool]$script:ApiToken)"
}

# ---------------------------------------------------------------------------
# Invoke-OnexAPI
# Internal helper: calls the ONEX REST API with PS 5.1/7+ compatibility.
# ---------------------------------------------------------------------------
function Invoke-OnexAPI {
    param(
        [string]$Method,
        [string]$Path,
        [object]$Body = $null
    )

    $uri     = "$($script:BaseURL)$Path"
    $headers = @{}

    if ($script:ApiToken) {
        $headers["Authorization"] = "Bearer $($script:ApiToken)"
    }

    $params = @{
        Uri         = $uri
        Method      = $Method
        Headers     = $headers
        ErrorAction = "Stop"
    }

    if ($Body) {
        # Always send as UTF-8 bytes to avoid encoding issues
        $jsonStr      = $Body | ConvertTo-Json -Depth 10 -Compress
        $bodyBytes    = [System.Text.Encoding]::UTF8.GetBytes($jsonStr)
        $params["Body"]        = $bodyBytes
        $params["ContentType"] = "application/json; charset=utf-8"
    }

    # PS 7+ supports SkipCertificateCheck natively
    if ($script:PS7Plus) {
        $params["SkipCertificateCheck"] = $true
    }
    # PS 5.1: TLS bypass is already global from Install-TlsBypass

    return Invoke-RestMethod @params
}

# ---------------------------------------------------------------------------
# Test-OnexConnectivity
# Quick check that the ONEX API is reachable before starting a scan.
# ---------------------------------------------------------------------------
function Test-OnexConnectivity {
    Write-Host "[ONEX-CONTROL] Testing connectivity to $($script:BaseURL)..."
    try {
        $resp = Invoke-OnexAPI -Method "GET" -Path "/info"
        Write-Host "[ONEX-CONTROL] ONEX API reachable. Auth mode: $($resp.data)"
        return $true
    } catch {
        $statusCode = $null
        if ($_.Exception.Response) {
            $statusCode = [int]$_.Exception.Response.StatusCode
        }
        if ($statusCode -eq 401 -or $statusCode -eq 403) {
            Write-Warning "[ONEX-CONTROL] Authentication required (HTTP $statusCode)."
            Write-Warning "[ONEX-CONTROL] Add your ONEX API token to config.json as 'onex_api_token'."
            Write-Warning "[ONEX-CONTROL] Create one: ONEX web UI -> Settings -> API Tokens -> New Token"
            throw "ONEX authentication failed (HTTP $statusCode). Please set 'onex_api_token' in config.json."
        }
        Write-Warning "[ONEX-CONTROL] Cannot reach ONEX API: $_"
        return $false
    }
}

# ---------------------------------------------------------------------------
# Start-OnexScan
# Ensures Docker stack is up, then creates a new flow via the REST API.
# ---------------------------------------------------------------------------
function Start-OnexScan {
    param(
        [Parameter(Mandatory)][string]$Target,
        [string]$ResumeFromPhase = "recon",
        [string]$Provider = "nvidia"
    )

    # --- Ensure containers are running ---
    $running = & docker ps --filter "name=^/pentagi$" --format "{{.Names}}" 2>$null
    if (-not $running) {
        Write-Host "[ONEX-CONTROL] Starting ONEX (PentAGI) via docker compose..."
        $repoPath = Get-OnexRepoPath
        Push-Location $repoPath
        try {
            & docker compose up -d
        } finally {
            Pop-Location
        }
        Write-Host "[ONEX-CONTROL] Waiting 20 s for services to become healthy..."
        Start-Sleep -Seconds 20
    } else {
        Write-Host "[ONEX-CONTROL] ONEX containers already running: $running"
    }

    # --- Test connectivity first ---
    $reachable = Test-OnexConnectivity
    if (-not $reachable) {
        throw "[ONEX-CONTROL] ONEX API is not reachable at $($script:BaseURL). Is the container up?"
    }

    # --- Build the scan prompt ---
    $inputPrompt = if ($ResumeFromPhase -eq "recon") {
        "Perform a comprehensive penetration test against: $Target"
    } else {
        "Resume penetration test against: $Target - continue from $ResumeFromPhase phase"
    }

    $body = @{
        input    = $inputPrompt
        provider = $Provider
    }

    Write-Host "[ONEX-CONTROL] Creating flow for target: $Target (provider: $Provider)..."

    try {
        $resp = Invoke-OnexAPI -Method "POST" -Path "/flows/" -Body $body
        $script:CurrentFlowID = $resp.data.id
        Write-Host "[ONEX-CONTROL] Flow created - ID: $($script:CurrentFlowID), status: $($resp.data.status)"
        Write-Host "[ONEX-CONTROL] Monitor at: https://localhost:8443/flows"
    } catch {
        $errMsg = $_.ToString()
        # Detect common auth errors
        if ($errMsg -match "401|403|Unauthorized|Forbidden") {
            Write-Warning "[ONEX-CONTROL] Authentication failed. Check 'onex_api_token' in config.json."
        } elseif ($errMsg -match "422|Unprocessable") {
            Write-Warning "[ONEX-CONTROL] Invalid request (422). Check that provider '$Provider' is configured in ONEX."
        }
        throw
    }
}

# ---------------------------------------------------------------------------
# Wait-ForPhaseCompletion
# Polls agentlogs + msglogs until phase appears done, or timeout fires.
# Returns transcript array (objects with .content field).
# ---------------------------------------------------------------------------
function Wait-ForPhaseCompletion {
    param(
        [Parameter(Mandatory)][string]$Phase,
        [int]$TimeoutSeconds = 600
    )

    if (-not $script:CurrentFlowID) {
        throw "[ONEX-CONTROL] No active flow. Call Start-OnexScan first."
    }

    Write-Host "[ONEX-CONTROL] Watching flow $($script:CurrentFlowID) for phase '$Phase' (timeout: ${TimeoutSeconds}s)..."
    $sw         = [Diagnostics.Stopwatch]::StartNew()
    $seenIDs    = @{}
    $transcript = [System.Collections.Generic.List[object]]::new()
    $lastCount  = 0

    while ($sw.Elapsed.TotalSeconds -lt $TimeoutSeconds) {
        try {
            # --- Agentlogs (agent task + result pairs) ---
            $aResp = Invoke-OnexAPI -Method "GET" -Path "/flows/$($script:CurrentFlowID)/agentlogs/?type=page&page=1&pageSize=200"
            foreach ($log in $aResp.data.agentlogs) {
                $key = "a$($log.id)"
                if (-not $seenIDs.ContainsKey($key)) {
                    $seenIDs[$key] = $true
                    $transcript.Add([PSCustomObject]@{
                        type    = "agentlog"
                        content = "$($log.initiator) -> $($log.executor): $($log.task) | result: $($log.result)"
                        raw     = $log
                    })
                }
            }

            # --- Msglogs (LLM messages) ---
            $mResp = Invoke-OnexAPI -Method "GET" -Path "/flows/$($script:CurrentFlowID)/msglogs/?type=page&page=1&pageSize=100"
            foreach ($msg in $mResp.data.msglogs) {
                $key = "m$($msg.id)"
                if (-not $seenIDs.ContainsKey($key)) {
                    $seenIDs[$key] = $true
                    $transcript.Add([PSCustomObject]@{
                        type    = "msglog"
                        content = "[$($msg.type)] $($msg.message)"
                        raw     = $msg
                    })
                }
            }

            # --- Check flow status ---
            $flowResp   = Invoke-OnexAPI -Method "GET" -Path "/flows/$($script:CurrentFlowID)"
            $flowStatus = $flowResp.data.status
            $elapsed    = [int]$sw.Elapsed.TotalSeconds

            if ($transcript.Count -ne $lastCount) {
                Write-Host "[ONEX-CONTROL] [${elapsed}s] Status: $flowStatus | Events: $($transcript.Count)"
                # Print last new event for live monitoring
                if ($transcript.Count -gt 0) {
                    $newest = $transcript | Select-Object -Last 1
                    Write-Host "             >> $($newest.content.Substring(0, [Math]::Min(120, $newest.content.Length)))"
                }
                $lastCount = $transcript.Count
            } else {
                Write-Host "[ONEX-CONTROL] [${elapsed}s] Status: $flowStatus | Events: $($transcript.Count) (polling...)"
            }

            # Terminal flow states
            if ($flowStatus -in @("finished", "failed")) {
                Write-Host "[ONEX-CONTROL] Flow reached terminal state: $flowStatus"
                break
            }

            # Phase completion heuristics (keyword matching on transcripts)
            $phaseKeywords = @{
                recon           = @("recon.*complet", "reconnaissance.*done", "crawl.*finish", "discovery.*complet", "endpoint.*found", "spider.*done")
                surface_mapping = @("surface.*map.*complet", "attack.*surface.*done", "parameter.*enumerat", "injection.*point.*found")
                hypothesis      = @("hypothesis.*board", "hypothes.*creat", "vuln.*candidate", "attack.*plan")
                exploitation    = @("exploit.*complet", "payload.*confirm", "proof.*of.*concept", "confirmed.*vuln", "sqli.*confirm", "xss.*confirm")
                reporting       = @("report.*complet", "finding.*summar", "final.*report", "scan.*summar")
                final           = @("scan.*complet", "all.*phase.*done", "report.*generat")
            }

            $patterns = $phaseKeywords[$Phase]
            if ($patterns) {
                $recent = @($transcript | Select-Object -Last 30)
                foreach ($item in $recent) {
                    foreach ($p in $patterns) {
                        if ($item.content -match "(?i)$p") {
                            Write-Host "[ONEX-CONTROL] Phase '$Phase' completion detected: '$($item.content.Substring(0,[Math]::Min(80,$item.content.Length)))'"
                            return $transcript
                        }
                    }
                }
            }

        } catch {
            Write-Warning "[ONEX-CONTROL] API poll error (will retry): $_"
        }

        Start-Sleep -Seconds 8
    }

    if ($sw.Elapsed.TotalSeconds -ge $TimeoutSeconds) {
        Write-Warning "[ONEX-CONTROL] Phase '$Phase' timeout after ${TimeoutSeconds}s. Returning partial transcript ($($transcript.Count) events)."
    }

    return $transcript
}

# ---------------------------------------------------------------------------
# Stop-OnexScan
# Sends a stop action to the running flow via the REST API.
# ---------------------------------------------------------------------------
function Stop-OnexScan {
    Write-Host "[ONEX-CONTROL] Stopping ONEX flow (backend-level)..."

    if ($script:CurrentFlowID) {
        try {
            Invoke-OnexAPI -Method "PUT" -Path "/flows/$($script:CurrentFlowID)" -Body @{ action = "stop" }
            Write-Host "[ONEX-CONTROL] Stop signal sent for flow $($script:CurrentFlowID)."
            Start-Sleep -Seconds 3
            return
        } catch {
            Write-Warning "[ONEX-CONTROL] REST stop failed: $_. Falling back to docker stop."
        }
    }

    $repoPath = Get-OnexRepoPath
    Push-Location $repoPath
    try {
        & docker compose stop pentagi
    } finally {
        Pop-Location
    }
}

# ---------------------------------------------------------------------------
# Rebuild-Onex
# Full down/build/up cycle (only needed when Go or frontend files changed).
# ---------------------------------------------------------------------------
function Rebuild-Onex {
    param([Parameter(Mandatory)][string]$OnexRepoPath)

    Write-Host "[ONEX-CONTROL] Rebuilding ONEX (down -> build -> up). This may take several minutes..."
    Push-Location $OnexRepoPath
    try {
        & docker compose down
        & docker compose build
        & docker compose up -d
        Write-Host "[ONEX-CONTROL] Waiting 25 s for rebuilt containers..."
        Start-Sleep -Seconds 25
    } finally {
        Pop-Location
    }
    $script:CurrentFlowID = $null
}

# ---------------------------------------------------------------------------
# Get-OnexFlowSummary
# Returns the last N agentlog entries as plain text.
# ---------------------------------------------------------------------------
function Get-OnexFlowSummary {
    param([int]$Last = 30)

    if (-not $script:CurrentFlowID) { return "(no active flow)" }
    try {
        $resp = Invoke-OnexAPI -Method "GET" -Path "/flows/$($script:CurrentFlowID)/agentlogs/?type=page&page=1&pageSize=$Last"
        $lines = $resp.data.agentlogs | ForEach-Object { "$($_.initiator) -> $($_.executor): $($_.task)" }
        return $lines -join "`n"
    } catch {
        return "(could not fetch summary: $_)"
    }
}
