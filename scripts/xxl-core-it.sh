#!/usr/bin/env bash
# Run the official xxl-job-core 3.5.0 integration test.
# Requires Docker with the compose plugin. Does not use production credentials.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

if ! docker compose version >/dev/null 2>&1; then
  echo "docker compose is required. See docs/xxl-core-it.md" >&2
  exit 1
fi

compose=(docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.xxl-core.yml)

cleanup() {
  "${compose[@]}" --profile xxl-core --profile xxl-core-it down -v --remove-orphans >/dev/null 2>&1 || true
}

on_err() {
  echo "---- xxl-core compose logs ----" >&2
  "${compose[@]}" --profile xxl-core --profile xxl-core-it logs --no-color --tail 200 >&2 || true
  cleanup
  exit 1
}
trap on_err ERR
trap cleanup EXIT

# xxl-core-it depends_on xxl-core, so the run must enable both profiles.
# --profile xxl-core-it alone drops xxl-core from the project model.
"${compose[@]}" --profile xxl-core up -d --build --wait
"${compose[@]}" --profile xxl-core --profile xxl-core-it run --rm --no-deps xxl-core-it
# SIGTERM so the executor's shutdown hook calls registryRemove.
"${compose[@]}" --profile xxl-core stop -t 25 xxl-core
"${compose[@]}" --profile xxl-core --profile xxl-core-it run --rm --no-deps -e ROUNDJOB_IT_PHASE=remove xxl-core-it
echo "xxl-job-core 3.5.0 integration test passed"
