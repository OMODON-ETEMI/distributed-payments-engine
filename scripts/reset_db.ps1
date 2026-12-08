<#
.SYNOPSIS
    Drops and recreates the Postgres database, flushes Redis idempotency cache,
    re-runs all migrations, and restarts payment_service_engine cleanly.
.PARAMETER KeepAppStopped
    Do not restart payment_service_engine after resetting the database.
#>
param(
    [switch]$KeepAppStopped
)

$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
Set-Location $RepoRoot

# Load .env values if present
$DbUser = "payment_user"
$DbName = "distributed_payments"
$ApiUrl = "http://localhost:8000"

$EnvFile = Join-Path $RepoRoot ".env"
if (Test-Path $EnvFile) {
    Get-Content $EnvFile | ForEach-Object {
        if ($_ -match '^\s*([^#][^=]+)=(.*)$') {
            $k = $matches[1].Trim()
            $v = $matches[2].Trim()
            if ($k -eq "DB_USER" -and $v) { $DbUser = $v }
            if ($k -eq "DB_NAME" -and $v) { $DbName = $v }
            if ($k -eq "API_BASE_URL" -and $v) { $ApiUrl = $v.TrimEnd("/") }
        }
    }
}

Write-Host "=== Resetting Database ($DbName) & Redis ===" -ForegroundColor Cyan

Write-Host "[1/5] Stopping payment_service_engine..." -ForegroundColor Yellow
docker-compose stop payment_service_engine | Out-Null

Write-Host "[2/5] Ensuring postgres & redis are running..." -ForegroundColor Yellow
docker-compose up -d postgres redis | Out-Null
$pgReady = $false
for ($i = 0; $i -lt 20; $i++) {
    $health = docker inspect -f "{{.State.Health.Status}}" distributed-payments-engine-postgres-1 2>$null
    if ($health -eq "healthy") { $pgReady = $true; break }
    Start-Sleep -Seconds 1
}
if (-not $pgReady) {
    throw "Postgres container did not become healthy in time."
}

Write-Host "[3/5] Dropping and recreating database '$DbName'..." -ForegroundColor Yellow
docker exec distributed-payments-engine-postgres-1 psql -U $DbUser -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS $DbName WITH (FORCE);"
if ($LASTEXITCODE -ne 0) { throw "Failed to drop database $DbName" }

docker exec distributed-payments-engine-postgres-1 psql -U $DbUser -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE $DbName OWNER $DbUser;"
if ($LASTEXITCODE -ne 0) { throw "Failed to create database $DbName" }

Write-Host "[4/5] Flushing Redis idempotency cache & running migrations..." -ForegroundColor Yellow
docker exec distributed-payments-engine-redis-1 redis-cli FLUSHALL | Out-Null
docker-compose up -d migrate
if ($LASTEXITCODE -ne 0) { throw "Failed to run migrations" }

# Wait for migrate container to exit 0
for ($i = 0; $i -lt 20; $i++) {
    $state = docker inspect -f "{{.State.Status}}:{{.State.ExitCode}}" distributed-payments-engine-migrate-1 2>$null
    if ($state -eq "exited:0") { break }
    if ($state -match "^exited:" -and $state -ne "exited:0") {
        throw "Migration container failed ($state)"
    }
    Start-Sleep -Seconds 1
}

if (-not $KeepAppStopped) {
    Write-Host "[5/5] Starting payment_service_engine and waiting for /v1/healthz..." -ForegroundColor Yellow
    docker-compose up -d payment_service_engine | Out-Null
    $up = $false
    for ($i = 0; $i -lt 30; $i++) {
        try {
            $r = Invoke-WebRequest -Uri "$ApiUrl/v1/healthz" -UseBasicParsing -TimeoutSec 2
            if ($r.StatusCode -eq 200) { $up = $true; break }
        } catch {}
        Start-Sleep -Seconds 1
    }
    if (-not $up) {
        throw "payment_service_engine did not become healthy at $ApiUrl/v1/healthz"
    }
}

Write-Host "`n=== Database reset complete. Clean state ready! ===" -ForegroundColor Green
