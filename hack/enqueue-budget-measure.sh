#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Measures what control-admission evidence costs a command enqueue.
#
# This runs command delivery and device management as two processes on one host, each over its
# own database on one throwaway PostgreSQL. It compares enqueue latency with the evidence read
# off and on. For a tenant that has never held a claim the limits are +1 ms at single-command
# p99 and +5% at batch p50. Batch p99 and the separate latency figures for tenants with live
# holds are informational. Those tenants normally pay one evidence request per single command
# and one per chunk of up to 500 distinct devices in a batch. The benchmark also checks its
# controls (a planted delay, a slow and a silent peer, a refused connection).
#
#   hack/enqueue-budget-measure.sh                 # start a container, measure, tear it down
#   DC_IT_PGPORT=5432 hack/enqueue-budget-measure.sh --no-container
#   DC_EB_PLANT_LATENCY=1 hack/enqueue-budget-measure.sh  # expect nonzero for +5 ms on cached enqueue
#
# The report goes to stdout and to DC_EB_OUT (default: enqueue-budget-report.md in the current
# directory). Knobs are documented in
# backend/services/command-delivery/verify/enqueue_budget_integration_test.go.
#
# Manual, like the validation rigs: it needs docker (unless --no-container), Go, and a quiet
# host with a few cores to itself. The numbers are a property of the host as much as of the
# code; read the "noise" column before reading anything else.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CONTAINER=1
[ "${1:-}" = "--no-container" ] && CONTAINER=0

NAME=dc-enqueue-budget-pg
IMAGE=${DC_IT_IMAGE:-timescale/timescaledb:latest-pg16@sha256:61f891691050da6032023c01ea885730eeeba06b7c17b403e7d0b9c49c37dfe9}
ADDR=${DC_EB_ADDR:-127.0.0.1:18089}
OUT=${DC_EB_OUT:-$PWD/enqueue-budget-report.md}
LOGS=$(mktemp -d)
serve_pid=""

# shellcheck disable=SC2329  # invoked by the EXIT trap
cleanup() {
  curl -fsS -m 5 "http://$ADDR/stop" >/dev/null 2>&1 || true
  if [ -n "$serve_pid" ]; then
    # The serving half ends on /stop; give it a moment, then end it regardless.
    for _ in 1 2 3 4 5; do kill -0 "$serve_pid" 2>/dev/null || break; sleep 1; done
    kill "$serve_pid" 2>/dev/null || true
  fi
  [ "$CONTAINER" = 1 ] && docker rm -f "$NAME" >/dev/null 2>&1
  return 0
}
trap cleanup EXIT

if [ "$CONTAINER" = 1 ]; then
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  if [[ "$IMAGE" == *@sha256:* ]]; then
    IMAGE="$("$ROOT/hack/docker-pull.sh" "$IMAGE")"
  fi
  docker run -d --name "$NAME" -e POSTGRES_PASSWORD=postgres -P "$IMAGE" >/dev/null
  DC_IT_PGPORT=$(docker port "$NAME" 5432/tcp | sed -n '1s/.*://p')
  ready=0
  for _ in $(seq 1 90); do
    if docker exec "$NAME" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1 &&
       [ "$(docker exec "$NAME" psql -h 127.0.0.1 -U postgres -tAc 'select 1' 2>/dev/null)" = 1 ]; then
      ready=1; break
    fi
    sleep 2
  done
  [ "$ready" = 1 ] || { echo "postgres never became ready"; docker logs "$NAME" 2>&1 | tail -40; exit 1; }
fi
export DC_IT_PGPORT="${DC_IT_PGPORT:-5432}"
export DC_IT_PGHOST="${DC_IT_PGHOST:-localhost}"
export DC_IT_PGUSER="${DC_IT_PGUSER:-postgres}"
export DC_IT_PGPASSWORD="${DC_IT_PGPASSWORD:-postgres}"
echo "postgres on ${DC_IT_PGHOST}:${DC_IT_PGPORT}"

# Build both halves before either runs, so neither is measured against a compiler.
dm_bin="$LOGS/dm.test"; cd_bin="$LOGS/cd.test"
(cd "$ROOT/backend/services/device-management" && go test -tags integration -c -o "$dm_bin" ./graphql/)
(cd "$ROOT/backend/services/command-delivery" && go test -tags integration -c -o "$cd_bin" ./verify/)

echo "starting the device-management half on $ADDR (seeding three tenants takes a minute or two)"
(cd "$ROOT/backend/services/device-management/graphql" &&
  DC_IT_ENQUEUE_BUDGET_SERVE="$ADDR" "$dm_bin" -test.run '^$' \
    -test.bench 'BenchmarkServeControlAdmissionForTheEnqueueBudget' -test.benchtime 1x -test.timeout 0 -test.v \
    >"$LOGS/dm.log" 2>&1) &
serve_pid=$!

up=0
for _ in $(seq 1 600); do
  if curl -fsS -m 2 "http://$ADDR/fixture" >/dev/null 2>&1; then up=1; break; fi
  kill -0 "$serve_pid" 2>/dev/null || break
  sleep 1
done
[ "$up" = 1 ] || { echo "the device-management half never served:"; tail -60 "$LOGS/dm.log"; exit 1; }

rc=0
(cd "$ROOT/backend/services/command-delivery/verify" &&
  DC_IT_ENQUEUE_BUDGET_DM="http://$ADDR" DC_EB_OUT="$LOGS/report.md" "$cd_bin" -test.run '^$' \
    -test.bench 'BenchmarkCommandEnqueueControlEvidenceBudget' -test.benchtime 1x -test.timeout 0 -test.v) || rc=$?
if [ -f "$LOGS/report.md" ]; then
  cp -- "$LOGS/report.md" "$OUT"
fi
if [ "${DC_EB_PLANT_LATENCY:-0}" = 1 ]; then
  if [ "$rc" = 0 ] ||
    ! grep -q '^BUDGET MISSED ' "$LOGS/report.md" ||
    ! grep -q '^| planted enqueue latency |.*| MISSED |$' "$LOGS/report.md"; then
    echo "planted enqueue latency did not fail the normal budget judgement" >&2
    exit 2
  fi
fi

echo "--- device-management half (tail) ---"
tail -5 "$LOGS/dm.log" || true
echo "report: $OUT"
exit "$rc"
