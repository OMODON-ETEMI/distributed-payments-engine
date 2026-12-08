# Distributed Payments Engine — Published Benchmark Results

> **Provenance warning:** This snapshot is retained as a historical artifact, not a publishable or reproducible benchmark. The source revision, exact runner command, and Docker CPU/memory allocation were not captured. Its latency, throughput, and drain figures must not be used for capacity claims or PR comparisons.

- **Generated (UTC)**: 2026-12-08T12:25:55Z
- **Go performance-suite runs**: 1 (individual artifacts retained under `tests/performance/results/runs` when repeated)
- **Environment**: Windows (11th Gen Intel(R) Core(TM) i7-11800H @ 2.30GHz, 15.7 GB RAM), Go 1.26.2 (windows/amd64), Docker Compose (PostgreSQL 16, Redis 7, Kafka KRaft 7.9.0)
- **Target API**: `http://localhost:8000`
- **Source revision**: Not captured by the run
- **Exact runner command**: Not captured by the run
- **Docker CPU/memory allocation**: Not captured by the run

---

## Executive Summary

- The simulated user journey completed **20/20 users**; idempotency retries and active withdrawal holds were each verified **20/20**, and the ledger variance was **0 NGN**.
- The Go K-16 run completed **1,645/1,645 requests** with **0 unexpected errors** and **0 NGN ledger variance**. Its P50 was **114.54 ms**, above the report-only 100 ms comparison objective; P95 and P99 were within their objectives.
- The 24-worker sustained profile recorded **136.77 req/s**, with P95 **575.06 ms**, above the report-only 500 ms objective.
- The 32-worker P2P transfer baseline was a clear latency outlier: **56.66 req/s**, P50 **504.57 ms**, and P95 **1,084.10 ms**.
- The 80-worker spike profile completed without unexpected errors or ledger variance, but settlement drain took **128.87 seconds**.

These are measurements from a single local run, not production capacity claims. The report does not include PostgreSQL lock-wait samples, so it does not prove the cause of the transfer latency. The source revision, exact runner command, and Docker resource limits were not recorded; use the results as an environment-qualified baseline, not a fully reproducible benchmark specification.

---

# Simulated User Journeys Report

- **Simulated Concurrent Users**: 20
- **Users Completed Cleanly**: 20 / 20
- **Total Duration**: 0.96s
- **Idempotency Duplicate Retries Verified**: 20 / 20
- **Active Withdrawal Holds Verified**: 20 / 20
- **Overdraw Boundary Guard Verified**: 1 / 1
- **HTTP Step Latency**: P50 = 37.02 ms, P95 = 206.68 ms, P99 = 262.65 ms
- **Async Kafka Deposit Settlement**: P50 = 372.72 ms, P99 = 478.85 ms
- **Double-Entry Ledger Conservation**: Expected = 4698000 NGN, Actual = 4698000 NGN, Variance = 0 NGN


---

# K-16 Mixed Workload

- **Timestamp**: 2026-12-08T12:23:24Z
- **Target**: http://localhost:8000
- **Concurrency**: 16
- **Requests**: 1645 (1645 successful, 0 unexpected errors, 0 expected business rejections, 45 idempotency retries)
- **Duration**: 13.63s
- **Throughput**: 120.72 req/s
- **Error Rate**: 0.000%
- **Ledger Variance**: 0 NGN
- **Settlement Drain Time**: 2.25 seconds

| Metric | Value | Provisional objective | Observation |
|---|---:|---|---|
| P50 Latency | 114.54 ms | <= 100 ms | ABOVE |
| P95 Latency | 316.67 ms | <= 500 ms | WITHIN |
| P99 Latency | 421.98 ms | <= 1000 ms | WITHIN |
| Unexpected Error Rate | 0.000% | <= 0.1% | WITHIN |
| Throughput | 120.72 req/s | Informational | — |


---

# Operation Baseline Benchmark Results

Per-operation latency, throughput, and error rates are observations only; no product capacity targets are configured.

| Operation | Concurrency | Reqs | Throughput | P50 | P95 | P99 | Unexpected Error Rate |
|---|---:|---:|---:|---:|---:|---:|---:|
| CreateUser | 50 | 1000 | 3816.18 req/s | 7.65 ms | 35.22 ms | 142.70 ms | 0.000% |
| CreateAccount | 50 | 1000 | 2623.53 req/s | 17.99 ms | 23.11 ms | 29.93 ms | 0.000% |
| Deposit_202_Ack | 64 | 1000 | 2793.54 req/s | 1.52 ms | 48.93 ms | 256.69 ms | 0.000% |
| Transfer_P2P | 32 | 1000 | 56.66 req/s | 504.57 ms | 1084.10 ms | 1563.99 ms | 0.000% |
| BalanceQuery | 50 | 1000 | 10695.22 req/s | 3.90 ms | 9.10 ms | 11.77 ms | 0.000% |
| WebhookIngest | 50 | 1000 | 17729.52 req/s | 2.31 ms | 4.85 ms | 6.43 ms | 0.000% |

