#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Migration-flatten equivalence harness (see backend/tools/migrationdiff).
#
# Stands up a throwaway TimescaleDB, runs every service's gormigrate chain through the
# real core/rdb path, and snapshots or verifies each functional area's schema:
#
#   hack/migration-diff.sh snapshot   # capture golden schemas from the current chains
#   hack/migration-diff.sh verify     # run all verification stages
#   hack/migration-diff.sh verify <schema|replay|replay-fleet|planner>  # one CI part
#   hack/migration-diff.sh coverage   # assert the tenant purge accounts for every table
#   hack/migration-diff.sh replay     # assert every migration is individually re-runnable
#   MDIFF_REPORT_DIR=/tmp/mdiff hack/migration-diff.sh verify replay  # timings and worker logs
#
# `verify` is the guard: it fails if a migration changes a schema without the golden
# being refreshed, and — at the GA migration-squash — it proves a single baseline
# migration reproduces the exact schema the incremental chain built.
#
# `verify` ALSO runs `coverage` against the same freshly migrated database, because the
# two guards answer different questions about the same migration and only one of them
# is about the schema's text. Coverage asserts that every table an instance ends up with
# can be accounted for by the tenant purge — a tenant column, a foreign key into
# tenant-bearing data, or a registered exemption stating why it holds none. A migration
# that adds a table holding tenant data with no tenant column passes `verify` cleanly
# (the golden simply gains the new table) and would leave that data un-erasable forever.
# Running it here rather than as its own CI step is deliberate: it needs a database with
# EVERY area migrated into it, which is what this harness already builds, on both
# supported Postgres majors.
#
# 🔴 The default image here is NOT the one deploy/opentofu ships, and that is deliberate.
# The goldens were captured on PostgreSQL 16 against the community image pinned below, and
# they are version-sensitive (continuous-aggregate dumps vary by Timescale version), so
# snapshot + verify must keep using the image the goldens came from. The DEPLOYED event
# store runs our own PostgreSQL 17 operand image, which CI verifies against these same
# goldens in a second pass (MDIFF_LAUNCH=operand) — that second pass is what pins the
# claim that both majors produce identical schema. Override with MDIFF_IMAGE to check
# another one.
#
# 🔴 A GOLDEN AND THE DIFFER THAT CAPTURED IT ARE ONE ARTIFACT. RE-SNAPSHOT AGAINST THE
# TREE YOU WILL COMMIT, NOT THE ONE YOU STARTED FROM.
#
# The pinned image above is only half of what a golden depends on: the other half is
# backend/tools/migrationdiff itself — its pg_dump flags and its normalizeDump. A
# sibling PR that changes either produces a differently-shaped dump from the same
# database, so a golden captured before you rebased onto it can be wrong under the
# differ that CI will actually run, and the failure arrives as a schema diff that
# looks like your migration's fault.
#
# This is not hypothetical: #893 changed the differ's dump flags and normalization
# while #894 was re-snapshotting for a new table. The golden had to be captured
# twice — once, then again after the rebase — and only the second capture was
# checked by the instrument CI uses.
#
# So: rebase FIRST, snapshot SECOND, and if main moves under you again, re-run
# `verify` before pushing. Verify is cheap and it is the only thing that can tell
# you the artifact and the instrument still agree.
set -euo pipefail

MODE="${1:-verify}"
case "$MODE" in
  snapshot | verify | coverage | replay) ;;
  *) echo "usage: $0 <snapshot|verify|coverage|replay>" >&2; exit 2 ;;
esac

