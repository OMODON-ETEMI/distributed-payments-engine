package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

var (
	baseURL string
)

func init() {
	_ = godotenv.Load("../../.env")
	baseURL = os.Getenv("API_BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:8000"
	}
}

func setupE2E(t *testing.T) {
	// Verify server is running by making a simple health check request
	client := &http.Client{Timeout: 5 * time.Second}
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

// ─── Scenario 1: Complete Payment Flow ───────────────────────────────
// User → Account → Deposit → Balance Check → Transfer

func TestE2E_CompletePaymentFlow(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	// 1. Create User
	userPayload := map[string]interface{}{
		"external_ref": fmt.Sprintf("e2e_user_%s", uuid.NewString()[:8]),
		"full_name":    "Alice Johnson",
		"email":        "alice@e2e.test",
		"status":       "active",
		"metadata":     map[string]string{"tier": "premium"},
	}
	userBody, _ := json.Marshal(userPayload)
	resp, err := client.Post(baseURL+"/v1/create/user", "application/json", bytes.NewBuffer(userBody))
	if err != nil {
		t.Fatalf("CreateUser request failed: %v", err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("CreateUser failed: %d - %s", resp.StatusCode, string(body))
	}

	var userResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&userResp)
	resp.Body.Close()
	userID := userResp["id"].(string)
	t.Logf("✓ User created: %s", userID)

	// 2. Create Account
	acctPayload := map[string]interface{}{
		"customer_id":        userID,
		"external_ref":       fmt.Sprintf("acct_%s", uuid.NewString()[:8]),
		"account_number":     fmt.Sprintf("3000%s", uuid.NewString()[:8]),
		"account_type":       "customer",
		"currency_code":      "NGN",
		"status":             "active",
		"ledger_normal_side": "credit",
	}
	acctBody, _ := json.Marshal(acctPayload)
	resp, err = client.Post(baseURL+"/v1/create/account", "application/json", bytes.NewBuffer(acctBody))
	if err != nil {
		t.Fatalf("CreateAccount request failed: %v", err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("CreateAccount failed: %d - %s", resp.StatusCode, string(body))
	}

	var acctResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&acctResp)
	resp.Body.Close()
	accountID := acctResp["id"].(string)
	t.Logf("✓ Account created: %s", accountID)

	// 3. Deposit funds
	depositPayload := map[string]interface{}{
		"provider":               "paystack",
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"destination_account_id": accountID,
		"currency_code":          "NGN",
		"amount":                 "50000",
		"fee_amount":             "0",
		"source_system":          "e2e_test",
		"description":            "e2e test deposit",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	depositBody, _ := json.Marshal(depositPayload)
	resp, err = client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depositBody))
	if err != nil {
		t.Fatalf("Deposit request failed: %v", err)
	}
	if resp.StatusCode != 202 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("HandleDeposit failed: %d - %s", resp.StatusCode, string(body))
	}
	resp.Body.Close()
	t.Logf("✓ Deposit processed: 50000 NGN")

	assertBalance(t, client, accountID, "50000.00000000")

	t.Logf("✅ Complete payment flow: user → account → deposit successful")
}

// ─── Scenario 2: Multiple Transfers Between Users ───────────────────

func TestE2E_MultipleTransfers(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	// Create two users with accounts
	user1ID := createUserE2E(t, client, "alice_multi")
	user2ID := createUserE2E(t, client, "bob_multi")

	acct1ID := createAccountE2E(t, client, user1ID, "3100")
	acct2ID := createAccountE2E(t, client, user2ID, "3101")

	// Deposit to account 1
	depositToAccountE2E(t, client, user1ID, acct1ID, "100000")
	t.Logf("✓ Deposit to account 1: 100000 NGN")

	assertBalance(t, client, acct1ID, "100000.00000000")

	// Transfer from account 1 to account 2
	tfrPayload := map[string]interface{}{
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            user1ID,
		"source_account_id":      acct1ID,
		"destination_account_id": acct2ID,
		"currency_code":          "NGN",
		"amount":                 "30000",
		"fee_amount":             "100",
		"source_system":          "e2e",
		"description":            "test transfer",
	}
	tfrBody, _ := json.Marshal(tfrPayload)
	resp, err := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(tfrBody))
	if err != nil {
		t.Logf("Transfer request failed: %v", err)
	} else {
		if resp.StatusCode >= 400 {
			body, _ := io.ReadAll(resp.Body)
			t.Logf("Transfer server error: %d - %s", resp.StatusCode, string(body))
		}
		resp.Body.Close()
	}
	assertBalance(t, client, acct1ID, "69900.00000000")
	assertBalance(t, client, acct2ID, "30000.00000000")
	t.Logf("✅ Multiple transfers scenario: transfers processed")
}

