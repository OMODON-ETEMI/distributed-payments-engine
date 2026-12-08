<#
.SYNOPSIS
    Runs the full Distributed Payments Engine simulated user & benchmark suite
    and compiles a consolidated publishable report.
.PARAMETER SkipDocker
    Skip starting Docker Compose services (use if stack is already running).
.PARAMETER K6Profile
    k6 profile to run: k16, journey, spike, soak, all, smoke (default: all).
.PARAMETER RepeatCount
    Number of Go performance-suite runs to execute and retain (default: 1).
#>
param(
    [switch]$SkipDocker,
    [string]$K6Profile = "all",
    [ValidateRange(1, 20)]
    [int]$RepeatCount = 1
)

$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
Set-Location $RepoRoot

$ResultsDir = Join-Path $RepoRoot "tests\performance\results"
New-Item -ItemType Directory -Force -Path $ResultsDir | Out-Null

if (-not $env:API_BASE_URL) {
    $env:API_BASE_URL = "http://localhost:8000"
}
Write-Host "=== Distributed Payments Engine — Benchmark Suite ===" -ForegroundColor Cyan
Write-Host "Target API: $env:API_BASE_URL | k6 Profile: $K6Profile"

if (-not $SkipDocker) {
    Write-Host "`n[1/6] Starting infrastructure (Postgres, Redis, Kafka, Migrate)..." -ForegroundColor Yellow
    docker-compose up -d postgres redis broker
    Write-Host "Waiting for Kafka broker health..."
    $ready = $false
    for ($i = 0; $i -lt 30; $i++) {
        $health = docker inspect -f "{{.State.Health.Status}}" broker 2>$null
        if ($health -eq "healthy") { $ready = $true; break }
        Start-Sleep -Seconds 2
    }
    if (-not $ready) {
        throw "Kafka broker did not become healthy in time. Ensure Docker Desktop is running."
    }

    docker-compose up -d migrate
    docker-compose up -d --build payment_service_engine
}

Write-Host "`n[2/6] Waiting for API healthz ($env:API_BASE_URL/v1/healthz)..." -ForegroundColor Yellow
$apiUp = $false
for ($i = 0; $i -lt 45; $i++) {
    try {
        $resp = Invoke-WebRequest -Uri "$env:API_BASE_URL/v1/healthz" -UseBasicParsing -TimeoutSec 2
        if ($resp.StatusCode -eq 200) { $apiUp = $true; break }
    } catch {}
    Start-Sleep -Seconds 2
}
if (-not $apiUp) {
    throw "API server not reachable at $env:API_BASE_URL/v1/healthz"
}
Write-Host "API is healthy." -ForegroundColor Green

Write-Host "`n[3/6] Running E2E Functional Verification..." -ForegroundColor Yellow
$E2ELog = Join-Path $ResultsDir "e2e.log"
New-Item -ItemType Directory -Force -Path $ResultsDir | Out-Null
go test -v -count=1 -timeout 120s ./tests/e2e/... | Tee-Object -FilePath $E2ELog
if ($LASTEXITCODE -ne 0) { throw "E2E tests failed" }

Write-Host "`n[4/6] Running Go performance suite ($RepeatCount run(s))..." -ForegroundColor Yellow
$PerfRunDirs = @()
$RunTimestamp = (Get-Date).ToUniversalTime().ToString("yyyyMMddTHHmmssfffZ")
for ($run = 1; $run -le $RepeatCount; $run++) {
    if ($RepeatCount -eq 1) {
        $RunDir = $ResultsDir
        $RunLog = Join-Path $RunDir "go_perf.log"
    } else {
        $RunName = "go-perf-$RunTimestamp-run-{0:D2}" -f $run
        $RunDir = Join-Path (Join-Path $ResultsDir "runs") $RunName
        New-Item -ItemType Directory -Force -Path $RunDir | Out-Null
        $RunLog = Join-Path $RunDir "go_perf.log"
    }

    $env:PERF_RESULTS_DIR = $RunDir
    Write-Host "Performance run $run/$RepeatCount; artifacts: $RunDir" -ForegroundColor DarkCyan
    go test -v -count=1 -timeout 600s ./tests/performance/... | Tee-Object -FilePath $RunLog
    if ($LASTEXITCODE -ne 0) { throw "Go performance tests failed on run $run/$RepeatCount" }
    $PerfRunDirs += $RunDir
}

Write-Host "`n[5/6] Running Go Micro-Benchmarks (-bench=. -benchmem)..." -ForegroundColor Yellow
Remove-Item Env:\PERF_RESULTS_DIR -ErrorAction SilentlyContinue
go test '-run=^$' '-bench=.' -benchmem -benchtime=1s -cpu=2 -timeout 180s ./tests/performance/... | Tee-Object -FilePath (Join-Path $ResultsDir "go_bench.txt")
if ($LASTEXITCODE -ne 0) { throw "Go micro-benchmarks failed" }

if (Get-Command k6 -ErrorAction SilentlyContinue) {
    Write-Host "`n[6/6] Running k6 Simulated User Load Suite (profile=$K6Profile)..." -ForegroundColor Yellow
    $env:K6_PROFILE = $K6Profile
    $env:REPORT_DIR = $ResultsDir
    k6 run tests/performance/k6-scenario.js | Tee-Object -FilePath (Join-Path $ResultsDir "k6_$K6Profile.log")
} else {
    Write-Warning "k6 not found in PATH; skipping k6 load suite."
}