PART="${2-all}"
if (( $# > 2 )) || [[ $# == 2 && "$MODE" != verify ]]; then
  echo "only verify accepts a part" >&2
  exit 2
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TOOL_DIR="$ROOT/backend/tools/migrationdiff"
GOLDEN_DIR="${MDIFF_GOLDEN_DIR:-$TOOL_DIR/golden}"

CONTAINER="${MDIFF_CONTAINER:-dc-mdiff}"
# Pinned by DIGEST, not by the `latest-pg16` tag it resolves to. Goldens are
# version-sensitive, and `latest-pg16` is a moving tag: the day Timescale
# republishes it, `verify` starts failing on every PR for a reason that has
# nothing to do with the PR. The digest below is the image the goldens were
# captured against (TimescaleDB 2.28.3 / PostgreSQL 16).
IMAGE="${MDIFF_IMAGE:-timescale/timescaledb:latest-pg16@sha256:61f891691050da6032023c01ea885730eeeba06b7c17b403e7d0b9c49c37dfe9}"
# MDIFF_PORT pins the host port for local debugging; unset (the default, and CI) lets
# Docker assign a free ephemeral port on loopback. A hardcoded host port is fragile in
# CI — the throwaway container failed to start with "address already in use" on
# 0.0.0.0:55432 when something else held the port — and there is no reason to pin one:
# the tool connects to whatever port we discover below, and the port is bound to
# 127.0.0.1 rather than 0.0.0.0 so it is never exposed off-box.
PORT="${MDIFF_PORT:-}"
# Match Docker's IPv4 loopback binding even when localhost resolves to ::1 first.
HOST="${MDIFF_HOST:-127.0.0.1}"
PASSWORD="postgres"
DB="dcmigrationdiff"

export DC_IT_PGHOST=127.0.0.1

# A UTC start and end line around each phase, so a job that hangs or dies names where.
# Keep each worker's timing events beside its log so the two streams never interleave.
report=''
timing_events=''
phase() {
  printf '%s migration-diff %s %s\n' "$(date -u +'%Y-%m-%dT%H:%M:%SZ')" "$1" "$2"
  if [[ -n "$timing_events" ]]; then
    printf '%s\t%s\t%s\n' "$EPOCHREALTIME" "$1" "$2" >> "$timing_events"
  fi
}

write_report() {
  local rc="$1" events
  {
    printf 'phase\telapsed_ms\tstatus\n'
    for events in "$report"/*.events; do
      LC_ALL=C awk -F '\t' '
        $2 == "start" { start[$3] = $1 }
        $2 == "end" && ($3 in start) {
          printf "%s\t%.0f\tcomplete\n", $3, ($1 - start[$3]) * 1000
          delete start[$3]
        }
        $2 == "stop" || ($2 == "start" && $3 == "PostgreSQL cleanup") { stop = $1 }
        { last = $1 }
        END {
          for (name in start)
            printf "%s\t%.0f\tinterrupted\n", name, ((stop ? stop : last) - start[name]) * 1000
        }
      ' "$events" || return 1
    done
  } > "$report/timings.tsv" || return 1
  if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
    {
      printf '### Migration verify (%s, exit %s)\n\n' "$PART" "$rc"
      printf '| Phase | Elapsed (s) | Status |\n| --- | ---: | --- |\n'
      LC_ALL=C awk -F '\t' '
        NR == 1 { next }
        # The TSV keeps each migration ID. Sum comparisons by area in the summary.
        $1 ~ /^replay compare / { sub(/ [^ ]+$/, "", $1) }
        {
          key = $1 "|" $3
          if (!(key in elapsed)) order[++n] = key
          elapsed[key] += $2
        }
        END {
          for (i = 1; i <= n; i++) {
            split(order[i], fields, "|")
            printf "| %s | %.3f | %s |\n", fields[1], elapsed[order[i]] / 1000, fields[2]
          }
        }
      ' "$report/timings.tsv"
    } >> "$GITHUB_STEP_SUMMARY" || return 1
  fi
  if [[ -n "${MDIFF_REPORT_DIR:-}" ]]; then
    mkdir -p "$MDIFF_REPORT_DIR" || return 1
    cp "$report/timings.tsv" "$MDIFF_REPORT_DIR/" || return 1
    if [[ -f "$report/replay.log" ]]; then
      cp "$report/replay.log" "$report/witnesses.log" "$MDIFF_REPORT_DIR/" || return 1
    fi
    if [[ -n "${f6m_report:-}" && -f "$f6m_report/clean.jsonl" ]]; then
      cp "$f6m_report/clean.jsonl" "$MDIFF_REPORT_DIR/snapshot-planner-clean.jsonl" || return 1
    fi
  fi
}

fleetpg_counts=''
cleanup() {
  docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
}
finish() {
  local rc="$1"
  phase start "PostgreSQL cleanup"
  cleanup
  phase end "PostgreSQL cleanup"
  if [[ -n "$report" ]]; then
    if ! write_report "$rc"; then
      echo "could not write migration verify timings" >&2
      if (( rc == 0 )); then rc=1; fi
    fi
    rm -rf -- "$report"
  fi
  exit "$rc"
}
trap 'finish "$?"' EXIT
if [[ "$MODE" == verify ]]; then
  # Resolve to an absolute path before cd into the tool module.
  if [[ -n "${MDIFF_REPORT_DIR:-}" ]]; then
    mkdir -p "$MDIFF_REPORT_DIR"
    MDIFF_REPORT_DIR="$(cd "$MDIFF_REPORT_DIR" && pwd)"
  fi
  report="$(mktemp -d)"
  timing_events="$report/main.events"
  fleetpg_counts="$report/fleetpg-counts"
  : > "$fleetpg_counts"
  phase start "verify wall time"
fi
phase start "PostgreSQL setup"
cleanup

if [ -n "$PORT" ]; then
  PUBLISH="127.0.0.1:$PORT:5432"
else
  PUBLISH="127.0.0.1::5432" # empty middle field → Docker picks a free ephemeral port
fi

# How to start the image. Two image families are in play during the ADR-020 A2
# migration to CloudNativePG, and they boot in incompatible ways:
#
#   entrypoint (default) — `timescale/timescaledb`, which inherits the official
#     postgres image's docker-entrypoint: it reads POSTGRES_PASSWORD, runs initdb
#     itself and starts the server. This is what deploy/opentofu ships today.
#
#   operand — a CloudNativePG operand image (deploy/images/timescaledb, ADR-020
#     A2.6). It has NO entrypoint at all and its CMD is `bash`, because in
#     production CNPG's instance manager does the initdb. Started the default way
#     it would run a shell, exit, and leave this harness waiting on a server that
#     was never going to arrive.
LAUNCH="${MDIFF_LAUNCH:-entrypoint}"

# Guard: `snapshot` against a non-default server would overwrite the committed
# goldens with dumps from a DIFFERENT PostgreSQL/TimescaleDB, and the result
# looks exactly like a legitimate refresh — a diff full of plausible schema
# changes, committed by someone who ran the documented command. Require an
# explicit destination instead.
if [ "$MODE" = "snapshot" ] && [ "$LAUNCH" != "entrypoint" ] && [ -z "${MDIFF_GOLDEN_DIR:-}" ]; then
  echo "refusing to snapshot into the committed goldens from launch=$LAUNCH." >&2
  echo "The goldens belong to the default image; a snapshot from another server" >&2
  echo "would silently replace them. Set MDIFF_GOLDEN_DIR to a scratch directory," >&2
  echo "or run with the default launch mode." >&2
  exit 2
fi

echo "==> Starting throwaway TimescaleDB ($IMAGE, launch=$LAUNCH) as $CONTAINER"
case "$LAUNCH" in
  entrypoint)
    # Pulled by digest with a Docker Hub outage fallback (hack/docker-pull.sh); it prints
    # the reference to run, which is a local tag when a mirror served the pull. An
    # MDIFF_IMAGE override with no digest keeps docker's implicit pull.
    if [[ "$IMAGE" == *@sha256:* ]]; then
      phase start "image pull"
      IMAGE="$("$ROOT/hack/docker-pull.sh" "$IMAGE")" || exit 1
      phase end "image pull"
    fi
    phase start "PostgreSQL readiness"
    docker run -d --name "$CONTAINER" \
      -e POSTGRES_PASSWORD="$PASSWORD" \
      -p "$PUBLISH" \
      "$IMAGE" >/dev/null

    # Discover the host port Docker actually bound (the ephemeral one, or the pinned one).
    # `docker port <c> 5432/tcp` prints e.g. "127.0.0.1:49153"; take the port after the colon.
    HOST_PORT="$(docker port "$CONTAINER" 5432/tcp | sed -n '1s/.*://p')"
    [ -n "$HOST_PORT" ] || { echo "could not determine the container's published port" >&2; docker logs "$CONTAINER" | tail -20 >&2; exit 1; }
    echo "==> Postgres published on 127.0.0.1:$HOST_PORT"

    echo -n "==> Waiting for Postgres to accept connections"
    ok=
    for _ in $(seq 1 60); do
      # The entrypoint initializes over a Unix socket before opening TCP.
      if docker exec "$CONTAINER" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; then ok=1; break; fi
      echo -n "."; sleep 1
    done
    echo
    [ "${ok:-}" = 1 ] || { echo "Postgres did not become ready" >&2; docker logs "$CONTAINER" | tail -20 >&2; exit 1; }
    ;;
  operand)
    # shellcheck source=../deploy/images/timescaledb/standalone.sh
    . "$ROOT/deploy/images/timescaledb/standalone.sh"
    phase start "PostgreSQL readiness"
    HOST_PORT="$(dc_operand_start "$IMAGE" "$CONTAINER" "$PUBLISH")"
    echo "==> Postgres published on 127.0.0.1:$HOST_PORT"
    ;;
  *)
    echo "unknown MDIFF_LAUNCH='$LAUNCH' (expected 'entrypoint' or 'operand')" >&2
    exit 2
    ;;
esac
phase end "PostgreSQL readiness"
phase end "PostgreSQL setup"

migrationdiff() {
  echo "==> Running migrationdiff (mode=$1)"
  phase start "migrationdiff $1"
  MDIFF_TIMING_EVENTS="$timing_events" go run . -mode "$1" -container "$CONTAINER" -host "$HOST" -port "$HOST_PORT" \
    -user postgres -password "$PASSWORD" -db "$DB" -golden-dir "$GOLDEN_DIR" "${@:2}" || return 1
  phase end "migrationdiff $1"
}

stage_goldens() { migrationdiff verify; }
stage_coverage() { migrationdiff coverage; }
stage_replay() { replay_part replay; }
stage_replay_remaining() { replay_part replay-fleet; }

replay_part() {
  if [[ "$PART" != all && "$PART" != "$1" ]]; then
    echo "verify part $PART cannot run replay part $1" >&2
    return 1
  fi
  migrationdiff replay -replay-part "$1" | require_replay_summary
}

require_replay_summary() {
  # A successful exit alone also describes a command that never reached replay.
  awk '
    { print }
    /^replay +[1-9][0-9]* migration\(s\) replay cleanly across [1-9][0-9]* area\(s\); [0-9]+ known-bad confirmed still bad; 0 failing$/ { summaries++ }
    END { if (summaries != 1) { print "missing or duplicate replay verdict" > "/dev/stderr"; exit 1 } }
  '
}

stage_migration_tests() {
  # The purge DRILL, which is a different claim from the coverage gate above and the only
  # one that touches a row. Coverage proves every table is accounted for; this proves a
  # sweep of the real foreign-key graph erases one tenant and leaves another intact — and
  # that a continuous aggregate's materialized copy goes with it, which is invisible to a
  # schema-only check because no ROW appears in a pg_dump.
  #
  # These run here rather than in the `go` CI job because they need exactly what this
  # script already has: a real PostgreSQL with the TimescaleDB extension, and (for the
  # drill) every area's chain applied. The `go` job has no database at all, which is why
  # both suites were previously only VETTED and never executed.
  #
  # -count=1 because they read a database, and a cached PASS would replay over a broken
  # tree. No -run filter, deliberately: naming the tests here is the same
  # remember-to-add-it coverage a list always turns out to be, and an integration test
  # added tomorrow should run tomorrow.
  echo "==> Running the tenant-purge drill"
  DC_IT_PGPORT="$HOST_PORT" go test -tags integration -count=1 -timeout 20m ./...
}

stage_guest() {
  # core/rdb's guest-connection suite. It is the only thing that proves a real "database
  # does not exist" error survives pgx, database/sql, gorm and our own wrapping as
  # something errors.As can still recognise — the single assumption the telemetry store's
  # "absent database ⇒ nothing to erase" conclusion rests on, and one a hand-built
  # pgconn.PgError structurally cannot check. Different module, so a separate invocation.
  echo "==> Running the guest-connection integration suite"
  rdb_out="$(mktemp)"
  if ! ( cd "$ROOT/backend/core" && DC_IT_PGPORT="$HOST_PORT" \
      go test -tags integration -count=1 -timeout 20m -v ./rdb/... >"$rdb_out" 2>&1 ); then
    cat "$rdb_out"
    echo "core/rdb's integration suite FAILED" >&2
    exit 1
  fi
  grep -E -- '^(ok|---|FAIL)' "$rdb_out" | grep -v -- '^--- PASS' || true
  # Tests that exist only from a major onward skip below it, and the go job's integration
  # (core) leg runs PostgreSQL 16, where hack/silent-skip-allowlist.txt allows their skip on
  # the promise kept HERE: on a PostgreSQL 17 server they must PASS, not skip and not vanish.
  rdb_major="$(docker exec "$CONTAINER" psql -U postgres -X -tAc 'SHOW server_version_num' | tr -d '[:space:]')"
  case "$rdb_major" in
    ''|*[!0-9]*) echo "could not read the server version from $CONTAINER (got '$rdb_major')" >&2; exit 1 ;;
  esac
  if [ "$rdb_major" -ge 170000 ]; then
    # The tests that exist only from PostgreSQL 17; add each new one here.
    rdb_pg17_only=(TestVerifyRefusesADefinerLoginTrigger)
    for t in "${rdb_pg17_only[@]}"; do
      if ! grep -q -- "--- PASS: $t (" "$rdb_out"; then
        echo "core/rdb's integration suite did not PASS $t on PostgreSQL $rdb_major" >&2
        exit 1
      fi
    done
  fi
  rm -f "$rdb_out"
}

record_fleetpg_count() {
  local suite="$1" prefix="$2" passed
  shift
  passed="$("$ROOT/hack/check-fleetpg-count.sh" --count-only "$@")" || return 1
  echo "ok: $passed $prefix* test(s) executed and passed ($suite)"
  printf '%s=%s\n' "$suite" "$passed" >> "$fleetpg_counts"
}

stage_fleetpg() {
  # The fleet module's real-Postgres suite (build tag fleetpg). The fleet schema and its
  # writer-exclusion protocol are row locks, triggers, partial indexes and roles, which SQLite
  # cannot test, and nothing else in CI has a Postgres a unit test can reach. Each test makes
  # its own database on this server, so nothing here touches the one `verify` asserted.
  #
  # 🔴 The COUNT of passed TestFleetPG* tests is asserted, not just the exit status: without the
  # tag the tests are not compiled, so a mistyped tag reports success over an empty suite. The floor
  # is per PACKAGE (schema, provider, writerslot, opjournal, commitpoint): one package's tests running does not vouch for the other's,
  # and `provider` includes its fleet-provider command, whose startup check needs a real server too,
  # and a package that stopped compiling its tagged files would otherwise hide behind the rest.
  # Raise a floor when tests are added; never lower it.
  # `pipefail` keeps go test's own status.
  echo "==> Running the fleet module's real-Postgres suite"
  ( cd "$ROOT/backend/fleet" && set -o pipefail &&
      export DC_FLEET_PG_DSN="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" &&
      go build -tags fleetpg ./... &&
      go vet -tags fleetpg ./... &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./schema | record_fleetpg_count schema TestFleetPG 11 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./provider/... | record_fleetpg_count provider TestFleetPG 118 40 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./writerslot | record_fleetpg_count writerslot TestFleetPG 59 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./opjournal | record_fleetpg_count opjournal TestFleetPG 14 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./commitpoint | record_fleetpg_count commitpoint TestFleetPG 41 22 &&
      go test -tags fleetpg -count=1 -timeout 20m ./internal/... ) || {
    echo "the fleet module's real-Postgres suite FAILED" >&2
    exit 1
  }
  # The suite binds an adoption key on both paths and a password verifier on
  # the rotation path, all as canaries, with debug and statement logging on.
  # Never echo the disposable server log.
  secret_log_self_test || exit 1
  docker logs "$CONTAINER" 2>&1 | check_secret_log || {
    echo "secret log check failed: unsafe output or missing bind evidence" >&2
    exit 1
  }
}

# check_secret_log reads a PostgreSQL server log. It fails when a canary appears, as text or as
# the byte list a printed plan uses, when a bind is followed by debug output, or when the log
# does not show that every bind, and both provoked failures, really ran.
check_secret_log() {
  awk '
    function bytes(s,    i, out) {
      for (i = 1; i <= length(s); i++) out = out " " ascii[substr(s, i, 1)]
      return out
    }
    BEGIN {
      for (i = 32; i < 127; i++) ascii[sprintf("%c", i)] = i
      canary[1] = "adoption-key-that-must-not-reach-a-log"
      canary[2] = "dc71000001234567"
      canary[3] = "password-verifier-that-must-not-reach-a-log"
      for (i = 1; i <= 3; i++) encoded[i] = bytes(canary[i])
    }
    { for (i = 1; i <= 3; i++) if (index($0, canary[i]) || index($0, encoded[i])) leaked = 1 }
    /LOG:|ERROR:/ {
      debug = /LOG: *(parse tree:|rewritten parse tree:|plan:)/
      denied = /ERROR:.*permission denied for function set_config/
    }
    /SELECT (pg_catalog[.])?set_config.*devicechain[.](adoption_key|rotation)/ {
      if (/LOG:.*execute /) {
        if (/pg_catalog[.]/) serving = 1
        else if (/adoption_key/) proof = 1
        else rotation = 1
      }
      if (/STATEMENT:/ && denied && /pg_catalog[.]/) servingFailed = 1
      if (/STATEMENT:/ && debug) logged = 1
    }
    /ERROR:.*runtime password change refused/ { rotationFailed = 1 }
    END { exit (leaked || logged || !serving || !servingFailed || !proof || !rotation || !rotationFailed) }
  '
}

# A check that has never failed proves nothing: feed it a clean log, then plant each defect.
secret_log_self_test() {
  local serving proof rotation clean line key="adoption-key-that-must-not-reach-a-log"
  serving="SELECT pg_catalog.set_config('devicechain.adoption_key', \$1, true)"
  proof="SELECT set_config('devicechain.adoption_key',\$1,true)"
  rotation="SELECT set_config('devicechain.rotation',\$1,true)"
  clean="$(printf '%s\n' \
    "[1] LOG:  execute a: $serving" \
    "[1] ERROR:  permission denied for function set_config" \
    "[1] STATEMENT:  $serving" \
    "[2] LOG:  execute b: $proof" \
    "[3] LOG:  execute c: $rotation" \
    "[3] ERROR:  runtime password change refused")"
  printf '%s\n' "$clean" | check_secret_log || { echo "secret log self-test: a clean log was refused" >&2; return 1; }
  while IFS= read -r line; do
    if printf '%s\n' "$clean" | grep -vF -- "$line" | check_secret_log; then
      echo "secret log self-test: a log without this evidence passed: $line" >&2
      return 1
    fi
  done <<<"$clean"
  for line in \
    "[1] DETAIL:  parameters: \$1 = '$key'" \
    "[2] DETAIL:  parameters: \$1 = 'dc71000001234567'" \
    "[3] CONTEXT:  SQL statement \"ALTER ROLE CURRENT_USER PASSWORD 'password-verifier-that-must-not-reach-a-log'\"" \
    "[1] DETAIL:  :constvalue 42 [ -88 0 0 0$(printf '%s' "$key" | od -An -v -tu1 | tr -s ' \n' ' ')]" \
    "[2] LOG:  plan:"$'\n'"[2] STATEMENT:  $proof" \
    "[3] LOG:  parse tree:"$'\n'"[3] STATEMENT:  $rotation"; do
    if printf '%s\n%s\n' "$clean" "$line" | check_secret_log; then
      echo "secret log self-test: planted output passed: ${line%%$'\n'*}" >&2
      return 1
    fi
  done
  echo "ok: the secret log check refuses each planted leak and each missing bind"
}

stage_bulk_change() {
  # F6-S exercises service-owned bulk-change queries on the same pinned servers.
  # Keep its floor separate so a passing fleet module cannot hide an empty service suite.
  echo "==> Running device-management's bulk-change real-Postgres controls"
  python3 "$ROOT/hack/f6s-pg-controls.py" --self-test
  (
    set -o pipefail
    f6s_dsn="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable"
    if [ -n "${DC_F6S_REPORT_DIR:-}" ]; then
      env DC_FLEET_PG_DSN="$f6s_dsn" python3 "$ROOT/hack/f6s-pg-controls.py" --pg-major "${DC_F6S_PG_MAJOR:?set the expected PostgreSQL major}" \
        --image-id "$(docker inspect --format '{{.Image}}' "$CONTAINER")" --output "$DC_F6S_REPORT_DIR" &&
        record_fleetpg_count bulk_change TestFleetPGBulkChange 15 15 < "$DC_F6S_REPORT_DIR/clean.jsonl"
    else
      cd "$ROOT/backend/services/device-management" &&
        DC_FLEET_PG_DSN="$f6s_dsn" go test -tags fleetpg -count=1 -timeout 15m -json -run '^TestFleetPGBulkChange' ./model |
        record_fleetpg_count bulk_change TestFleetPGBulkChange 15 15
    fi &&
      cd "$ROOT/backend/services/device-management" &&
      # The dormant ota.assign create: replay after a lost reply, and both orders of a device
      # delete against the seal. They need row locks, so SQLite cannot stand in for them.
      DC_FLEET_PG_DSN="$f6s_dsn" go test -tags fleetpg -count=1 -timeout 15m -json -run '^TestFleetPGOTA' ./model |
      record_fleetpg_count fleet_ota TestFleetPGOTA 3 3
  ) || {
    echo "device-management's bulk-change real-Postgres suite FAILED" >&2
    exit 1
  }
}

stage_snapshot_planner() {
  echo "==> Running device-management's snapshot-planner real-Postgres controls"
  python3 "$ROOT/hack/f6m-pg-controls.py" --check-plants
  f6m_report="${DC_F6M_REPORT_DIR:-$(mktemp -d)}"
  (
    set -o pipefail
    if [ "$LAUNCH" = operand ]; then f6m_major=17; else f6m_major=16; fi
    echo "==> Snapshot-planner reports in $f6m_report"
    env DC_FLEET_PG_DSN="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      python3 "$ROOT/hack/f6m-pg-controls.py" --pg-major "$f6m_major" \
        --image-id "$(docker inspect --format '{{.Image}}' "$CONTAINER")" --output "$f6m_report" &&
      "$ROOT/hack/check-fleetpg-count.sh" TestFleetPGSnapshotPlan 29 29 < "$f6m_report/clean.jsonl"
  ) || {
    echo "device-management's snapshot-planner real-Postgres suite FAILED" >&2
    exit 1
  }
}

stage_rollout_fence() {
  # The fence's ownership, privilege and writer-exclusion checks need a real
  # server. This verify block runs on both supported PostgreSQL majors.
  echo "==> Running core's rollout fence PostgreSQL suite"
  if ! fence_pg_out="$(cd "$ROOT/backend/core" &&
      DCCTL_TEST_POSTGRES_URL="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      go test -count=1 -v -timeout 2m -run Postgres ./rolloutfence 2>&1)"; then
    printf '%s\n' "$fence_pg_out"
    echo "core's rollout fence PostgreSQL suite FAILED" >&2
    exit 1
  fi
  printf '%s\n' "$fence_pg_out"
  if grep -q -- '--- SKIP' <<<"$fence_pg_out"; then
    echo "core's rollout fence PostgreSQL suite SKIPPED against a live server" >&2
    exit 1
  fi
  if ! grep -q -- '--- PASS: TestFencePostgresOwnershipAndWriterExclusion (' <<<"$fence_pg_out" ||
     ! grep -q -- '--- PASS: TestFencePostgresOwnershipAndWriterExclusion/pending_operation_and_guard_acknowledgements (' <<<"$fence_pg_out"; then
    echo "core's rollout fence PostgreSQL suite did not run its ownership and writer checks" >&2
    exit 1
  fi

  # The user-management migration must refuse a table owned by the wrong role.
  if ! fence_migration_out="$(cd "$ROOT/backend/services/user-management" &&
      DCCTL_TEST_POSTGRES_URL="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      go test -count=1 -v -timeout 2m -run '^TestRolloutFenceOwnershipPostgres$' ./schema 2>&1)"; then
    printf '%s\n' "$fence_migration_out"
    exit 1
  fi
  printf '%s\n' "$fence_migration_out"
  if ! grep -q -- '--- PASS: TestRolloutFenceOwnershipPostgres (' <<<"$fence_migration_out"; then
    echo "user-management's rollout fence PostgreSQL migration test did not run" >&2
    exit 1
  fi
}

stage_claims_journal() {
  # Require every named witness on the actual major under test, even if a build tag or a renamed
  # test would otherwise leave a successful empty run, and refuse any skip, subtests included.
  claims_major=16
  if [ "$LAUNCH" = operand ]; then claims_major=17; fi
  # The owner tests exist only under the claimsfixture tag. Their names, unit and PostgreSQL, come
  # from the list hack/go-race.sh also uses, which must be exactly what the tag compiles.
  # shellcheck source=hack/lib/claims-fixture.sh
  . "$ROOT/hack/lib/claims-fixture.sh"

  echo "==> Checking guard installation under live writes on PostgreSQL $claims_major"
  run_claims_tests backend/tools/migrationdiff . integration '^TestMigrationLock' \
    TestMigrationLock{BatchOrder,DevicePurge,Resumes,Successor,ContinuousWriters}
  run_claims_tests backend/tools/migrationdiff . integration '^TestUpgrade(UnderOldWriters|CredentialReaders|LostCommit|PriorUnit)' \
    TestUpgrade{UnderOldWriters,CredentialReaders,LostCommit,PriorUnitEveryCommit,PriorUnitBackfill}
  run_claims_tests backend/core ./rdb integration '^Test(AlterBusyTable(AlarmCyclePurge|AttemptSharesOneWait|CallbackRollback|ChangeSpendsTheSharedWait)|AlterBusyTables(ReleasesBeforeRetry|ShareOnlyLockTime)|MigrationStartupOneDeadlinePostgres)$' \
    TestAlterBusyTable{AlarmCyclePurge,AttemptSharesOneWait,CallbackRollback,ChangeSpendsTheSharedWait} TestAlterBusyTables{ReleasesBeforeRetry,ShareOnlyLockTime} TestMigrationStartupOneDeadlinePostgres
  run_claims_tests backend/services/user-management . integration '^TestProviderRuntimePostgres$' TestProviderRuntimePostgres
  run_claims_tests backend/services/device-management . integration '^TestTheReplacementPreflightRunsOnTheMigrateDocumentPostgres$' \
    TestTheReplacementPreflightRunsOnTheMigrateDocumentPostgres

  echo "==> Running user-management's claims journal suite on PostgreSQL $claims_major"
  run_claims_tests backend/services/user-management ./iam integration '^TestClaimsV20' \
    TestClaimsV20{RequestReplayAndConflict,OneOpenOperationAndLeaseTakeover,ReceiptBindingAndDecisionUniqueness} \
    TestClaimsV20{PolicyRevisionConstraintsAndOldWriter,UMCrashReplayAndTenantErasure,CoordinatorUsesTheDurableSigner} \
    TestClaimsV20{OldPolicyWriteStopsAnOpenActivation,PolicyEpochGuard,LegacyInstanceInsertWaitsForPrepare} \
    TestClaimsV20{LegacyPolicyIsolation,PolicyEpochBusyMigration,PolicyEpochMigrationPurgeOrder} \
    TestClaimsV20{DeliveryReturnProtectsRouteUntilBothLifts,PostCommitDeliveryRecovery,DeliveryHoldRecovery,DeliveryDeadlineOnASlowPod,RestrictedRecovery}
  run_claims_tests backend/services/user-management ./identity integration '^TestClaimsV20ActivationSigner' \
    TestClaimsV20ActivationSigner{FirstKey,Registry,Journal,OldPod}Postgres

  echo "==> Running device-management claims owner tests on PostgreSQL $claims_major"
  claims_fixture_witnesses backend/services/device-management
  run_claims_tests backend/services/device-management ./model integration,claimsfixture \
    "^(TestClaimsV20DM.*|TestClaimsWriterAndCleanupOnPostgres|TestAttributeJournalHoldBracketsFleetPostingOnPostgres|$(IFS='|'; echo "${fixture_witnesses[*]}"))\$" \
    TestClaimsV20DM{ExactPredecessorAndReplay,WarmPolicyAndLegacyWriter,StageOldAndNewTenant,ReleaseProofAndProjectionLoss} \
    TestClaimsV20DM{RequiresReadCommitted,HoldPendingStopsOtherPods,HoldCancelRacesCommit,HoldWritersDoNotDeadlock} \
    TestClaimsV20DM{WriteDoesNotSendAnotherHeldKey,HeldKeyWritersDoNotDeadlock,ConfigurationRevisionGuard} \
    TestClaimsV20DM{ConfigurationGuardMigration,ReadinessNamesTheGuard} \
    TestClaimsV20DM{RouteExclusionPostgres,RouteClosureWaitsForWriterPostgres,RouteClosureWaitsForDeliveryPostgres} \
    TestClaimsV20DM{RouteWriterReadsAfterTheLockPostgres,RouteFenceDormantPostgres,RouteCancelledDeliveryHoldsTheRoutePostgres} \
    TestClaimsV20DM{RouteDeletedTypeStaysDeletedPostgres,ProfileNeverOutlivesItsTypePostgres,RouteSettleAgreesWithReadinessPostgres} \
    TestClaimsV20DM{DefinitionNeverOutlivesItsProfilePostgres,DeletedParentStaysDeletedPostgres,TypeNeverOutlivesItsProfilePostgres} \
    TestClaimsV20DM{ProfileDeleteWaitIsBoundedPostgres,ReviewNeverOutlivesItsProfilePostgres,OrphanRepairPostgres} \
    TestClaimsV20DM{TypeRepointsDoNotDeadlockPostgres,StaleRetypeDoesNotDeadlockPostgres,StaleRetypeIsRefusedPostgres} \
    TestClaimsV20DM{RetypeFromADeletedSourceIsStalePostgres,ParentWritersDoNotDeadlockWithPurgePostgres,CrossTenantOrphanRepairsDoNotDeadlockPostgres} \
    TestClaimsV20DM{TypeRepointBusyDevicePostgres,DeletesRetryAgainstPurgePostgres,AreaDeleteRetriesLateLockTimeoutPostgres} \
TestClaimsV20DM{RestoredProfileIsNotPassedOverPostgres,LateRestoredProfileVictimIsStalePostgres} \
    TestClaimsV20DM{RouteMQTT5Postgres,RouteMQTT5DormantPostgres} \
    TestClaimsV20DMWriter{Compatibility,Catalog,RaceAndReplay,SnapshotBeforeInstall} \
    TestClaimsV20DMWriter{InstallOverlaps,InstallUnderTraffic,HistoricalReplay} \
    TestClaimsWriterAndCleanupOnPostgres TestAttributeJournalHoldBracketsFleetPostingOnPostgres "${fixture_witnesses[@]}"

  echo "==> Running command-delivery claims owner tests on PostgreSQL $claims_major"
  claims_fixture_witnesses backend/services/command-delivery
  local cd_witnesses=(
    TestClaimsV20CDConsumeStartBudgetPostgres
    TestClaimsV20CDExternal{HistoryPostgres,PurgePostgres,RollbackPostgres}
    TestClaimsV20CDRoute{ExclusionPostgres,ClosureWaitsForClaimPostgres,ClaimReadsAfterTheLockPostgres}
    TestClaimsV20CDRouteFence{Dormant,UnderActivation}Postgres
    TestClaimsV20CDWriter{Compatibility,Catalog,RaceAndReplay,SnapshotBeforeInstall}
    TestClaimsV20CDWriter{InstallOverlaps,InstallUnderTraffic,HistoricalReplay}
    TestClaimsV20CDReadinessNamesTheGuard
    "${fixture_witnesses[@]}"
  )
  # Bounds the memory this package's build takes beside the replay.
  GOFLAGS="${GOFLAGS:-} -p=2" run_claims_tests backend/services/command-delivery ./model integration,claimsfixture \
    "^($(IFS='|'; echo "${cd_witnesses[*]}"))\$" "${cd_witnesses[@]}"
}

# claims_fixture_witnesses <module>: sets fixture_witnesses to every listed test of the module.
claims_fixture_witnesses() {
  local names more
  names="$(claims_fixture_names "$1" unit)" && more="$(claims_fixture_names "$1" postgres)" &&
    claims_fixture_inventory "$1" all || exit 1
  mapfile -t fixture_witnesses <<<"$names"$'\n'"$more"
}

# run_claims_tests <module> <package> <tags> <run pattern> <TestName>...
run_claims_tests() {
  local module="$1" package="$2" tags="$3" pattern="$4" claims_out
  shift 4
  if ! claims_out="$(cd "$ROOT/$module" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      DC_IT_PGMAJOR="$claims_major" go test -tags "$tags" -count=1 -timeout 5m -v -run "$pattern" "$package" 2>&1)"; then
    printf '%s\n' "$claims_out"
    exit 1
  fi
  printf '%s\n' "$claims_out"
  require_named_passes "PostgreSQL $claims_major" "$claims_out" "$@" || exit 1
}

stage_effect_permit() {
  # The device permit's partial unique index and recovery transitions need actual
  # PostgreSQL sessions. Run on both majors, with each witness required to pass.
  echo "==> Running device-management's effect permit PostgreSQL suite"
  if ! permit_pg_out="$(cd "$ROOT/backend/services/device-management" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      go test -tags integration -count=1 -timeout 5m -v -run '^TestEffectPermitPostgres' ./model 2>&1)"; then
    printf '%s\n' "$permit_pg_out"
    exit 1
  fi
  printf '%s\n' "$permit_pg_out"
  for permit_test in Contention Recovery EffectIdentityRace IdentityStorageAndPurge \
      ConcurrentConsumeSucceedsOnce HandoffClaimWaitsForRelease HandoffFence ReplayAfterDeviceChange; do
    if ! grep -q -- "--- PASS: TestEffectPermitPostgres$permit_test (" <<<"$permit_pg_out"; then
      echo "device-management's effect permit PostgreSQL suite did not pass $permit_test" >&2
      exit 1
    fi
  done
}

stage_protocol_storage() {
  # The trigger, rolling writes and purge must agree on both PostgreSQL majors.
  echo "==> Running device-management's protocol-2 storage PostgreSQL suite"
  if ! fleet_storage_out="$(cd "$ROOT/backend/services/device-management" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      go test -tags integration -count=1 -timeout 5m -v -run '^TestFleetExecutionV2Postgres' ./schema ./model 2>&1)"; then
    printf '%s\n' "$fleet_storage_out"
    exit 1
  fi
  printf '%s\n' "$fleet_storage_out"
  for storage_test in ReplayAndOldShape Counters PurgeLineWriter ErasureChunks ScalePlanning ScalePlanningCachedRead PartitionedDueGenericPlan StripedAccounting StripedPromotion \
      StripedMigrationTakesNoLineLock PurgeLocksLinesInOrder PurgeRetriesForPlanners PurgePlannerRace OldPurgePlannerRace; do
    if ! grep -q -- "--- PASS: TestFleetExecutionV2Postgres$storage_test (" <<<"$fleet_storage_out"; then
      echo "device-management's protocol-2 storage PostgreSQL suite did not pass $storage_test" >&2
      exit 1
    fi
  done
}

stage_instance_logins() {
  # dcctl's per-instance database logins. PostgreSQL 16 changed what CREATEROLE grants,
  # and whether one instance's login is refused by another instance's database — the
  # property these exist for — is the server's behaviour, which nothing short of a
  # server can check. So they run on every major this script is run against. Without
  # DCCTL_TEST_POSTGRES_URL they skip, which is why the `go` job's green says nothing
  # about them.
  echo "==> Running dcctl's per-instance database suite"
  if ! dcctl_db_out="$(cd "$ROOT/backend/cli" &&
      DCCTL_TEST_POSTGRES_URL="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      go test -count=1 -timeout 10m -v -run 'InstanceDatabase|Provisioner|ADropBlockedByASuperuserSession|ProviderAbortProofPostgres|ProviderHandoffPostgres|ProviderPublicationPostgres' ./bootstrap 2>&1)"; then
    printf '%s\n' "$dcctl_db_out"
    echo "dcctl's per-instance database suite FAILED" >&2
    exit 1
  fi
  printf '%s\n' "$dcctl_db_out"
  # A skip against a live server is a gate that examined nothing, and so is a filter
  # that stopped matching the one test the suite exists for.
  if grep -q -- '--- SKIP' <<<"$dcctl_db_out"; then
    echo "dcctl's per-instance database suite SKIPPED against a live server" >&2
    exit 1
  fi
  if ! grep -q -- '--- PASS: TestInstanceDatabaseLoginsCannotReachEachOthersDatabases' <<<"$dcctl_db_out"; then
    echo "dcctl's per-instance database suite did not run its isolation test" >&2
    exit 1
  fi
  # The area logins' own tests ride the same filter by name (TestInstanceDatabase*), so a
  # rename out of it would skip them everywhere without a SKIP line to catch here.
  for t in TestInstanceDatabaseAreaLoginConnectsAndCanBuildNothing \
           TestInstanceDatabaseAreaLoginRefusesWhatIsNotDcctls \
           TestInstanceDatabaseAdmissionCountsInstanceAndAreaLoginsOnce \
           TestInstanceDatabaseAdmissionCountsRetainedAreaLogins \
           TestInstanceDatabaseUpgradeCreatesAreaLoginIdempotently \
           TestInstanceDatabaseDestroyDropsAreaLogins \
           TestInstanceDatabaseDestroyEndsOpenAreaLoginSessions \
           TestInstanceDatabaseRoleSharingThePrefixIsNotAnAreaLogin \
           TestInstanceDatabaseAreaLoginSwitchedToNologinIsRestored \
           TestInstanceDatabaseRolloutPeakRefusesAShrinkingInstanceThatAddsAnAreaLogin \
           TestInstanceDatabaseUnchangedUpgradeRepairsAReplacedAreaPassword \
           TestInstanceDatabaseBootstrapStepGivesAreaLoginsTheirSecretsPasswords \
           TestInstanceDatabaseUpgradeBracketGivesAreaLoginsTheirSecretsPasswordsAndShrinksAfter \
           TestInstanceDatabaseReEnablingADisabledAreaLoginIsAdmittedAsNew \
           TestInstanceDatabaseARefusedAreaLoginIsNotEnabledOrRePassworded \
           TestInstanceDatabaseUpgradeRestoresADisabledInstanceLoginUnderAdmission \
           TestInstanceDatabaseBridgeWriterIsolation \
           TestInstanceDatabaseFenceTakeoverLeavesNoSchemaOrConnect; do
    if ! grep -q -- "--- PASS: $t" <<<"$dcctl_db_out"; then
      echo "dcctl's per-instance database suite did not run $t" >&2
      exit 1
    fi
  done
  # The provider proofs run against the migrated databases behind verified TLS.
  for t in TestProviderPublicationPostgres \
           TestProviderHandoffPostgres \
           TestProviderHandoffPostgres/user-management \
           TestProviderHandoffPostgres/fleet \
           TestProviderAbortProofPostgres \
           TestProviderAbortProofPostgres/identity-db \
           TestProviderAbortProofPostgres/fleet-db \
           TestProviderAbortProofPostgres/adoption \
           TestProviderAbortProofPostgres/signing; do
    if ! grep -q -- "--- PASS: $t " <<<"$dcctl_db_out"; then
      echo "dcctl's per-instance database suite did not run $t" >&2
      exit 1
    fi
  done
  # `dcctl disable-area`'s guarded login drop. This step is the ONLY place these run: what a
  # REVOKE by the grantor takes with it, what DROP ROLE refuses, and how the server spells an
  # object's kind are the server's, so without it the drop that must never take a table is
  # checked against a script of what its author believed. Subtests are named too: a parent
  # passes when a subtest is renamed out of existence.
  for t in TestInstanceDatabaseDisableDropsTheAreaLoginAndKeepsTheData \
           TestInstanceDatabaseDisableRefusesAnAreaLoginThatOwnsATable \
           TestInstanceDatabaseDisableRefusesALoginThatIsNotDcctlsAreaLogin \
           TestInstanceDatabaseDisableRefusesALoginThatIsNotDcctlsAreaLogin/not_created_by_the_provisioner \
           TestInstanceDatabaseDisableRefusesALoginThatIsNotDcctlsAreaLogin/a_member_of_another_role \
           TestInstanceDatabaseReEnablingAfterADisableBringsTheSameRowsBack \
           TestInstanceDatabaseDisableCleanupDropsTheLoginThenTheSecrets \
           TestInstanceDatabaseDisableReportsAGrantMadeByAnotherRole \
           TestInstanceDatabaseDisableRevokesEveryKindOfGrantItKnows \
           TestInstanceDatabaseDisableRefusesAPrivilegeItHasNoRevokeFor \
           TestInstanceDatabaseDisableResumesAfterAKilledRun \
           TestInstanceDatabaseDisableResumesAfterAKilledRun/killed_before_the_privileges_were_removed \
           TestInstanceDatabaseDisableResumesAfterAKilledRun/killed_after_the_privileges_were_removed \
           TestInstanceDatabaseEnableAfterAKilledDisableTakesBackWhatItLeft \
           TestInstanceDatabaseDisableTakesBackConnectWhenTheRunIsCut \
           TestInstanceDatabaseDisableTakesBackConnectWhenTheRunIsCut/the_run_is_cancelled_inside_the_drop \
           TestInstanceDatabaseDisableTakesBackConnectWhenTheRunIsCut/the_session_it_was_given_is_gone; do
    # Anchored at the end of the name: "--- PASS: TestX" alone is also a prefix of TestX/sub.
    if ! grep -q -- "--- PASS: $t (" <<<"$dcctl_db_out"; then
      echo "dcctl's disable-area database suite did not run $t" >&2
      exit 1
    fi
  done
}

run_stages() {
  local receipt="$1" stage
  shift
  for stage in "$@"; do
    echo "==> Starting verify stage $stage"
    phase start "verify stage $stage"
    "stage_$stage"
    phase end "verify stage $stage"
    printf '%s\n' "$stage" >> "$receipt"
  done
}

run_replay_worker() (
  local worker="$1"
  shift
  timing_events="$report/$worker.events"
  trap 'printf "%s\tstop\t%s\n" "$EPOCHREALTIME" "$worker" >> "$timing_events"' EXIT
  run_stages "$report/$worker.stages" "$@"
)

cd "$TOOL_DIR"
if [[ "$MODE" == verify ]]; then
  mapfile -t implemented < <(compgen -A function stage_)
  plan="$(go run ./verifyplan plan "$PART" "${implemented[@]}")"
  read -ra stages <<< "$plan"
  (( ${#stages[@]} )) || { echo "empty verify plan" >&2; exit 1; }
  receipt="$report/completed"
  if [[ "$PART" == replay ]]; then
    # Replay mutates dcmigrationdiff_replay. The four witness fixtures create
    # private databases on the same server. Only the witness writes FleetPG counts.
    echo "==> Running replay and service witnesses concurrently"
    : > "$report/replay.stages"
    : > "$report/witnesses.stages"
    phase start "replay and witnesses"
    run_replay_worker replay "${stages[0]}" > "$report/replay.log" 2>&1 &
    replay_pid=$!
    run_replay_worker witnesses "${stages[@]:1}" > "$report/witnesses.log" 2>&1 &
    witnesses_pid=$!
    replay_rc=0 witnesses_rc=0
    wait "$replay_pid" || replay_rc=$?
    wait "$witnesses_pid" || witnesses_rc=$?
    phase end "replay and witnesses"
    for worker in replay witnesses; do
      echo "==> $worker worker log"
      cat "$report/$worker.log"
    done
    go run ./verifyplan replay-complete "$replay_rc" "$witnesses_rc" \
      "$(< "$report/replay.stages")" "$(< "$report/witnesses.stages")" > "$receipt"
  else
    run_stages "$receipt" "${stages[@]}"
  fi
  phase end "verify wall time"
  if [[ "$PART" != all && -n "${GITHUB_OUTPUT:-}" ]]; then
    completed="$(paste -sd ' ' "$receipt")"
    echo "$PART=$completed" >> "$GITHUB_OUTPUT"
    if [[ "$PART" == replay || "$PART" == replay-fleet ]]; then
      counts="$(paste -sd ' ' "$fleetpg_counts")"
      echo "$PART-count=$counts" >> "$GITHUB_OUTPUT"
    fi
  fi
else
  migrationdiff "$MODE"
fi

echo "==> Done."
