# Promotion and pricing engine

M1 bootstrap plus M2 rule parsing and compilation. It starts PostgreSQL 16, two Go API replicas, and nginx. The app now validates the supported promotion rule types, compiles item/category indexes, and expands cart line quantities into stable unit IDs.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.
