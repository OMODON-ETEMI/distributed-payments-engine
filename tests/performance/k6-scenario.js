import http from 'k6/http';
import { check, sleep, group } from 'k6';
import { Trend, Counter, Rate } from 'k6/metrics';
import { randomBytes } from 'k6/crypto';

// ─── Configuration ──────────────────────────────────────────────────────────
const BASE_URL = (__ENV.API_BASE_URL || 'http://localhost:8000').replace(/\/+$/, '');
const PROFILE = (__ENV.K6_PROFILE || 'k16').toLowerCase();
const REPORT_DIR = __ENV.REPORT_DIR || 'tests/performance/results';

// ─── Custom Metrics ─────────────────────────────────────────────────────────
const createUserMs = new Trend('op_create_user_ms', true);
const createAccountMs = new Trend('op_create_account_ms', true);
const depositAckMs = new Trend('op_deposit_ack_ms', true);
const depositE2ESettleMs = new Trend('op_deposit_e2e_settle_ms', true);
const transferMs = new Trend('op_transfer_ms', true);
const withdrawMs = new Trend('op_withdraw_ms', true);
const balanceQueryMs = new Trend('op_balance_query_ms', true);
const transferGetMs = new Trend('op_transfer_get_ms', true);
const webhookMs = new Trend('op_webhook_ms', true);
const k16RequestMs = new Trend('k16_request_ms', true);

const txSuccess = new Counter('tx_success_total');
const txFailed = new Counter('tx_failed_total');
const idempRetryHits = new Counter('idempotency_retry_total');
const opSuccessRate = new Rate('op_success_rate');

// ─── Scenario Profiles ──────────────────────────────────────────────────────
function buildScenarios() {
  switch (PROFILE) {
    case 'smoke':
      return {
        k16_mixed_workload: {
          executor: 'constant-vus',
          exec: 'k16Workload',
          vus: 4,
          duration: '10s',
        },
        user_journey: {
          executor: 'per-vu-iterations',
          exec: 'realisticUserJourney',
          vus: 2,
          iterations: 2,
          startTime: '11s',
        },
      };
    case 'journey':
      return {
        user_journey: {
          executor: 'ramping-vus',
          exec: 'realisticUserJourney',
          startVUs: 0,
          stages: [
            { duration: '10s', target: 10 },
            { duration: '25s', target: 30 },
            { duration: '15s', target: 50 },
            { duration: '10s', target: 0 },
          ],
          gracefulRampDown: '10s',
        },
      };
    case 'spike':
      return {
        spike_load: {
          executor: 'ramping-vus',
          exec: 'k16Workload',
          startVUs: 5,
          stages: [
            { duration: '10s', target: 16 },
            { duration: '15s', target: 80 },
            { duration: '15s', target: 16 },
            { duration: '5s', target: 0 },
          ],
          gracefulRampDown: '5s',
        },
      };
    case 'soak':
      return {
        soak_load: {
          executor: 'constant-vus',
          exec: 'k16Workload',
          vus: 24,
          duration: '120s',
        },
      };
    case 'all':
      return {
        k16_mixed_workload: {
          executor: 'constant-vus',
          exec: 'k16Workload',
          vus: 16,
          duration: '30s',
        },
        user_journey: {
          executor: 'ramping-vus',
          exec: 'realisticUserJourney',
          startVUs: 0,
          startTime: '32s',
          stages: [
            { duration: '10s', target: 16 },
            { duration: '20s', target: 32 },
            { duration: '10s', target: 0 },
          ],
          gracefulRampDown: '5s',
        },
        spike_burst: {
          executor: 'ramping-vus',
          exec: 'k16Workload',
          startVUs: 10,
          startTime: '75s',
          stages: [
            { duration: '5s', target: 64 },
            { duration: '10s', target: 64 },
            { duration: '5s', target: 0 },
          ],
          gracefulRampDown: '5s',
        },
      };
    case 'k16':
    default:
      return {
        k16_mixed_workload: {
          executor: 'constant-vus',
          exec: 'k16Workload',
          vus: 16,
          duration: '30s',
        },
      };
  }
}

