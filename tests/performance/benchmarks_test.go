package performance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type OpBenchmarkResult struct {
	Operation       string  `json:"operation"`
	Concurrency     int     `json:"concurrency"`
	TotalRequests   int64   `json:"total_requests"`
	Successful      int64   `json:"successful"`
	Failed          int64   `json:"failed"`
	DurationSeconds float64 `json:"duration_seconds"`
	ThroughputRPS   float64 `json:"throughput_rps"`
	P50Ms           float64 `json:"p50_ms"`
	P95Ms           float64 `json:"p95_ms"`
	P99Ms           float64 `json:"p99_ms"`
	MaxMs           float64 `json:"max_ms"`
	ErrorRatePct    float64 `json:"error_rate_pct"`
}

func runConcurrentOpBenchmark(
	t *testing.T,
	opName string,
	concurrency int,
	totalRequests int,
	fn func(workerID int, iter int) (time.Duration, bool),
) OpBenchmarkResult {
	t.Helper()

	latencies := make([]float64, 0, totalRequests)
	var mu sync.Mutex
	var successCount int64
	var failCount int64
	var counter int64

	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				idx := int(atomic.AddInt64(&counter, 1)) - 1
				if idx >= totalRequests {
					return
				}
				dur, ok := fn(workerID, idx)
				if ok {
					atomic.AddInt64(&successCount, 1)
				} else {
					atomic.AddInt64(&failCount, 1)
				}
				mu.Lock()
				latencies = append(latencies, float64(dur.Microseconds())/1000.0)
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()
	if elapsed <= 0 {
		elapsed = 0.001
	}

	sort.Float64s(latencies)
	p50 := percentile(latencies, 50)
	p95 := percentile(latencies, 95)
	p99 := percentile(latencies, 99)
	maxLat := latencies[len(latencies)-1]
	total := successCount + failCount
	rps := float64(total) / elapsed
	errRate := (float64(failCount) / float64(total)) * 100.0

	res := OpBenchmarkResult{
		Operation:       opName,
		Concurrency:     concurrency,
		TotalRequests:   total,
		Successful:      successCount,
		Failed:          failCount,
		DurationSeconds: elapsed,
		ThroughputRPS:   rps,
		P50Ms:           p50,
		P95Ms:           p95,
		P99Ms:           p99,
		MaxMs:           maxLat,
		ErrorRatePct:    errRate,
	}

	t.Logf("[%s] %d requests in %.2fs = %.2f req/s | P50=%.2fms P95=%.2fms P99=%.2fms | unexpected errors=%.3f%%",
		opName, total, elapsed, rps, p50, p95, p99, errRate)
	return res
}

// ─── Simulated Realistic End-User Wallet Journeys ───────────────────────────

