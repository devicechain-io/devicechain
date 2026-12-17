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
#   hack/migration-diff.sh verify     # assert the chains still reproduce the goldens
#   hack/migration-diff.sh coverage   # assert the tenant purge accounts for every table
#   hack/migration-diff.sh replay     # assert every migration is individually re-runnable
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

cleanup() { docker rm -f "$CONTAINER" >/dev/null 2>&1 || true; }
trap cleanup EXIT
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
      IMAGE="$("$ROOT/hack/docker-pull.sh" "$IMAGE")" || exit 1
    fi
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
    for _ in $(seq 1 60); do
      if docker exec "$CONTAINER" pg_isready -U postgres >/dev/null 2>&1; then ok=1; break; fi
      echo -n "."; sleep 1
    done
    echo
    [ "${ok:-}" = 1 ] || { echo "Postgres did not become ready" >&2; docker logs "$CONTAINER" | tail -20 >&2; exit 1; }
    ;;
  operand)
    # shellcheck source=../deploy/images/timescaledb/standalone.sh
    . "$ROOT/deploy/images/timescaledb/standalone.sh"
    HOST_PORT="$(dc_operand_start "$IMAGE" "$CONTAINER" "$PUBLISH")"
    echo "==> Postgres published on 127.0.0.1:$HOST_PORT"
    ;;
  *)
    echo "unknown MDIFF_LAUNCH='$LAUNCH' (expected 'entrypoint' or 'operand')" >&2
    exit 2
    ;;
esac

echo "==> Running migrationdiff (mode=$MODE)"
cd "$TOOL_DIR"
go run . \
  -mode "$MODE" \
  -container "$CONTAINER" \
  -host "$HOST" -port "$HOST_PORT" \
  -user postgres -password "$PASSWORD" \
  -db "$DB" \
  -golden-dir "$GOLDEN_DIR"

