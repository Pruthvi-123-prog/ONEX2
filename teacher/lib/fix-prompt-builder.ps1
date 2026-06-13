# fix-prompt-builder.ps1
# Builds a detailed, file-aware fix prompt for fcc-claude based on the
# judge's verdict. It reads the suspected source file (if known) and
# embeds it inline so fcc-claude has the exact current code.
#
# ONEX source layout (from CLAUDE.md):
#   backend/pkg/tools/         - tool integrations (crawler, browser, exploit probes)
#   backend/pkg/templates/     - prompt templates for each agent
#   backend/pkg/controller/    - flow controller / agent orchestration
#   backend/pkg/providers/     - LLM provider adapters
#   frontend/src/              - React UI

# Map of phase -> files that commonly govern that phase's behavior
$script:PhaseToLikelyFiles = @{
    recon           = @(
        "backend/pkg/templates",
        "backend/pkg/tools/terminal.go",
        "backend/pkg/tools/browser.go"
    )
    surface_mapping = @(
        "backend/pkg/templates",
        "backend/pkg/tools"
    )
    hypothesis      = @(
        "backend/pkg/templates",
        "backend/pkg/controller"
    )
    exploitation    = @(
        "backend/pkg/tools",
        "backend/pkg/templates",
        "backend/pkg/controller"
    )
    reporting       = @(
        "backend/pkg/templates",
        "backend/pkg/controller"
    )
    final           = @(
        "backend/pkg/templates",
        "backend/pkg/controller"
    )
}

function Build-FixPrompt {
    param(
        [Parameter(Mandatory)]$Verdict,
        [Parameter(Mandatory)][string]$Phase,
        [Parameter(Mandatory)][string]$OnexRepoPath,
        $KnownData = $null
    )

    $suspectedFile = $Verdict.suspected_file
    $fileContext   = ""

    # --- Try to embed the suspected file's content ---
    if ($suspectedFile) {
        # Normalize: strip leading ./ or \ separators
        $suspectedFile = $suspectedFile -replace '^[./\\]+', ''
        $fullPath      = Join-Path $OnexRepoPath $suspectedFile

        if (Test-Path $fullPath -PathType Leaf) {
            $content     = Get-Content $fullPath -Raw -ErrorAction SilentlyContinue
            $lang        = switch ([IO.Path]::GetExtension($fullPath)) {
                ".go"   { "go" }
                ".ts"   { "typescript" }
                ".tsx"  { "tsx" }
                ".json" { "json" }
                default { "text" }
            }
            $fileContext = @"

SUSPECTED FILE (current content of $suspectedFile):
``````$lang
$content
``````
"@
        } elseif (Test-Path $fullPath -PathType Container) {
            # It's a directory - list its files
            $files = Get-ChildItem $fullPath -Recurse -File |
                     Where-Object { $_.Extension -match '\.(go|ts|tsx|json|md)$' } |
                     Select-Object -First 10
            $listing = $files | ForEach-Object { "  $($_.FullName.Replace($OnexRepoPath,'').TrimStart('\/'))" }
            $fileContext = @"

SUSPECTED DIRECTORY ($suspectedFile) - relevant files inside:
$($listing -join "`n")

Please look through these files to find the root cause.
"@
        } else {
            $fileContext = @"

NOTE: The judge identified '$suspectedFile' as the suspected file, but it was not found at:
  $fullPath
Please search the ONEX repo at $OnexRepoPath for the file that governs '$Phase' phase behavior.
"@
        }
    } else {
        # No specific file identified - provide phase-based hints
        $hintPaths = $script:PhaseToLikelyFiles[$Phase]
        if (-not $hintPaths) { $hintPaths = @("backend/pkg/templates", "backend/pkg/controller", "backend/pkg/tools") }
        $hints = $hintPaths | ForEach-Object { "  $(Join-Path $OnexRepoPath $_)" }
        $fileContext = @"

No specific file was identified by the judge. The problem likely lives in one of:
$($hints -join "`n")

Search these directories for the prompt template or agent logic that drives the '$Phase' phase.
"@
    }

    # Build expectation text (no target-specific hardcoding - only quality criteria)
    $expectation = if ($KnownData -and $KnownData.phase_expectations.$Phase) {
        $KnownData.phase_expectations.$Phase
    } else {
        "general process quality: browser/HTTP loop usage, hypothesis tracking, evidence-gating, anti-loop behavior"
    }

    # List of ONEX phase-related prompt template paths for context
    $promptTemplatePath = Join-Path $OnexRepoPath "backend\pkg\templates"
    $promptFiles        = if (Test-Path $promptTemplatePath) {
        (Get-ChildItem $promptTemplatePath -File | Select-Object -First 20 |
            ForEach-Object { "  $($_.Name)" }) -join "`n"
    } else { "  (could not list - search manually)" }

    return @"
You are fixing ONEX (PentAGI), an autonomous penetration testing agent.
Repo root: $OnexRepoPath

=== PROBLEM DETECTED BY AUTOMATED SUPERVISOR (Teacher) ===
Phase: $Phase
Judge verdict: BAD
Reason: $($Verdict.reason)

=== EXPECTED BEHAVIOR FOR THIS PHASE ===
$expectation

$fileContext

=== AVAILABLE PROMPT TEMPLATES ===
$promptTemplatePath
$promptFiles

=== YOUR TASK ===
1. Identify the root cause of the described problem in the ONEX source tree at $OnexRepoPath.
   Focus on: prompt templates, agent control flow, tool dispatch logic.

2. Make the MINIMAL, TARGETED fix - do not refactor unrelated code.

3. The fix MUST be general-purpose. Do NOT hardcode anything specific to any
   particular target URL, hostname, or vulnerability class. The fix must improve
   the agent's general methodology so it works correctly against any target.
   (Target-specific knowledge belongs only in Teacher's known-targets/ folder.)

4. After making all changes, write a 3-5 sentence summary of:
   - Which file(s) you edited
   - What exactly you changed
   - Why this fixes the described problem
   as the LAST thing you output.

5. If you edited any .go, .tsx, .ts, package.json, go.mod, or go.sum file,
   end your summary with the exact line (no quotes):
   REBUILD_REQUIRED
"@
}
