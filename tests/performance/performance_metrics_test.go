package performance

import (
	"sync"
	"testing"
	"time"
)

func TestExpectedTransferRejectionRequiresInsufficientFundsBadRequest(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		want       bool
	}{
		{name: "insufficient funds", statusCode: 400, body: `{"error":"insufficient funds"}`, want: true},
		{name: "other bad request", statusCode: 400, body: `{"error":"invalid account"}`},
		{name: "server error", statusCode: 500, body: `{"error":"insufficient funds"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isExpectedTransferRejection(tt.statusCode, []byte(tt.body)); got != tt.want {
				t.Fatalf("isExpectedTransferRejection() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestExpectedRejectionsAreExcludedFromUnexpectedErrorRate(t *testing.T) {
	now := time.Now()
	results := &PerformanceResults{
		ResponseTimes: make([]float64, 0, 3),
		StartTime:     now,
		EndTime:       now.Add(time.Second),
		mu:            &sync.Mutex{},
	}
	recordMetricOutcome(results, 10*time.Millisecond, false, true)
	recordMetricOutcome(results, 20*time.Millisecond, false, false)
	recordMetricOutcome(results, 30*time.Millisecond, true, false)

	report := analyzePerformanceResults(t, "metrics-test", 1, results)
	if report.ExpectedRejections != 1 || report.FailedTxns != 1 {
		t.Fatalf("expected one business rejection and one unexpected failure; got %d and %d", report.ExpectedRejections, report.FailedTxns)
	}
	if report.ErrorRatePct != 50 || report.SuccessRatePct != 50 {
		t.Fatalf("unexpected error/success rates: %.2f%% / %.2f%%", report.ErrorRatePct, report.SuccessRatePct)
	}
}
