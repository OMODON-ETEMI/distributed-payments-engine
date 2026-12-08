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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

const (
	provisionalP50TargetMs     = 100.0
	provisionalP95TargetMs     = 500.0
	provisionalP99TargetMs     = 1000.0
	provisionalErrorRateTarget = 0.1
)

var (
	baseURL string
	results = &PerformanceResults{
		ResponseTimes: make([]float64, 0, 10000),
		mu:            &sync.Mutex{},
	}
)

type PerformanceResults struct {
	ResponseTimes      []float64
	TotalRequests      int64
	SuccessfulTxns     int64
	FailedTxns         int64
	ExpectedRejections int64
	IdempotencyHits    int64
	TotalDeposited     int64
	TotalWithdrawn     int64
	TotalFeesCharged   int64
	StartTime          time.Time
	EndTime            time.Time
	KafkaLag           time.Duration
	DBPoolUtilization  int
	mu                 *sync.Mutex
}

type PerformanceReport struct {
	TestName               string             `json:"test_name"`
	Timestamp              string             `json:"timestamp"`
	TargetURL              string             `json:"target_url"`
	Concurrency            int                `json:"concurrency"`
	TotalRequests          int64              `json:"total_requests"`
	SuccessfulTxns         int64              `json:"successful_txns"`
	FailedTxns             int64              `json:"failed_txns"`
	IdempotencyHits        int64              `json:"idempotency_hits"`
	DurationSeconds        float64            `json:"duration_seconds"`
	ThroughputRPS          float64            `json:"throughput_rps"`
	SuccessRatePct         float64            `json:"success_rate_pct"`
	ErrorRatePct           float64            `json:"error_rate_pct"`
	ExpectedRejections     int64              `json:"expected_business_rejections"`
	LatencyMs              map[string]float64 `json:"latency_ms"`
	SLOPass                map[string]bool    `json:"provisional_slo_pass"`
	AllSLOsMet             bool               `json:"all_provisional_slos_met"`
	LedgerVariance         int64              `json:"ledger_variance_ngn"`
	SettlementDrainSeconds float64            `json:"settlement_drain_seconds"`
}

func init() {
	_ = godotenv.Load("../../.env")
	baseURL = os.Getenv("API_BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:8000"
	}
	baseURL = strings.TrimRight(baseURL, "/")
}

func newPerfHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			MaxIdleConns:        512,
			MaxIdleConnsPerHost: 512,
			MaxConnsPerHost:     512,
			IdleConnTimeout:     90 * time.Second,
		},
	}
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

func performanceResultsDir() string {
	if dir := os.Getenv("PERF_RESULTS_DIR"); dir != "" {
		return dir
	}
	return "results"
}

// ─── K-16 Performance Test: High Concurrency, Mixed Workload ───────────────

