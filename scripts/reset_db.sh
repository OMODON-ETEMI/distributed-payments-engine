#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

if [[ -f ".env" ]]; then
  set -a
  source .env
  set +a
fi

DB_USER="${DB_USER:-payment_user}"
DB_NAME="${DB_NAME:-distributed_payments}"
API_BASE_URL="${API_BASE_URL:-http://localhost:8000}"

echo "=== Resetting Database ($DB_NAME) & Redis ==="

echo "[1/5] Stopping payment_service_engine..."
docker-compose stop payment_service_engine

echo "[2/5] Ensuring postgres & redis are running..."
docker-compose up -d postgres redis

echo "[3/5] Dropping and recreating database '$DB_NAME'..."
docker exec distributed-payments-engine-postgres-1 psql -U "$DB_USER" -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS $DB_NAME WITH (FORCE);"
docker exec distributed-payments-engine-postgres-1 psql -U "$DB_USER" -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE $DB_NAME OWNER $DB_USER;"

echo "[4/5] Flushing Redis & running migrations..."
docker exec distributed-payments-engine-redis-1 redis-cli FLUSHALL
docker-compose up -d migrate

echo "[5/5] Starting payment_service_engine..."
docker-compose up -d payment_service_engine
for i in $(seq 1 30); do
  if curl -fsS "$API_BASE_URL/v1/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

echo "=== Database reset complete. Clean state ready! ==="
