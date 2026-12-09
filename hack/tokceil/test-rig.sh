#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Offline sampler-to-judge contract. No kubeconfig, Go, or cluster commands.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
rig="$here/../tokceil-rig.sh"
# shellcheck source=exercise.sh
source "$here/exercise.sh"
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) jq() { command jq -b "$@"; } ;; esac

(
  # cmd_skew in exercise.sh reads the repo root and baseline tag.
  # shellcheck disable=SC2034
  root="$(cd "$here/../.." && pwd)"
  # shellcheck disable=SC2034
  DC_BASELINE_TAG=v1.12.1
  # cmd_skew and baseline_feature in exercise.sh invoke these offline stubs.
  # shellcheck disable=SC2329
  need() { :; }
  # shellcheck disable=SC2329
  git() {
    case "$3" in
      rev-parse) return 0 ;;
      grep) [[ "${*: -1}" == backend/services/user-management/main.go ]] ;;
      *) return 2 ;;
    esac
  }
  # shellcheck disable=SC2329
  prepare_evidence() {
    # cmd_skew sets this local before invoking the stub.
    [[ "${baseline_has_mode:?cmd_skew must detect the mode metric}" == true ]] ||
      { echo 'skew missed the mode metric registration' >&2; exit 1; }
    exit 0
  }
  cmd_skew
)

tmp="$(mktemp -d)"
cleanup() {
  rm -f -- "$tmp/before/"* "$tmp/after/"* "$tmp/mcp/"* "$tmp/"*.json "$tmp/"*.samples "$tmp/pass" "$tmp/gap"
  rmdir -- "$tmp/before" "$tmp/after" "$tmp/mcp" "$tmp"
}
trap cleanup EXIT
mkdir -p "$tmp/before" "$tmp/after" "$tmp/mcp"
cat >"$tmp/before/pods.json" <<'EOF'
{"items":[
  {"metadata":{"name":"es-1","uid":"es","labels":{"devicechain.io/functional-area":"event-sources"}},
   "spec":{"containers":[{"name":"event-sources","image":"caller:test","ports":[{"name":"ops","containerPort":9090}]}]},
   "status":{"phase":"Running","containerStatuses":[{"name":"event-sources","restartCount":0,"state":{"running":{"startedAt":"1970-01-01T00:00:01Z"}}}]}},
  {"metadata":{"name":"um-1","uid":"um","labels":{"devicechain.io/functional-area":"user-management"}},
   "spec":{"containers":[{"name":"user-management","image":"identity:test","ports":[{"name":"ops","containerPort":9090}]}]},
   "status":{"phase":"Running","containerStatuses":[{"name":"user-management","restartCount":0,"state":{"running":{"startedAt":"1970-01-01T00:00:01Z"}}}]}}
]}
EOF
cp "$tmp/before/pods.json" "$tmp/after/pods.json"
for phase in before after; do
  case "$phase" in before) at=10; count=4 ;; after) at=20; count=5 ;; esac
  printf '%s\n' "$at" >"$tmp/$phase/at"
  cat >"$tmp/$phase/es-1.prom" <<EOF
# HELP devicechain_svcclient_service_token_grant_mints_total Service token mint attempts by grant.
devicechain_svcclient_service_token_grant_mints_total{caller="event-sources",grant="command:claim,device:read",result="ok"} $count
devicechain_svcclient_service_token_grant_mints_total{result="error",grant="command:claim,device:read",caller="event-sources"} 0
devicechain_svcclient_service_token_mints_total{result="ok"} $count
devicechain_svcclient_service_token_mints_total{result="error"} 0
EOF
  cat >"$tmp/$phase/um-1.prom" <<EOF
devicechain_usermanagement_service_token_ceiling_mode{mode="observe"} 1
devicechain_usermanagement_service_token_ceiling_mode{mode="enforce"} 0
devicechain_usermanagement_service_token_checks_total{verdict="within_ceiling",caller="event-sources"} $count
EOF
done
printf '%s\n' '[{"caller":"event-sources","grant":"command:claim,device:read","kind":"direct"}]' >"$tmp/sites.json"
printf '%s\n' '[]' >"$tmp/exempt.json"
printf '%s\n' '{"complete":true,"pods":[
  {"uid":"es","area":"event-sources","started":1,"restarts":0,"retired":false},
  {"uid":"um","area":"user-management","started":1,"restarts":0,"retired":false}
]}' >"$tmp/pod-inventory.json"