func TestPerformance_K16_HighConcurrency(t *testing.T) {
	client := newPerfHTTPClient(30 * time.Second)
	setupPerformanceTest(t, client)

	concurrency := envInt("PERF_CONCURRENCY", 16)
	opsPerWorker := envInt("PERF_OPS_PER_WORKER", 100)
	numAccounts := concurrency
	if numAccounts < 5 {
		numAccounts = 5
	}
	initialPerAccount := int64(20000000) // 20M NGN per account

	// Create test infrastructure
	userID := createPerfUser(t, client, "perf_user")
	accounts := make([]string, numAccounts)
	for i := 0; i < numAccounts; i++ {
		accounts[i] = createPerfAccount(t, client, userID, fmt.Sprintf("30%02d", i))
		depositToPerfAccount(t, client, userID, accounts[i], strconv.FormatInt(initialPerAccount, 10))
	}
	t.Logf("✓ Setup complete: %d accounts, %d NGN each", numAccounts, initialPerAccount)

	// ─── Performance Test Execution ───────────────────────

	results = &PerformanceResults{
		ResponseTimes: make([]float64, 0, concurrency*opsPerWorker),
		mu:            &sync.Mutex{},
	}
	results.StartTime = time.Now()

	var wg sync.WaitGroup

	// Concurrent operations: K-16 goroutines hitting pre-funded accounts
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(time.Now().UnixNano() + int64(idx)*7919))

			for j := 0; j < opsPerWorker; j++ {
				srcAccountIdx := idx % numAccounts
				dstAccountIdx := (idx + 1) % numAccounts

				sourceAccount := accounts[srcAccountIdx]
				destAccount := accounts[dstAccountIdx]

				// Mixed workload: 50% transfers, 30% deposits, 20% withdrawals
				workloadType := rng.Intn(100)
				var startTime time.Time
				var duration time.Duration
				var success bool
				var expectedRejection bool

				if workloadType < 50 {
					// 50% Transfers (5,000 NGN + 50 NGN fee)
					idempKey := uuid.NewString()
					startTime = time.Now()
					var firstID string
					success, firstID, expectedRejection = perfTransferWithIDOutcome(t, client, userID, sourceAccount, destAccount, "5000", idempKey)
					duration = time.Since(startTime)

					if success {
						atomic.AddInt64(&results.TotalFeesCharged, 50)
						// 5% simulated network retry with the same idempotency key
						if rng.Intn(100) < 5 {
							retryStart := time.Now()
							retryOK, retryID, retryExpectedRejection := perfTransferWithIDOutcome(t, client, userID, sourceAccount, destAccount, "5000", idempKey)
							retryDur := time.Since(retryStart)
							recordMetricOutcome(results, retryDur, retryOK, retryExpectedRejection)
							if retryOK && firstID != "" && retryID == firstID {
								atomic.AddInt64(&results.IdempotencyHits, 1)
							}
						}
					}

				} else if workloadType < 80 {
					// 30% Deposits (10,000 NGN)
					startTime = time.Now()
					success = perfDeposit(t, client, userID, destAccount, "10000")
					duration = time.Since(startTime)
					if success {
						atomic.AddInt64(&results.TotalDeposited, 10000)
					}

				} else {
					// 20% Withdrawals (3,000 NGN)
					startTime = time.Now()
					success = perfWithdraw(t, client, userID, sourceAccount, destAccount, "3000")
					duration = time.Since(startTime)
					if success {
						atomic.AddInt64(&results.TotalWithdrawn, 3000)
					}
				}

				recordMetricOutcome(results, duration, success, expectedRejection)
			}
		}(i)
	}

	wg.Wait()
	results.EndTime = time.Now()

	// ─── Analyze Results & Money Integrity ─────────────────

	report := analyzePerformanceResults(t, fmt.Sprintf("K-%d Mixed Workload", concurrency), concurrency, results)
	variance, drainDuration := validateMoneyIntegrity(t, client, accounts, initialPerAccount, results)
	report.LedgerVariance = variance
	report.SettlementDrainSeconds = drainDuration.Seconds()

	if err := writePerformanceReport("k16_go_report", report); err != nil {
		t.Errorf("write K-16 performance report: %v", err)
	}

	if variance != 0 {
		t.Errorf("Ledger integrity failure: non-zero variance of %d NGN", variance)
	}
}

func recordMetricOutcome(res *PerformanceResults, duration time.Duration, success bool, expectedRejection bool) {
	if success {
		atomic.AddInt64(&res.SuccessfulTxns, 1)
	} else if expectedRejection {
		atomic.AddInt64(&res.ExpectedRejections, 1)
	} else {
		atomic.AddInt64(&res.FailedTxns, 1)
	}
	responseTimeMs := float64(duration.Microseconds()) / 1000.0
	res.mu.Lock()
	res.ResponseTimes = append(res.ResponseTimes, responseTimeMs)
	atomic.AddInt64(&res.TotalRequests, 1)
	res.mu.Unlock()
}

// ─── Helper: Performance Metrics Analysis ─────────────────────────────

