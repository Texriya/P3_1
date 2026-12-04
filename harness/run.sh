#!/usr/bin/env bash
set -euo pipefail

export COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-pricing_engine}"
compose=(docker compose --profile harness)
"${compose[@]}" up -d --build postgres app1 app2 nginx mock-services
"${compose[@]}" build harness
"${compose[@]}" run --rm harness -mode=prepare

container="m7-harness-load-$$"
"${compose[@]}" run -d --no-deps --name "$container" harness -mode=load -duration=30s -rps=200 -profile >/dev/null

# Restart both a serving replica and the database while the 30-second load is active.
sleep 5
"${compose[@]}" restart app1
sleep 4
"${compose[@]}" restart postgres

status="$(docker wait "$container")"
load_output="$(docker logs "$container" 2>&1)"
printf '%s\n' "$load_output"
if printf '%s' "$load_output" | grep -q 'PROFILE_REQUIRED=1'; then
  for app in app1 app2; do
    docker cp "$container:/state/$app.cpu.pprof" ".harness-$app.cpu.pprof"
  done
  docker cp "$("${compose[@]}" ps -q app1):/usr/local/bin/pricing-engine" .harness-pricing-engine
  for app in app1 app2; do
    echo "CPU pprof top for $app (highest-cost symbols identify the bottleneck):"
    docker run --rm -v "${PWD}:/src" -w /src golang:1.22-alpine \
      go tool pprof -top -nodecount=12 ./.harness-pricing-engine ".harness-$app.cpu.pprof"
  done
  rm -f .harness-app1.cpu.pprof .harness-app2.cpu.pprof .harness-pricing-engine
fi
docker rm "$container" >/dev/null
if [[ "$status" != "0" ]]; then
  echo "FAIL load/chaos run (exit $status)"
  exit 1
fi
echo "PASS app replica and PostgreSQL restart during load"

"${compose[@]}" run --rm harness -mode=verify
