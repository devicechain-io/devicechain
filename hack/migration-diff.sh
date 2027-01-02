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
postgres_ready=''

postgres_failure_excerpt() {
  # Fleet tests enable SQL/debug logging. Verifiers can appear in STATEMENT,
  # DETAIL (including the crashing query), CONTEXT and multiline continuations.
  # Copy only PostgreSQL lifecycle messages with fixed text or numeric fields.
  LC_ALL=C awk '
    {
      sub(/\r$/, "")
      message = $0
      sub(/^[0-9-]+ [0-9:.]+ (UTC|GMT|[+-][0-9:]+) \[[0-9]+\] /, "", message)
      prefix = substr($0, 1, length($0) - length(message))
      crash = match(message, /^LOG: +(server process \(PID [0-9]+\) was terminated by signal [0-9]+(: (Segmentation fault|Killed|Aborted|Bus error))?|database system was interrupted|all server processes terminated; reinitializing)/)
      if (crash) {
        line = prefix substr(message, 1, RLENGTH)
      } else if (message ~ /^LOG: +(terminating any other active server processes|automatic recovery in progress|database system is ready to accept (read-only )?connections)$/ ||
                 message ~ /^FATAL: +the database system is (starting up|in recovery mode|shutting down)$/) {
        line = prefix message
      } else {
        line = ""
      }

      # Keep the final 60 raw lines, or a 60-line window through 20 lines
      # after the last crash marker. Recovery errors can push the crash far back.
      slot = NR % 60
      recent[slot] = line
      if (crash) {
        anchor = NR
        for (i = 0; i < 60; i++) excerpt[i] = recent[i]
      } else if (anchor && NR <= anchor + 20) {
        excerpt[slot] = line
      }
    }
    END {
      if (anchor) print "PostgreSQL crashed during this stage; the migrations are not judged"
      else print "PostgreSQL restart evidence: none found in the server log"
      print "PostgreSQL server log (up to 60 lines; potentially sensitive messages omitted):"
      end = anchor && NR > anchor + 20 ? anchor + 20 : NR
      for (i = (end > 60 ? end - 59 : 1); i <= end; i++) {
        line = anchor ? excerpt[i % 60] : recent[i % 60]
        if (line != "") print line
      }
    }
  '
}

report_postgres_failure() {
  local state excerpt
  state="$(docker inspect --format 'status={{.State.Status}} OOMKilled={{.State.OOMKilled}} exit_code={{.State.ExitCode}}' "$CONTAINER" 2>/dev/null)" || state='unavailable'
  printf 'PostgreSQL container state: %s\n' "$state"
  if excerpt="$(docker logs "$CONTAINER" 2>&1 | postgres_failure_excerpt)"; then
    printf '%s\n' "$excerpt"
  else
    echo 'PostgreSQL server log unavailable; restart status unknown'
  fi
}