bash "$rig" record "$tmp/record.json" fresh 2 "$tmp/before" "$tmp/after"
jq -e '
  .legs[0].samples | length == 4 and
  any(.[]; .uid == "es" and .image == "caller:test" and .started == 1 and .restarts == 0 and
    .at == 20 and .mints[0] == ["event-sources","command:claim,device:read","ok",5] and .mint_totals.ok == 5) and
  any(.[]; .uid == "um" and .mode == "observe" and .checks == [["event-sources","within_ceiling",5]])
' "$tmp/record.json" >/dev/null
bash "$rig" judge "$tmp/record.json" "$tmp/sites.json" "$tmp/exempt.json" >"$tmp/pass"
grep -Fxq 'TOKCEIL RIG PASS' "$tmp/pass"

# Even a complete fresh record cannot make the driverless rig pass.
rc=0
bash "$rig" judge --run "$tmp/record.json" "$tmp/run.json" "$tmp/sites.json" "$tmp/exempt.json" >"$tmp/gap" || rc=$?
[[ "$rc" == 2 ]]
grep -Fxq 'TOKCEIL RIG GAP' "$tmp/gap"
grep -Fq 'missing required leg refresh' "$tmp/gap"

# The existing judge must see the missing final UM sample as a conservation GAP.
jq 'del(.legs[0].samples[] | select(.uid == "um" and .at == 20))' "$tmp/record.json" >"$tmp/dropped.json"
rc=0
bash "$rig" judge "$tmp/dropped.json" "$tmp/sites.json" "$tmp/exempt.json" >"$tmp/gap" || rc=$?
[[ "$rc" == 2 ]]
grep -Fxq 'TOKCEIL RIG GAP' "$tmp/gap"
grep -Fq 'conservation mismatch: mints=1, checks=0' "$tmp/gap"

# A caller that vanishes during the scrape remains in the inventory.
rm "$tmp/after/es-1.prom"
bash "$rig" record "$tmp/missing.json" fresh 2 "$tmp/before" "$tmp/after"
jq -e '.legs[0].pod_inventory.pods | any(.uid == "es" and .at == 20)' "$tmp/missing.json" >/dev/null
rc=0
bash "$rig" judge "$tmp/missing.json" "$tmp/sites.json" "$tmp/exempt.json" >"$tmp/gap" || rc=$?
[[ "$rc" == 2 ]]
grep -Fq 'missing terminal sample for pod es' "$tmp/gap"
# mcp holds no service credential: zero process totals and no per-grant series are accepted,
# but a mint on it with no per-grant series is not.
cat >"$tmp/mcp/pods.json" <<'EOF2'
{"items":[
  {"metadata":{"name":"mcp-1","uid":"mcp","labels":{"devicechain.io/functional-area":"mcp"}},
   "spec":{"containers":[{"name":"mcp","image":"mcp:test","ports":[{"name":"ops","containerPort":9090}]}]},
   "status":{"phase":"Running","containerStatuses":[{"name":"mcp","restartCount":0,"state":{"running":{"startedAt":"1970-01-01T00:00:01Z"}}}]}}
]}
EOF2
printf '%s
' 10 >"$tmp/mcp/at"
printf '%s
' 'devicechain_svcclient_service_token_mints_total{result="ok"} 0'   'devicechain_svcclient_service_token_mints_total{result="error"} 0' >"$tmp/mcp/mcp-1.prom"
bash "$rig" record "$tmp/mcp.json" fresh 2 "$tmp/mcp"
jq -e '.legs[0].samples == [{area: "mcp", pod: "mcp-1", uid: "mcp", started: 1, container_id: null,
  restarts: 0, image: "mcp:test", at: 10, mint_totals: {ok: 0, error: 0}}]' "$tmp/mcp.json" >/dev/null