func analyzePerformanceResults(t *testing.T, label string, concurrency int, res *PerformanceResults) PerformanceReport {
	if len(res.ResponseTimes) == 0 {
		t.Fatalf("No performance data collected")
	}

	sorted := make([]float64, len(res.ResponseTimes))
	copy(sorted, res.ResponseTimes)
	sort.Float64s(sorted)

	p50 := percentile(sorted, 50)
	p95 := percentile(sorted, 95)
	p99 := percentile(sorted, 99)
	maxLat := sorted[len(sorted)-1]
	minLat := sorted[0]
	avgLat := calculateAverage(sorted)

	testDuration := res.EndTime.Sub(res.StartTime).Seconds()
	if testDuration <= 0 {
		testDuration = 0.001
	}
	throughput := float64(res.TotalRequests) / testDuration
	unexpectedRequestCount := res.TotalRequests - res.ExpectedRejections
	successRate := 0.0
	errRate := 0.0
	if unexpectedRequestCount > 0 {
		successRate = (float64(res.SuccessfulTxns) / float64(unexpectedRequestCount)) * 100
		errRate = (float64(res.FailedTxns) / float64(unexpectedRequestCount)) * 100
	}

	t.Logf("\n")
	t.Logf("╔════════════════════════════════════════════════════════════════╗")
	t.Logf("║          PERFORMANCE TEST REPORT (%-24s)   ║", label)
	t.Logf("╚════════════════════════════════════════════════════════════════╝\n")

	t.Logf("📊 LATENCY METRICS (milliseconds)")
	t.Logf("┌────────────────────────────────────────────┐")
	t.Logf("│ P50 (Median):      %7.2f ms              │", p50)
	t.Logf("│ P95 (Good):        %7.2f ms              │", p95)
	t.Logf("│ P99 (Acceptable):  %7.2f ms              │", p99)
	t.Logf("│ MAX (Outlier):     %7.2f ms              │", maxLat)
	t.Logf("│ MIN (Best):        %7.2f ms              │", minLat)
	t.Logf("│ AVG (Mean):        %7.2f ms              │", avgLat)
	t.Logf("└────────────────────────────────────────────┘\n")

	t.Logf("⚡ THROUGHPUT METRICS")
	t.Logf("┌────────────────────────────────────────────┐")
	t.Logf("│ Total Requests:    %-8d                │", res.TotalRequests)
	t.Logf("│ Req/sec:           %7.2f                  │", throughput)
	t.Logf("│ Duration:          %7.2f seconds          │", testDuration)
	t.Logf("└────────────────────────────────────────────┘\n")

	t.Logf("✅ RELIABILITY METRICS")
	t.Logf("┌────────────────────────────────────────────┐")
	t.Logf("│ Successful Txns:   %-6d (%.2f%%)         │", res.SuccessfulTxns, successRate)
	t.Logf("│ Expected 4xx:      %-6d                  │", res.ExpectedRejections)
	t.Logf("│ Unexpected Errors: %-6d (%.2f%%)          │", res.FailedTxns, errRate)
	t.Logf("│ Idempotency Hits:  %-6d                  │", res.IdempotencyHits)
	t.Logf("└────────────────────────────────────────────┘\n")

	p50Pass := p50 <= provisionalP50TargetMs
	p95Pass := p95 <= provisionalP95TargetMs
	p99Pass := p99 <= provisionalP99TargetMs
	errorRatePass := errRate <= provisionalErrorRateTarget

	t.Logf("🎯 PROVISIONAL OBJECTIVE COMPARISON (report-only)")
	t.Logf("┌────────────────────────────────────────────────────────┐")
	t.Logf("│ P50 <= %.0fms:         %s (%7.2f ms)            %s │", provisionalP50TargetMs, statusEmoji(p50Pass), p50, statusSymbol(p50Pass))
	t.Logf("│ P95 <= %.0fms:         %s (%7.2f ms)            %s │", provisionalP95TargetMs, statusEmoji(p95Pass), p95, statusSymbol(p95Pass))
	t.Logf("│ P99 <= %.0fms:         %s (%7.2f ms)            %s │", provisionalP99TargetMs, statusEmoji(p99Pass), p99, statusSymbol(p99Pass))
	t.Logf("│ Unexpected errors <= %.1f%%: %s (%6.2f%%)          %s │", provisionalErrorRateTarget, statusEmoji(errorRatePass), errRate, statusSymbol(errorRatePass))
	t.Logf("│ Throughput observed: %7.2f req/s (no target configured) │", throughput)
	t.Logf("└────────────────────────────────────────────────────────┘\n")

	allPass := p50Pass && p95Pass && p99Pass && errorRatePass
	if allPass {
		t.Logf("✅ RESULT: Measurements are within the provisional local objectives\n")
	} else {
		t.Logf("⚠️  RESULT: One or more provisional local objectives were exceeded\n")
	}

	return PerformanceReport{
		TestName:           label,
		Timestamp:          time.Now().UTC().Format(time.RFC3339),
		TargetURL:          baseURL,
		Concurrency:        concurrency,
		TotalRequests:      res.TotalRequests,
		SuccessfulTxns:     res.SuccessfulTxns,
		FailedTxns:         res.FailedTxns,
		ExpectedRejections: res.ExpectedRejections,
		IdempotencyHits:    res.IdempotencyHits,
		DurationSeconds:    testDuration,
		ThroughputRPS:      throughput,
		SuccessRatePct:     successRate,
		ErrorRatePct:       errRate,
		LatencyMs: map[string]float64{
			"p50": p50, "p95": p95, "p99": p99, "max": maxLat, "min": minLat, "avg": avgLat,
		},
		SLOPass: map[string]bool{
			"p50_le_100ms":    p50Pass,
			"p95_le_500ms":    p95Pass,
			"p99_le_1000ms":   p99Pass,
			"error_le_0_1pct": errorRatePass,
		},
		AllSLOsMet: allPass,
	}
}