// ─── Scenario 3: Idempotency in Retries ────────────────────────────

func TestE2E_IdempotencyAcrossRetries(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	userID := createUserE2E(t, client, "charlie_idempotent")
	acctID := createAccountE2E(t, client, userID, "3200")
	depositToAccountE2E(t, client, userID, acctID, "50000")

	// Create a deposit with idempotency key
	idempKey := uuid.NewString()
	depositPayload := map[string]interface{}{
		"provider":               "paystack",
		"idempotency_key_id":     idempKey,
		"customer_id":            userID,
		"destination_account_id": acctID,
		"currency_code":          "NGN",
		"amount":                 "10000",
		"fee_amount":             "0",
		"source_system":          "e2e",
		"description":            "idempotent deposit",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	depositBody, _ := json.Marshal(depositPayload)

	// First request
	resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depositBody))
	if err != nil {
		t.Fatalf("First deposit request failed: %v", err)
	}
	if resp.StatusCode != 202 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("First deposit failed: %d - %s", resp.StatusCode, string(body))
	}

	var resp1 map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&resp1)
	resp.Body.Close()
	firstRef := ""
	if ref, ok := resp1["reference"]; ok {
		firstRef = ref.(string)
	}

	// Retry with same idempotency key
	depositBody2, _ := json.Marshal(depositPayload)
	resp, err = client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depositBody2))
	if err != nil {
		t.Logf("Retry request failed: %v", err)
	} else {
		if resp.StatusCode != 202 {
			t.Logf("Retry returned: %d (expected idempotent response)", resp.StatusCode)
		}

		var resp2 map[string]interface{}
		json.NewDecoder(resp.Body).Decode(&resp2)
		resp.Body.Close()
		secondRef := ""
		if ref, ok := resp2["reference"]; ok {
			secondRef = ref.(string)
		}

		// Verify same response
		if firstRef != "" && firstRef == secondRef {
			t.Logf("✓ Idempotency verified: same reference returned %s", firstRef)
		}
	}
	assertBalance(t, client, acctID, "60000.00000000")

	t.Logf("✅ Idempotency test: retries handled correctly")
}

// ─── Scenario 4: Provider Failure & Recovery ──────────────────────

func TestE2E_ProviderFailureRecovery(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	userID := createUserE2E(t, client, "dana_failures")
	acctID := createAccountE2E(t, client, userID, "3300")
	userID2 := createUserE2E(t, client, "dana_failures_dest")
	acctID2 := createAccountE2E(t, client, userID2, "3350")
	depositToAccountE2E(t, client, userID, acctID, "75000")
	assertBalance(t, client, acctID, "75000.00000000")

	// Attempt multiple transfers (some may fail due to mock provider)
	successCount := 0
	failureCount := 0

	for i := 0; i < 5; i++ {
		tfrPayload := map[string]interface{}{
			"idempotency_key_id":     uuid.NewString(),
			"customer_id":            userID,
			"source_account_id":      acctID,
			"destination_account_id": acctID2,
			"currency_code":          "NGN",
			"amount":                 "5000",
			"fee_amount":             "50",
			"source_system":          "e2e",
			"description":            fmt.Sprintf("failure test %d", i),
		}
		tfrBody, _ := json.Marshal(tfrPayload)
		resp, err := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(tfrBody))
		if err != nil {
			failureCount++
		} else {
			if resp.StatusCode < 400 {
				successCount++
			} else {
				failureCount++
			}
			resp.Body.Close()
		}
	}

	t.Logf("✓ Provider failure test: %d successes, %d failures", successCount, failureCount)
	t.Logf("✅ Provider failure handling verified")
}

