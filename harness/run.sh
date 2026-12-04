#!/usr/bin/env bash
set -euo pipefail

compose=(docker compose --profile harness)
"${compose[@]}" up -d --build postgres app1 app2 nginx mock-services
"${compose[@]}" build harness
"${compose[@]}" run --rm harness -mode=prepare

container="m7-harness-load-$$"
"${compose[@]}" run -d --no-deps --name "$container" harness -mode=load -duration=30s -rps=200 >/dev/null

# Restart both a serving replica and the database while the 30-second load is active.
sleep 5
"${compose[@]}" restart app1
sleep 4
"${compose[@]}" restart postgres

status="$(docker wait "$container")"
docker logs "$container"
docker rm "$container" >/dev/null
if [[ "$status" != "0" ]]; then
  echo "FAIL load/chaos run (exit $status)"
  exit 1
fi
echo "PASS app replica and PostgreSQL restart during load"

"${compose[@]}" run --rm harness -mode=verify
