# Promotion and pricing engine

This is a Go API for pricing retail carts against promotion rules. It runs behind nginx with two API replicas and PostgreSQL. Each quote stores the rule version, a trace of the pricing decision, and the amount paid for each line so it can be replayed or used for a partial return. The pricing search is deterministic and bounded; see the [design note](DESIGN.md) or its [PDF version](output/pdf/promotion-and-pricing-engine-design.pdf) for the trade-offs.

`POST /quotes/{id}/redeem` reserves eligible once-per-30-days claims for 15 minutes. Send `{"confirm":true}` to mark the reservation redeemed for 30 days. Repeating a reservation for the same quote is idempotent. `POST /quotes/{id}/release` releases claims, and the background sweeper releases expired claims once a minute. Quotes only read claim state and never reserve claims.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.

## Run the checks

The separate `/harness` module generates repeatable carts and 500 promotion rules. Its 40-cart golden pack includes eight cases where a greedy choice would give the wrong price. The harness checks replay, exact line allocations, rule changes during load, and concurrent redemptions against the running Compose stack. It also includes mock branch, till, and customer services. The load run targets 200 requests per second with 30-line carts and restarts one API replica and PostgreSQL to exercise recovery.

```sh
make harness
```

On Windows, run `bash ./harness/run.sh` from the repository root. If the default host port 8080 is already in use, set `HTTP_PORT=8081` before running. The harness state is stored in the `harness_state` Docker volume.

## Verify and performance

Run the Go checks with `go test ./...`. The harness reports load percentiles and captures app CPU pprof profiles when p95 is at least 50 ms; it prints the top symbols to identify the hot path. Pprof is enabled only in Compose and blocked at nginx.

Steady-state measurement on 2026-12-04: 30-line carts, 500 active rules, 200 rps target; 196.9 achieved rps, p50 17.4 ms, p95 43.7 ms, p99 105.8 ms. This run used a single Compose stack after stopping duplicate benchmark stacks. The M7 chaos run includes restart delays, so its latency percentiles are not the steady-state target measurement.

A later unprofiled, no-restart repeat after replacing reflection-based sorting measured 172.8 rps, p50 41.8 ms, p95 198.7 ms, and p99 596.4 ms. This repeat did not meet the 200 rps / 50 ms target. Other local containers were active, so the result is not a clean capacity limit; benchmark on an isolated host before claiming the target.

## Known limits and next steps

The search has a deterministic 5,000-node budget and a greedy incumbent for complex carts. If it reaches the budget, the selected result stays deterministic but may not be globally optimal. The current laptop benchmark met p95 but fell slightly short of the exact 200 rps throughput target. With another week, I would replace string-keyed search state with indexed unit bitsets, profile on a dedicated benchmark host, and increase the 200 rps load margin while preserving the p95 limit.

## API examples

Publish a percentage rule:

```sh
curl -X POST http://localhost:8080/rulesets \
  -H 'Content-Type: application/json' \
  -d '[{"id":"shirt-10","type":"percentage","priority":1,"stackable":false,"params":{"item_ids":["shirt"],"percent_bps":1000}}]'
```

Price a cart, then replay its stored quote using the returned quote ID:

```sh
curl -X POST http://localhost:8080/quotes \
  -H 'Content-Type: application/json' \
  -d '{"cart":[{"id":"line-1","item_id":"shirt","quantity":1,"unit_price":2000}],"customer_id":"customer-1","branch_id":"branch-01"}'
curl http://localhost:8080/quotes/QUOTE_ID/replay
```

Simulate a draft rules array against all quotes from the last seven days:

```sh
curl -X POST http://localhost:8080/simulate \
  -H 'Content-Type: application/json' \
  -d '[{"id":"draft-shirt","type":"percentage","params":{"item_ids":["shirt"],"percent_bps":1500}}]'
```

The response contains the quote count, original and simulated totals, and `total_delta` (`simulated_total - original_total`). Simulation is read-only and does not publish the draft rules. Quotes are read in batches ordered by creation time; a `(created_at, id)` index supports that scan.