// ─── Validate Money Integrity ───────────────────────────────────────────

func validateMoneyIntegrity(t *testing.T, client *http.Client, accounts []string, initialPerAccount int64, res *PerformanceResults) (int64, time.Duration) {
	t.Logf("\n🔐 VALIDATING MONEY INTEGRITY (Double-Entry Ledger Check)")
	t.Logf("┌─────────────────────────────────────────────────────────┐")

	totalInitial := initialPerAccount * int64(len(accounts))
	expectedTotal := totalInitial + res.TotalDeposited - res.TotalWithdrawn - res.TotalFeesCharged

	// A 202 means accepted, not posted; measure the drain after load stops.
	drainStarted := time.Now()
	var totalActual int64
	var totalHeld int64
	var haveCompleteSnapshot bool
	var lastReadFailures int
	deadline := drainStarted.Add(time.Duration(envInt("PERF_SETTLEMENT_DRAIN_TIMEOUT_SECONDS", 300)) * time.Second)
	settled := false
	for {
		snapshotActual := int64(0)
		snapshotHeld := int64(0)
		readFailures := 0
		for _, acctID := range accounts {
			avail, held, _, ok := fetchAccountBalance(client, acctID)
			if !ok {
				readFailures++
				continue
			}
			snapshotActual += avail
			snapshotHeld += held
		}
		lastReadFailures = readFailures
		if readFailures == 0 {
			totalActual = snapshotActual
			totalHeld = snapshotHeld
			haveCompleteSnapshot = true
			if totalActual+totalHeld == expectedTotal && totalHeld == 0 {
				settled = true
				break
			}
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}

	totalLedger := totalActual + totalHeld
	variance := expectedTotal - totalLedger
	drainDuration := time.Since(drainStarted)
	if !haveCompleteSnapshot {
		t.Errorf("could not read a complete balance snapshot for all %d accounts", len(accounts))
		variance = expectedTotal
	}

	t.Logf("│ Initial Seeded:   %12d NGN (%d accts × %d)", totalInitial, len(accounts), initialPerAccount)
	t.Logf("│ + Deposits:       %12d NGN", res.TotalDeposited)
	t.Logf("│ - Withdrawals:    %12d NGN", res.TotalWithdrawn)
	t.Logf("│ - Transfer Fees:  %12d NGN", res.TotalFeesCharged)
	t.Logf("├─────────────────────────────────────────────────────────┤")
	t.Logf("│ Expected Ledger:  %12d NGN", expectedTotal)
	t.Logf("│ Actual Available: %12d NGN", totalActual)
	t.Logf("│ Pending Held:     %12d NGN", totalHeld)
	t.Logf("│ Actual Ledger:    %12d NGN", totalLedger)
	t.Logf("│ Variance:         %12d NGN", variance)
	t.Logf("├─────────────────────────────────────────────────────────┤")
	drainStatus := "deadline reached"
	if settled {
		drainStatus = "settled"
	}
	t.Logf("│ Settlement drain: %12.2f seconds (%s)", drainDuration.Seconds(), drainStatus)
	if lastReadFailures > 0 {
		t.Logf("│ Balance reads failed in final snapshot: %d / %d", lastReadFailures, len(accounts))
	}

	if variance == 0 {
		t.Logf("│ ✅ PERFECT LEDGER BALANCE - Zero variance")
	} else {
		t.Logf("│ ❌ LEDGER MISMATCH - %d NGN unaccounted for!", variance)
	}
	t.Logf("└─────────────────────────────────────────────────────────┘\n")

	return variance, drainDuration
}

func fetchAccountBalance(client *http.Client, acctID string) (avail int64, held int64, ledger int64, ok bool) {
	resp, err := client.Get(baseURL + "/v1/account/" + acctID + "/balances")
	if err != nil {
		return 0, 0, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, 0, 0, false
	}

	var balList []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&balList); err != nil || len(balList) == 0 {
		return 0, 0, 0, false
	}
	var availOK, heldOK, ledgerOK bool
	avail, availOK = parseWholeAmount(balList[0]["available_balance"])
	held, heldOK = parseWholeAmount(balList[0]["held_balance"])
	ledger, ledgerOK = parseWholeAmount(balList[0]["ledger_balance"])
	if !availOK || !heldOK || !ledgerOK {
		return 0, 0, 0, false
	}
	return avail, held, ledger, true
}