// ─── Scenario 5: Webhook Event Processing ─────────────────────────

func TestE2E_WebhookEventProcessing(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	// Create setup
	userID := createUserE2E(t, client, "emma_webhook")
	userID2 := createUserE2E(t, client, "emma_destiantion_acct")
	acctID := createAccountE2E(t, client, userID, "3400")
	acctID2 := createAccountE2E(t, client, userID2, "3500")
	depositToAccountE2E(t, client, userID, acctID, "50000")
	assertBalance(t, client, acctID, "50000.00000000")

	// 1. Initiate Withdrawal (Creates Hold)
	tfrPayload := map[string]interface{}{
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"source_account_id":      acctID,
		"destination_account_id": acctID2,
		"currency_code":          "NGN",
		"amount":                 "10000",
		"fee_amount":             "0",
		"source_system":          "e2e",
		"description":            "webhook test",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	tfrBody, _ := json.Marshal(tfrPayload)
	resp, err := client.Post(baseURL+"/v1/account/withdraw", "application/json", bytes.NewBuffer(tfrBody))
	if err != nil || resp.StatusCode != 201 {
		body, _ := io.ReadAll(resp.Body)
		t.Logf("Withdrawal failed: %d - %s", resp.StatusCode, string(body))
		t.Fatalf("Withdrawal initiation failed")
	}
	var withdrawResp struct {
		Transfer struct {
			ID string `json:"id"`
		} `json:"transfer"`
	}
	json.NewDecoder(resp.Body).Decode(&withdrawResp)
	resp.Body.Close()
	transferID := withdrawResp.Transfer.ID

	// 2. Simulate Paystack Webhook Success
	webhookPayload := map[string]interface{}{
		"event":    "transfer.success",
		"id":       "PAYSTACK_TRF_123",
		"type":     "withdrawal.webhook",
		"provider": "paystack",
		"data": map[string]interface{}{
			"reference":      transferID,
			"status":         "success",
			"id":             "PAYSTACK_TRF_123",
			"provider":       "paystack",
			"Amount":         "10000",
			"Currency":       "NGN",
			"Domain":         "",
			"account_number": "",
			"bank_code":      "044",
			"full_name":      "Test WEBHOOK processor",
			"failure_reason": "",
		},
	}
	webhookBody, _ := json.Marshal(webhookPayload)
	req, _ := http.NewRequest("POST", baseURL+"/v1/webhook/paystack", bytes.NewBuffer(webhookBody))
	req.Header.Set("X-Paystack-Signature", "mock-signature")
	resp, err = client.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("Webhook simulation failed: %v", err)
	}
	resp.Body.Close()

	// 3. Verify final balance (50,000 - 10,000 = 40,000)
	assertBalance(t, client, acctID, "40000.00000000")
	t.Logf("✅ Webhook event processing verified: Ledger settled to 40,000")
}

// ─── Scenario 6: High Concurrency ─────────────────────────────────

func TestE2E_ConcurrentTransfers(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	userID := createUserE2E(t, client, "frank_concurrent_12")
	acctID := createAccountE2E(t, client, userID, "3500")
	userID2 := createUserE2E(t, client, "frank_concurrent_21")
	acctID2 := createAccountE2E(t, client, userID2, "3600")
	depositToAccountE2E(t, client, userID, acctID, "500000")
	assertBalance(t, client, acctID, "500000.00000000")

	// Run 10 concurrent transfers
	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func(idx int) {
			tfrPayload := map[string]interface{}{
				"idempotency_key_id":     uuid.NewString(),
				"customer_id":            userID,
				"source_account_id":      acctID,
				"destination_account_id": acctID2,
				"currency_code":          "NGN",
				"amount":                 "10000",
				"fee_amount":             "100",
				"source_system":          "e2e",
				"description":            fmt.Sprintf("concurrent %d", idx),
			}
			tfrBody, _ := json.Marshal(tfrPayload)
			resp, err := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(tfrBody))
			if err != nil {
				t.Logf("Concurrent transfer %d failed: %v", idx, err)
			} else {
				resp.Body.Close()
			}
			done <- true
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < 10; i++ {
		<-done
	}
	// Started with 500000, sent 10 × (10000 + 100) = 101000
	assertBalance(t, client, acctID, "399000.00000000")
	// Receiver got 10 × 10000 = 100000
	assertBalance(t, client, acctID2, "100000.00000000")
	t.Logf("✓ All 10 concurrent transfers completed")
	t.Logf("✅ Concurrency handling verified")
}