export const options = {
  scenarios: buildScenarios(),
  setupTimeout: '120s',
  teardownTimeout: '60s',
};

// ─── Pure JS UUIDv4 Helper (no external network imports) ─────────────────────
function uuidv4() {
  const bytes = new Uint8Array(randomBytes(16));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = [];
  for (let i = 0; i < 16; i++) {
    hex.push((bytes[i] + 0x100).toString(16).substring(1));
  }
  return (
    hex[0] + hex[1] + hex[2] + hex[3] + '-' +
    hex[4] + hex[5] + '-' +
    hex[6] + hex[7] + '-' +
    hex[8] + hex[9] + '-' +
    hex[10] + hex[11] + hex[12] + hex[13] + hex[14] + hex[15]
  );
}

const JSON_HEADERS = { 'Content-Type': 'application/json' };

function createUser(prefix) {
  const uid = uuidv4().slice(0, 8);
  const payload = JSON.stringify({
    external_ref: `${prefix}_${uid}`,
    full_name: `Simulated User ${uid}`,
    email: `${prefix}_${uid}@sim.local`,
    status: 'active',
    metadata: { tier: 'gold', sim: 'k6' },
  });
  const res = http.post(`${BASE_URL}/v1/create/user`, payload, {
    headers: JSON_HEADERS,
    tags: { operation: 'create_user' },
  });
  createUserMs.add(res.timings.duration);
  const ok = check(res, { 'create_user 200': (r) => r.status === 200 });
  opSuccessRate.add(ok);
  if (!ok) {
    txFailed.add(1);
    return null;
  }
  txSuccess.add(1);
  return res.json('id');
}

function createAccount(customerId, prefix) {
  const uid = uuidv4().slice(0, 8);
  const payload = JSON.stringify({
    customer_id: customerId,
    external_ref: `acct_${prefix}_${uid}`,
    account_number: `${prefix}${uid}`.slice(0, 14),
    account_type: 'customer',
    currency_code: 'NGN',
    status: 'active',
    ledger_normal_side: 'credit',
  });
  const res = http.post(`${BASE_URL}/v1/create/account`, payload, {
    headers: JSON_HEADERS,
    tags: { operation: 'create_account' },
  });
  createAccountMs.add(res.timings.duration);
  const ok = check(res, { 'create_account 200': (r) => r.status === 200 });
  opSuccessRate.add(ok);
  if (!ok) {
    txFailed.add(1);
    return null;
  }
  txSuccess.add(1);
  return res.json('id');
}

function getAvailableBalance(accountId) {
  const res = http.get(`${BASE_URL}/v1/account/${accountId}/balances`, {
    tags: { operation: 'balance_query' },
  });
  balanceQueryMs.add(res.timings.duration);
  const ok = check(res, { 'get_balance 200': (r) => r.status === 200 });
  opSuccessRate.add(ok);
  if (!ok) return null;
  try {
    const arr = res.json();
    if (Array.isArray(arr) && arr.length > 0 && arr[0].available_balance) {
      return parseFloat(arr[0].available_balance.amount);
    }
  } catch (_) {}
  return null;
}

function waitForBalanceAtLeast(accountId, minExpected, maxWaitMs) {
  const start = Date.now();
  while (Date.now() - start < maxWaitMs) {
    const bal = getAvailableBalance(accountId);
    if (bal !== null && bal >= minExpected) {
      return Date.now() - start;
    }
    sleep(0.05);
  }
  return -1;
}