# Consolidate publishable report
$ReportPath = Join-Path $ResultsDir "BENCHMARK_REPORT.md"
$Timestamp = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$CpuName = (Get-CimInstance Win32_Processor | Select-Object -First 1 -ExpandProperty Name)
$RamGB = [math]::Round((Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory / 1GB, 1)
$CommitSha = (git rev-parse HEAD).Trim()
$ExactGoCommand = "go test -v -count=1 -timeout 600s ./tests/performance/... "
$PerfEnvironment = @(
    "PERF_CONCURRENCY=$((if ($env:PERF_CONCURRENCY) { $env:PERF_CONCURRENCY } else { '16' }))"
    "PERF_OPS_PER_WORKER=$((if ($env:PERF_OPS_PER_WORKER) { $env:PERF_OPS_PER_WORKER } else { '100' }))"
    "PERF_SUSTAINED_VUS=$((if ($env:PERF_SUSTAINED_VUS) { $env:PERF_SUSTAINED_VUS } else { '24' }))"
    "PERF_SUSTAINED_SECONDS=$((if ($env:PERF_SUSTAINED_SECONDS) { $env:PERF_SUSTAINED_SECONDS } else { '20' }))"
    "PERF_SPIKE_BASE_VUS=$((if ($env:PERF_SPIKE_BASE_VUS) { $env:PERF_SPIKE_BASE_VUS } else { '10' }))"
    "PERF_SPIKE_PEAK_VUS=$((if ($env:PERF_SPIKE_PEAK_VUS) { $env:PERF_SPIKE_PEAK_VUS } else { '80' }))"
    "PERF_SPIKE_BASE_SECONDS=$((if ($env:PERF_SPIKE_BASE_SECONDS) { $env:PERF_SPIKE_BASE_SECONDS } else { '5' }))"
    "PERF_SPIKE_BURST_SECONDS=$((if ($env:PERF_SPIKE_BURST_SECONDS) { $env:PERF_SPIKE_BURST_SECONDS } else { '8' }))"
    "PERF_SPIKE_RECOVERY_SECONDS=$((if ($env:PERF_SPIKE_RECOVERY_SECONDS) { $env:PERF_SPIKE_RECOVERY_SECONDS } else { '5' }))"
    "PERF_SPIKE_ACCOUNT_COUNT=$((if ($env:PERF_SPIKE_ACCOUNT_COUNT) { $env:PERF_SPIKE_ACCOUNT_COUNT } else { '16' }))"
    "PERF_SETTLEMENT_DRAIN_TIMEOUT_SECONDS=$((if ($env:PERF_SETTLEMENT_DRAIN_TIMEOUT_SECONDS) { $env:PERF_SETTLEMENT_DRAIN_TIMEOUT_SECONDS } else { '300' }))"
    "DB_CONNECTION_POOL_SIZE=$((if ($env:DB_CONNECTION_POOL_SIZE) { $env:DB_CONNECTION_POOL_SIZE } else { '50' }))"
) -join "`n"

$DockerInspect = docker inspect postgres redis broker payment_service_engine 2>$null |
    ConvertFrom-Json |
    ForEach-Object {
        "- **Container** ``$($_.Name.TrimStart('/'))``: NanoCPUs=$($_.HostConfig.NanoCpus); Memory=$($_.HostConfig.Memory) bytes"
    }
$DockerStats = docker stats --no-stream --format "{{.Name}},CPU={{.CPUPerc}},Mem={{.MemUsage}},Limit={{.MemPerc}}" 2>$null

$ManifestPath = Join-Path $ResultsDir "benchmark_provenance.txt"
@"
Generated (UTC): $Timestamp
Git commit SHA: $CommitSha
Go: $(go version)
Host: $CpuName, ${RamGB} GB RAM
Exact Go performance command: $ExactGoCommand
Load environment:
$PerfEnvironment
Target API: $env:API_BASE_URL
Docker Compose resource limits:
$($DockerInspect -join "`n")
Docker stats snapshot:
$($DockerStats -join "`n")
"@ | Set-Content -Path $ManifestPath

$Header = @"
# Distributed Payments Engine — Published Benchmark Results

- **Generated (UTC)**: $Timestamp
- **Git commit SHA**: ``$CommitSha``
- **Go performance command**: ``$ExactGoCommand``
- **Go performance environment**:
$($PerfEnvironment.Split("`n") | ForEach-Object { "`n  - ``$_``" })
- **Go performance-suite runs**: $RepeatCount (individual artifacts retained under ``tests/performance/results/runs`` when repeated)
- **Environment**: Windows ($CpuName, ${RamGB} GB RAM), Go $(go version), Docker Compose (PostgreSQL 16, Redis 7, Kafka KRaft 7.9.0)
- **Target API**: ``$env:API_BASE_URL``
- **Docker container limits**:
$($DockerInspect | ForEach-Object { "`n  $_" })
- **Docker stats snapshot**:
$($DockerStats | ForEach-Object { "`n  - ``$_``" })

---

"@
Set-Content -Path $ReportPath -Value $Header

$ReportSourceDir = $ResultsDir
if ($RepeatCount -gt 1) {
    $ReportSourceDir = $PerfRunDirs[-1]
}
foreach ($part in @("simulated_users_report.md", "k16_go_report.md", "operation_baselines.md", "sustained_load_report.md", "spike_load_report.md", "k6_report_$K6Profile.md")) {
    $sourceDir = $ReportSourceDir
    if ($part -like "k6_report_*") { $sourceDir = $ResultsDir }
    $full = Join-Path $sourceDir $part
    if (Test-Path $full) {
        Add-Content -Path $ReportPath -Value "`n---`n"
        Add-Content -Path $ReportPath -Value (Get-Content -Raw $full)
    }
}

Write-Host "`n=== Done! Publishable report written to: $ReportPath ===" -ForegroundColor Green
