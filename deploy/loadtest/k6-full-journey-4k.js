// =============================================================================
// PEMIRA 2026 - k6 Full-Journey Load & Spike Test (4,000 Peak Users - STAGING)
// =============================================================================
// Never run against production. Requires a staging backend with:
//   SERVER_ENV=development (mock login enabled) and ENABLE_TURNSTILE_VERIFY=false
//
// Note on Rate Limiting:
//   cmd/api/router.go limits /auth/mock-login to 10 req/min per IP, and
//   RateLimiter does not currently skip when RATE_LIMIT_ENABLED=false.
//   For 4,000 VU staging tests from a single load generator, either:
//     1. Configure TRUSTED_PROXIES to include the load generator IP and pass
//        -e SPOOF_CLIENT_IP=true (sends unique X-Forwarded-For per VU), OR
//     2. Temporarily raise the staging mock-login limit in router.go.
//
// Usage:
//   # 1. Ramp-up to 4,000 peak VUs (default)
//   k6 run -e API_BASE=http://localhost:8080 -e RUN_ID=$(date +%s) k6-full-journey-4k.js
//
//   # 2. Spike test (sudden jump to 4,000 VUs)
//   k6 run -e API_BASE=http://localhost:8080 -e MODE=spike k6-full-journey-4k.js
// =============================================================================
import http from 'k6/http';
import { check, group, sleep } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

const API_BASE = (__ENV.API_BASE || 'http://localhost:8080').replace(/\/+$/, '');
const RUN_ID = __ENV.RUN_ID || `${Date.now()}`;
const MAJOR = __ENV.MAJOR || 'Teknik Informatika dan Komputer';
const MODE = (__ENV.MODE || 'surge').toLowerCase(); // 'surge' | 'spike'
const SPOOF_CLIENT_IP = __ENV.SPOOF_CLIENT_IP === 'true';

export const loginFailures = new Counter('pemira_login_failures');
export const rateLimitedCount = new Counter('pemira_rate_limited_429');
export const submitSuccess = new Counter('pemira_submit_success');
export const submitRejected = new Counter('pemira_submit_rejected');
export const receiptFailures = new Counter('pemira_receipt_failures');
export const submitLatency = new Trend('pemira_submit_latency', true);
export const successRate = new Rate('pemira_success_rate');

const surgeStages = [
  { duration: '2m', target: 1000 },
  { duration: '2m', target: 2500 },
  { duration: '3m', target: 4000 },
  { duration: '5m', target: 4000 },
  { duration: '1m', target: 0 },
];

const spikeStages = [
  { duration: '30s', target: 200 },
  { duration: '30s', target: 4000 },
  { duration: '3m', target: 4000 },
  { duration: '1m', target: 0 },
];

export const options = {
  scenarios: {
    peak_voters: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: MODE === 'spike' ? spikeStages : surgeStages,
      gracefulRampDown: '30s',
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],
    'http_req_duration{expected_response:true}': ['p(95)<1500', 'p(99)<3000'],
    pemira_submit_latency: ['p(95)<1500'],
    pemira_success_rate: ['rate>0.99'],
  },
};

function buildHeaders(token, vu) {
  const h = { 'Content-Type': 'application/json' };
  if (token) {
    h.Authorization = `Bearer ${token}`;
  }
  if (SPOOF_CLIENT_IP) {
    // Spread simulated campus/home IPs across 10.x.x.x when testing behind a trusted proxy
    const octet2 = Math.floor(vu / 65536) % 256;
    const octet3 = Math.floor(vu / 256) % 256;
    const octet4 = (vu % 254) + 1;
    h['X-Forwarded-For'] = `10.${octet2}.${octet3}.${octet4}`;
  }
  return h;
}

function trackRateLimit(res) {
  if (res.status === 429) {
    rateLimitedCount.add(1);
  }
}

