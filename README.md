# Promotion and pricing engine

M1 bootstrap through M6 versioned rules, quote replay, and cross-replica promotion claims. It starts PostgreSQL 16, two Go API replicas, and nginx. The app validates and indexes promotion rules, chooses discounts with deterministic bounded branch-and-bound search, and stores an immutable rule version with every quote. Order discounts use exact largest-remainder allocation; returns refund each line's paid amount.

`POST /quotes/{id}/redeem` reserves eligible once-per-30-days claims for 15 minutes. Send `{"confirm":true}` to mark the reservation redeemed for 30 days. Repeating a reservation for the same quote is idempotent. `POST /quotes/{id}/release` releases claims, and the background sweeper releases expired claims once a minute. Quotes only read claim state and never reserve claims.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.

## M7 harness

The isolated `/harness` module generates seeded random carts and 500 promotion rules, includes a 40-cart golden pack (8 adversarial greedy-wrong cases), and runs load, replay, allocation, rule-version, and redemption invariants against the live Compose stack. A separate mock-services container supplies branch, till, and customer lookups. The load run targets 200 requests per second with 30-line carts, publishes a new ruleset mid-run, and reports p50/p95/p99 latency. It restarts one API replica and PostgreSQL during load.

```sh
make harness
```

On Windows, run `bash ./harness/run.sh` from the repository root. If the default host port 8080 is already in use, set `HTTP_PORT=8081` before running. The harness state is stored in the `harness_state` Docker volume.
