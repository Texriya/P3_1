# Promotion and pricing engine

M1 bootstrap, M2 rule parsing and compilation, M3 best-price search, and M4 discount allocation and returns. It starts PostgreSQL 16, two Go API replicas, and nginx. The app validates and indexes promotion rules, expands cart quantities into stable units, and chooses discounts with a deterministic bounded branch-and-bound search. Order discounts use exact largest-remainder allocation, and `GET`/`POST /quotes/{id}/return` calculate refunds from each line's paid amount.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.
