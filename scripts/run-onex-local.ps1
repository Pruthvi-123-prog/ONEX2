param(
    [switch]$NoFrontend
)

$ErrorActionPreference = "Stop"

function Get-FreeTcpPort {
    param([int]$PreferredPort)

    if ($PreferredPort -gt 0) {
        try {
            $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, $PreferredPort)
            $listener.Start()
            $port = $PreferredPort
            $listener.Stop()
            return $port
        } catch {
        }
    }

    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    $port = $listener.LocalEndpoint.Port
    $listener.Stop()
    return $port
}

function Wait-ForDocker {
    param([int]$TimeoutSeconds = 90)

    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        try {
            docker version *> $null
            if ($LASTEXITCODE -eq 0) {
                return
            }
        } catch {
        }

        Start-Sleep -Seconds 2
    }

    throw "Docker daemon did not become ready within $TimeoutSeconds seconds."
}

function Wait-ForTcpPort {
    param(
        [string]$Address,
        [int]$Port,
        [int]$TimeoutSeconds = 90
    )

    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        $client = $null
        try {
            $client = [System.Net.Sockets.TcpClient]::new()
            $async = $client.BeginConnect($Address, $Port, $null, $null)
            if ($async.AsyncWaitHandle.WaitOne(1500)) {
                $client.EndConnect($async)
                if ($client.Connected) {
                    return
                }
            }
        } catch {
        } finally {
            if ($client -ne $null) {
                $client.Dispose()
            }
        }

        Start-Sleep -Seconds 2
    }

    throw "TCP endpoint $Address`:$Port did not become ready within $TimeoutSeconds seconds."
}

function Wait-ForContainerHealth {
    param(
        [string]$ContainerName,
        [int]$TimeoutSeconds = 180
    )

    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    while ((Get-Date) -lt $deadline) {
        try {
            $status = docker inspect --format "{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}" $ContainerName 2>$null
            if ($LASTEXITCODE -eq 0) {
                $trimmed = "$status".Trim()
                if ($trimmed -eq "healthy" -or $trimmed -eq "running") {
                    return
                }
            }
        } catch {
        }

        Start-Sleep -Seconds 2
    }

    throw "Container '$ContainerName' did not become healthy within $TimeoutSeconds seconds."
}

function Ensure-Pnpm {
    try {
        pnpm --version | Out-Null
        return
    } catch {
    }

    corepack enable | Out-Null
    corepack prepare pnpm@10.32.1 --activate | Out-Null

    try {
        pnpm --version | Out-Null
        return
    } catch {
        throw "pnpm is not available even after Corepack activation."
    }
}

$repoRoot = Split-Path -Parent $PSScriptRoot
$backendDir = Join-Path $repoRoot "backend"
$frontendDir = Join-Path $repoRoot "frontend"

$pgPort = Get-FreeTcpPort 55432
$playwrightPort = Get-FreeTcpPort 13001
$backendPort = Get-FreeTcpPort 18080
$profilerPort = Get-FreeTcpPort 17777
$frontendPort = Get-FreeTcpPort 18000

Write-Host "Starting Docker Desktop if needed..." -ForegroundColor Cyan
try {
    docker version *> $null
    if ($LASTEXITCODE -ne 0) {
        throw "Docker daemon not ready"
    }
} catch {
    Start-Process "C:\Program Files\Docker\Docker\Docker Desktop.exe" | Out-Null
}
Wait-ForDocker
Ensure-Pnpm

