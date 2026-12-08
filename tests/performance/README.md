# Performance Test Suite

These tests exercise the running API and its PostgreSQL/Kafka-backed workflows. They are useful for comparing builds in a controlled environment; they do not represent universal fintech SLAs or prove production capacity.

## Workloads and objectives

| Profile | Default workload | Purpose |
|---|---|---|
| K-16 mixed workload | 16 workers × 100 operations; 50% transfers, 30% deposits, 20% withdrawals | Fixed-size local baseline |
| Sustained | 24 workers for 20 seconds | Observe steady traffic and settlement drain |
| Spike | 10 → 80 → 10 workers for 5 → 8 → 5 seconds | Observe burst and recovery behavior |
| Operation baselines | 1,000 requests per operation | Record per-operation latency and throughput without hard-coded targets |

K-16 worker count and operations are configurable with `PERF_CONCURRENCY` and `PERF_OPS_PER_WORKER`. Sustained settings use `PERF_SUSTAINED_VUS` and `PERF_SUSTAINED_SECONDS`. Spike settings use `PERF_SPIKE_BASE_VUS`, `PERF_SPIKE_PEAK_VUS`, `PERF_SPIKE_BASE_SECONDS`, `PERF_SPIKE_BURST_SECONDS`, `PERF_SPIKE_RECOVERY_SECONDS`, and `PERF_SPIKE_ACCOUNT_COUNT`.

The Go aggregate report shows **provisional local objectives** of P50 ≤ 100 ms, P95 ≤ 500 ms, P99 ≤ 1,000 ms, and unexpected error rate ≤ 0.1%. These are report-only measurements and never fail the suite. Ledger conservation and idempotency checks remain correctness gates.

The settlement-drain check waits up to 300 seconds by default after load stops. Override with `PERF_SETTLEMENT_DRAIN_TIMEOUT_SECONDS` when deliberately testing a different settlement window.

Per-operation latency/throughput and the k6 run are observational by default. Choose capacity targets only after defining the intended product workload and measuring repeat runs on a documented environment. `-RepeatCount` on the PowerShell runner retains each Go performance run in a separate results directory.

### Acknowledgement versus settlement

A successful deposit `202 Accepted` measures request acceptance/publication; it does not mean the ledger has been credited. The Go test records the time to obtain a complete, settled balance snapshot after load stops. Reports keep acknowledgement latency and end-to-end settlement/drain time separate.

### Metrics collected

- Latency percentiles, request count, duration, and observed throughput
- Successful operations, unexpected failures, expected insufficient-funds rejections, and idempotency retries
- Deposit settlement drain time and exact balance conservation across test accounts

## How to Run

### Prerequisites
- Server running: `go run src/main.go` or `docker-compose up payment_service_engine`
- PostgreSQL, Redis, Kafka all healthy
- `API_BASE_URL` environment variable set (defaults to `http://localhost:8000`)

### Progressive Load Testing (Recommended)

Start small, work your way up:

```bash
# STEP 1: Test if server is alive
curl -i http://localhost:8000/v1/healthz

# STEP 2: Run E2E tests first (validates your system works)
go test -v -timeout 60s ./tests/e2e/...

# STEP 3: Run a smaller performance sample (K-8)
PERF_CONCURRENCY=8 PERF_OPS_PER_WORKER=40 go test -v -run TestPerformance_K16_HighConcurrency -timeout 120s ./tests/performance/...

# STEP 4: Run the Go performance suite
go test -v -count=1 -timeout 600s ./tests/performance/...

# STEP 5: Optionally repeat and retain separate Go performance artifacts (PowerShell)
.\scripts\run_benchmarks.ps1 -SkipDocker -RepeatCount 3

# Optionally run k6 (profiles: k16 | journey | spike | soak | all)
K6_PROFILE=all k6 run tests/performance/k6-scenario.js

# Or run the full automated pipeline once:
.\scripts\run_benchmarks.ps1
```

### Run K-16 Performance Test

```bash
# All performance tests
go test -v -count=1 -timeout 600s ./tests/performance/...

# K-16 specifically
go test -v -count=1 -run TestPerformance_K16_HighConcurrency -timeout 420s ./tests/performance/...

# With detailed output
go test -v -count=1 ./tests/performance/... 2>&1 | tee perf_results.log
```

### If Test Still Fails

**Check in this order:**

1. **Are all services running?**
   ```bash
   docker-compose ps
   # Should show: postgres, redis, broker, migration, payment_service_engine all running
   ```

2. **Can the server respond to its health endpoint?**
   ```bash
   curl -i http://localhost:8000/v1/healthz
   # Should return 200 OK
   ```

3. **Is Kafka processing messages?**
   ```bash
   docker logs broker | tail -20
   docker logs payment_service_engine | grep -i kafka | tail -20
   ```

4. **Is the database accepting connections?**
   ```bash
   docker exec test-db psql -U payment_user -d distributed_payments_test -c "SELECT count(*) FROM pg_stat_activity;" 
   ```

5. **Inspect the failure before changing capacity:**
   - Distinguish an API request failure from a ledger assertion or a settlement-drain timeout.
   - Review `go_perf.log` and the matching JSON/Markdown report in `tests/performance/results`.
   - Check PostgreSQL and Kafka health/lag during the run; do not raise worker counts or pool sizes without evidence.

---

