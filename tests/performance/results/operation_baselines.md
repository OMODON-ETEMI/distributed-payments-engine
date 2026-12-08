# Operation Baseline Benchmark Results

> Historical artifact: provenance is incomplete. Commit SHA, exact runner command, host/container resources, and Docker limits were not captured; values below are not publishable benchmark baselines.

Per-operation latency, throughput, and error rates are observations only; no product capacity targets are configured.

| Operation | Concurrency | Reqs | Throughput | P50 | P95 | P99 | Unexpected Error Rate |
|---|---:|---:|---:|---:|---:|---:|---:|
| CreateUser | 50 | 1000 | 3816.18 req/s | 7.65 ms | 35.22 ms | 142.70 ms | 0.000% |
| CreateAccount | 50 | 1000 | 2623.53 req/s | 17.99 ms | 23.11 ms | 29.93 ms | 0.000% |
| Deposit_202_Ack | 64 | 1000 | 2793.54 req/s | 1.52 ms | 48.93 ms | 256.69 ms | 0.000% |
| Transfer_P2P | 32 | 1000 | 56.66 req/s | 504.57 ms | 1084.10 ms | 1563.99 ms | 0.000% |
| BalanceQuery | 50 | 1000 | 10695.22 req/s | 3.90 ms | 9.10 ms | 11.77 ms | 0.000% |
| WebhookIngest | 50 | 1000 | 17729.52 req/s | 2.31 ms | 4.85 ms | 6.43 ms | 0.000% |