printf '%s
' 'devicechain_svcclient_service_token_mints_total{result="ok"} 1' >"$tmp/mcp/mcp-1.prom"
if bash "$rig" record "$tmp/mcp-minted.json" fresh 2 "$tmp/mcp" 2>/dev/null; then
  echo 'a mint with no per-grant series was accepted' >&2
  exit 1
fi

# The pre-counter allowance is explicit, retaining the release's aggregate data.
jq -n -e -L "$here" '
  include "metrics";
  {area: "event-sources", pod: "es"} |
  sample("devicechain_svcclient_service_token_mints_total{result=\"ok\"} 4"; true; false) |
  .mint_totals.ok == 4 and (has("mints") | not)
' >/dev/null
jq -n -e -L "$here" '
  include "metrics";
  {area: "user-management", pod: "um"} |
  sample("devicechain_usermanagement_service_token_checks_total{caller=\"event-sources\",verdict=\"within_ceiling\"} 4";
    false; true) |
  .checks == [["event-sources", "within_ceiling", 4]] and (has("mode") | not)
' >/dev/null

# Readiness is checked for every replica and against the pinned image, including
# the identity deployment that serves the callers.
printf '%s\n' '{"items":[{"metadata":{"name":"event-sources"},"spec":{"replicas":1}},
  {"metadata":{"name":"user-management"},"spec":{"replicas":1}}]}' >"$tmp/deployments.json"
images='{"event-sources":"caller:test","user-management":"identity:test"}'
jq '.items |= map(.status.conditions = [{type: "Ready", status: "True"}] | .status.containerStatuses[0].ready = true)' \
  "$tmp/before/pods.json" >"$tmp/ready.json"
check_ready "$images" "$tmp/deployments.json" "$tmp/ready.json"
for defect in \
  '.items[0].status.conditions[0].status = "False"' \
  '.items[0].status.containerStatuses[0].ready = false' \
  '.items[1].spec.containers[0].image = "identity:wrong"' \
  '.items[0].metadata.deletionTimestamp = "2026-12-04T00:00:00Z"' \
  'del(.items[1])'; do
  jq "$defect" "$tmp/ready.json" >"$tmp/planted.json"
  if check_ready "$images" "$tmp/deployments.json" "$tmp/planted.json"; then
    echo "readiness accepted planted defect: $defect" >&2
    exit 1
  fi
done
# Share links need trusted proxies in the instance Secret itself. The automation area's migrate
# Secret also has an `instance` key and no http block; it must not count, while the same gap in
# the instance Secret must still be refused.
b64() { printf '%s' "$1" | base64 | tr -d '\r\n'; }
with_http="$(b64 '{"infrastructure":{"http":{"trustedProxies":["10.244.0.0/24","10.244.1.0/24"]}}}')"
without_http="$(b64 '{"persistence":{"rdb":{"type":"postgres"}}}')"
printf '%s\n' "{\"items\":[
  {\"metadata\":{\"name\":\"dci-t-config\"},\"data\":{\"instance\":\"$with_http\",\"instance-runtime\":\"$with_http\"}},
  {\"metadata\":{\"name\":\"dci-t-config-automation-migrate\"},\"data\":{\"instance\":\"$without_http\"}},
  {\"metadata\":{\"name\":\"dci-t-root-key\"},\"data\":{\"rootKey\":\"$(b64 x)\"}}
]}" >"$tmp/secrets.json"
got="$(instance_trusted_proxies dci-t-config <"$tmp/secrets.json")"
[[ "$got" == 2 ]] || { echo "trusted proxies: want 2 from the instance Secret, got $got" >&2; exit 1; }
for defect in \
  '.items[0].data["instance-runtime"] = $bare' \
  '.items[0].data.instance = $bare' \
  '.items[0].data = {}' \
  '.items[0].data.instance = "bm90IGpzb24="' \
  'del(.items[0])'; do
  got="$(jq --arg bare "$without_http" "$defect" "$tmp/secrets.json" | instance_trusted_proxies dci-t-config)"
  [[ "$got" == 0 ]] || { echo "trusted proxies accepted planted defect ($got): $defect" >&2; exit 1; }
done
echo 'TOKCEIL OFFLINE CONTROLS PASS'
