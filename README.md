# Promotion and pricing engine

M1 bootstrap, M2 rule parsing and compilation, and M3 best-price search. It starts PostgreSQL 16, two Go API replicas, and nginx. The app validates and indexes promotion rules, expands cart quantities into stable units, and chooses discounts with a deterministic bounded branch-and-bound search. Pricing operates on compiled in-memory rules.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.
