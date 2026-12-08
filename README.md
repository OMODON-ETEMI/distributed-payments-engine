# Distributed Payments Engine

> A non-production-certified Go payments and ledger engine for exploring double-entry accounting, idempotent APIs, asynchronous settlement, and local load behavior.
>
> **Scope:** This repository implements a local development and engineering-portfolio system. PostgreSQL holds the ledger, Redis supports idempotency coordination, Kafka is used for asynchronous workflows, and external providers are simulated. It is not audited, deployed as a live processor, or production-certified.

[![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16+-316192?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![Redis](https://img.shields.io/badge/Redis-7+-DC382D?style=for-the-badge&logo=redis&logoColor=white)](https://redis.io/)
[![Kafka](https://img.shields.io/badge/Kafka-Streaming-231F20?style=for-the-badge&logo=apachekafka&logoColor=white)](https://kafka.apache.org/)
[![CI](https://github.com/OMODON-ETEMI/distributed-payments-engine/actions/workflows/ci.yml/badge.svg)](https://github.com/OMODON-ETEMI/distributed-payments-engine/actions/workflows/ci.yml)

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

```mermaid
flowchart LR
    Client[Client] --> API[Go API / Chi]
    API --> PostgreSQL[(PostgreSQL)]
    PostgreSQL --> Outbox[Transactional outbox]
    Outbox -->|NOTIFY| Kafka[Kafka]
    Kafka --> Worker[Settlement worker]
    Worker --> PostgreSQL
```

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
| **Language** | Go | Chosen over Node or Python for explicit dependency handling, typed concurrent workers, and predictable single-binary deployment in this ledger service |
| **Router** | Chi | Chosen over Gin and `net/http` because middleware is composable and the API stays close to the standard library without coupling handlers to a framework |
| **Database** | PostgreSQL 16+ | Chosen over a document store or SQLite for ACID transactions, row locks, constraints, and `LISTEN/NOTIFY` required by the ledger and outbox |
| **Query Generation** | sqlc | Chosen over GORM or reflection-based mapping for compile-time typed SQL and direct control of locking and transaction statements |
| **Cache** | Redis 7+ | Chosen over an application-only cache for fast idempotency coordination; PostgreSQL remains the durable source of truth |
| **Messaging** | Apache Kafka | Chosen over a database-only queue when demonstrating replayable, consumer-group-based asynchronous settlement; the local broker is single-node and non-production |
| **API Docs** | Swagger/OpenAPI | Chosen over ad hoc README-only endpoints so the running API exposes an interactive contract and generated route documentation |
| **External Providers** | Paystack-style mock | Chosen over a live gateway for deterministic local tests; the implementation is not an integration or certification of Paystack |
| **Local Operations** | Docker Compose | Chosen over separate manual installation scripts to give the API, PostgreSQL, Redis, Kafka, and migrations one reproducible local lifecycle; it is not a production deployment topology |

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

## 60-Second Demo

From a clean checkout with Docker running:

```bash
docker compose up -d --build
curl -i http://localhost:8000/v1/healthz
go test -count=1 -timeout 120s ./tests/e2e/...
go test -count=1 -timeout 600s ./tests/performance/...
docker compose ps
```

- **Transfer:** The end-to-end suite creates accounts and posts a P2P transfer through the HTTP API, then verifies journal and balance state.
- **Duplicate idempotency retry:** Repeating the same idempotency key must not post the transfer again. A concurrent retry receives `429`; a completed retry returns the cached response instead of creating another journal effect.
- **Zero ledger variance:** The performance suite reconciles account balances and expected journal totals and fails if variance is non-zero.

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

The prior snapshot is not published as a reproducible benchmark because its commit SHA, exact runner command, and Docker CPU/memory limits were not captured. These values are retained only as unverified historical artifacts. Do not use them for capacity, trend, or PR-comparison decisions.

The benchmark runner now captures a commit SHA, exact Go command, load environment, host CPU/RAM, Docker container limits, and `docker stats` in `benchmark_provenance.txt`. See [the reproducible benchmark template](tests/performance/README.md#reproducible-benchmark-template).

The P2P hot path holds source, destination, and fee-revenue account rows plus balance-projection rows in one PostgreSQL transaction. Shared accounts serialize through ordered `FOR UPDATE` locks. The API also defaults to 50 pgx connections, while the spike profile can run 80 workers, so pool acquisition and lock wait become the likely first load-pressure mechanisms to measure. The outbox publisher processes batches of 100 with 10 goroutines, so Kafka backlog and delivery health can also extend drain time. These are hypotheses, not a confirmed diagnosis: capture lock waits, pool saturation, consumer lag, and Docker utilization before attributing latency.

The k6 HTTP failure ratio is status-based; it is not the same metric as the Go report's unexpected error rate.

### Per-operation baseline

Per-operation latency and throughput numbers are withheld from the README as unverified historical artifacts. They lack the commit SHA, exact runner command, and Docker resource limits required for comparative publication.

No transfer or settlement latency value is currently a publishable baseline until the provenance and resource diagnostics above are captured.

### Correctness evidence is separate

The recorded simulated journey report completed 20/20 users, verified 20/20 idempotency retries and active holds, passed the overdraw boundary check, and reported zero ledger variance. The Go K-16 run recorded 1,645 successful requests and zero unexpected errors. These results validate the tested scenarios; they are not a formal audit or a guarantee for every deployment.

### Hardware and resource guidance

The published run used Windows on an Intel Core i7-11800H (8 physical cores / 16 threads, 2.30 GHz), 15.7 GB RAM, Go 1.26.2, PostgreSQL 16, Redis 7, and Kafka 7.9.0 in Docker Compose.

For a comparable run, use a host in at least that class: **8 CPU cores and 16 GB of RAM**. As a practical starting allocation, give Docker about **6 vCPUs and 8 GB RAM** for the full local stack, keep several GB available to the host, and avoid running the benchmark while CPU- or memory-heavy workloads are active. These Docker values are recommendations, not a measured minimum: the published run did not record Docker Desktop’s CPU or memory limits. Check `docker stats` and host utilization before interpreting a latency regression. Under-provisioning or power throttling can cause timeouts and queueing without indicating a functional defect.

See the [full benchmark report](tests/performance/results/BENCHMARK_REPORT.md) and [performance test guide](tests/performance/README.md) for run details and methodology.

---

## Production Trade-offs

- **Ledger consistency:** Double-entry writes and ordered row locks protect invariants, while shared account rows serialize some concurrent transfers. Higher throughput requires partitioning or workload isolation with an explicit correctness proof.
- **Multi-broker Kafka durability:** The local Compose topology has one broker and replication factor 1. Production would use multiple brokers, replicated topics, min-in-sync-replicas and acknowledgement policies matched to the replay and delivery requirements, consumer lag monitoring, and a documented dead-letter and replay procedure.
- **Separate balance reads from ledger writes:** PostgreSQL balance projections serve account reads while journal and projection updates remain in the same ledger transaction. A production read/write separation or cache/projection strategy must define replication lag, invalidation, reconciliation, and stale-read behavior rather than bypassing ledger truth.
- **External-provider resilience:** Live provider calls would require connection and response timeouts, bounded retries with jitter and backoff, provider idempotency keys, circuit-breaker state, reconciliation, and dead-letter handling. The mock provider in this repository proves local behavior only and does not demonstrate a live gateway integration.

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

**Code is cheap, but financial integrity is priceless.**

</div>