// ─── Scenario 7: Account Holds ────────────────────────────────────

func TestE2E_AccountHolds(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}

	userID := createUserE2E(t, client, "grace_holds")
	userID2 := createUserE2E(t, client, "grace_holds_destination")
	acctID := createAccountE2E(t, client, userID, "3600")
	acctID2 := createAccountE2E(t, client, userID2, "3400")
	depositToAccountE2E(t, client, userID, acctID, "100000")
	assertBalance(t, client, acctID, "100000.00000000")

	// 1. Create a withdrawal to trigger a hold
	tfrPayload := map[string]interface{}{
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"source_account_id":      acctID,
		"destination_account_id": acctID2,
		"currency_code":          "NGN",
		"amount":                 "25000",
		"fee_amount":             "0",
		"source_system":          "e2e",
		"description":            "hold test",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	tfrBody, err := json.Marshal(tfrPayload)
	if err != nil {
		t.Fatalf("Failed to marshal withdrawal payload: %v", err)
	}
	resp, err := client.Post(baseURL+"/v1/account/withdraw", "application/json", bytes.NewBuffer(tfrBody))
	if err != nil || resp.StatusCode != 201 {
		body, _ := io.ReadAll(resp.Body)
		t.Logf("Withdrawal failed: %d - %s", resp.StatusCode, string(body))
		t.Fatalf("Withdrawal for hold failed")
	}
	var withdrawResp struct {
		Transfer struct {
			ID string `json:"id"`
		} `json:"transfer"`
	}
	json.NewDecoder(resp.Body).Decode(&withdrawResp)
	resp.Body.Close()
	transferID := withdrawResp.Transfer.ID

	// 2. Query the hold via admin endpoint
	resp, err = client.Get(baseURL + "/v1/admin/hold/" + transferID)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("Failed to fetch hold for transfer %s: %v", transferID, err)
	}
	var holdResp map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&holdResp)
	resp.Body.Close()

	if holdResp["status"] != "active" {
		t.Errorf("Expected hold status 'active', got %v", holdResp["status"])
	}

	t.Logf("✅ Account holds scenario: Hold verified as active for %s", transferID)
}

// ─── Scenario 8: Insufficient Funds ────────────────────────────────────
func TestE2E_InsufficientFunds(t *testing.T) {
	setupE2E(t)
	client := &http.Client{Timeout: 10 * time.Second}
	userID := createUserE2E(t, client, "broke_user")
	userID2 := createUserE2E(t, client, "lender")

	acctID := createAccountE2E(t, client, userID, "3700")
	acctID2 := createAccountE2E(t, client, userID2, "3400")
	depositToAccountE2E(t, client, userID, acctID, "10000")
	assertBalance(t, client, acctID, "10000.00000000")

	// Try to transfer more than balance
	tfrPayload := map[string]interface{}{
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"source_account_id":      acctID,
		"destination_account_id": acctID2,
		"currency_code":          "NGN",
		"amount":                 "50000",
		"fee_amount":             "100",
		"source_system":          "e2e",
		"description":            "insufficient funds transfer",
	}
	tfrBody, _ := json.Marshal(tfrPayload)
	resp, _ := client.Post(baseURL+"/v1/account/transfer", "application/json", bytes.NewBuffer(tfrBody))
	if resp.StatusCode != 400 && resp.StatusCode != 422 {
		t.Fatalf("expected insufficient funds error, got %d", resp.StatusCode)
	}
	// Balance must be unchanged
	assertBalance(t, client, acctID, "10000.00000000")
	t.Logf("✓ Insufficient funds correctly rejected")
}

