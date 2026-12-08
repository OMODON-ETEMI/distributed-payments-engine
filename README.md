# Distributed Payments Engine

> A Go payment-ledger project focused on transaction integrity, idempotent APIs, asynchronous settlement, and measurable performance under load.
>
> **Scope:** This is an engineering portfolio and local-development project. It is not an audited or production-certified payment processor; external-provider behavior is simulated.

[![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16+-316192?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![Redis](https://img.shields.io/badge/Redis-7+-DC382D?style=for-the-badge&logo=redis&logoColor=white)](https://redis.io/)
[![Kafka](https://img.shields.io/badge/Kafka-Streaming-231F20?style=for-the-badge&logo=apachekafka&logoColor=white)](https://kafka.apache.org/)

---

## Engineering Goals

Payment workflows need more than a successful HTTP response. The system must preserve ledger invariants, make retries safe, and distinguish request acceptance from asynchronous settlement.

This project demonstrates:

- Double-entry journal writes and balance projections for account activity
- Idempotency and retry handling across API and persistence layers
- PostgreSQL transactions and concurrent account updates
- Kafka-backed workers for asynchronous deposit and withdrawal workflows
- Unit, integration, end-to-end, and performance test layers

---

## Architecture and Trade-offs

### 1. **Double-Entry Accounting (Not Just "Create Transfer")**

**The Problem:** A naive transfer implementation might do:
```go
balance -= amount  // Update balance
transfer.Status = "success"  // Mark transfer done
// What if it crashes between these two lines?
```

Transfers record journal lines for the source, destination, and fee revenue where applicable. Balance projections support account queries; the journal provides the accounting record. The test reports verify ledger conservation for the exercised workloads.

---

### 2. **Kafka + Background Workers for Asynchronous Work**

**Flow:**
```
POST /v1/account/deposit → Publish to Kafka → Return 202 (Accepted)
Background Worker → Consume event → Run the simulated provider workflow → Update ledger
```

`202 Accepted` means the request was accepted for processing; it does not mean settlement has completed. The local Compose stack uses a single Kafka broker, so it is a development/test topology rather than a production durability configuration.

---

### 3. **LISTEN/NOTIFY Instead of Cronjobs**

**The Problem:**
```sql
Cronjob every 5 seconds: SELECT * FROM outbox_events WHERE processed=false
-- 10,000 events waiting? Query 10,000 times before finding them. Wasteful.
```

**The Solution:** PostgreSQL's real-time notifications:
```
Background worker: LISTEN outbox_events_channel
Database: INSERT into outbox → NOTIFY outbox_events_channel
Worker wakes up instantly (zero polling, zero waste)
```

Notifications wake workers when relevant database state changes, reducing the need for repeated polling. The durable event/outbox state remains the source of truth; notification delivery is not presented as a production-scale guarantee.

---

### 4. **Concurrent Writes: PostgreSQL Transactions and Row Locks**

Transfer writes run in a database transaction and acquire account and balance-projection row locks in a deterministic order. This protects concurrent balance changes and avoids inconsistent reads. It also creates a throughput trade-off: transfers that touch the same row can queue behind one another. The performance results below make that trade-off visible rather than claiming contention-free transfers.

---

### 5. **Hybrid Idempotency (Redis + Postgres)**

**The Problem:** User retries a request due to network timeout. Does it get charged twice?

**The Solution:**
- **Redis** supports fast idempotency checks and cached responses.
- **PostgreSQL** stores durable idempotency state and enforces database-level uniqueness.

**Why it matters:** Retries can be handled without blindly repeating a financial operation. The API still reports errors when idempotency state cannot be checked or persisted.

---

### 6. **Circuit Breaker (Smart Failure Handling)**

**The Problem:** A provider timeout or error can cause repeated calls and extend request latency.

**The Solution:** The local mock-provider circuit breaker is configured to open after 3 consecutive failures, with a 10-second open timeout and one half-open request.

**Why it matters:** The breaker limits calls during an unhealthy-provider window. Its behavior is exercised against the local mock provider; it is not evidence of integration with a live payment gateway.

---

## ✨ Key Features

* **Comprehensive Transfers:** P2P, Deposits (inbound), and Withdrawals (outbound)
* **Funds Reservation (Holds):** Two-stage withdrawals—place a hold, call the provider, then consume or release based on outcome
* **Internal Webhooks:** Secure webhook processing with signature verification and idempotency
* **Background Workers:** Workers for outbox events and webhook processing
* **Real-time Event Streaming:** PostgreSQL `LISTEN/NOTIFY` → Kafka → Consumers
* **Swagger/OpenAPI Docs:** Full API documentation at `/swagger/`

---

## 🛠️ Tech Stack

| Component | Choice | Why |
|-----------|--------|-----|
| **Language** | Go (Golang) | Fast compile, simple syntax, goroutines make concurrency easy |
| **Router** | Chi | Lightweight, fast, minimal overhead |
| **Database** | PostgreSQL 16+ | Transactions, constraints, `LISTEN/NOTIFY`, and JSON support |
| **Query Generation** | sqlc | Generates typed Go methods from SQL queries |
| **Cache** | Redis 7+ | Idempotency coordination and cached responses |
| **Messaging** | Apache Kafka | Asynchronous event processing |
| **API Docs** | Swagger/OpenAPI | Self-documenting, interactive testing |
| **External Providers** | Paystack (mock) | Real payment gateway patterns |

---

## Project Structure

```
cmd/
├── main.go                      # API entry point and dependency wiring
├── database/
│   ├── gen/                     # sqlc-generated queries and models
│   ├── migrations/              # Database migrations
│   └── queries/                 # SQL query definitions
└── routes/                      # HTTP handlers, middleware, and providers

internal/
├── services/                    # Payment and account workflows
├── messaging/                   # Kafka producers and consumers
├── worker/                      # Background workers
├── outbox/                      # Outbox/event notification handling
└── utilities/                   # Shared types and helpers

tests/
├── unit/                        # Isolated behavior tests
├── integration/                 # Database and service integration tests
├── e2e/                         # End-to-end API workflows
└── performance/                 # Load profiles, benchmarks, and reports
```

---

## 🚀 Getting Started

### Prerequisites
- Go 1.25+
- PostgreSQL 16+
- Redis 7+
- Apache Kafka 7.9.0+ (with KRaft mode)
- Docker & Docker Compose (recommended for full stack)

### Run the local stack with Docker Compose

```bash
# Clone the repository
git clone https://github.com/OMODON-ETEMI/distributed-payments-engine
cd distributed-payments-engine

# Create local configuration
cp .env.example .env

# Start the API and dependencies; the migration service runs as part of Compose
docker compose up -d --build
docker compose ps
curl -i http://localhost:8000/v1/healthz
```

Inside the Compose network, the API connects to PostgreSQL at `postgres:5432`, Redis at `redis:6379`, and Kafka at `broker:29092`. The example environment is configured for containers; if you run the Go process directly on the host, use host-reachable service addresses instead.

To inspect the API documentation, open `http://localhost:8000/swagger/index.html`. To follow application logs:
```bash
docker compose logs -f payment_service_engine
```

---

## Validation Strategy

Correctness and performance answer different questions. Unit, integration, and end-to-end tests validate behavior and financial invariants; performance tests measure latency, throughput, and settlement under a defined local workload. A passing test process does not imply every report-only performance objective was met.

**Latest local verification:** The functional and simulated user-flow tests passed. The performance run also completed its correctness checks with zero unexpected errors and zero ledger variance, while the report flagged the K-16 P50 and sustained P95 latency objectives as above target. Those are performance gaps, not failures of the tested payment behavior.

```bash
# Unit tests
go test ./tests/unit/...

# Integration tests (requires the configured PostgreSQL and Redis test services)
go test ./tests/integration/...

# End-to-end tests (requires the API and supporting services to be running)
go test -count=1 -timeout 120s ./tests/e2e/...

# Performance suite (requires a running API; resource guidance below)
go test -count=1 -timeout 600s ./tests/performance/...
```

See [`tests/performance/README.md`](tests/performance/README.md) for workload profiles, tuning variables, and repeatable run instructions.

---

## Design Decisions and Operational Boundaries

### Asynchronous acceptance is not settlement

The deposit endpoint accepts work and returns `202 Accepted`; a background worker continues the provider and ledger workflow. Tests therefore report acceptance latency separately from settlement latency. The local Compose stack uses a single Kafka broker with replication factor 1, which is useful for development but is not a highly available production topology.

### PostgreSQL protects financial writes

Transfers use database transactions and ordered row-level locks for accounts and balance projections. This provides a clear consistency boundary, but shared rows can serialize concurrent transactions. The transfer baseline below is a concrete example of that throughput trade-off.

### Compose is a reproducible development environment

The Compose stack wires the API, PostgreSQL, Redis, Kafka, and Control Center together. It is not a production deployment blueprint: the local provider is simulated, the broker is single-node, and the published benchmark does not include a Docker resource-limit profile.

---

## Engineering Evidence

| Area | Implementation | Evidence |
|---|---|---|
| Ledger integrity | Transfer workflow writes journal entries and updates balance projections in a PostgreSQL transaction ([`transfer.go`](internal/services/transfer.go)); account and projection locks are acquired in deterministic order ([`locking.sql`](cmd/database/queries/locking.sql)). | The recorded workloads reported zero ledger variance. |
| Retry safety | Redis/PostgreSQL idempotency checks are shared across transfer, deposit, and withdrawal services ([`utility.go`](internal/utilities/utility.go)). | The journey report verified 20/20 duplicate retries; Go K-16 recorded 45 idempotency retries. |
| Asynchronous settlement | Deposit and withdrawal processing is split across service, Kafka, and worker components ([`deposits.go`](internal/services/deposits.go), [`background_workers.go`](internal/worker/background_workers.go)). | Acceptance latency is reported separately from Kafka settlement and settlement-drain time. |
| Concurrency trade-offs | Transfers use explicit database row locks rather than claiming contention-free writes ([`transfer.go`](internal/services/transfer.go), [`locking.sql`](cmd/database/queries/locking.sql)). | The 32-worker transfer baseline records P50/P95 latency and throughput in the [benchmark report](tests/performance/results/BENCHMARK_REPORT.md). |
| Validation | End-to-end scenarios and load profiles live in [`e2e_test.go`](tests/e2e/e2e_test.go), [`performance_test.go`](tests/performance/performance_test.go), and [`benchmarks_test.go`](tests/performance/benchmarks_test.go). | Correctness assertions and report-only latency objectives are intentionally reported separately. |

---

## Performance Baseline

These are **project-local comparison objectives**, not universal SLAs or production capacity claims. They are report-only: a `go test` run can pass its correctness assertions while one or more latency objectives are exceeded.

| Metric | Local comparison objective |
|---|---:|
| P50 latency | ≤ 100 ms |
| P95 latency | ≤ 500 ms |
| P99 latency | ≤ 1,000 ms |
| Unexpected error rate | ≤ 0.1% |
| Ledger variance | 0 (correctness requirement) |

### Recorded workload results

Snapshot generated 2026-12-08 on one local run. `ABOVE` means the measured value exceeded the local comparison objective; it does not mean the payment functionality assertion failed. The exact source revision and runner command were not captured; Docker CPU and memory limits were also not recorded. See the report for the provenance limitations.

| Profile | Load | Throughput | P50 | P95 | P99 | Correctness / notes |
|---|---|---:|---:|---:|---:|---|
| Go K-16 mixed | 16 workers, 1,645 requests | 120.72 req/s | 114.54 ms (above) | 316.67 ms | 421.98 ms | 0 unexpected errors; 0 ledger variance; 2.25 s settlement drain |
| Sustained | 24 workers, 20.25 s | 136.77 req/s | 37.97 ms | 575.06 ms (above) | 813.37 ms | 0 unexpected errors; 0 ledger variance; 0.32 s drain |
| Spike | 10 → 80 → 10 workers, 19.78 s | 685.81 req/s | 35.81 ms | 168.64 ms | 607.62 ms | 0 unexpected errors; 0 ledger variance; 128.87 s settlement drain |
| k6 mixed workload | 23,282 total requests | 243.31 req/s | 196.20 ms (above) | 608.41 ms (above) | Not reported | 0% HTTP failure ratio; all operation checks passed |

The k6 HTTP failure ratio is status-based; it is not the same metric as the Go report's unexpected error rate.

### Per-operation baseline

The operation baseline used 1,000 requests per operation. These are observations, not acceptance thresholds.

| Operation | Concurrency | Throughput | P50 | P95 | P99 |
|---|---:|---:|---:|---:|---:|
| Create user | 50 | 3,816 req/s | 7.65 ms | 35.22 ms | 142.70 ms |
| Create account | 50 | 2,624 req/s | 17.99 ms | 23.11 ms | 29.93 ms |
| Deposit acknowledgement | 64 | 2,794 req/s | 1.52 ms | 48.93 ms | 256.69 ms |
| P2P transfer | 32 | 56.66 req/s | 504.57 ms | 1,084.10 ms | 1,563.99 ms |
| Balance query | 50 | 10,695 req/s | 3.90 ms | 9.10 ms | 11.77 ms |
| Webhook ingest | 50 | 17,730 req/s | 2.31 ms | 4.85 ms | 6.43 ms |

The separate sequential Go transfer microbenchmark measured **14.81 ms/op** (96 iterations, 8,184 B/op, 102 allocs/op). It sends one request at a time and is not directly comparable to the concurrent latency percentiles above.

Transfers are the clear performance outlier in this snapshot. At 32 workers, transfer P50 was 504.57 ms and P95 was 1,084.10 ms, while balance and webhook requests remained much faster. That is a performance investigation signal, not evidence that the transfer flow is functionally incorrect.

### Correctness evidence is separate

The recorded simulated journey report completed 20/20 users, verified 20/20 idempotency retries and active holds, passed the overdraw boundary check, and reported zero ledger variance. The Go K-16 run recorded 1,645 successful requests and zero unexpected errors. These results validate the tested scenarios; they are not a formal audit or a guarantee for every deployment.

### Hardware and resource guidance

The published run used Windows on an Intel Core i7-11800H (8 physical cores / 16 threads, 2.30 GHz), 15.7 GB RAM, Go 1.26.2, PostgreSQL 16, Redis 7, and Kafka 7.9.0 in Docker Compose.

For a comparable run, use a host in at least that class: **8 CPU cores and 16 GB of RAM**. As a practical starting allocation, give Docker about **6 vCPUs and 8 GB RAM** for the full local stack, keep several GB available to the host, and avoid running the benchmark while CPU- or memory-heavy workloads are active. These Docker values are recommendations, not a measured minimum: the published run did not record Docker Desktop’s CPU or memory limits. Check `docker stats` and host utilization before interpreting a latency regression. Under-provisioning or power throttling can cause timeouts and queueing without indicating a functional defect.

See the [full benchmark report](tests/performance/results/BENCHMARK_REPORT.md) and [performance test guide](tests/performance/README.md) for run details and methodology.

---

## 🎓 What I Learned Building This

**Go:**
- Goroutines for concurrent processing
- Context for graceful shutdown
- Error handling patterns

**Distributed Systems:**
- Transactional Outbox Pattern
- Event sourcing principles
- Circuit breaker pattern
- Idempotency strategies

**PostgreSQL:**
- Transaction boundaries and row-level locking
- LISTEN/NOTIFY as a worker wake-up mechanism
- SQLC-generated typed query methods

**Kafka:**
- Topic initialization and consumer group management
- At-least-once delivery semantics
- Partition leadership and rebalancing

**Fintech:**
- Why double-entry ledgers are non-negotiable
- How real payment systems are built
- Risk mitigation strategies

**Docker:**
- Multi-container networking (this was surprisingly hard)
- Image optimization (multi-stage builds)
- Service-to-service communication

**Testing:**
- E2E test patterns for async systems
- Using `assertBalance()` to wait for async consumers
- Idempotency verification in tests

---

## 🔗 Let's Connect

I'm a **Backend Engineer** focused on reliable Go services, transaction integrity, distributed workflows, and evidence-driven performance work.

**I am currently open to new opportunities.** If you are looking for an engineer who treats every line of code as a liability and every transaction as sacred, let's talk.

**Oritsetemi Omodon**
- 📧 [etemiomodon@gmail.com](mailto:etemiomodon@gmail.com)
- 💼 [LinkedIn](https://linkedin.com/in/oritsetemi-omodon)
- 🐙 [GitHub](https://github.com/OMODON-ETEMI)

---

<div align="center">

**"Code is cheap, but financial integrity is priceless."**

Built with ❤️ and a lot of Go.

</div>