func parseWholeAmount(obj interface{}) (int64, bool) {
	m, ok := obj.(map[string]interface{})
	if !ok {
		return 0, false
	}
	amountStr, ok := m["amount"].(string)
	if !ok {
		return 0, false
	}
	parts := strings.Split(amountStr, ".")
	if len(parts) == 0 {
		return 0, false
	}
	val, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, false
	}
	return val, true
}

func writePerformanceReport(name string, report PerformanceReport) error {
	dir := performanceResultsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	jsonBytes, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), jsonBytes, 0o644); err != nil {
		return err
	}
	md := fmt.Sprintf(`# %s

- **Timestamp**: %s
- **Target**: %s
- **Concurrency**: %d
- **Requests**: %d (%d successful, %d unexpected errors, %d expected business rejections, %d idempotency retries)
- **Duration**: %.2fs
- **Throughput**: %.2f req/s
- **Error Rate**: %.3f%%
- **Ledger Variance**: %d NGN
- **Settlement Drain Time**: %.2f seconds

| Metric | Value | Provisional objective | Observation |
|---|---:|---|---|
| P50 Latency | %.2f ms | <= 100 ms | %s |
| P95 Latency | %.2f ms | <= 500 ms | %s |
| P99 Latency | %.2f ms | <= 1000 ms | %s |
| Unexpected Error Rate | %.3f%% | <= 0.1%% | %s |
| Throughput | %.2f req/s | Informational | — |
`,
		report.TestName,
		report.Timestamp,
		report.TargetURL,
		report.Concurrency,
		report.TotalRequests, report.SuccessfulTxns, report.FailedTxns, report.ExpectedRejections, report.IdempotencyHits,
		report.DurationSeconds,
		report.ThroughputRPS,
		report.ErrorRatePct,
		report.LedgerVariance,
		report.SettlementDrainSeconds,
		report.LatencyMs["p50"], statusSymbol(report.SLOPass["p50_le_100ms"]),
		report.LatencyMs["p95"], statusSymbol(report.SLOPass["p95_le_500ms"]),
		report.LatencyMs["p99"], statusSymbol(report.SLOPass["p99_le_1000ms"]),
		report.ErrorRatePct, statusSymbol(report.SLOPass["error_le_0_1pct"]),
		report.ThroughputRPS,
	)
	return os.WriteFile(filepath.Join(dir, name+".md"), []byte(md), 0o644)
}

