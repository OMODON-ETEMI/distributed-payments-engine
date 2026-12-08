# Simulated User Journeys Report

> Historical artifact: provenance is incomplete. Commit SHA, exact runner command, host/container resources, and Docker limits were not captured.

- **Simulated Concurrent Users**: 20
- **Users Completed Cleanly**: 20 / 20
- **Total Duration**: 0.96s
- **Idempotency Duplicate Retries Verified**: 20 / 20
- **Active Withdrawal Holds Verified**: 20 / 20
- **Overdraw Boundary Guard Verified**: 1 / 1
- **HTTP Step Latency**: P50 = 37.02 ms, P95 = 206.68 ms, P99 = 262.65 ms
- **Async Kafka Deposit Settlement**: P50 = 372.72 ms, P99 = 478.85 ms
- **Double-Entry Ledger Conservation**: Expected = 4698000 NGN, Actual = 4698000 NGN, Variance = 0 NGN