function submitDeposit(customerId, accountId, amount) {
  const payload = JSON.stringify({
    provider: 'paystack',
    idempotency_key_id: uuidv4(),
    customer_id: customerId,
    destination_account_id: accountId,
    currency_code: 'NGN',
    amount: String(amount),
    fee_amount: '0',
    source_system: 'k6_sim',
    description: 'k6 simulated deposit',
    client_reference: uuidv4(),
    external_reference: uuidv4(),
  });
  const res = http.post(`${BASE_URL}/v1/account/deposit`, payload, {
    headers: JSON_HEADERS,
    tags: { operation: 'deposit' },
  });
  depositAckMs.add(res.timings.duration);
  const ok = check(res, { 'deposit 202': (r) => r.status === 202 });
  opSuccessRate.add(ok);
  if (ok) txSuccess.add(1);
  else txFailed.add(1);
  return { ok, duration: res.timings.duration };
}

// ─── Setup: Health Check + Pre-Seeded Pool for K-16 & Peer Transfers ────────
export function setup() {
  const health = http.get(`${BASE_URL}/v1/healthz`);
  if (health.status !== 200) {
    throw new Error(`API not healthy at ${BASE_URL}/v1/healthz (status ${health.status})`);
  }

  // Create 16 pre-funded user accounts (each funded with 20,000,000 NGN)
  // so K-16 concurrent traffic never fails due to insufficient balance.
  const poolSize = 16;
  const seedDeposit = 20000000;
  const userId = createUser('k6_pool_owner');
  if (!userId) throw new Error('Failed to create setup user');

  const accounts = [];
  for (let i = 0; i < poolSize; i++) {
    const acctId = createAccount(userId, `88${String(i).padStart(2, '0')}`);
    if (!acctId) throw new Error(`Failed to create setup account ${i}`);
    const dep = submitDeposit(userId, acctId, seedDeposit);
    if (!dep.ok) throw new Error(`Failed to seed deposit for account ${i}`);
    accounts.push(acctId);
  }

  // Wait for async Kafka deposits to settle on all seeded accounts
  for (let i = 0; i < accounts.length; i++) {
    const settledIn = waitForBalanceAtLeast(accounts[i], seedDeposit, 20000);
    if (settledIn < 0) {
      throw new Error(`Timed out waiting for seed deposit on account ${accounts[i]}`);
    }
  }

  return {
    userId,
    accounts,
    seedDeposit,
  };
}

// ─── Scenario 1: K-16 Mixed Workload ─────────────────────────────────────────
export function k16Workload(data) {
  const idx = (__VU - 1) % data.accounts.length;
  const srcAcct = data.accounts[idx];
  const dstAcct = data.accounts[(idx + 1) % data.accounts.length];

  const roll = Math.random() * 100;

  if (roll < 50) {
    // 50% P2P Transfer (with 5% simulated network retry using same idempotency key)
    const idempKey = uuidv4();
    const body = JSON.stringify({
      idempotency_key_id: idempKey,
      customer_id: data.userId,
      source_account_id: srcAcct,
      destination_account_id: dstAcct,
      currency_code: 'NGN',
      amount: '5000',
      fee_amount: '50',
      source_system: 'k6_k16',
      description: 'k16 simulated P2P transfer',
    });
    const res = http.post(`${BASE_URL}/v1/account/transfer`, body, {
      headers: JSON_HEADERS,
      tags: { operation: 'transfer' },
    });
    transferMs.add(res.timings.duration);
    k16RequestMs.add(res.timings.duration);
    const ok = check(res, { 'transfer 201': (r) => r.status === 201 });
    opSuccessRate.add(ok);
    if (ok) {
      txSuccess.add(1);
      // 5% simulated client timeout retry
      if (Math.random() < 0.05) {
        const retryRes = http.post(`${BASE_URL}/v1/account/transfer`, body, {
          headers: JSON_HEADERS,
          tags: { operation: 'transfer_retry' },
        });
        transferMs.add(retryRes.timings.duration);
        const retryOk = check(retryRes, {
          'transfer idempotent retry 201': (r) => r.status === 201,
          'transfer idempotent same id': (r) => r.json('id') === res.json('id'),
        });
        opSuccessRate.add(retryOk);
        if (retryOk) idempRetryHits.add(1);
      }
    } else {
      txFailed.add(1);
    }
  } else if (roll < 80) {
    // 30% Async Deposit
    const dep = submitDeposit(data.userId, dstAcct, 10000);
    k16RequestMs.add(dep.duration);
  } else {
    // 20% Withdrawal (with external mock provider + hold reservation)
    const body = JSON.stringify({
      idempotency_key_id: uuidv4(),
      customer_id: data.userId,
      source_account_id: srcAcct,
      destination_account_id: dstAcct,
      currency_code: 'NGN',
      amount: '3000',
      fee_amount: '0',
      source_system: 'k6_k16',
      description: 'k16 simulated withdrawal',
      client_reference: uuidv4(),
      external_reference: uuidv4(),
    });
    const res = http.post(`${BASE_URL}/v1/account/withdraw`, body, {
      headers: JSON_HEADERS,
      tags: { operation: 'withdraw' },
    });
    withdrawMs.add(res.timings.duration);
    k16RequestMs.add(res.timings.duration);
    const ok = check(res, { 'withdraw 201': (r) => r.status === 201 });
    opSuccessRate.add(ok);
    if (ok) txSuccess.add(1);
    else txFailed.add(1);
  }
}

