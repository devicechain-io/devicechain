#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# bash hack/check-claim-bridge.sh 16  (repeat with 17)
# Requires the local v1.18.0 tag, Go, Docker, jq, tar and diff. The tag's
# migrationdiff probes Timescale even for areas without hypertables.
set -euo pipefail
umask 077

die() { echo "claim bridge: $*" >&2; exit 1; }
[[ $# == 1 && "$1" =~ ^(16|17|selftest)$ ]] || die "usage: bash hack/check-claim-bridge.sh 16|17|selftest"
major="$1"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
container=""
cleanup() {
  if [[ -n "$container" ]]; then docker rm -fv "$container" >/dev/null; fi
  rm -rf "$work"
}
trap cleanup EXIT

# One line per trigger, including the owner. Keep duplicates and compare
# BOTH directions, including CD's empty command_batches trigger set.
canonical() {
  jq -cS -s 'sort_by(.Owner,.Table,.Trigger)[]'
}

compare() {
  diff -u --label BridgeTriggersV20 --label "v1.18.0 PG$major" "$work/expected" "$work/actual"
}

# Reject an unrelated diff or a failed tool as evidence of the planted fault.
expect_disabled() {
  local rc=0
  compare >"$work/diff" || rc=$?
  [[ "$rc" == 1 ]] || die "disabled trigger did not give a catalog mismatch (status $rc)"
  jq -cS 'if .Owner=="device-management" and .Table=="entity_attributes" and
      .Trigger=="dc_enforce_control_write" then .Enabled="D" else . end' "$work/expected" >"$work/planted"
  diff -u "$work/planted" "$work/actual" || die "unexpected difference during negative control"
  cat "$work/diff"
}

if [[ "$major" == selftest ]]; then
  canonical >"$work/expected" <<'ROWS'
{"Owner":"device-management","Table":"entity_attributes","Trigger":"dc_enforce_control_write","Enabled":"A","SourceSHA256":"one"}
{"Owner":"command-delivery","Table":"commands","Trigger":"usage","NewTable":"rows","SearchPath":"pg_catalog","EventMask":4,"Function":"count"}
ROWS
  canonical <"$work/expected" >"$work/actual"
  compare
  if (expect_disabled) >/dev/null 2>&1; then die "accepted a missing plant"; fi
  for change in 'del(.NewTable)' 'del(.SearchPath)' '.EventMask=23' '.Function="other"' \
      '.Table="other"' '.SourceSHA256="two"' '.Invalid="WHEN"' 'select(.Owner=="command-delivery")' '.,.'; do
    jq -cS "$change" "$work/expected" >"$work/actual"
    if compare >/dev/null; then die "accepted $change"; fi
  done
  if (expect_disabled) >/dev/null 2>&1; then die "unrelated drift passed as a disabled trigger"; fi
  jq -cS 'if .Enabled=="A" then .Enabled="D" else . end' "$work/expected" >"$work/actual"
  expect_disabled >/dev/null
  echo "Bridge comparison fixtures passed (no database)"
  exit 0
fi

# Do not inherit a workspace pointing at the other tree. Only the expected
# side imports the candidate. No source parsing or normalized dump hashes.
unset GOWORK
commit="$(git -C "$root" rev-parse --verify 'refs/tags/v1.18.0^{commit}')"
echo "v1.18.0 $commit against PG$major"
git -C "$root" archive "$commit" go.work go.work.sum backend deploy examples/ota-device |
  tar -xf - -C "$work"
cat >"$work/expected.go" <<'GO'
// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

func main() {
	out := json.NewEncoder(os.Stdout)
	for _, owner := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		guards, err := cj.BridgeTriggersV20(owner)
		if err != nil || len(guards) == 0 {
			panic("missing bridge contract for " + owner)
		}
		for _, guard := range guards {
			if err := out.Encode(struct {
				Owner string
				cj.BridgeTrigger
			}{owner, guard}); err != nil {
				panic(err)
			}
		}
	}
}
GO
(cd "$root/backend/core" && go run -p 2 "$work/expected.go") | canonical >"$work/expected"

container="$(docker run -d -p 127.0.0.1::5432 -e POSTGRES_PASSWORD=postgres "timescale/timescaledb:latest-pg$major" | tr -d '\r')"
port="$(docker port "$container" 5432/tcp | tr -d '\r')"
[[ "$port" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || die "unexpected port $port"
port="${BASH_REMATCH[1]}"
for i in {1..60}; do
  if docker exec "$container" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; then break; fi
  (( i < 60 )) || die "PostgreSQL did not start"
  sleep 1
done
psql_in() {
  docker exec -i "$container" psql -XAtq -v ON_ERROR_STOP=1 -U postgres -d "$1" | tr -d '\r'
}
[[ "$(psql_in postgres <<<"SELECT current_setting('server_version_num')::int / 10000")" == "$major" ]] ||
  die "server is not PG$major"

# snapshot writes only inside the disposable archive. Read the resulting
# database directly while it is still running, never the snapshot text.
(
  cd "$work/backend/tools/migrationdiff"
  go run -p 2 . -mode snapshot -only device-management,command-delivery -golden-dir scratch \
    -container "$container" -host 127.0.0.1 -port "$port" -db claimbridge
)

catalog() {
  psql_in claimbridge <<'SQL' | canonical
SELECT jsonb_build_object(
    'Owner', n.nspname, 'Table', c.relname, 'Trigger', t.tgname,
    'EventMask', t.tgtype, 'Enabled', t.tgenabled, 'Function', p.proname,
    'SourceSHA256', encode(sha256(convert_to(p.prosrc,'UTF8')),'hex'),
    'NewTable', coalesce(t.tgnewtable::text,''),
    'SearchPath', CASE WHEN p.proconfig IS NULL THEN ''
                       WHEN p.proconfig=ARRAY['search_path=pg_catalog'] THEN 'pg_catalog'
                       ELSE p.proconfig::text END
  ) || jsonb_strip_nulls(jsonb_build_object('Invalid', CASE
    WHEN t.tgisinternal THEN 'internal'
    WHEN t.tgqual IS NOT NULL THEN 'WHEN'
    WHEN t.tgattr::text<>'' THEN 'column filter'
    WHEN t.tgnargs<>0 OR p.pronargs<>0 THEN 'arguments'
    WHEN t.tgoldtable IS NOT NULL THEN 'old transition table'
    WHEN p.pronamespace<>c.relnamespace THEN 'function schema'
    WHEN p.prorettype<>'trigger'::regtype THEN 'return type'
    WHEN p.provolatile<>'v' THEN 'volatility'
    WHEN p.prosecdef THEN 'security definer'
    WHEN l.lanname<>'plpgsql' THEN 'language'
    WHEN c.relkind<>'r' OR c.relpersistence<>'p' THEN 'relation kind or persistence'
  END))
FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid
JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
JOIN pg_catalog.pg_language l ON l.oid=p.prolang
WHERE (n.nspname='device-management' AND c.relname='entity_attributes')
   OR (n.nspname='command-delivery' AND c.relname IN ('commands','command_batches','command_control_verdicts'));
SQL
}

catalog >"$work/actual"
compare
echo "PG$major: v1.18.0 DM and CD triggers match BridgeTriggersV20"
psql_in claimbridge <<'SQL'
ALTER TABLE "device-management".entity_attributes DISABLE TRIGGER dc_enforce_control_write;
SQL
catalog >"$work/actual"
expect_disabled
echo "PG$major: rejected the disabled DM trigger"
