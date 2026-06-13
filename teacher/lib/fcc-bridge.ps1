# fcc-bridge.ps1
# Ensures fcc-server is running, then runs fcc-claude with a fix prompt.
#
# fcc (Forge Claude Code) is the AI-assisted code-editing CLI.
# Common invocation patterns (check `fcc-claude --help` for actual flags):
#   fcc-claude --prompt "..."          -- direct prompt string
#   fcc-claude --prompt-file path.txt  -- prompt from file
#   Get-Content file.txt | fcc-claude  -- stdin pipe
#
# This bridge tries --prompt-file first (most common), then falls back to
# stdin pipe, then --prompt flag.

function Ensure-FccServer {
    param([Parameter(Mandatory)]$Config)

    # Try to find a running fcc-server process
    $running = Get-Process -Name "fcc-server" -ErrorAction SilentlyContinue
    if (-not $running) {
        Write-Host "[FCC-BRIDGE] fcc-server not running. Starting..."
        try {
            $serverCmd = if ($Config.fcc_server_check_cmd) { $Config.fcc_server_check_cmd } else { "fcc-server" }
            Start-Process -FilePath $serverCmd -WindowStyle Hidden -ErrorAction Stop
            Write-Host "[FCC-BRIDGE] fcc-server started. Waiting 5 s..."
            Start-Sleep -Seconds 5
        } catch {
            Write-Warning "[FCC-BRIDGE] Could not start fcc-server automatically: $_"
            Write-Warning "[FCC-BRIDGE] Please start fcc-server manually and press Enter to continue..."
            Read-Host | Out-Null
        }
    } else {
        Write-Host "[FCC-BRIDGE] fcc-server is already running (PID $($running[0].Id))."
    }
}

function Invoke-FccClaude {
    param(
        [Parameter(Mandatory)]$Config,
        [Parameter(Mandatory)][string]$Prompt
    )

    Ensure-FccServer -Config $Config

    # Write prompt to a timestamped file for auditability
    $logsDir     = Join-Path $PSScriptRoot "..\logs"
    if (-not (Test-Path $logsDir)) { New-Item -ItemType Directory -Path $logsDir | Out-Null }
    $promptFile  = Join-Path $logsDir "fix-prompt-$(Get-Date -Format 'yyyyMMdd-HHmmss').txt"
    Set-Content -Path $promptFile -Value $Prompt -Encoding UTF8
    Write-Host "[FCC-BRIDGE] Fix prompt written to: $promptFile"

    $claudeCmd = if ($Config.fcc_claude_cmd) { $Config.fcc_claude_cmd } else { "fcc-claude" }
    $output    = $null

    # --- Strategy 1: -p (print) with prompt as argument ---
    try {
        Write-Host "[FCC-BRIDGE] Running: $claudeCmd --permission-mode bypassPermissions -p <prompt>"
        $output = & $claudeCmd --permission-mode bypassPermissions -p $Prompt 2>&1
        if ($LASTEXITCODE -ne 0 -and -not $output) { throw "exit code $LASTEXITCODE" }
    } catch {
        Write-Warning "[FCC-BRIDGE] Strategy 1 failed: $_. Trying stdin pipe..."

        # --- Strategy 2: stdin pipe ---
        try {
            $output = Get-Content $promptFile -Raw | & $claudeCmd --permission-mode bypassPermissions -p 2>&1
        } catch {
            Write-Warning "[FCC-BRIDGE] All fcc-claude invocation strategies failed: $_"
            $output = @("ERROR: fcc-claude could not be invoked. Check that it is installed and on PATH.")
        }
    }

    # Log raw output
    $outputLines = if ($output -is [array]) { $output } else { @($output) }
    $outputStr   = $outputLines -join "`n"

    $rawLogPath  = Join-Path $logsDir "fix-output-$(Get-Date -Format 'yyyyMMdd-HHmmss').txt"
    Set-Content -Path $rawLogPath -Value $outputStr -Encoding UTF8
    Write-Host "[FCC-BRIDGE] fcc-claude output logged to: $rawLogPath"
    Write-Host $outputStr

    # Detect rebuild requirement from file extensions touched
    $rebuildNeeded = $outputStr -match '(?i)\.(go|tsx|ts|jsx|package\.json|go\.mod|go\.sum)\b'

    # Extract summary: last non-empty lines before REBUILD_REQUIRED marker (if present)
    $summaryLines  = $outputLines | Where-Object { ([string]$_).Trim() -ne "" } | Select-Object -Last 10
    $summary       = $summaryLines -join "`n"

    # Check explicit REBUILD_REQUIRED marker from fcc-claude output
    if ($outputStr -match "REBUILD_REQUIRED") {
        $rebuildNeeded = $true
    }

    return @{
        summary          = $summary
        rebuild_required = [bool]$rebuildNeeded
        raw_output       = $outputStr
        prompt_file      = $promptFile
    }
}