The runner writes `BENCHMARK_REPORT.md`, Go logs, and per-test JSON/Markdown reports under `tests/performance/results`. With `-RepeatCount` greater than 1, each Go run is retained under `tests/performance/results/runs/`; the consolidated report includes the latest run's measurements.

## Troubleshooting

- **A deposit acknowledgement succeeds but balance is not updated:** `202 Accepted` means accepted for processing. Check the test's settlement-drain duration, balance snapshots, Kafka consumer health, and service logs before changing the timeout or workload.
- **Ledger variance is non-zero:** Treat this as a correctness failure, not a performance miss. Inspect test request outcomes and the related ledger/balance state; do not waive the assertion to make the run pass.
- **Unexpected request failures:** The Go report separates expected insufficient-funds rejections from unexpected failures. The k6 HTTP failure ratio is status-based and may include 4xx responses, so it must not be interpreted as the Go unexpected-error rate.
- **Long tail latency:** Compare repeated runs on the same host and inspect PostgreSQL/Kafka metrics and application logs during the run. The report alone does not identify a bottleneck.
- **Connection errors:** Confirm `/v1/healthz` and service/container health, then inspect API, database, Redis, and broker logs for the failing interval.

## Integration with CI/CD

There is currently no checked-in CI workflow. Before publishing a report in CI, add a pinned runner environment and capture the commit SHA, exact command and load variables, host CPU/RAM, Docker CPU/memory limits, and container versions.

For a report-only CI run, start the required services and execute:

```yaml
performance-test:
  script:
    - docker-compose up -d
    - sleep 10  # Wait for services
    - go test -v -count=1 -timeout 600s ./tests/performance/...
  only:
    - branches: [main]
```

Performance objectives are report-only; financial correctness assertions remain enforced.

## Next Steps

Use `k6 run tests/performance/k6-scenario.js` for the additional k6 profiles. k6 thresholds are intentionally not configured; inspect its report alongside the Go correctness checks.

## Profiling and Optimization

### CPU Profiling

```bash
go test -bench=BenchmarkTransfer -cpuprofile=cpu.prof ./tests/performance/...
go tool pprof -http=:8081 cpu.prof

# Look for:
# - Hot functions (>10% CPU)
# - Unnecessary allocations
# - Database query time
# - JSON marshaling overhead
```

### Memory Profiling

```bash
go test -bench=BenchmarkTransfer -memprofile=mem.prof ./tests/performance/...
go tool pprof -alloc_space -http=:8081 mem.prof

# Look for:
# - Large allocations
# - Memory leaks (alloc_live)
# - Unnecessary string/slice copies
```

### Database Query Analysis

```sql
-- Find slow queries
SELECT query, mean_exec_time, max_exec_time, calls 
FROM pg_stat_statements 
ORDER BY mean_exec_time DESC 
LIMIT 20;

-- Check table sizes
SELECT schemaname, tablename, pg_size_pretty(pg_total_relation_size(schemaname||'.'||tablename)) 
FROM pg_tables 
ORDER BY pg_total_relation_size(schemaname||'.'||tablename) DESC;
```

## Optimization Strategies

1. **Caching**: Implement Redis caching for frequently queried data
2. **Batching**: Batch database operations where possible
3. **Connection Pooling**: Tune PostgreSQL and application connection pool sizes
4. **Indexing**: Add database indexes on frequently queried columns
5. **Query Optimization**: Use EXPLAIN ANALYZE to optimize slow queries
6. **Async Processing**: Move non-critical operations to async workers

## Comparing runs

Compare runs made with the same code, workload settings, host, and service configuration. The runner's `-RepeatCount` option archives Go reports per run; k6 reports are separate and do not inherit that repeat count. Treat a single small sample as directional evidence, not a reliability claim.

## Reproducible benchmark template

Use the runner for a provenance-bearing run:

```powershell
git rev-parse HEAD
$env:PERF_CONCURRENCY="16"; $env:PERF_OPS_PER_WORKER="100"
$env:PERF_SUSTAINED_VUS="24"; $env:PERF_SUSTAINED_SECONDS="20"
$env:PERF_SPIKE_BASE_VUS="10"; $env:PERF_SPIKE_PEAK_VUS="80"
$env:PERF_SPIKE_BASE_SECONDS="5"; $env:PERF_SPIKE_BURST_SECONDS="8"; $env:PERF_SPIKE_RECOVERY_SECONDS="5"
$env:PERF_SPIKE_ACCOUNT_COUNT="16"
$env:PERF_SETTLEMENT_DRAIN_TIMEOUT_SECONDS="300"
$env:DB_CONNECTION_POOL_SIZE="50"
.\scripts\run_benchmarks.ps1 -SkipDocker -RepeatCount 3 -K6Profile all
```

Record the generated `benchmark_provenance.txt` alongside the reports. A publishable run must include:

- Git commit SHA and `git status --short` (the worktree must be clean)
- Exact environment-variable values and exact Go/k6 commands
- K-16 mixed, sustained, spike, and operation payload counts
- Host CPU model, logical/physical cores, RAM, and power plan
- Docker CPU/memory limits and a `docker stats --no-stream` snapshot
- PostgreSQL lock waits/pool saturation and Kafka consumer lag for the run

Before interpreting transfer tail latency or settlement drain, capture these measurements:

- `pg_stat_activity` rows waiting on account or balance-projection locks
- `pgxpool` acquire wait time and pool exhausted events
- Kafka broker lag and consumer group lag
- P2P account distribution and whether several workers target the same account
- Outbox `processing`, `failed`, and `pending` counts during load and recovery
