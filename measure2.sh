#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Run in vm-gate on a quiet PG16/17 TimescaleDB with pg_walinspect.
set -euo pipefail
cd backend/services/event-management
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
export DC_IT_PGHOST=127.0.0.1 DC_WAL_EVENTS=100000 DC_WAL_DEVICES=6000 DC_BENCH_PACED=3000:0:10:10
unset DC_WAL_TIME_INDEX || true
base=25518c593295e2c0a08a99638380c1bb05143fa8
for f in model/api.go model/calculated_backfill.go processor/persist_batch.go; do git show "$base:./$f" > "$T/${f##*/}"; done
printf '{"Replace":{"model/api.go":"%s/api.go","model/calculated_backfill.go":"%s/calculated_backfill.go","processor/persist_batch.go":"%s/persist_batch.go"}}' "$T" "$T" "$T" > "$T/base.json"
go vet -p 2 -tags integration ./model ./processor
go test -p 2 -tags integration -count=1 -run '^TestIntegration(ExportRetry|MarkerRetry|MarkerOff)$' -v ./processor | tail -15
echo "LOAD $(cut -d' ' -f1-3 /proc/loadavg)"
n=0
# Keep the copy control outside the balanced nine runs.
for arm in base marker off marker base off base off marker on; do
  n=$((n+1)); export DC_EXPORT_COST=$arm; flags=(); [ "$arm" != base ] || flags=(-overlay="$T/base.json")
  for batch in 23 1; do
    export DC_WAL_BATCH=$batch
    for plain in 0 1; do
      echo "== $n $arm wal batch=$batch plain=$plain load $(cut -d' ' -f1 /proc/loadavg)"
      DC_WAL_PLAIN=$plain go test -p 2 -tags integration "${flags[@]}" -run '^$' -bench '^BenchmarkWalPerEventReport$' -benchtime=1x -count=1 -v ./model
    done
  done
  echo "== $n $arm paced load $(cut -d' ' -f1 /proc/loadavg)"
  go test -p 2 -tags integration "${flags[@]}" -run '^$' -bench '^BenchmarkPersistBatch$/^paced$' -benchtime=30000x -count=1 -v ./processor
done
for batch in 23 1; do
  DC_EXPORT_COST=marker DC_WAL_BATCH=$batch go test -p 2 -tags integration -run '^$' -bench '^BenchmarkMarkerCleanup$' -benchtime=1x -count=1 -v ./model
done
echo "MEASURE DONE"
