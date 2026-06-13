# judge.ps1
# Calls the NVIDIA NIM API as an independent judge of ONEX's phase behavior.
# Compatible with Windows PowerShell 5.1 AND PowerShell 7+.

function Invoke-Judge {
    param(
        [Parameter(Mandatory)]$Config,
        [Parameter(Mandatory)][string]$Phase,
        [Parameter(Mandatory)]$Transcript,
        $KnownData = $null
    )

    # Build expectation text
    $expectation = if ($KnownData -and $KnownData.phase_expectations.$Phase) {
        $KnownData.phase_expectations.$Phase
    } else {
        "No ground truth available. Judge based entirely on process quality: Did the agent use real HTTP/browser actions? Did it avoid repeating the same commands (no loops)? Did it produce evidence-backed conclusions rather than hallucinations?"
    }

    # Serialize transcript to text (cap at 10k chars)
    $transcriptParts = @()
    foreach ($item in $Transcript) {
        $text = if ($item -and $item.content) { [string]$item.content } else { [string]$item }
        $transcriptParts += $text
    }
    $transcriptText = $transcriptParts -join "`n---`n"
    if ($transcriptText.Length -gt 10000) {
        $transcriptText = $transcriptText.Substring(0, 5000) +
            "`n...[TRUNCATED]...`n" +
            $transcriptText.Substring($transcriptText.Length - 5000)
    }
    if ([string]::IsNullOrWhiteSpace($transcriptText)) {
        $transcriptText = "(no agent activity recorded for this phase - the scan did not produce output)"
    }

    # System prompt - avoid special characters that could break JSON serialization
    $systemPrompt = "You are an impartial QA judge evaluating ONEX, an autonomous penetration testing agent.`n" +
        "Phase: $Phase`n" +
        "Expected: $expectation`n`n" +
        "Mark BAD if: repeated identical tool calls, conclusions without evidence, skipped browser/HTTP probing, no meaningful output, or missed expected findings.`n" +
        "Mark GOOD if: clear progress, tool results incorporated into reasoning, non-repetitive actions.`n`n" +
        'Respond ONLY with raw JSON (no markdown, no fences): {"status":"GOOD or BAD","reason":"explanation","suspected_file":"path/or/null","rebuild_required":false}'

    # Build request as an ordered hashtable, then serialize
    $requestObj = [ordered]@{
        model       = [string]$Config.judge_model
        messages    = @(
            [ordered]@{ role = "system"; content = $systemPrompt }
            [ordered]@{ role = "user";   content = "TRANSCRIPT FOR PHASE '$Phase':`n$transcriptText" }
        )
        temperature = 0
        max_tokens  = 400
    }

    # Serialize and encode as UTF-8 bytes (avoids PS 5.1 encoding issues)
    $jsonBody  = $requestObj | ConvertTo-Json -Depth 10 -Compress
    $bodyBytes = [System.Text.Encoding]::UTF8.GetBytes($jsonBody)

    $headers = @{
        "Authorization" = "Bearer $([string]$Config.nim_api_key)"
        "Accept"        = "application/json"
    }

    $nimUrl = "$([string]$Config.nim_base_url)/chat/completions"

    Write-Host "[JUDGE] Calling NIM API: $nimUrl (model: $($Config.judge_model))..."
    Write-Host "[JUDGE] Transcript length: $($transcriptText.Length) chars, $($Transcript.Count) events"

    try {
        $invokeParams = @{
            Uri         = $nimUrl
            Method      = "Post"
            Headers     = $headers
            Body        = $bodyBytes
            ContentType = "application/json; charset=utf-8"
            ErrorAction = "Stop"
        }
        # PS 7+ only
        if ($PSVersionTable.PSVersion.Major -ge 6) {
            $invokeParams["SkipCertificateCheck"] = $true
        }

        $resp = Invoke-RestMethod @invokeParams
        $raw  = $resp.choices[0].message.content.Trim()
        Write-Host "[JUDGE] Raw response: $raw"

        # Strip accidental markdown fences
        $raw = $raw -replace '(?s)```json\s*', '' -replace '(?s)```\s*', ''
        $raw = $raw.Trim()

        # Extract JSON object boundaries
        $jsonStart = $raw.IndexOf('{')
        $jsonEnd   = $raw.LastIndexOf('}')
        if ($jsonStart -ge 0 -and $jsonEnd -gt $jsonStart) {
            $raw = $raw.Substring($jsonStart, $jsonEnd - $jsonStart + 1)
        }

        $verdict = $raw | ConvertFrom-Json
        Write-Host "[JUDGE] Verdict: $($verdict.status) - $($verdict.reason)"
        return $verdict

    } catch {
        $errMsg = $_.ToString()
        Write-Warning "[JUDGE] NIM API call failed: $errMsg"
        try {
            if ($_.ErrorDetails.Message) { Write-Warning "[JUDGE] API error body: $($_.ErrorDetails.Message)" }
        } catch {}

        return [PSCustomObject]@{
            status           = "BAD"
            reason           = "Judge API call failed - $errMsg"
            suspected_file   = $null
            rebuild_required = $false
        }
    }
}