// ─── Scenario 2: Full Simulated End-User Lifecycle Journey ──────────────────
export function realisticUserJourney(data) {
  let userId;
  let acctId;
  let transferId;
  const peerAcct = data.accounts[(__VU - 1) % data.accounts.length];

  group('01_onboarding', () => {
    userId = createUser('sim_user');
    if (!userId) return;
    acctId = createAccount(userId, '70');
  });
  if (!userId || !acctId) return;

  group('02_deposit_and_async_settlement', () => {
    const depStart = Date.now();
    const dep = submitDeposit(userId, acctId, 100000);
    if (!dep.ok) return;

    const settled = waitForBalanceAtLeast(acctId, 100000, 15000);
    if (settled >= 0) {
      depositE2ESettleMs.add(Date.now() - depStart);
    }
    check(settled, { 'deposit settled via kafka': (v) => v >= 0 });
  });

  group('03_p2p_transfer_and_idempotency_retry', () => {
    const idempKey = uuidv4();
    const body = JSON.stringify({
      idempotency_key_id: idempKey,
      customer_id: userId,
      source_account_id: acctId,
      destination_account_id: peerAcct,
      currency_code: 'NGN',
      amount: '25000',
      fee_amount: '50',
      source_system: 'mobile_app',
      description: 'simulated user P2P transfer',
    });
    const res = http.post(`${BASE_URL}/v1/account/transfer`, body, {
      headers: JSON_HEADERS,
      tags: { operation: 'transfer' },
    });
    transferMs.add(res.timings.duration);
    const ok = check(res, { 'journey transfer 201': (r) => r.status === 201 });
    opSuccessRate.add(ok);
    if (!ok) {
      txFailed.add(1);
      return;
    }
    txSuccess.add(1);
    transferId = res.json('id');

    // Simulate user double-tap / network timeout retry
    const retryRes = http.post(`${BASE_URL}/v1/account/transfer`, body, {
      headers: JSON_HEADERS,
      tags: { operation: 'transfer_retry' },
    });
    transferMs.add(retryRes.timings.duration);
    const retryOk = check(retryRes, {
      'journey retry 201': (r) => r.status === 201,
      'journey retry same transfer id': (r) => r.json('id') === transferId,
    });
    opSuccessRate.add(retryOk);
    if (retryOk) idempRetryHits.add(1);

    // Fetch transfer receipt
    const getRes = http.get(`${BASE_URL}/v1/transfer/${transferId}`, {
      tags: { operation: 'get_transfer' },
    });
    transferGetMs.add(getRes.timings.duration);
    check(getRes, { 'get transfer 201': (r) => r.status === 201 });
  });

  group('04_withdrawal_and_webhook_callback', () => {
    const body = JSON.stringify({
      idempotency_key_id: uuidv4(),
      customer_id: userId,
      source_account_id: acctId,
      destination_account_id: peerAcct,
      currency_code: 'NGN',
      amount: '10000',
      fee_amount: '0',
      source_system: 'mobile_app',
      description: 'simulated user bank withdrawal',
      client_reference: uuidv4(),
      external_reference: uuidv4(),
    });
    const res = http.post(`${BASE_URL}/v1/account/withdraw`, body, {
      headers: JSON_HEADERS,
      tags: { operation: 'withdraw' },
    });
    withdrawMs.add(res.timings.duration);
    const ok = check(res, { 'journey withdraw 201': (r) => r.status === 201 });
    opSuccessRate.add(ok);
    if (!ok) {
      txFailed.add(1);
      return;
    }
    txSuccess.add(1);

    // Also test explicit webhook endpoint throughput & signature verification
    const wTransferId = res.json('transfer.id');
    const whId = `K6-WH-${uuidv4().slice(0, 8)}`;
    const whBody = JSON.stringify({
      provider: 'paystack',
      event: 'transfer.success',
      id: whId,
      type: 'withdrawal.webhook',
      data: {
        id: whId,
        reference: wTransferId,
        provider: 'paystack',
        status: 'success',
        Amount: '10000',
        Currency: 'NGN',
        bank_code: '044',
        full_name: 'Simulated User',
        failure_reason: '',
      },
    });
    const whRes = http.post(`${BASE_URL}/v1/webhook/paystack`, whBody, {
      headers: {
        'Content-Type': 'application/json',
        'X-Paystack-Signature': 'mock-signature',
      },
      tags: { operation: 'webhook' },
    });
    webhookMs.add(whRes.timings.duration);
    const whOk = check(whRes, { 'webhook 200': (r) => r.status === 200 });
    opSuccessRate.add(whOk);
  });

  group('05_final_balance_check', () => {
    // 100,000 deposited - 25,000 transfer - 50 fee - 10,000 withdrawal = 64,950 available
    const bal = getAvailableBalance(acctId);
    check(bal, {
      'final available balance == 64950 (no double charge)': (b) => b === 64950,
    });
  });

  sleep(0.1);
}