Write-Host "Starting ONEX runtime, pgvector, and Playwright server..." -ForegroundColor Cyan
Push-Location $repoRoot
$env:PGVECTOR_LISTEN_PORT = "$pgPort"
$env:PLAYWRIGHT_SERVER_PORT = "$playwrightPort"
$env:DOCKER_DEFAULT_IMAGE_FOR_PENTEST = "onex-runtime:latest"
docker compose up -d onex-runtime pgvector playwright-server | Out-Host
Pop-Location
Write-Host "Waiting for ONEX runtime container health..." -ForegroundColor Cyan
Wait-ForContainerHealth -ContainerName "onex-runtime"
Write-Host "Waiting for pgvector to accept connections on 127.0.0.1:$pgPort ..." -ForegroundColor Cyan
Wait-ForTcpPort -Address "127.0.0.1" -Port $pgPort
Write-Host "Waiting for Playwright server to accept connections on 127.0.0.1:$playwrightPort ..." -ForegroundColor Cyan
Wait-ForTcpPort -Address "127.0.0.1" -Port $playwrightPort

$backendCommand = @"
`$Host.UI.RawUI.WindowTitle = 'ONEX Backend'
Set-Location '$backendDir'
`$env:DEBUG = 'false'
`$env:SERVER_HOST = '127.0.0.1'
`$env:SERVER_PORT = '$backendPort'
`$env:PROFILING_ADDR = '127.0.0.1:$profilerPort'
`$env:DATABASE_URL = 'postgres://postgres:postgres@127.0.0.1:$pgPort/pentagidb?sslmode=disable'
`$env:PLAYWRIGHT_SERVER_URL = 'http://127.0.0.1:$playwrightPort'
`$env:DOCKER_DEFAULT_IMAGE_FOR_PENTEST = 'onex-runtime:latest'
`$env:NUCLEI_TEMPLATES = '/root/nuclei-templates'
`$env:ONEX_DISABLE_RUNTIME_INSTALLS = 'true'
`$env:ONEX_RUNTIME_STATUS_CONTAINER = 'onex-runtime'
Write-Host 'Backend URL: http://127.0.0.1:$backendPort' -ForegroundColor Green
Write-Host 'Profiler URL: http://127.0.0.1:$profilerPort/profiler/' -ForegroundColor Green
go run .\cmd\pentagi\main.go
Read-Host 'Backend exited. Press Enter to close'
"@

Write-Host "Launching backend on http://127.0.0.1:$backendPort ..." -ForegroundColor Cyan
Start-Process powershell.exe -ArgumentList "-NoExit", "-Command", $backendCommand

if (-not $NoFrontend) {
    $frontendCommand = @"
`$Host.UI.RawUI.WindowTitle = 'ONEX Frontend'
Set-Location '$frontendDir'
if (-not (Test-Path '.\node_modules')) {
    pnpm install
}
`$env:VITE_API_URL = '127.0.0.1:$backendPort'
`$env:VITE_USE_HTTPS = 'false'
`$env:VITE_PORT = '$frontendPort'
`$env:VITE_HOST = '127.0.0.1'
Write-Host 'Frontend URL: http://127.0.0.1:$frontendPort' -ForegroundColor Green
pnpm run dev
Read-Host 'Frontend exited. Press Enter to close'
"@

    Write-Host "Launching frontend on http://127.0.0.1:$frontendPort ..." -ForegroundColor Cyan
    Start-Process powershell.exe -ArgumentList "-NoExit", "-Command", $frontendCommand
}

Write-Host ""
Write-Host "Started ONEX Mythos components:" -ForegroundColor Green
Write-Host "  pgvector  : postgres://postgres:postgres@127.0.0.1:$pgPort/pentagidb?sslmode=disable"
Write-Host "  playwright: http://127.0.0.1:$playwrightPort"
Write-Host "  backend   : http://127.0.0.1:$backendPort"
Write-Host "  profiler  : http://127.0.0.1:$profilerPort/profiler/"
if (-not $NoFrontend) {
    Write-Host "  frontend  : http://127.0.0.1:$frontendPort"
}
Write-Host ""
Write-Host "To stop the database later:" -ForegroundColor Yellow
Write-Host "  cd '$repoRoot'"
Write-Host "  `\$env:PGVECTOR_LISTEN_PORT='$pgPort'; docker compose down"
