# Promotion and pricing engine

M1 bootstrap for the take-home project. It starts PostgreSQL 16, two Go API replicas, and nginx. The initial database schema is mounted into PostgreSQL's first-run migration directory.

## Run

```sh
docker compose up --build
curl http://localhost:8080/healthz
```

The health endpoint checks PostgreSQL connectivity. Database initialization scripts run only when the PostgreSQL data volume is empty; use `docker compose down -v` to reset a local development database.
