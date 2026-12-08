#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

RESULTS_DIR="$REPO_ROOT/tests/performance/results"
mkdir -p "$RESULTS_DIR"

export API_BASE_URL="${API_BASE_URL:-http://localhost:8000}"
K6_PROFILE="${K6_PROFILE:-all}"

echo "=== Distributed Payments Engine — Serious Benchmark Suite ==="
echo "Target API: $API_BASE_URL | k6 Profile: $K6_PROFILE"

if [[ "${SKIP_DOCKER:-false}" != "true" ]]; then
  echo "[1/6] Starting Docker Compose infrastructure..."
  docker-compose up -d postgres redis broker
  echo "Waiting for Kafka broker..."
  for i in $(seq 1 30); do
    if [[ "$(docker inspect -f '{{.State.Health.Status}}' broker 2>/dev/null || true)" == "healthy" ]]; then
      break
    fi
    sleep 2
  done
  docker-compose up -d migrate
  docker-compose up -d --build payment_service_engine
fi

echo "[2/6] Waiting for API healthz..."
for i in $(seq 1 45); do
  if curl -fsS "$API_BASE_URL/v1/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 2
done
curl -fsS "$API_BASE_URL/v1/healthz" >/dev/null

echo "[3/6] Running E2E tests..."
go test -v -count=1 -timeout 120s ./tests/e2e/... | tee "$RESULTS_DIR/e2e.log"

echo "[4/6] Running Go Simulated User Journeys, K-16, Operation Baselines, Sustained & Spike Tests..."
go test -v -count=1 -timeout 300s ./tests/performance/... | tee "$RESULTS_DIR/go_perf.log"

echo "[5/6] Running Go Micro-Benchmarks..."
go test -run='^$' -bench=. -benchmem -benchtime=3s -timeout 180s ./tests/performance/... | tee "$RESULTS_DIR/go_bench.txt"

if command -v k6 >/dev/null 2>&1; then
  echo "[6/6] Running k6 Simulated User Load Suite (profile=$K6_PROFILE)..."
  K6_PROFILE="$K6_PROFILE" k6 run tests/performance/k6-scenario.js | tee "$RESULTS_DIR/k6_${K6_PROFILE}.log"
fi

REPORT_PATH="$RESULTS_DIR/BENCHMARK_REPORT.md"
{
  echo "# Distributed Payments Engine — Published Benchmark Results"
  echo ""
  echo "- **Generated (UTC)**: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "- **Go Version**: $(go version)"
  echo "- **Target API**: \`$API_BASE_URL\`"
  for part in simulated_users_report.md k16_go_report.md operation_baselines.md sustained_load_report.md spike_load_report.md "k6_report_${K6_PROFILE}.md"; do
    if [[ -f "$RESULTS_DIR/$part" ]]; then
      echo ""
      echo "---"
      echo ""
      cat "$RESULTS_DIR/$part"
    fi
  done
} > "$REPORT_PATH"

echo "Publishable report written to: $REPORT_PATH"