export default function () {
  const vu = __VU;
  const iter = __ITER;
  const email = `loadtest+${RUN_ID}-${vu}-${iter}@stu.pnj.ac.id`;
  const nim = `LT${RUN_ID}${vu}${iter}`.slice(0, 20);
  const baseHeaders = buildHeaders(null, vu);

  // 1. Public Landing Page: Fetch all chairs
  let okFlow = true;
  group('01_landing_all_chairs', () => {
    const res = http.get(`${API_BASE}/api/v1/booth/all-chairs`, {
      headers: baseHeaders,
      tags: { endpoint: 'all-chairs' },
    });
    trackRateLimit(res);
    if (!check(res, { 'all-chairs 200': (r) => r.status === 200 })) {
      okFlow = false;
    }
  });
  if (!okFlow) {
    successRate.add(false);
    sleep(1);
    return;
  }

  sleep(0.5 + Math.random());

  // 2. Voter Login (Dev Mock Login)
  let token = '';
  group('02_auth_mock_login', () => {
    const loginRes = http.post(
      `${API_BASE}/api/v1/auth/mock-login`,
      JSON.stringify({ email, nim, name: `Load Test ${vu}`, major: MAJOR }),
      { headers: baseHeaders, tags: { endpoint: 'mock-login' } }
    );
    trackRateLimit(loginRes);
    if (!check(loginRes, { 'login 200': (r) => r.status === 200 })) {
      loginFailures.add(1);
      okFlow = false;
      return;
    }
    token = loginRes.json('token') || '';
    if (!token) {
      loginFailures.add(1);
      okFlow = false;
    }
  });
  if (!okFlow) {
    successRate.add(false);
    sleep(1);
    return;
  }

  const authHeaders = buildHeaders(token, vu);

  // 3. Fetch Voter Profile (/auth/me) & Eligible Candidates (/booth/candidates)
  let votes = [];
  group('03_booth_profile_and_candidates', () => {
    const meRes = http.get(`${API_BASE}/api/v1/auth/me`, {
      headers: authHeaders,
      tags: { endpoint: 'auth-me' },
    });
    trackRateLimit(meRes);
    if (!check(meRes, { 'auth/me 200': (r) => r.status === 200 })) {
      okFlow = false;
      return;
    }

    const chairsRes = http.get(`${API_BASE}/api/v1/booth/candidates`, {
      headers: authHeaders,
      tags: { endpoint: 'booth-candidates' },
    });
    trackRateLimit(chairsRes);
    if (!check(chairsRes, { 'candidates 200': (r) => r.status === 200 })) {
      okFlow = false;
      return;
    }

    const chairs = chairsRes.json() || [];
    for (const chair of chairs) {
      // Only submit ballots for votable chairs (matches vote_service.go IsVotable check)
      if (chair.isVotable === false) {
        continue;
      }
      const candidates = chair.candidates || [];
      if (candidates.length > 0) {
        votes.push({
          chairId: chair.id,
          candidateGroupId: candidates[iter % candidates.length].id,
        });
      }
    }
    if (votes.length === 0) {
      okFlow = false;
    }
  });

  if (!okFlow) {
    successRate.add(false);
    sleep(1);
    return;
  }

  // Think time simulating student reading candidate vision/mission
  sleep(1 + Math.random() * 2);

  // 4. Submit Vote
  let receiptToken = '';
  group('04_vote_submit', () => {
    const started = Date.now();
    const voteRes = http.post(
      `${API_BASE}/api/v1/vote/submit`,
      JSON.stringify({ turnstileToken: 'loadtest-bypass', votes }),
      { headers: authHeaders, tags: { endpoint: 'vote-submit' } }
    );
    submitLatency.add(Date.now() - started);
    trackRateLimit(voteRes);

    const ok = voteRes.status === 200 || voteRes.status === 201;
    if (ok) {
      submitSuccess.add(1);
      receiptToken = voteRes.json('receiptToken') || '';
    } else {
      submitRejected.add(1);
      okFlow = false;
    }
    check(voteRes, { 'vote accepted (200/201)': () => ok });
  });

  // 5. Verify Receipt
  if (okFlow && receiptToken) {
    group('05_verify_receipt', () => {
      const rcptRes = http.get(`${API_BASE}/api/v1/vote/receipt/${encodeURIComponent(receiptToken)}`, {
        headers: baseHeaders,
        tags: { endpoint: 'vote-receipt' },
      });
      trackRateLimit(rcptRes);
      const rcptOk = check(rcptRes, {
        'receipt 200': (r) => r.status === 200,
        'receipt valid true': (r) => r.json('valid') === true,
      });
      if (!rcptOk) {
        receiptFailures.add(1);
        okFlow = false;
      }
    });
  }

  successRate.add(okFlow);
  sleep(Math.random() * 2);
}