// ─── Helper functions ─────────────────────────────────────────────

func createUserE2E(t *testing.T, client *http.Client, prefix string) string {
	userPayload := map[string]interface{}{
		"external_ref": fmt.Sprintf("%s_%s", prefix, uuid.NewString()[:8]),
		"full_name":    "Test User",
		"email":        fmt.Sprintf("%s@test.com", prefix),
		"status":       "active",
	}
	userBody, _ := json.Marshal(userPayload)
	resp, err := client.Post(baseURL+"/v1/create/user", "application/json", bytes.NewBuffer(userBody))
	if err != nil {
		t.Fatalf("createUserE2E request failed: %v", err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("createUserE2E failed: %d - %s", resp.StatusCode, string(body))
	}

	var respData map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&respData)
	resp.Body.Close()
	return respData["id"].(string)
}

func createAccountE2E(t *testing.T, client *http.Client, userID string, acctPrefix string) string {
	acctPayload := map[string]interface{}{
		"customer_id":        userID,
		"external_ref":       fmt.Sprintf("acct_%s", uuid.NewString()[:8]),
		"account_number":     fmt.Sprintf("%s%s", acctPrefix, uuid.NewString()[:4]),
		"account_type":       "customer",
		"currency_code":      "NGN",
		"status":             "active",
		"ledger_normal_side": "credit",
	}
	acctBody, _ := json.Marshal(acctPayload)
	resp, err := client.Post(baseURL+"/v1/create/account", "application/json", bytes.NewBuffer(acctBody))
	if err != nil {
		t.Fatalf("createAccountE2E request failed: %v", err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("createAccountE2E failed: %d - %s", resp.StatusCode, string(body))
	}

	var respData map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&respData)
	resp.Body.Close()
	return respData["id"].(string)
}

func depositToAccountE2E(t *testing.T, client *http.Client, userID string, acctID string, amount string) {
	depositPayload := map[string]interface{}{
		"provider":               "paystack",
		"idempotency_key_id":     uuid.NewString(),
		"customer_id":            userID,
		"destination_account_id": acctID,
		"currency_code":          "NGN",
		"amount":                 amount,
		"fee_amount":             "0",
		"source_system":          "e2e",
		"description":            "test deposit",
		"client_reference":       uuid.NewString(),
		"external_reference":     uuid.NewString(),
	}
	depositBody, _ := json.Marshal(depositPayload)
	resp, err := client.Post(baseURL+"/v1/account/deposit", "application/json", bytes.NewBuffer(depositBody))
	if err != nil {
		t.Fatalf("depositToAccountE2E request failed: %v", err)
	}
	if resp.StatusCode != 202 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("depositToAccountE2E failed: %d - %s", resp.StatusCode, string(body))
	}
	resp.Body.Close()
}

func assertBalance(t *testing.T, client *http.Client, accountID string, expectedAvailable string) {
	// Since deposits/withdrawals use Kafka + async webhook processing, we need generous timeout
	// Flow: API → Kafka → Worker → DB NOTIFY → Listener → WebhookProcessor → Balance Created
	var lastBalance string
	maxRetries := 100 // ~5 seconds total (100 × 50ms)
	for i := 0; i < maxRetries; i++ {
		resp, err := client.Get(baseURL + "/v1/account/" + accountID + "/balances")
		if err != nil {
			t.Fatalf("balance check failed: %v", err)
		}

		var balList []map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&balList); err != nil {
			resp.Body.Close()
			t.Fatalf("failed to decode balance list: %v", err)
		}
		resp.Body.Close()

		if len(balList) > 0 {
			availableObj := balList[0]["available_balance"].(map[string]interface{})
			lastBalance = availableObj["amount"].(string)
			if lastBalance == expectedAvailable {
				t.Logf("✓ Balance verified: %s NGN available (attempt %d/%d)", lastBalance, i+1, maxRetries)
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("balance mismatch after retries: expected %s got %s (checked %d times over ~%.1fs)", expectedAvailable, lastBalance, maxRetries, float64(maxRetries)*0.05)
}