// ─── Utility Functions ─────────────────────────────────────────────────

func percentile(data []float64, p float64) float64 {
	if len(data) == 0 {
		return 0
	}
	index := int(float64(len(data)) * p / 100)
	if index >= len(data) {
		index = len(data) - 1
	}
	return data[index]
}

func calculateAverage(data []float64) float64 {
	if len(data) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range data {
		sum += v
	}
	return sum / float64(len(data))
}

func statusEmoji(pass bool) string {
	if pass {
		return "✅"
	}
	return "❌"
}

func statusSymbol(pass bool) string {
	if pass {
		return "WITHIN"
	}
	return "ABOVE"
}

// ─── Performance Test Operations ───────────────────────────────────────

func setupPerformanceTest(t testing.TB, client *http.Client) {
	resp, err := client.Get(baseURL + "/v1/healthz")
	if err != nil {
		t.Skipf("Server not running at %s: %v", baseURL, err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Skipf("Server health check returned %d at %s", resp.StatusCode, baseURL)
	}
	t.Logf("✓ Server running at %s", baseURL)
}

func createPerfUser(t testing.TB, client *http.Client, prefix string) string {
	uid := uuid.NewString()[:8]
	userPayload := map[string]interface{}{
		"external_ref": fmt.Sprintf("%s_%s", prefix, uid),
		"full_name":    "Performance Test User",
		"email":        fmt.Sprintf("%s_%s@test.com", prefix, uid),
		"status":       "active",
	}
	userBody, _ := json.Marshal(userPayload)
	resp, err := client.Post(baseURL+"/v1/create/user", "application/json", bytes.NewBuffer(userBody))
	if err != nil {
		t.Fatalf("createPerfUser failed: %v", err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("createPerfUser failed: %d - %s", resp.StatusCode, string(body))
	}

	var respData map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&respData)
	resp.Body.Close()
	return respData["id"].(string)
}

func createPerfAccount(t testing.TB, client *http.Client, userID string, acctPrefix string) string {
	acctPayload := map[string]interface{}{
		"customer_id":        userID,
		"external_ref":       fmt.Sprintf("acct_%s", uuid.NewString()[:8]),
		"account_number":     fmt.Sprintf("%s%s", acctPrefix, uuid.NewString()[:6]),
		"account_type":       "customer",
		"currency_code":      "NGN",
		"status":             "active",
		"ledger_normal_side": "credit",
	}
	acctBody, _ := json.Marshal(acctPayload)
	resp, err := client.Post(baseURL+"/v1/create/account", "application/json", bytes.NewBuffer(acctBody))
	if err != nil {
		t.Fatalf("createPerfAccount failed: %v", err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("createPerfAccount failed: %d - %s", resp.StatusCode, string(body))
	}

	var respData map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&respData)
	resp.Body.Close()
	return respData["id"].(string)
}

func depositToPerfAccount(t testing.TB, client *http.Client, userID string, acctID string, amount string) {
	depositPayload := map[string]interface{}{
		"provider":               "paystack",
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"destination_account_id": acctID,
		"currency_code":          "NGN",
		"amount":                 amount,
		"fee_amount":             "0",
		"source_system":          "perf_test",
		"description":            "perf test deposit",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	depositBody, _ := json.Marshal(depositPayload)
	resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depositBody))
	if err != nil {
		t.Fatalf("depositToPerfAccount failed: %v", err)
	}
	if resp.StatusCode != 202 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("depositToPerfAccount failed: %d - %s", resp.StatusCode, string(body))
	}
	resp.Body.Close()

	// Wait for balance to update (async via Kafka -> LISTEN/NOTIFY -> Postgres)
	expectedAmount, _ := strconv.ParseInt(amount, 10, 64)
	maxRetries := 1200 // up to 60s
	for i := 0; i < maxRetries; i++ {
		avail, _, _, ok := fetchAccountBalance(client, acctID)
		if ok && avail >= expectedAmount {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("depositToPerfAccount timed out waiting for %d NGN on account %s", expectedAmount, acctID)
}

func perfTransferWithID(t testing.TB, client *http.Client, userID string, sourceAcct string, destAcct string, amount string, idempKey string) (bool, string) {
	ok, id, _ := perfTransferWithIDOutcome(t, client, userID, sourceAcct, destAcct, amount, idempKey)
	return ok, id
}

func perfTransferWithIDOutcome(t testing.TB, client *http.Client, userID string, sourceAcct string, destAcct string, amount string, idempKey string) (bool, string, bool) {
	tfrPayload := map[string]interface{}{
		"idempotency_key_id":     idempKey,
		"customer_id":            userID,
		"source_account_id":      sourceAcct,
		"destination_account_id": destAcct,
		"currency_code":          "NGN",
		"amount":                 amount,
		"fee_amount":             "50",
		"source_system":          "perf",
		"description":            "perf test transfer",
	}
	tfrBody, _ := json.Marshal(tfrPayload)
	resp, err := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(tfrBody))
	if err != nil {
		t.Logf("Transfer request error: %v", err)
		return false, "", false
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		msg := string(body)
		expectedRejection := isExpectedTransferRejection(resp.StatusCode, []byte(msg))
		if len(msg) > 120 {
			msg = msg[:120]
		}
		if !expectedRejection {
			t.Logf("Transfer failed (%d): %s", resp.StatusCode, msg)
		}
		return false, "", expectedRejection
	}

	var resObj map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&resObj)
	id, _ := resObj["id"].(string)
	return true, id, false
}

