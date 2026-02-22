import http from 'k6/http';
import { check } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const RATE = Number(__ENV.RATE || 1000);
const DURATION = __ENV.DURATION || '60s';

export const options = {
  scenarios: {
    create_orders: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: Number(__ENV.PRE_ALLOCATED_VUS || 300),
      maxVUs: Number(__ENV.MAX_VUS || 8000),
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<250'],
  },
};

export function setup() {
  const res = http.post(
    `${BASE_URL}/v1/auth/token`,
    JSON.stringify({ user_id: __ENV.LOAD_USER || 'loadtest-user' }),
    { headers: { 'Content-Type': 'application/json' } }
  );

  check(res, {
    'token status is 200': (r) => r.status === 200,
  });

  if (res.status !== 200) {
    throw new Error(`failed to obtain token: status=${res.status} body=${res.body}`);
  }

  const body = JSON.parse(res.body);
  return { token: body.token };
}

export default function (data) {
  const payload = JSON.stringify({
    symbol: 'AAPL',
    side: 'BUY',
    quantity: 10,
    price_cents: 18999,
  });

  const idempotencyKey = `${__VU}-${__ITER}-${Date.now()}`;

  const res = http.post(`${BASE_URL}/v1/orders`, payload, {
    headers: {
      Authorization: `Bearer ${data.token}`,
      'Content-Type': 'application/json',
      'Idempotency-Key': idempotencyKey,
    },
  });

  check(res, {
    'create order status is 201/200': (r) => r.status === 201 || r.status === 200,
  });
}