cleanup() {
  docker rm -fv "$CONTAINER" >/dev/null 2>&1 || true
}
finish() {
  local rc="$1"
  if (( rc != 0 )) && [[ -n "$postgres_ready" ]]; then
    report_postgres_failure >&2 || true
  fi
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
    # Every database made from template1 has TimescaleDB and holds one scheduler worker. The
    # stages leave more of them than the default limit of 16, and past it a new database's
    # jobs never start, which the v2 pause test needs.
    docker run -d --name "$CONTAINER" \
      -e POSTGRES_PASSWORD="$PASSWORD" \
      -p "$PUBLISH" \
      "$IMAGE" -c max_prepared_transactions=10 \
      -c timescaledb.max_background_workers=64 -c max_worker_processes=128 >/dev/null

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
postgres_ready=1
phase end "PostgreSQL readiness"

if [[ "$MODE" == verify ]]; then
  # Query the running server once, before any stage can publish a receipt.
  if ! server_version="$(docker exec "$CONTAINER" psql -U postgres -X -tAc 'SHOW server_version_num' | tr -d '[:space:]')" ||
     [[ ! "$server_version" =~ ^[1-9][0-9]{5}$ ]]; then
    echo "::error::could not read PostgreSQL server_version_num from $CONTAINER" >&2
    exit 1
  fi
  server_major="$((server_version / 10000))"
  if [[ -n "${MDIFF_EXPECT_PG_MAJOR:-}" && "$server_major" != "$MDIFF_EXPECT_PG_MAJOR" ]]; then
    echo "::error::migration verify expected PostgreSQL $MDIFF_EXPECT_PG_MAJOR, but the server reports PostgreSQL $server_major (server_version_num=$server_version)" >&2
    exit 1
  fi
  # This expectation belongs to this server. Nested fixtures start their own.
  unset MDIFF_EXPECT_PG_MAJOR
  echo "==> Verified running PostgreSQL $server_major (server_version_num=$server_version)"
fi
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

# Witness files list one Go test or subtest per line, in C-locale order.
read_witnesses() {
  local file="$ROOT/hack/witnesses/$1.txt"
  if [[ ! -f "$file" || ! -r "$file" ]]; then
    echo "missing or unreadable PostgreSQL witness list: $file" >&2
    return 1
  fi
  LC_ALL=C awk '
    function reject(reason) {
      print FILENAME ":" FNR ": " reason > "/dev/stderr"
      invalid = 1
      exit 1
    }
    /^[[:space:]]*(#|$)/ { next }
    $0 !~ /^Test[A-Za-z0-9_]+(\/[A-Za-z0-9_-]+)*$/ { reject("invalid witness name: " $0) }
    seen[$0]++ { reject("duplicate witness: " $0) }
    $0 < previous { reject("unsorted witness: " $0 " follows " previous) }
    { previous = $0; print }
    END { if (!invalid && !previous) reject("empty PostgreSQL witness list") }
  ' "$file"
}

require_witness_passes() {
  local output="$1" names="$2" label="$3"
  LC_ALL=C awk -v names="$names" -v label="$label" '
    /^--- PASS: [^ /]+ [(]/ || /^[[:blank:]]+--- PASS: [^ /]+\/[^ ]+ [(]/ {
      sub(/^[[:blank:]]*--- PASS: /, "")
      passed[$1] = 1
    }
    END {
      count = split(names, required, "\n")
      for (i = 1; i <= count; i++) {
        if (!passed[required[i]]) {
          print "missing " label " pass for " required[i] > "/dev/stderr"
          missing = 1
        }
      }
      exit missing
    }
  ' <<<"$output"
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
  # Run the entire suite uncached, and require a live drill pass even if other tests pass.
  local output status
  echo "==> Running the tenant-purge drill"
  output="$(DC_IT_PGPORT="$HOST_PORT" go test -tags integration -count=1 -timeout 20m -v ./... 2>&1)" || {
    status=$?
    printf '%s\n' "$output"
    return "$status"
  }
  grep -E '^ok[[:space:]]' <<<"$output" || true
  require_witness_passes "$output" TestPurgeDrillErasesOneTenantAndLeavesTheOther "tenant-purge drill" || return 1

  # Use the same psql protocol and verdict as the stamped overlap, on temp tables.
  local names
  names="$(read_witnesses upgrade-overlap)" || return 1
  output="$(python3 "$ROOT/hack/lib/upgrade-overlap.py" TestUpgradeOverlapPostgres "$CONTAINER")" || {
    printf '%s\n' "$output"
    return 1
  }
  printf '%s\n' "$output"
  require_witness_passes "$output" "$names" "upgrade overlap PostgreSQL" || return 1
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
  require_witness_passes "$(<"$rdb_out")" $'TestAGuestConnectsToADatabaseItDoesNotOwn\nTestARealMissingDatabaseSurvivesEveryLayerAsOne' "core/rdb guest" || return 1
  # Tests that exist only from a major onward skip below it, and the go job's integration
  # (core) leg runs PostgreSQL 16, where hack/silent-skip-allowlist.txt allows their skip on
  # the promise kept HERE: on a PostgreSQL 17 server they must PASS, not skip and not vanish.
  # The lock cleanup's witness must PASS on every major, not skip.
  local names
  names="$(read_witnesses guest-pg)" || return 1
  require_witness_passes "$(<"$rdb_out")" "$names" "core/rdb PostgreSQL $server_major" || return 1
  if [ "$server_major" -ge 17 ]; then
    names="$(read_witnesses guest-pg17)" || return 1
    require_witness_passes "$(<"$rdb_out")" "$names" "core/rdb PostgreSQL $server_major" || return 1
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
  # is per PACKAGE (schema, provider, usage, writerslot, opjournal, commitpoint): one package's tests running does not vouch for the other's,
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
      go test -tags fleetpg -count=1 -timeout 20m -json ./provider/... | record_fleetpg_count provider TestFleetPG 161 64 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./usage | record_fleetpg_count usage TestFleetPG 1 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./writerslot | record_fleetpg_count writerslot TestFleetPG 59 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./opjournal | record_fleetpg_count opjournal TestFleetPG 14 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./commitpoint | record_fleetpg_count commitpoint TestFleetPG 43 24 &&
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
      DC_FLEET_PG_DSN="$f6s_dsn" go test -tags fleetpg -count=1 -timeout 15m -json -run '^TestFleetPG(OTA|Commands)' ./model |
      record_fleetpg_count fleet_ota TestFleetPG 16 16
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
  local names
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
  names="$(read_witnesses rollout-fence)" || return 1
  require_witness_passes "$fence_pg_out" "$names" "core rollout fence PostgreSQL" || return 1

  # The user-management migration must refuse a table owned by the wrong role.
  if ! fence_migration_out="$(cd "$ROOT/backend/services/user-management" &&
      DCCTL_TEST_POSTGRES_URL="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      go test -count=1 -v -timeout 2m -run '^TestRolloutFenceOwnershipPostgres$' ./schema 2>&1)"; then
    printf '%s\n' "$fence_migration_out"
    exit 1
  fi
  printf '%s\n' "$fence_migration_out"
  names="$(read_witnesses rollout-fence-migration)" || return 1
  require_witness_passes "$fence_migration_out" "$names" "user-management rollout fence PostgreSQL" || return 1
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
  claims_witnesses migration-lock
  run_claims_tests backend/tools/migrationdiff . integration '^TestMigrationLock' "${witness_names[@]}"
  claims_witnesses migration-upgrade
  run_claims_tests backend/tools/migrationdiff . integration '^TestUpgrade(UnderOldWriters|CredentialReaders|LostCommit|PriorUnit)' "${witness_names[@]}"
  claims_witnesses alter-busy
  run_claims_tests backend/core ./rdb integration '^Test(AlterBusyTable(AlarmCyclePurge|AttemptSharesOneWait|CallbackRollback|ChangeSpendsTheSharedWait)|AlterBusyTables(ReleasesBeforeRetry|ShareOnlyLockTime)|MigrationStartupOneDeadlinePostgres)$' "${witness_names[@]}"
  claims_witnesses purge-two-slots
  run_claims_tests backend/services/user-management ./purge integration '^TestPurgeTwoSlots' "${witness_names[@]}"
  claims_witnesses provider-runtime
  run_claims_tests backend/services/user-management . integration '^TestProviderRuntimePostgres$' "${witness_names[@]}"
  claims_witnesses replacement-preflight
  run_claims_tests backend/services/device-management . integration '^TestTheReplacementPreflightRunsOnTheMigrateDocumentPostgres$' "${witness_names[@]}"

  echo "==> Checking AI provider credential pairing on PostgreSQL $claims_major"
  run_claims_tests backend/services/ai-inference ./model integration '^TestProviderCreateHidesRowUntilKeyCommitPG$' \
    TestProviderCreateHidesRowUntilKeyCommitPG
  run_claims_tests backend/services/ai-inference ./inference integration '^TestResolveProviderCredentialPairPG$' \
    TestResolveProviderCredentialPairPG

  echo "==> Checking notification channel credentials on PostgreSQL $claims_major"
  claims_witnesses notification-channel-pair
  DC_IT_PGPASSWORD="$PASSWORD" run_claims_tests backend/services/notification-management ./model integration '^TestChannelPair' \
    "${witness_names[@]}"

  echo "==> Running user-management's claims journal suite on PostgreSQL $claims_major"
  claims_witnesses claims-journal
  run_claims_tests backend/services/user-management ./iam integration '^TestClaimsV20' "${witness_names[@]}"
  claims_witnesses claims-signer
  run_claims_tests backend/services/user-management ./identity integration '^TestClaimsV20ActivationSigner' "${witness_names[@]}"

  echo "==> Running device-management's attribute orphan sweep on PostgreSQL $claims_major"
  claims_witnesses attribute-orphan-sweep
  run_claims_tests backend/services/device-management ./model integration '^TestAttributeOrphanSweep.*Postgres$' \
    "${witness_names[@]}"

  echo "==> Running device-management claims owner tests on PostgreSQL $claims_major"
  claims_witnesses claims-device-management
  claims_fixture_witnesses backend/services/device-management
  run_claims_tests backend/services/device-management ./model integration,claimsfixture \
    "^(TestClaimsV20DM.*|TestEveryEdgeDeleteHoldsItsRowWhenItStampsTheDeletion|TestClaimsWriterAndCleanupOnPostgres|TestAttributeJournalHoldBracketsFleetPostingOnPostgres|$(IFS='|'; echo "${fixture_witnesses[*]}"))\$" \
    "${witness_names[@]}" "${fixture_witnesses[@]}"

  # The tests whose subject is the switched-off build run under claims_dormant, by exact
  # name, and the enforcing runs leave them out.
  local off_build
  claims_witnesses claims-dormant-update-management
  off_build="^($(IFS='|'; echo "${witness_names[*]}"))\$"
  run_claims_tests backend/services/update-management ./model integration,claims_dormant "$off_build" "${witness_names[@]}"
  claims_witnesses claims-dormant-update-management-startup
  run_claims_tests backend/services/update-management . integration,claims_dormant \
    "^($(IFS='|'; echo "${witness_names[*]}"))\$" "${witness_names[@]}"

  echo "==> Running update-management issuer tests on PostgreSQL $claims_major"
  claims_witnesses claims-update-management
  CLAIMS_SKIP="$off_build" run_claims_tests backend/services/update-management ./model integration '^TestClaimsV20OTA' "${witness_names[@]}"

  claims_witnesses claims-dormant-command-delivery
  run_claims_tests backend/services/command-delivery ./model integration,claims_dormant \
    "^($(IFS='|'; echo "${witness_names[*]}"))\$" "${witness_names[@]}"

  echo "==> Running command-delivery claims owner tests on PostgreSQL $claims_major"
  claims_witnesses claims-command-delivery
  claims_fixture_witnesses backend/services/command-delivery
  local cd_witnesses=("${witness_names[@]}" "${fixture_witnesses[@]}")
  # Bounds the memory this package's build takes beside the replay.
  GOFLAGS="${GOFLAGS:-} -p=2" run_claims_tests backend/services/command-delivery ./model integration,claimsfixture \
    "^($(IFS='|'; echo "${cd_witnesses[*]}"))\$" "${cd_witnesses[@]}"
}

# claims_witnesses <list>: sets witness_names to the names in hack/witnesses/<list>.txt.
claims_witnesses() {
  local names
  names="$(read_witnesses "$1")" || exit 1
  mapfile -t witness_names <<<"$names"
}

# claims_fixture_witnesses <module>: sets fixture_witnesses to every listed test of the module.
claims_fixture_witnesses() {
  local names more
  names="$(claims_fixture_names "$1" unit)" && more="$(claims_fixture_names "$1" postgres)" &&
    claims_fixture_inventory "$1" all || exit 1
  mapfile -t fixture_witnesses <<<"$names"$'\n'"$more"
}

# run_claims_tests <module> <package> <tags> <run pattern> <TestName>...
# CLAIMS_SKIP, when set, is a go test -skip pattern.
run_claims_tests() {
  local module="$1" package="$2" tags="$3" pattern="$4" claims_out
  shift 4
  # device-management's suite takes three and a half minutes in CI and still grows.
  if ! claims_out="$(cd "$ROOT/$module" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      DC_IT_PGMAJOR="$claims_major" go test -tags "$tags" -count=1 -timeout 20m -v -run "$pattern" \
      ${CLAIMS_SKIP:+-skip "$CLAIMS_SKIP"} "$package" 2>&1)"; then
    printf '%s\n' "$claims_out"
    exit 1
  fi
  printf '%s\n' "$claims_out"
  require_named_passes "PostgreSQL $claims_major" "$claims_out" "$@" || exit 1
}

stage_effect_permit() {
  local names
  # The device permit's partial unique index and recovery transitions need actual
  # PostgreSQL sessions. Run on both majors, with each witness required to pass.
  echo "==> Running device-management's effect permit PostgreSQL suite"
  names="$(read_witnesses effect-permit)" || return 1
  if ! permit_pg_out="$(cd "$ROOT/backend/services/device-management" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      go test -tags integration -count=1 -timeout 5m -v -run '^TestEffectPermitPostgres' ./model 2>&1)"; then
    printf '%s\n' "$permit_pg_out"
    exit 1
  fi
  printf '%s\n' "$permit_pg_out"
  require_witness_passes "$permit_pg_out" "$names" "effect permit PostgreSQL" || return 1
}

stage_protocol_storage() {
  local names
  # The trigger, rolling writes and purge must agree on both PostgreSQL majors.
  echo "==> Running device-management's protocol-2 storage PostgreSQL suite"
  names="$(read_witnesses protocol-storage)" || return 1
  if ! fleet_storage_out="$(cd "$ROOT/backend/services/device-management" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      go test -tags integration -count=1 -timeout 5m -v -run '^TestFleetExecutionV2Postgres' ./schema ./model 2>&1)"; then
    printf '%s\n' "$fleet_storage_out"
    exit 1
  fi
  printf '%s\n' "$fleet_storage_out"
  require_witness_passes "$fleet_storage_out" "$names" "protocol-2 storage PostgreSQL" || return 1
}

# Every database holds a TimescaleDB job scheduler for as long as it exists, and the stages
# before this one leave more databases than there are worker slots. The v2 pause test needs a
# job to start in a database it creates, so give the slots back.
free_job_schedulers() {
  docker exec -i "$CONTAINER" bash -euo pipefail <<'EOS'
q=(psql -h 127.0.0.1 -U postgres -X -v ON_ERROR_STOP=1 -Atq)
dbs="$("${q[@]}" -c "SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate")"
while read -r db; do
  # Without the extension the function does not exist, and naming it is an error.
  has="$("${q[@]}" -d "$db" -c "SELECT count(*) FROM pg_extension WHERE extname = 'timescaledb'" </dev/null)"
  [ "$has" = 0 ] || "${q[@]}" -d "$db" -c "SELECT _timescaledb_functions.stop_background_workers()" </dev/null >/dev/null
done <<< "$dbs"
used="$("${q[@]}" -c "SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'TimescaleDB Background Worker Scheduler'")"
echo "==> Job schedulers still running, over $(wc -l <<< "$dbs") databases: $used"
EOS
}

stage_instance_logins() {
  local names
  # dcctl's per-instance database logins. PostgreSQL 16 changed what CREATEROLE grants,
  # and whether one instance's login is refused by another instance's database — the
  # property these exist for — is the server's behaviour, which nothing short of a
  # server can check. So they run on every major this script is run against. Without
  # DCCTL_TEST_POSTGRES_URL they skip, which is why the `go` job's green says nothing
  # about them.
  free_job_schedulers || { echo "could not stop the job schedulers the earlier stages left" >&2; exit 1; }
  echo "==> Running dcctl's per-instance database suite"
  if ! dcctl_db_out="$(cd "$ROOT/backend/cli" &&
      DCCTL_TEST_POSTGRES_URL="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      go test -count=1 -timeout 10m -v -run 'InstanceDatabase|Provisioner|ADropBlockedByASuperuserSession|ProviderAbortProofPostgres|ProviderHandoffPostgres|ProviderPublicationPostgres|ParquetRestore' ./bootstrap 2>&1)"; then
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
  # Require named subtests too. Their parent can pass if a subtest is renamed away.
  names="$(read_witnesses instance-logins)" || return 1
  require_witness_passes "$dcctl_db_out" "$names" "dcctl instance database PostgreSQL" || return 1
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
