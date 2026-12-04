# Promotion and pricing engine

M1 bootstrap through M5 versioned rules, quote persistence, and replay. It starts PostgreSQL 16, two Go API replicas, and nginx. The app validates and indexes promotion rules, chooses discounts with a deterministic bounded branch-and-bound search, and stores an immutable rule version with every quote. Replays use the saved version; order discounts use exact largest-remainder allocation, and `GET`/`POST /quotes/{id}/return` calculate refunds from each line's paid amount.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.
