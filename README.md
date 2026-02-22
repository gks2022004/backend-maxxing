# Order Service (Go + Postgres + Redis)

A practical order service you can use to learn backend fundamentals while building:
- API design
- Connection pooling
- Idempotency
- Caching strategies
- Observability
- Rate limiting and auth

## Features

- `POST /v1/orders` to create orders
- `GET /v1/orders/{orderID}` to fetch orders
- JWT authentication (`Authorization: Bearer <token>`)
- Idempotent create requests with `Idempotency-Key`
- Redis-backed rate limiting per user
- Redis cache-aside for order reads
- Prometheus metrics at `/metrics`
- Health and readiness endpoints (`/healthz`, `/readyz`)

## Architecture

- API layer: `internal/api/server.go`
- Auth middleware: `internal/middleware/auth.go`
- Rate limit middleware: `internal/middleware/rate_limit.go`
- Store/data access: `internal/store/order_store.go`
- Metrics: `internal/metrics/metrics.go`
- Bootstrapping: `cmd/ordersvc/main.go`
- Schema migration: `migrations/001_init.sql`

## Quick Start

1. Start dependencies (Postgres + Redis):

```bash
make deps-up
```

2. Copy environment config:

```bash
cp .env.example .env
```

3. Export env vars (one option):

```bash
set -a
source .env
set +a
```

4. Run the service:

```bash
make run
```

Service listens on `http://localhost:8080` by default.

## API Walkthrough

### 1) Issue a token

```bash
curl -sS http://localhost:8080/v1/auth/token \
  -H 'Content-Type: application/json' \
  -d '{"user_id":"alice"}'
```

Response:

```json
{"token":"<jwt>"}
```

### 2) Create an order

```bash
TOKEN="<jwt>"

curl -i -sS http://localhost:8080/v1/orders \
  -X POST \
  -H "Authorization: Bearer ${TOKEN}" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: order-001' \
  -d '{"symbol":"AAPL","side":"BUY","quantity":10,"price_cents":18999}'
```

- First request returns `201 Created`.
- Re-sending the same request with same `Idempotency-Key` returns `200 OK` and `Idempotency-Replayed: true`.
- Reusing the same key with different payload returns `409 Conflict`.

### 3) Read an order

```bash
ORDER_ID="<uuid>"

curl -sS http://localhost:8080/v1/orders/${ORDER_ID} \
  -H "Authorization: Bearer ${TOKEN}"
```

This endpoint uses Redis cache-aside:
- Cache miss: reads from Postgres and fills Redis.
- Cache hit: serves from Redis.

## Learning Notes

### API Design

- Uses resource-oriented paths (`/v1/orders/{id}`).
- Separate auth token endpoint for local development and testing.
- Consistent JSON error envelope: `{"error":"..."}`.
- Uses HTTP semantics (`201` create, `404` not found, `409` idempotency conflict, `429` rate-limited).

### Connection Pooling

- Postgres uses `pgxpool` with tunable pool settings:
  - `PG_MIN_CONNS`
  - `PG_MAX_CONNS`
  - `PG_MAX_CONN_LIFETIME`
  - `PG_MAX_CONN_IDLE_TIME`
- Redis uses internal pooling via go-redis:
  - `REDIS_POOL_SIZE`
  - `REDIS_MIN_IDLE_CONNS`

### Idempotency

- Client must send `Idempotency-Key` for creates.
- Server hashes normalized request payload and stores `(user_id, idempotency_key, request_hash, order_id)`.
- Same key + same hash => replay existing order.
- Same key + different hash => reject with conflict.
- Uses Postgres transaction + advisory lock to avoid race bugs on concurrent retries.

### Caching Strategy

- Cache-aside read path on `GET /v1/orders/{id}`.
- Key format: `order:<user_id>:<order_id>`.
- Writes update cache after successful create/replay.
- Cache TTL controlled by `ORDER_CACHE_TTL`.

### Observability

- Prometheus metrics at `/metrics`.
- Includes:
  - request count/latency by method+route+status
  - cache hits/misses
  - rate-limit denials
  - order creations and idempotent replays
  - auth failures
- JSON structured logs with request timing.
- `/readyz` checks Postgres + Redis connectivity.

## Stretch Goal: Load Test to 10k req/s

k6 script:

```bash
k6 run loadtest/orders.js
```

Scale up toward 10k req/s:

```bash
RATE=10000 PRE_ALLOCATED_VUS=2000 MAX_VUS=10000 DURATION=60s k6 run loadtest/orders.js
```

Notes:
- 10k req/s usually requires significant local resources and DB/Redis tuning.
- Tune pool sizes and run dependencies on dedicated machines or fast containers.
- Watch `/metrics` while load runs to identify bottlenecks.

## Useful Commands

```bash
make test
make build
make deps-up
make deps-down
```

## Security Note

`/v1/auth/token` is intentionally simplified for learning. In production, replace it with real identity integration (OIDC, OAuth2, or your auth provider).
