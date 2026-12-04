# Promotion and pricing engine

M1 bootstrap through M6 versioned rules, quote replay, and cross-replica promotion claims. It starts PostgreSQL 16, two Go API replicas, and nginx. The app validates and indexes promotion rules, chooses discounts with deterministic bounded branch-and-bound search, and stores an immutable rule version with every quote. Order discounts use exact largest-remainder allocation; returns refund each line's paid amount.

`POST /quotes/{id}/redeem` reserves eligible once-per-30-days claims for 15 minutes. Send `{"confirm":true}` to mark the reservation redeemed for 30 days. Repeating a reservation for the same quote is idempotent. `POST /quotes/{id}/release` releases claims, and the background sweeper releases expired claims once a minute. Quotes only read claim state and never reserve claims.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.