// ─── Publishable Summary Report Generator ───────────────────────────────────
function fmtMs(metric, stat) {
  if (!metric || !metric.values || metric.values[stat] === undefined) return 'N/A';
  return `${metric.values[stat].toFixed(2)} ms`;
}

function objectiveBadge(metric) {
  if (!metric || !metric.values || metric.values.med === undefined || metric.values['p(95)'] === undefined || metric.values['p(99)'] === undefined) return 'N/A';
  const { med, 'p(95)': p95, 'p(99)': p99 } = metric.values;
  return med <= 100 && p95 <= 500 && p99 <= 1000 ? 'Within objectives' : 'Missed objectives';
}

export function handleSummary(data) {
  const m = data.metrics;
  const durationSec = (data.state.testRunDurationMs / 1000).toFixed(2);
  const totalReqs = m.http_reqs ? m.http_reqs.values.count : 0;
  const rps = m.http_reqs ? m.http_reqs.values.rate.toFixed(2) : '0.00';
  const errRate = m.http_req_failed ? (m.http_req_failed.values.rate * 100).toFixed(3) : '0.000';
  const txSuccessCount = m.tx_success_total ? m.tx_success_total.values.count : 0;
  const txFailedCount = m.tx_failed_total ? m.tx_failed_total.values.count : 0;
  const checkSuccessRate = m.op_success_rate ? (m.op_success_rate.values.rate * 100).toFixed(2) : 'N/A';

  const md = [
    `# Distributed Payments Engine — k6 Benchmark Report (${PROFILE.toUpperCase()})`,
    ``,
    `- **Target URL**: \`${BASE_URL}\``,
    `- **Profile**: \`${PROFILE}\``,
    `- **Duration**: ${durationSec} s`,
    `- **Total HTTP Requests**: ${totalReqs} (${rps} req/s)`,
    `- **HTTP failure ratio**: ${errRate}% (k6 status-based metric; not an unexpected-server-error rate)`,
    `- **Operation checks passed**: ${checkSuccessRate}%`,
    `- **Tracked transaction outcomes**: ${txSuccessCount} successful, ${txFailedCount} failed`,
    `- **Idempotency Retry Verifications**: ${m.idempotency_retry_total ? m.idempotency_retry_total.values.count : 0}`,
    ``,
    `## Observed Objectives (report-only)`,
    ``,
    `No k6 thresholds are enforced. The provisional latency objective below is for the local mixed-workload profile only; per-operation numbers are informational.`,
    ``,
    `| Metric / Operation | P50 | P95 | P99 | Objective / interpretation | Observation |`,
    `|---|---:|---:|---:|---|---|`,
    `| **K-16 Mixed Workload** | ${fmtMs(m.k16_request_ms, 'med')} | ${fmtMs(m.k16_request_ms, 'p(95)')} | ${fmtMs(m.k16_request_ms, 'p(99)')} | P50<=100ms, P95<=500ms, P99<=1000ms | ${objectiveBadge(m.k16_request_ms)} |`,
    `| **CreateUser** | ${fmtMs(m.op_create_user_ms, 'med')} | ${fmtMs(m.op_create_user_ms, 'p(95)')} | ${fmtMs(m.op_create_user_ms, 'p(99)')} | Informational; no target configured | Report only |`,
    `| **CreateAccount** | ${fmtMs(m.op_create_account_ms, 'med')} | ${fmtMs(m.op_create_account_ms, 'p(95)')} | ${fmtMs(m.op_create_account_ms, 'p(99)')} | Informational; no target configured | Report only |`,
    `| **Deposit (202 Ack)** | ${fmtMs(m.op_deposit_ack_ms, 'med')} | ${fmtMs(m.op_deposit_ack_ms, 'p(95)')} | ${fmtMs(m.op_deposit_ack_ms, 'p(99)')} | Acceptance latency; not settlement time | Report only |`,
    `| **Deposit (E2E Kafka Settle)** | ${fmtMs(m.op_deposit_e2e_settle_ms, 'med')} | ${fmtMs(m.op_deposit_e2e_settle_ms, 'p(95)')} | ${fmtMs(m.op_deposit_e2e_settle_ms, 'p(99)')} | Async end-to-end | INFO |`,
    `| **Transfer (P2P + Fee)** | ${fmtMs(m.op_transfer_ms, 'med')} | ${fmtMs(m.op_transfer_ms, 'p(95)')} | ${fmtMs(m.op_transfer_ms, 'p(99)')} | Informational; no target configured | Report only |`,
    `| **Withdraw (Hold + Provider)** | ${fmtMs(m.op_withdraw_ms, 'med')} | ${fmtMs(m.op_withdraw_ms, 'p(95)')} | ${fmtMs(m.op_withdraw_ms, 'p(99)')} | Includes mock provider delay | Report only |`,
    `| **Balance Query** | ${fmtMs(m.op_balance_query_ms, 'med')} | ${fmtMs(m.op_balance_query_ms, 'p(95)')} | ${fmtMs(m.op_balance_query_ms, 'p(99)')} | Informational; no target configured | Report only |`,
    `| **Webhook Ingest** | ${fmtMs(m.op_webhook_ms, 'med')} | ${fmtMs(m.op_webhook_ms, 'p(95)')} | ${fmtMs(m.op_webhook_ms, 'p(99)')} | Informational; no target configured | Report only |`,
    ``,
  ].join('\n');

  const out = { stdout: '\n' + md + '\n' };
  out[`${REPORT_DIR}/k6_summary_${PROFILE}.json`] = JSON.stringify(data, null, 2);
  out[`${REPORT_DIR}/k6_report_${PROFILE}.md`] = md;
  return out;
}