# The tenant-purge coverage gate, over the database `verify` just migrated. It re-runs
# the chains first, which is a no-op on an already-migrated database, so the only cost
# here is the classification itself.
if [ "$MODE" = "verify" ]; then
  echo "==> Running migrationdiff (mode=coverage)"
  go run . \
    -mode coverage \
    -host "$HOST" -port "$HOST_PORT" \
    -user postgres -password "$PASSWORD" \
    -db "$DB"

  # The REPLAY gate. `verify` compares pg_dump output, which is blind to this property by
  # construction: gormigrate skips an ID it has already recorded, so running a chain twice
  # is a no-op that produces an identical dump. Every migrations.go tells the next
  # maintainer their migration must be individually re-runnable — this is the first thing
  # that checks.
  #
  # It works in its own database (<db>_replay) because it repeatedly DROPs and rebuilds
  # schemas, which would destroy the artefact `verify` above just finished asserting
  # against the goldens. Nothing after this point reads that database today — the drill
  # builds its own — so the separation is defensive: it is what keeps a check ADDED after
  # this one from silently running against a rebuilt schema.
  echo "==> Running migrationdiff (mode=replay)"
  go run . \
    -mode replay \
    -container "$CONTAINER" \
    -host "$HOST" -port "$HOST_PORT" \
    -user postgres -password "$PASSWORD" \
    -db "$DB"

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

  # The fleet module's real-Postgres suite (build tag fleetpg). The fleet schema and its
  # writer-exclusion protocol are row locks, triggers, partial indexes and roles, which SQLite
  # cannot test, and nothing else in CI has a Postgres a unit test can reach. Each test makes
  # its own database on this server, so nothing here touches the one `verify` asserted.
  #
  # 🔴 The COUNT of passed TestFleetPG* tests is asserted, not just the exit status: without the
  # tag the tests are not compiled, so a mistyped tag reports success over an empty suite. The floor
  # is per PACKAGE (schema, provider, writerslot, opjournal, commitpoint): one package's tests running does not vouch for the other's,
  # and a package that stopped compiling its tagged files would otherwise hide behind the rest.
  # Raise a floor when tests are added; never lower it.
  # `pipefail` keeps go test's own status.
  echo "==> Running the fleet module's real-Postgres suite"
  ( cd "$ROOT/backend/fleet" && set -o pipefail &&
      export DC_FLEET_PG_DSN="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" &&
      go build -tags fleetpg ./... &&
      go vet -tags fleetpg ./... &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./schema | "$ROOT/hack/check-fleetpg-count.sh" TestFleetPG 11 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./provider | "$ROOT/hack/check-fleetpg-count.sh" TestFleetPG 1 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./writerslot | "$ROOT/hack/check-fleetpg-count.sh" TestFleetPG 59 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./opjournal | "$ROOT/hack/check-fleetpg-count.sh" TestFleetPG 14 &&
      go test -tags fleetpg -count=1 -timeout 20m -json ./commitpoint | "$ROOT/hack/check-fleetpg-count.sh" TestFleetPG 41 22 &&
      go test -tags fleetpg -count=1 -timeout 20m ./internal/... ) || {
    echo "the fleet module's real-Postgres suite FAILED" >&2
    exit 1
  }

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
        "$ROOT/hack/check-fleetpg-count.sh" TestFleetPGBulkChange 15 15 < "$DC_F6S_REPORT_DIR/clean.jsonl"
    else
      cd "$ROOT/backend/services/device-management" &&
        env DC_FLEET_PG_DSN="$f6s_dsn" go test -tags fleetpg -count=1 -timeout 15m -json -run '^TestFleetPGBulkChange' ./model |
        "$ROOT/hack/check-fleetpg-count.sh" TestFleetPGBulkChange 15 15
    fi
  ) || {
    echo "device-management's bulk-change real-Postgres suite FAILED" >&2
    exit 1
  }
  echo "==> Running device-management's snapshot-planner real-Postgres controls"
  python3 "$ROOT/hack/f6m-pg-controls.py" --check-plants
  (
    set -o pipefail
    if [ "$LAUNCH" = operand ]; then f6m_major=17; else f6m_major=16; fi
    f6m_report="${DC_F6M_REPORT_DIR:-$(mktemp -d)}"
    echo "==> Snapshot-planner reports in $f6m_report"
    env DC_FLEET_PG_DSN="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      python3 "$ROOT/hack/f6m-pg-controls.py" --pg-major "$f6m_major" \
        --image-id "$(docker inspect --format '{{.Image}}' "$CONTAINER")" --output "$f6m_report" &&
      "$ROOT/hack/check-fleetpg-count.sh" TestFleetPGSnapshotPlan 28 28 < "$f6m_report/clean.jsonl"
  ) || {
    echo "device-management's snapshot-planner real-Postgres suite FAILED" >&2
    exit 1
  }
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

  # Require all five witnesses on the actual major under test, even if a
  # build tag or a renamed test would otherwise leave a successful empty run.
  claims_major=16
  if [ "$LAUNCH" = operand ]; then claims_major=17; fi
  echo "==> Running user-management's claims journal suite on PostgreSQL $claims_major"
  if ! claims_out="$(cd "$ROOT/backend/services/user-management" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      DC_IT_PGMAJOR="$claims_major" go test -tags integration -count=1 -timeout 5m -v -run '^TestClaimsV20' ./iam 2>&1)"; then
    printf '%s\n' "$claims_out"
    exit 1
  fi
  printf '%s\n' "$claims_out"
  for witness in RequestReplayAndConflict OneOpenOperationAndLeaseTakeover ReceiptBindingAndDecisionUniqueness \
      PolicyRevisionConstraintsAndOldWriter UMCrashReplayAndTenantErasure; do
    if ! grep -q -- "^--- PASS: TestClaimsV20$witness (" <<<"$claims_out"; then
      echo "missing PostgreSQL $claims_major pass for TestClaimsV20$witness" >&2
      exit 1
    fi
  done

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

  # The trigger, rolling writes and purge must agree on both PostgreSQL majors.
  echo "==> Running device-management's protocol-2 storage PostgreSQL suite"
  if ! fleet_storage_out="$(cd "$ROOT/backend/services/device-management" && DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT="$HOST_PORT" \
      go test -tags integration -count=1 -timeout 5m -v -run '^TestFleetExecutionV2Postgres' ./schema ./model 2>&1)"; then
    printf '%s\n' "$fleet_storage_out"
    exit 1
  fi
  printf '%s\n' "$fleet_storage_out"
  for storage_test in ReplayAndOldShape Counters PurgeLineWriter ErasureChunks ScalePlanning ScalePlanningCachedRead PartitionedDueGenericPlan; do
    if ! grep -q -- "--- PASS: TestFleetExecutionV2Postgres$storage_test (" <<<"$fleet_storage_out"; then
      echo "device-management's protocol-2 storage PostgreSQL suite did not pass $storage_test" >&2
      exit 1
    fi
  done

  # dcctl's per-instance database logins. PostgreSQL 16 changed what CREATEROLE grants,
  # and whether one instance's login is refused by another instance's database — the
  # property these exist for — is the server's behaviour, which nothing short of a
  # server can check. So they run on every major this script is run against. Without
  # DCCTL_TEST_POSTGRES_URL they skip, which is why the `go` job's green says nothing
  # about them.
  echo "==> Running dcctl's per-instance database suite"
  if ! dcctl_db_out="$(cd "$ROOT/backend/cli" &&
      DCCTL_TEST_POSTGRES_URL="postgres://postgres:$PASSWORD@127.0.0.1:$HOST_PORT/postgres?sslmode=disable" \
      go test -count=1 -timeout 10m -v -run 'InstanceDatabase|Provisioner|ADropBlockedByASuperuserSession' ./bootstrap 2>&1)"; then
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
           TestInstanceDatabaseUpgradeRestoresADisabledInstanceLoginUnderAdmission            TestInstanceDatabaseFenceTakeoverLeavesNoSchemaOrConnect; do
    if ! grep -q -- "--- PASS: $t" <<<"$dcctl_db_out"; then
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
fi

echo "==> Done."
