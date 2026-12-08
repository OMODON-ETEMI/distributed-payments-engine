# Distributed Payments Engine — k6 Benchmark Report (ALL)

> Historical artifact: provenance is incomplete. Commit SHA, exact k6 command and load parameters, host/container resources, and Docker limits were not captured; values below are not publishable benchmark baselines.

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