## Sequential Go Transfer Microbenchmark

`BenchmarkTransfer` issued one request at a time and measured **14.81 ms/op** across 96 iterations, with **8,184 B/op** and **102 allocs/op**. This is a separate sequential microbenchmark, not directly comparable to the 32-worker operation baseline's latency percentiles.

---

# Sustained-20s-24VUs

- **Timestamp**: 2026-12-08T12:20:34Z
- **Target**: http://localhost:8000
- **Concurrency**: 24
- **Requests**: 2770 (2770 successful, 0 unexpected errors, 0 expected business rejections, 0 idempotency retries)
- **Duration**: 20.25s
- **Throughput**: 136.77 req/s
- **Error Rate**: 0.000%
- **Ledger Variance**: 0 NGN
- **Settlement Drain Time**: 0.32 seconds

| Metric | Value | Provisional objective | Observation |
|---|---:|---|---|
| P50 Latency | 37.97 ms | <= 100 ms | WITHIN |
| P95 Latency | 575.06 ms | <= 500 ms | ABOVE |
| P99 Latency | 813.37 ms | <= 1000 ms | WITHIN |
| Unexpected Error Rate | 0.000% | <= 0.1% | WITHIN |
| Throughput | 136.77 req/s | Informational | — |


---

# Spike-10-80-10

- **Timestamp**: 2026-12-08T12:20:57Z
- **Target**: http://localhost:8000
- **Concurrency**: 80
- **Requests**: 13564 (13564 successful, 0 unexpected errors, 0 expected business rejections, 0 idempotency retries)
- **Duration**: 19.78s
- **Throughput**: 685.81 req/s
- **Error Rate**: 0.000%
- **Ledger Variance**: 0 NGN
- **Settlement Drain Time**: 128.87 seconds

| Metric | Value | Provisional objective | Observation |
|---|---:|---|---|
| P50 Latency | 35.81 ms | <= 100 ms | WITHIN |
| P95 Latency | 168.64 ms | <= 500 ms | WITHIN |
| P99 Latency | 607.62 ms | <= 1000 ms | WITHIN |
| Unexpected Error Rate | 0.000% | <= 0.1% | WITHIN |
| Throughput | 685.81 req/s | Informational | — |


---

# Distributed Payments Engine — k6 Benchmark Report (ALL)

- **Target URL**: `http://localhost:8000`
- **Profile**: `all`
- **Duration**: 95.69 s
- **Total HTTP Requests**: 23282 (243.31 req/s)
- **HTTP failure ratio**: 0.000% (k6 status-based metric; not an unexpected-server-error rate)
- **Operation checks passed**: 100.00%
- **Tracked transaction outcomes**: 11708 successful, 0 failed
- **Idempotency Retry Verifications**: 1355

## Observed Objectives (report-only)

No k6 thresholds are enforced. The provisional latency objective below is for the local mixed-workload profile only; per-operation numbers are informational.

| Metric / Operation | P50 | P95 | P99 | Objective / interpretation | Observation |
|---|---:|---:|---:|---|---|
| **K-16 Mixed Workload** | 196.20 ms | 608.41 ms | N/A | P50<=100ms, P95<=500ms, P99<=1000ms | N/A |
| **CreateUser** | 6.34 ms | 13.88 ms | N/A | Informational; no target configured | Report only |
| **CreateAccount** | 12.56 ms | 21.39 ms | N/A | Informational; no target configured | Report only |
| **Deposit (202 Ack)** | 1.15 ms | 2.70 ms | N/A | Acceptance latency; not settlement time | Report only |
| **Deposit (E2E Kafka Settle)** | 214.00 ms | 387.00 ms | N/A | Async end-to-end | INFO |
| **Transfer (P2P + Fee)** | 132.92 ms | 600.76 ms | N/A | Informational; no target configured | Report only |
| **Withdraw (Hold + Provider)** | 184.71 ms | 400.02 ms | N/A | Includes mock provider delay | Report only |
| **Balance Query** | 1.67 ms | 5.03 ms | N/A | Informational; no target configured | Report only |
| **Webhook Ingest** | 1.11 ms | 3.59 ms | N/A | Informational; no target configured | Report only |