func TestPerf_SimulatedUserJourneys(t *testing.T) {
	client := newPerfHTTPClient(30 * time.Second)
	setupPerformanceTest(t, client)

	numUsers := envInt("SIM_USERS", 20)
	if numUsers < 2 {
		numUsers = 2
	}

	// Pre-create a sink peer account so every simulated user can send P2P transfers immediately
	bankPeerUser := createPerfUser(t, client, "sim_peer_hub")
	bankPeerAcct := createPerfAccount(t, client, bankPeerUser, "9900")
	depositToPerfAccount(t, client, bankPeerUser, bankPeerAcct, "1000000")

	type userSession struct {
		userID        string
		acctID        string
		deposited     int64
		transferred   int64
		feesPaid      int64
		withdrawn     int64
		settleLatency time.Duration
		ok            bool
	}

	sessions := make([]userSession, numUsers)
	var totalDeposited int64 = 1000000 // initial peer hub deposit
	var totalFees int64
	var totalWithdrawn int64
	var totalTransferredToHub int64
	var idempVerified int64
	var insufficientRejected int64
	var holdVerified int64

	allDurations := make([]float64, 0, numUsers*8)
	settleDurations := make([]float64, 0, numUsers)
	var mu sync.Mutex

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < numUsers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sess := userSession{}

			// 1. User registers
			t0 := time.Now()
			uid := createPerfUser(t, client, fmt.Sprintf("sim_u%d", idx))
			mu.Lock()
			allDurations = append(allDurations, float64(time.Since(t0).Microseconds())/1000.0)
			mu.Unlock()
			sess.userID = uid

			// 2. User opens NGN wallet account
			t1 := time.Now()
			acctID := createPerfAccount(t, client, uid, fmt.Sprintf("60%02d", idx%100))
			mu.Lock()
			allDurations = append(allDurations, float64(time.Since(t1).Microseconds())/1000.0)
			mu.Unlock()
			sess.acctID = acctID

			// 3. User deposits 200,000 NGN and waits for async Kafka settlement
			depAmount := int64(200000)
			t2 := time.Now()
			depOK := perfDeposit(t, client, uid, acctID, strconv.FormatInt(depAmount, 10))
			ackDur := time.Since(t2)
			mu.Lock()
			allDurations = append(allDurations, float64(ackDur.Microseconds())/1000.0)
			mu.Unlock()
			if !depOK {
				sessions[idx] = sess
				return
			}
			sess.deposited += depAmount
			atomic.AddInt64(&totalDeposited, depAmount)

			settled := false
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				avail, _, _, ok := fetchAccountBalance(client, acctID)
				if ok && avail >= depAmount {
					settled = true
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !settled {
				t.Errorf("Simulated user %d deposit timed out waiting for Kafka settlement", idx)
				sessions[idx] = sess
				return
			}
			sess.settleLatency = time.Since(t2)
			mu.Lock()
			settleDurations = append(settleDurations, float64(sess.settleLatency.Microseconds())/1000.0)
			mu.Unlock()

			// 4. User makes 2 P2P transfers (50,000 NGN + 50 fee each) to peer hub, plus an idempotent retry
			for tx := 0; tx < 2; tx++ {
				idempKey := uuid.NewString()
				t3 := time.Now()
				ok, firstID := perfTransferWithID(t, client, uid, acctID, bankPeerAcct, "50000", idempKey)
				mu.Lock()
				allDurations = append(allDurations, float64(time.Since(t3).Microseconds())/1000.0)
				mu.Unlock()
				if !ok {
					t.Errorf("Simulated user %d transfer %d failed", idx, tx)
					sessions[idx] = sess
					return
				}
				sess.transferred += 50000
				sess.feesPaid += 50
				atomic.AddInt64(&totalTransferredToHub, 50000)
				atomic.AddInt64(&totalFees, 50)

				// Retry first transfer with identical idempotency key (simulate flaky mobile network)
				if tx == 0 {
					tRetry := time.Now()
					okRetry, retryID := perfTransferWithID(t, client, uid, acctID, bankPeerAcct, "50000", idempKey)
					mu.Lock()
					allDurations = append(allDurations, float64(time.Since(tRetry).Microseconds())/1000.0)
					mu.Unlock()
					if okRetry && firstID != "" && retryID == firstID {
						atomic.AddInt64(&idempVerified, 1)
					} else {
						t.Errorf("Simulated user %d idempotent retry mismatch: first=%s retry=%s", idx, firstID, retryID)
					}
				}
			}

			// 5. Boundary check on first user: overdraw attempt must be rejected with 400
			if idx == 0 {
				overOK, _ := perfTransferWithID(t, client, uid, acctID, bankPeerAcct, "99999999", uuid.NewString())
				if !overOK {
					atomic.AddInt64(&insufficientRejected, 1)
				} else {
					t.Errorf("Overdraw transfer unexpectedly succeeded!")
				}
			}

			// 6. User initiates withdrawal of 15,000 NGN and checks active hold
			wPayload, _ := json.Marshal(map[string]interface{}{
				"idempotency_key_id":     uuid.NewString(),
				"customer_id":            uid,
				"source_account_id":      acctID,
				"destination_account_id": bankPeerAcct,
				"currency_code":          "NGN",
				"amount":                 "15000",
				"fee_amount":             "0",
				"source_system":          "sim_mobile",
				"description":            "sim user withdrawal",
				"client_reference":       uuid.NewString(),
				"external_reference":     uuid.NewString(),
			})
			t4 := time.Now()
			resp, err := client.Post(baseURL+"/v1/account/withdraw", "application/json", bytes.NewBuffer(wPayload))
			mu.Lock()
			allDurations = append(allDurations, float64(time.Since(t4).Microseconds())/1000.0)
			mu.Unlock()
			if err != nil || resp.StatusCode != 201 {
				if resp != nil {
					resp.Body.Close()
				}
				t.Errorf("Simulated user %d withdrawal failed: %v", idx, err)
				sessions[idx] = sess
				return
			}
			var wResp struct {
				Transfer struct {
					ID string `json:"id"`
				} `json:"transfer"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&wResp)
			resp.Body.Close()
			sess.withdrawn += 15000
			atomic.AddInt64(&totalWithdrawn, 15000)

			// Verify hold exists right after withdrawal initiation
			if wResp.Transfer.ID != "" {
				hResp, hErr := client.Get(baseURL + "/v1/admin/hold/" + wResp.Transfer.ID)
				if hErr == nil {
					if hResp.StatusCode == 200 {
						atomic.AddInt64(&holdVerified, 1)
					}
					hResp.Body.Close()
				}
			}

			sess.ok = true
			sessions[idx] = sess
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()

	// Wait for MockProvider 2s async withdrawal webhooks to settle all accounts
	allAccounts := make([]string, 0, numUsers+1)
	allAccounts = append(allAccounts, bankPeerAcct)
	for _, s := range sessions {
		if s.acctID != "" {
			allAccounts = append(allAccounts, s.acctID)
		}
	}

	expectedTotal := totalDeposited - totalWithdrawn - totalFees
	var actualAvailTotal, actualHeldTotal int64
	settleDeadline := time.Now().Add(20 * time.Second)
	for {
		actualAvailTotal = 0
		actualHeldTotal = 0
		for _, id := range allAccounts {
			a, h, _, ok := fetchAccountBalance(client, id)
			if ok {
				actualAvailTotal += a
				actualHeldTotal += h
			}
		}
		if actualAvailTotal+actualHeldTotal == expectedTotal && actualHeldTotal == 0 {
			break
		}
		if time.Now().After(settleDeadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	variance := expectedTotal - (actualAvailTotal + actualHeldTotal)
	sort.Float64s(allDurations)
	sort.Float64s(settleDurations)

	passedUsers := 0
	for _, s := range sessions {
		if s.ok {
			passedUsers++
		}
	}

	t.Logf("\n╔════════════════════════════════════════════════════════════════╗")
	t.Logf("║        SIMULATED USER JOURNEY REPORT (%2d Concurrent Users)     ║", numUsers)
	t.Logf("╚════════════════════════════════════════════════════════════════╝")
	t.Logf("Completed Users:       %d / %d in %.2fs", passedUsers, numUsers, elapsed)
	t.Logf("Idempotency Verified:  %d / %d", idempVerified, numUsers)
	t.Logf("Active Holds Verified: %d / %d", holdVerified, numUsers)
	t.Logf("Overdraw Rejected:     %d / 1", insufficientRejected)
	t.Logf("API Step P50 / P99:    %.2f ms / %.2f ms", percentile(allDurations, 50), percentile(allDurations, 99))
	if len(settleDurations) > 0 {
		t.Logf("Kafka Deposit Settle:  P50=%.2f ms, P99=%.2f ms", percentile(settleDurations, 50), percentile(settleDurations, 99))
	}
	t.Logf("Ledger Expected Total: %d NGN | Actual: %d NGN (Avail=%d, Held=%d) | Variance: %d NGN",
		expectedTotal, actualAvailTotal+actualHeldTotal, actualAvailTotal, actualHeldTotal, variance)

	resultsDir := performanceResultsDir()
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		t.Errorf("create performance results directory: %v", err)
	}
	simSummary := fmt.Sprintf(`# Simulated User Journeys Report

- **Simulated Concurrent Users**: %d
- **Users Completed Cleanly**: %d / %d
- **Total Duration**: %.2fs
- **Idempotency Duplicate Retries Verified**: %d / %d
- **Active Withdrawal Holds Verified**: %d / %d
- **Overdraw Boundary Guard Verified**: %d / 1
- **HTTP Step Latency**: P50 = %.2f ms, P95 = %.2f ms, P99 = %.2f ms
- **Async Kafka Deposit Settlement**: P50 = %.2f ms, P99 = %.2f ms
- **Double-Entry Ledger Conservation**: Expected = %d NGN, Actual = %d NGN, Variance = %d NGN
`,
		numUsers, passedUsers, numUsers, elapsed,
		idempVerified, numUsers, holdVerified, numUsers, insufficientRejected,
		percentile(allDurations, 50), percentile(allDurations, 95), percentile(allDurations, 99),
		percentile(settleDurations, 50), percentile(settleDurations, 99),
		expectedTotal, actualAvailTotal+actualHeldTotal, variance,
	)
	if err := os.WriteFile(filepath.Join(resultsDir, "simulated_users_report.md"), []byte(simSummary), 0o644); err != nil {
		t.Errorf("write simulated users report: %v", err)
	}

	if passedUsers != numUsers {
		t.Fatalf("only %d/%d simulated user journeys completed successfully", passedUsers, numUsers)
	}
	if variance != 0 {
		t.Fatalf("ledger variance detected after simulated user journeys: %d NGN", variance)
	}
}

// ─── Per-Operation Throughput & Latency Baseline Tests ──────────────────────

func TestPerf_OperationBaselines(t *testing.T) {
	client := newPerfHTTPClient(30 * time.Second)
	setupPerformanceTest(t, client)

	allResults := make([]OpBenchmarkResult, 0, 6)

	// Operation targets are intentionally informational until product capacity objectives are defined.
	allResults = append(allResults, runConcurrentOpBenchmark(
		t, "CreateUser", 50, envInt("PERF_BASE_COUNT", 1000),
		func(w, i int) (time.Duration, bool) {
			uid := uuid.NewString()[:8]
			body, _ := json.Marshal(map[string]interface{}{
				"external_ref": fmt.Sprintf("bench_u_%d_%s", i, uid),
				"full_name":    "Bench User",
				"email":        fmt.Sprintf("bench_u_%d_%s@test.com", i, uid),
				"status":       "active",
			})
			start := time.Now()
			resp, err := client.Post(baseURL+"/v1/create/user", "application/json", bytes.NewBuffer(body))
			dur := time.Since(start)
			if err != nil {
				return dur, false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return dur, resp.StatusCode == 200
		},
	))

	// Seed user for Account, Deposit, Balance, Transfer, Webhook tests
	seedUser := createPerfUser(t, client, "ops_seed_user")

	allResults = append(allResults, runConcurrentOpBenchmark(
		t, "CreateAccount", 50, envInt("PERF_BASE_COUNT", 1000),
		func(w, i int) (time.Duration, bool) {
			uid := uuid.NewString()[:8]
			body, _ := json.Marshal(map[string]interface{}{
				"customer_id":        seedUser,
				"external_ref":       fmt.Sprintf("bench_a_%d_%s", i, uid),
				"account_number":     fmt.Sprintf("55%04d%s", i%10000, uid[:4]),
				"account_type":       "customer",
				"currency_code":      "NGN",
				"status":             "active",
				"ledger_normal_side": "credit",
			})
			start := time.Now()
			resp, err := client.Post(baseURL+"/v1/create/account", "application/json", bytes.NewBuffer(body))
			dur := time.Since(start)
			if err != nil {
				return dur, false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return dur, resp.StatusCode == 200
		},
	))

	// Create 32 funded accounts for Deposit, Balance, and Transfer benchmarks
	poolSize := 32
	accts := make([]string, poolSize)
	for i := 0; i < poolSize; i++ {
		accts[i] = createPerfAccount(t, client, seedUser, fmt.Sprintf("41%02d", i))
		depositToPerfAccount(t, client, seedUser, accts[i], "5000000")
	}

	allResults = append(allResults, runConcurrentOpBenchmark(
		t, "Deposit_202_Ack", 64, envInt("PERF_BASE_COUNT", 1000),
		func(w, i int) (time.Duration, bool) {
			body, _ := json.Marshal(map[string]interface{}{
				"provider":               "paystack",
				"idempotency_key_id":     uuid.NewString(),
				"customer_id":            seedUser,
				"destination_account_id": accts[i%poolSize],
				"currency_code":          "NGN",
				"amount":                 "1000",
				"fee_amount":             "0",
				"source_system":          "bench",
				"description":            "bench deposit",
				"client_reference":       uuid.NewString(),
				"external_reference":     uuid.NewString(),
			})
			start := time.Now()
			resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(body))
			dur := time.Since(start)
			if err != nil {
				return dur, false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return dur, resp.StatusCode == 202
		},
	))

	allResults = append(allResults, runConcurrentOpBenchmark(
		t, "Transfer_P2P", 32, envInt("PERF_BASE_COUNT", 1000),
		func(w, i int) (time.Duration, bool) {
			src := accts[w%poolSize]
			dst := accts[(w+1)%poolSize]
			body, _ := json.Marshal(map[string]interface{}{
				"idempotency_key_id":     uuid.NewString(),
				"customer_id":            seedUser,
				"source_account_id":      src,
				"destination_account_id": dst,
				"currency_code":          "NGN",
				"amount":                 "100",
				"fee_amount":             "10",
				"source_system":          "bench",
				"description":            "bench transfer",
			})
			start := time.Now()
			resp, err := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(body))
			dur := time.Since(start)
			if err != nil {
				return dur, false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return dur, resp.StatusCode == 201
		},
	))

	allResults = append(allResults, runConcurrentOpBenchmark(
		t, "BalanceQuery", 50, envInt("PERF_BASE_COUNT", 1000),
		func(w, i int) (time.Duration, bool) {
			start := time.Now()
			resp, err := client.Get(baseURL + "/v1/account/" + accts[i%poolSize] + "/balances")
			dur := time.Since(start)
			if err != nil {
				return dur, false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return dur, resp.StatusCode == 200
		},
	))

	allResults = append(allResults, runConcurrentOpBenchmark(
		t, "WebhookIngest", 50, envInt("PERF_BASE_COUNT", 1000),
		func(w, i int) (time.Duration, bool) {
			whID := fmt.Sprintf("WH-BENCH-%s", uuid.NewString()[:8])
			body, _ := json.Marshal(map[string]interface{}{
				"provider": "paystack",
				"event":    "transfer.success",
				"id":       whID,
				"type":     "withdrawal.webhook",
				"data": map[string]interface{}{
					"id":             whID,
					"reference":      uuid.NewString(),
					"provider":       "paystack",
					"status":         "success",
					"Amount":         "1000",
					"Currency":       "NGN",
					"bank_code":      "044",
					"full_name":      "Bench Webhook",
					"failure_reason": "",
				},
			})
			req, _ := http.NewRequest("POST", baseURL+"/v1/webhook/paystack", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Paystack-Signature", "mock-signature")
			start := time.Now()
			resp, err := client.Do(req)
			dur := time.Since(start)
			if err != nil {
				return dur, false
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return dur, resp.StatusCode == 200
		},
	))

	// Write publishable operation baselines artifact
	resultsDir := performanceResultsDir()
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		t.Fatalf("create performance results directory: %v", err)
	}
	if jBytes, err := json.MarshalIndent(allResults, "", "  "); err == nil {
		if err := os.WriteFile(filepath.Join(resultsDir, "operation_baselines.json"), jBytes, 0o644); err != nil {
			t.Errorf("write operation baseline JSON report: %v", err)
		}
	} else {
		t.Errorf("encode operation baseline JSON report: %v", err)
	}
	md := "# Operation Baseline Benchmark Results\n\nPer-operation latency, throughput, and error rates are observations only; no product capacity targets are configured.\n\n| Operation | Concurrency | Reqs | Throughput | P50 | P95 | P99 | Unexpected Error Rate |\n|---|---:|---:|---:|---:|---:|---:|---:|\n"
	for _, r := range allResults {
		md += fmt.Sprintf("| %s | %d | %d | %.2f req/s | %.2f ms | %.2f ms | %.2f ms | %.3f%% |\n",
			r.Operation, r.Concurrency, r.TotalRequests, r.ThroughputRPS, r.P50Ms, r.P95Ms, r.P99Ms, r.ErrorRatePct)
	}
	if err := os.WriteFile(filepath.Join(resultsDir, "operation_baselines.md"), []byte(md), 0o644); err != nil {
		t.Errorf("write operation baseline Markdown report: %v", err)
	}
}

// ─── Sustained & Spike Load Tests ───────────────────────────────────────────

func TestPerf_SustainedLoad(t *testing.T) {
	client := newPerfHTTPClient(30 * time.Second)
	setupPerformanceTest(t, client)

	durationSec := envInt("PERF_SUSTAINED_SECONDS", 20)
	concurrency := envInt("PERF_SUSTAINED_VUS", 24)
	if concurrency < 2 {
		concurrency = 2
	}

	userID := createPerfUser(t, client, "sustained_user")
	accts := make([]string, concurrency)
	for i := 0; i < concurrency; i++ {
		accts[i] = createPerfAccount(t, client, userID, fmt.Sprintf("77%02d", i))
		depositToPerfAccount(t, client, userID, accts[i], "10000000")
	}

	res := &PerformanceResults{
		ResponseTimes: make([]float64, 0, concurrency*200),
		mu:            &sync.Mutex{},
	}
	res.StartTime = time.Now()
	stopAt := res.StartTime.Add(time.Duration(durationSec) * time.Second)

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(time.Now().UnixNano() + int64(idx)*31))
			src := accts[idx%concurrency]
			dst := accts[(idx+1)%concurrency]

			for time.Now().Before(stopAt) {
				roll := rng.Intn(100)
				start := time.Now()
				var ok bool
				var expectedRejection bool
				if roll < 50 {
					ok, _, expectedRejection = perfTransferWithIDOutcome(t, client, userID, src, dst, "1000", uuid.NewString())
					if ok {
						atomic.AddInt64(&res.TotalFeesCharged, 50)
					}
				} else if roll < 80 {
					ok = perfDeposit(t, client, userID, dst, "2000")
					if ok {
						atomic.AddInt64(&res.TotalDeposited, 2000)
					}
				} else {
					_, _, _, ok = fetchAccountBalance(client, src)
				}
				recordMetricOutcome(res, time.Since(start), ok, expectedRejection)
			}
		}(i)
	}
	wg.Wait()
	res.EndTime = time.Now()

	report := analyzePerformanceResults(t, fmt.Sprintf("Sustained-%ds-%dVUs", durationSec, concurrency), concurrency, res)
	variance, drainDuration := validateMoneyIntegrity(t, client, accts, 10000000, res)
	report.LedgerVariance = variance
	report.SettlementDrainSeconds = drainDuration.Seconds()
	if err := writePerformanceReport("sustained_load_report", report); err != nil {
		t.Errorf("write sustained load report: %v", err)
	}

	if variance != 0 {
		t.Fatalf("Sustained load ledger variance: %d NGN", variance)
	}
}

func TestPerf_Spike(t *testing.T) {
	client := newPerfHTTPClient(30 * time.Second)
	setupPerformanceTest(t, client)

	userID := createPerfUser(t, client, "spike_user")
	accountCount := envInt("PERF_SPIKE_ACCOUNT_COUNT", 16)
	if accountCount < 2 {
		accountCount = 2
	}
	accts := make([]string, accountCount)
	for i := 0; i < accountCount; i++ {
		accts[i] = createPerfAccount(t, client, userID, fmt.Sprintf("88%02d", i))
		depositToPerfAccount(t, client, userID, accts[i], "10000000")
	}

	res := &PerformanceResults{
		ResponseTimes: make([]float64, 0, 5000),
		mu:            &sync.Mutex{},
	}
	res.StartTime = time.Now()

	runWave := func(workers int, dur time.Duration) {
		var wg sync.WaitGroup
		stop := time.Now().Add(dur)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				src := accts[idx%accountCount]
				dst := accts[(idx+1)%accountCount]
				for time.Now().Before(stop) {
					t0 := time.Now()
					var ok bool
					var expectedRejection bool
					if idx%2 == 0 {
						ok, _, expectedRejection = perfTransferWithIDOutcome(t, client, userID, src, dst, "500", uuid.NewString())
						if ok {
							atomic.AddInt64(&res.TotalFeesCharged, 50)
						}
					} else {
						ok = perfDeposit(t, client, userID, dst, "1000")
						if ok {
							atomic.AddInt64(&res.TotalDeposited, 1000)
						}
					}
					recordMetricOutcome(res, time.Since(t0), ok, expectedRejection)
				}
			}(w)
		}
		wg.Wait()
	}

	baseVUs := envInt("PERF_SPIKE_BASE_VUS", 10)
	peakVUs := envInt("PERF_SPIKE_PEAK_VUS", 80)
	baseSeconds := envInt("PERF_SPIKE_BASE_SECONDS", 5)
	burstSeconds := envInt("PERF_SPIKE_BURST_SECONDS", 8)
	recoverySeconds := envInt("PERF_SPIKE_RECOVERY_SECONDS", 5)

	t.Logf("Spike phase 1: baseline (%d workers, %ds)", baseVUs, baseSeconds)
	runWave(baseVUs, time.Duration(baseSeconds)*time.Second)
	t.Logf("Spike phase 2: burst (%d workers, %ds)", peakVUs, burstSeconds)
	runWave(peakVUs, time.Duration(burstSeconds)*time.Second)
	t.Logf("Spike phase 3: recovery (%d workers, %ds)", baseVUs, recoverySeconds)
	runWave(baseVUs, time.Duration(recoverySeconds)*time.Second)

	res.EndTime = time.Now()
	report := analyzePerformanceResults(t, fmt.Sprintf("Spike-%d-%d-%d", baseVUs, peakVUs, baseVUs), peakVUs, res)
	variance, drainDuration := validateMoneyIntegrity(t, client, accts, 10000000, res)
	report.LedgerVariance = variance
	report.SettlementDrainSeconds = drainDuration.Seconds()
	if err := writePerformanceReport("spike_load_report", report); err != nil {
		t.Errorf("write spike load report: %v", err)
	}

	if variance != 0 {
		t.Fatalf("Spike test ledger variance: %d NGN", variance)
	}
}

// ─── Retry & Idempotency Resilience Test ────────────────────────────────────

func TestPerf_RetryResilience(t *testing.T) {
	client := newPerfHTTPClient(30 * time.Second)
	setupPerformanceTest(t, client)

	retryBurst := envInt("PERF_RETRY_BURST", 10)

	userID := createPerfUser(t, client, "retry_resilience_user")
	acct1 := createPerfAccount(t, client, userID, "9501")
	acct2 := createPerfAccount(t, client, userID, "9502")
	depositToPerfAccount(t, client, userID, acct1, "500000")

	// 1. Duplicate Deposit Retries (same idempotency_key_id sent multiple times)
	depKey := uuid.NewString()
	depPayload, _ := json.Marshal(map[string]interface{}{
		"provider":               "paystack",
		"idempotency_key_id":     depKey,
		"customer_id":            userID,
		"destination_account_id": acct1,
		"currency_code":          "NGN",
		"amount":                 "100000",
		"fee_amount":             "0",
		"source_system":          "retry_test",
		"description":            "duplicate deposit retry test",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	})
	for i := 0; i < 3; i++ {
		resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depPayload))
		if err != nil {
			t.Fatalf("duplicate deposit attempt %d failed: %v", i, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 202 {
			t.Fatalf("duplicate deposit attempt %d returned %d", i, resp.StatusCode)
		}
	}

	// Wait for deposit to settle and verify it was credited ONLY ONCE (500k + 100k = 600k)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		avail, _, _, ok := fetchAccountBalance(client, acct1)
		if ok && avail >= 600000 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // allow any duplicate Kafka messages to settle if buggy
	availAfterDep, _, _, _ := fetchAccountBalance(client, acct1)
	if availAfterDep != 600000 {
		t.Fatalf("deposit idempotency failed: expected 600000 NGN, got %d NGN", availAfterDep)
	}
	t.Logf("✓ Duplicate deposit retry verified: credited once (600000 NGN)")

	// 2. Concurrent + Sequential Transfer Retries with identical idempotency_key_id
	tfrKey := uuid.NewString()
	okFirst, firstTfrID := perfTransferWithID(t, client, userID, acct1, acct2, "50000", tfrKey)
	if !okFirst || firstTfrID == "" {
		t.Fatalf("initial transfer failed")
	}

	var wg sync.WaitGroup
	var matchedIDs int64
	for i := 0; i < retryBurst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, id := perfTransferWithID(t, client, userID, acct1, acct2, "50000", tfrKey)
			if ok && id == firstTfrID {
				atomic.AddInt64(&matchedIDs, 1)
			}
		}()
	}
	wg.Wait()

	if int(matchedIDs) != retryBurst {
		t.Fatalf("concurrent transfer idempotency failed: %d/%d matched original ID %s", matchedIDs, retryBurst, firstTfrID)
	}
	availAfterTfr, _, _, _ := fetchAccountBalance(client, acct1)
	availDest, _, _, _ := fetchAccountBalance(client, acct2)
	// 600,000 - (50,000 + 50 fee) = 549,950
	if availAfterTfr != 549950 || availDest != 50000 {
		t.Fatalf("transfer retry double-charged! acct1=%d (want 549950), acct2=%d (want 50000)", availAfterTfr, availDest)
	}
	t.Logf("✓ Concurrent transfer retry verified (%d/%d matched ID %s, zero double-debit)", matchedIDs, retryBurst, firstTfrID)

	// 3. Duplicate Webhook Delivery (same transfer.success webhook delivered multiple times)
	wPayload, _ := json.Marshal(map[string]interface{}{
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"source_account_id":      acct1,
		"destination_account_id": acct2,
		"currency_code":          "NGN",
		"amount":                 "25000",
		"fee_amount":             "0",
		"source_system":          "retry_test",
		"description":            "duplicate webhook withdrawal test",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	})
	wResp, err := client.Post(baseURL+"/v1/account/withdraw", "application/json", bytes.NewBuffer(wPayload))
	if err != nil || wResp.StatusCode != 201 {
		t.Fatalf("withdrawal setup failed: %v", err)
	}
	var wOut struct {
		Transfer struct {
			ID string `json:"id"`
		} `json:"transfer"`
	}
	_ = json.NewDecoder(wResp.Body).Decode(&wOut)
	wResp.Body.Close()

	whID := "WH-RETRY-" + uuid.NewString()[:8]
	whBody, _ := json.Marshal(map[string]interface{}{
		"provider": "paystack",
		"event":    "transfer.success",
		"id":       whID,
		"type":     "withdrawal.webhook",
		"data": map[string]interface{}{
			"id":             whID,
			"reference":      wOut.Transfer.ID,
			"provider":       "paystack",
			"status":         "success",
			"Amount":         "25000",
			"Currency":       "NGN",
			"bank_code":      "044",
			"full_name":      "Retry Test",
			"failure_reason": "",
		},
	})
	for i := 0; i < 3; i++ {
		req, _ := http.NewRequest("POST", baseURL+"/v1/webhook/paystack", bytes.NewBuffer(whBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Paystack-Signature", "mock-signature")
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("duplicate webhook %d failed: %v", i, err)
		}
		resp.Body.Close()
	}

	// Wait for settlement: 549,950 - 25,000 = 524,950 available, 0 held
	settleDeadline := time.Now().Add(15 * time.Second)
	var finalAvail, finalHeld int64
	for time.Now().Before(settleDeadline) {
		finalAvail, finalHeld, _, _ = fetchAccountBalance(client, acct1)
		if finalAvail == 524950 && finalHeld == 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if finalAvail != 524950 || finalHeld != 0 {
		t.Fatalf("duplicate webhook settlement mismatch: avail=%d (want 524950), held=%d (want 0)", finalAvail, finalHeld)
	}
	t.Logf("✓ Duplicate webhook delivery verified: settled once (avail=%d, held=%d)", finalAvail, finalHeld)
}

// ─── Standard Go Benchmarks (go test -bench=. -benchmem) ─────────────────────

func reportBenchmarkFailure(b *testing.B, failed *atomic.Bool, format string, args ...any) {
	if failed.CompareAndSwap(false, true) {
		b.Errorf(format, args...)
	}
}

func BenchmarkCreateUser(b *testing.B) {
	client := newPerfHTTPClient(10 * time.Second)
	setupPerformanceTest(b, client)

	b.ResetTimer()
	var failed atomic.Bool
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if failed.Load() {
				return
			}
			uid := uuid.NewString()[:8]
			body, _ := json.Marshal(map[string]interface{}{
				"external_ref": fmt.Sprintf("go_bench_%s", uid),
				"full_name":    "Go Bench User",
				"email":        fmt.Sprintf("go_bench_%s@test.com", uid),
				"status":       "active",
			})
			resp, err := client.Post(baseURL+"/v1/create/user", "application/json", bytes.NewBuffer(body))
			if err != nil {
				reportBenchmarkFailure(b, &failed, "CreateUser error: %v", err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				reportBenchmarkFailure(b, &failed, "CreateUser status: %d", resp.StatusCode)
				return
			}
		}
	})
}

func BenchmarkCreateAccount(b *testing.B) {
	client := newPerfHTTPClient(10 * time.Second)
	setupPerformanceTest(b, client)
	userID := createPerfUser(b, client, "go_bench_acct_owner")

	b.ResetTimer()
	var failed atomic.Bool
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if failed.Load() {
				return
			}
			uid := uuid.NewString()[:8]
			body, _ := json.Marshal(map[string]interface{}{
				"customer_id":        userID,
				"external_ref":       fmt.Sprintf("go_bench_a_%s", uid),
				"account_number":     fmt.Sprintf("91%s", uid),
				"account_type":       "customer",
				"currency_code":      "NGN",
				"status":             "active",
				"ledger_normal_side": "credit",
			})
			resp, err := client.Post(baseURL+"/v1/create/account", "application/json", bytes.NewBuffer(body))
			if err != nil {
				reportBenchmarkFailure(b, &failed, "CreateAccount error: %v", err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				reportBenchmarkFailure(b, &failed, "CreateAccount status: %d", resp.StatusCode)
				return
			}
		}
	})
}

func BenchmarkDeposit(b *testing.B) {
	client := newPerfHTTPClient(10 * time.Second)
	setupPerformanceTest(b, client)
	userID := createPerfUser(b, client, "go_bench_dep_owner")
	acctID := createPerfAccount(b, client, userID, "9200")

	b.ResetTimer()
	var failed atomic.Bool
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if failed.Load() {
				return
			}
			body, _ := json.Marshal(map[string]interface{}{
				"provider":               "paystack",
				"idempotency_key_id":     uuid.NewString(),
				"customer_id":            userID,
				"destination_account_id": acctID,
				"currency_code":          "NGN",
				"amount":                 "1000",
				"fee_amount":             "0",
				"source_system":          "go_bench",
				"description":            "go bench deposit",
				"client_reference":       uuid.NewString(),
				"external_reference":     uuid.NewString(),
			})
			resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(body))
			if err != nil {
				reportBenchmarkFailure(b, &failed, "Deposit error: %v", err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 202 {
				reportBenchmarkFailure(b, &failed, "Deposit status: %d", resp.StatusCode)
				return
			}
		}
	})
}

func BenchmarkTransfer(b *testing.B) {
	client := newPerfHTTPClient(10 * time.Second)
	setupPerformanceTest(b, client)
	userID := createPerfUser(b, client, "go_bench_tfr_owner")
	acct1 := createPerfAccount(b, client, userID, "9301")
	acct2 := createPerfAccount(b, client, userID, "9302")
	depositToPerfAccount(b, client, userID, acct1, "100000000")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		body, _ := json.Marshal(map[string]interface{}{
			"idempotency_key_id":     uuid.NewString(),
			"customer_id":            userID,
			"source_account_id":      acct1,
			"destination_account_id": acct2,
			"currency_code":          "NGN",
			"amount":                 "100",
			"fee_amount":             "10",
			"source_system":          "go_bench",
			"description":            "go bench transfer",
		})
		resp, err := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(body))
		if err != nil {
			b.Fatalf("Transfer error: %v", err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 201 {
			b.Fatalf("Transfer status: %d", resp.StatusCode)
		}
	}
}

func BenchmarkBalanceQuery(b *testing.B) {
	client := newPerfHTTPClient(10 * time.Second)
	setupPerformanceTest(b, client)
	userID := createPerfUser(b, client, "go_bench_bal_owner")
	acctID := createPerfAccount(b, client, userID, "9400")

	b.ResetTimer()
	var failed atomic.Bool
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if failed.Load() {
				return
			}
			resp, err := client.Get(baseURL + "/v1/account/" + acctID + "/balances")
			if err != nil {
				reportBenchmarkFailure(b, &failed, "Balance error: %v", err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				reportBenchmarkFailure(b, &failed, "Balance status: %d", resp.StatusCode)
				return
			}
		}
	})
}

func BenchmarkWebhook(b *testing.B) {
	client := newPerfHTTPClient(10 * time.Second)
	setupPerformanceTest(b, client)

	b.ResetTimer()
	var failed atomic.Bool
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if failed.Load() {
				return
			}
			whID := "WH-GO-" + uuid.NewString()[:8]
			body, _ := json.Marshal(map[string]interface{}{
				"provider": "paystack",
				"event":    "transfer.success",
				"id":       whID,
				"type":     "withdrawal.webhook",
				"data": map[string]interface{}{
					"id":             whID,
					"reference":      uuid.NewString(),
					"provider":       "paystack",
					"status":         "success",
					"Amount":         "1000",
					"Currency":       "NGN",
					"bank_code":      "044",
					"full_name":      "Go Bench",
					"failure_reason": "",
				},
			})
			req, _ := http.NewRequest("POST", baseURL+"/v1/webhook/paystack", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Paystack-Signature", "mock-signature")
			resp, err := client.Do(req)
			if err != nil {
				reportBenchmarkFailure(b, &failed, "Webhook error: %v", err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				reportBenchmarkFailure(b, &failed, "Webhook status: %d", resp.StatusCode)
				return
			}
		}
	})
}