func isExpectedTransferRejection(statusCode int, body []byte) bool {
	return statusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(string(body)), "insufficient funds")
}

func perfDeposit(t testing.TB, client *http.Client, userID string, acctID string, amount string) bool {
	depositPayload := map[string]interface{}{
		"provider":               "paystack",
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"destination_account_id": acctID,
		"currency_code":          "NGN",
		"amount":                 amount,
		"fee_amount":             "0",
		"source_system":          "perf",
		"description":            "perf test deposit",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	depositBody, _ := json.Marshal(depositPayload)
	resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depositBody))
	if err != nil {
		t.Logf("Deposit request error: %v", err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(resp.Body)
		msg := string(body)
		if len(msg) > 120 {
			msg = msg[:120]
		}
		t.Logf("Deposit returned unexpected status (%d): %s", resp.StatusCode, msg)
	}
	return resp.StatusCode == 202
}

func perfWithdraw(t testing.TB, client *http.Client, userID string, srcAcctID string, dstAcctID string, amount string) bool {
	withdrawPayload := map[string]interface{}{
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"source_account_id":      srcAcctID,
		"destination_account_id": dstAcctID,
		"currency_code":          "NGN",
		"amount":                 amount,
		"fee_amount":             "0",
		"source_system":          "perf",
		"description":            "perf test withdraw",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	withdrawBody, _ := json.Marshal(withdrawPayload)
	resp, err := client.Post(baseURL+"/v1/account/withdraw", "application/json", bytes.NewBuffer(withdrawBody))
	if err != nil {
		t.Logf("Withdrawal request error: %v", err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		msg := string(body)
		if len(msg) > 120 {
			msg = msg[:120]
		}
		t.Logf("Withdrawal failed (%d): %s", resp.StatusCode, msg)
	}
	return resp.StatusCode < 400
}
