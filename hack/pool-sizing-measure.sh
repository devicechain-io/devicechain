#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run the connection-pool sizing measurement (BenchmarkPoolSizingMatrix in
# backend/core/rdb) against a throwaway PostgreSQL with a CPU limit.
#
#   hack/pool-sizing-measure.sh [report.md]
#
# Manual, like the other measurement rigs: it wants a quiet host with more cores than the
# database is given (the load generator needs the rest), and about half an hour. Every DC_PS_*
# knob of the benchmark passes through; calibrate first with a few cells, for example
#   DC_PS_CELLS='^(undersized/)?nominal/pool(2|20)/pods1/' DC_PS_SECONDS=20 hack/pool-sizing-measure.sh
#
# The benchmark changes the server's CPU limit itself, through `docker update`, and reads the
# effective limit back from the server's own control group, so it needs Docker with cgroup v2.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
out="${1:-}"
name="${DC_PS_CONTAINER:-dc-pool-sizing-pg}"
cpus="${DC_PS_DB_CPUS:-8}"
# The digest-pinned image hack/integration-tests.sh uses.
image="${DC_IT_IMAGE:-timescale/timescaledb:latest-pg16@sha256:61f891691050da6032023c01ea885730eeeba06b7c17b403e7d0b9c49c37dfe9}"

cleanup() { docker rm -f "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup

# --shm-size: the default 64 MB breaks parallel workers and VACUUM on a server of this size.
docker run -d --name "$name" --cpus "$cpus" --memory "${DC_PS_DB_MEMORY:-16g}" --shm-size 1g \
  -e POSTGRES_PASSWORD=postgres -p 127.0.0.1::5432 "$image" \
  -c max_connections=200 -c shared_buffers=4GB -c max_wal_size=8GB -c synchronous_commit=on >/dev/null
port="$(docker port "$name" 5432/tcp | sed -n '1s/.*://p')"

ready=0
for _ in $(seq 1 60); do
  # The image restarts the server once during initialisation; ask over TCP, which only the
  # final server listens on.
  if docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres 2>/dev/null; then ready=1; break; fi
  sleep 1
done
[ "$ready" = 1 ] || { echo "postgres did not become ready"; docker logs --tail 20 "$name"; exit 1; }

export DC_POOL_SIZING=1 DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$port" DC_PS_DB_CPUS="$cpus"
export DC_PS_SET_DB_CPUS="docker update --cpus %s $name >/dev/null"
if [ -n "$out" ]; then
  case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
  export DC_PS_OUT="$out"
fi

cd "$root/backend/core"
go test -tags integration -run '^$' -bench 'BenchmarkPoolSizingMatrix$' -benchtime=1x -count=1 -timeout 0 -v -p 1 ./rdb/
