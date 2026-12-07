#!/bin/sh
# Create an executor app and a job that fires every 10 seconds with APP_ROUND.
# Requires the console on http://127.0.0.1:8080 and the development admin password.
set -eu
BASE="${ROUNDJOB_URL:-http://127.0.0.1:8080}"
USER="${ROUNDJOB_ADMIN_USER:-admin}"
PASS="${ROUNDJOB_ADMIN_PASSWORD:-admin}"
TOKEN=$(curl -fsS -H 'Content-Type: application/json' \
  -d "{\"username\":\"$USER\",\"password\":\"$PASS\"}" \
  "$BASE/api/login" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
auth() { curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }
auth -X POST "$BASE/api/apps" -d '{"appName":"sample-executor","title":"Sample","addressType":0}' || true
auth -X POST "$BASE/api/jobs" -d '{"appName":"sample-executor","jobDesc":"demo every 10s","cron":"0/10 * * * * ?","routeStrategy":"APP_ROUND","blockStrategy":"SERIAL_EXECUTION","executorHandler":"demoJobHandler","executorParam":"hello","enabled":true}'
echo "job created. start two stubs:"
echo "  STUB_TOKEN=roundjob-dev-token STUB_APP=sample-executor STUB_LISTEN=:9999 STUB_ADVERTISE=http://127.0.0.1:9999/ go run ./cmd/stub-executor"
echo "  STUB_TOKEN=roundjob-dev-token STUB_APP=sample-executor STUB_LISTEN=:9998 STUB_ADVERTISE=http://127.0.0.1:9998/ go run ./cmd/stub-executor"
