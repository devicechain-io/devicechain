#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# End-to-end rig for failed-event replay, on a kind cluster of its own.
#
#   hack/replay-rig.sh all        # up, test, down (down runs even when a step fails)
#   hack/replay-rig.sh up|test|down
#   hack/replay-rig.sh selftest   # offline: each judge refuses a planted bad record
#
# WHAT `test` PROVES, with a device's own reading over its MQTT connection and dcctl's own switch:
#
#   R1  dcctl upgrade --failed-event-replay switches replay on in both services.
#       Planted: the same judge on the instance before the switch.
#   R2  A reading above the metric's maximum is recorded as INVALID and stored nowhere.
#       Planted: a reading inside the range.
#   R3  Once the metric is corrected, replay stores the reading exactly once.
#       Planted: the same replay before the metric is corrected.
#   R4  A second replay is a duplicate, and still one when only the stored event is left to say so.
#       Planted: the stored event removed as well, so the replay writes it again.
#   R5  Off refuses a replay. On again refuses a failure from before, and accepts a new one.
#       Planted: the switch record still accepting, and the recorded cutoff moved back to zero.
#   R6  Deleting the tenant removes its events, failures and every replay row.
#       Planted: one replay row put back.
#
# Each planted run is judged by the function that judges the clean run. NOT RUN IN CI except for
# `selftest`: it builds every image. Requires kind, kubectl, docker, jq, curl, go, ko, openssl.

# GraphQL documents are single-quoted on purpose: their $variables are GraphQL's, not the shell's.
# shellcheck disable=SC2016
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cluster="${DC_REPLAY_RIG_CLUSTER:-dc-replayrig}"
[[ "$cluster" =~ ^[a-z0-9]+(-[a-z0-9]+)*$ && "$cluster" != devicechain ]] ||
  { echo "refusing invalid or shared developer cluster '$cluster'" >&2; exit 2; }
kube_context="kind-$cluster"
instance="${DC_REPLAY_RIG_INSTANCE:-replayrig}"
namespace="dci-$instance"
host="$instance.localhost"
http_port="${DC_REPLAY_RIG_HTTP_PORT:-18711}"
state_dir="${DC_REPLAY_RIG_STATE:-$repo_root/.replay-rig}"
# shellcheck source=hack/lib/rig-registry.sh
source "$repo_root/hack/lib/rig-registry.sh"
min_free_gb="${DC_REPLAY_RIG_MIN_FREE_GB:-60}"
run="$(date -u +%H%M%S)"
tenant="replay-$run"
member_email="replay-admin@$instance.example"
dcctl="${DC_RIG_STAMPED_CLI:-$repo_root/backend/cli/build/dcctl}"
device_pod="replayrig-device"
device_image="${DC_REPLAY_RIG_DEVICE_IMAGE:-eclipse-mosquitto:2@sha256:860aeb5d63ce509508f6dcfb2bc8a1c1dd2bc60555b562b45ce90e52d8dabb0f}"
api="http://localhost:$http_port"
host_header=(-H "Host: $host")
um="$api/api/user-management"
dm="$api/api/device-management"
em="$api/api/event-management"
kubeconfig="$state_dir/kubeconfig"
rig_cmd="${1:-?}"
rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-replay-rig.XXXXXX")"
secrets_dir="$rig_tmp/devices"
down_on_exit=0
cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  if [[ "$down_on_exit" == 1 ]]; then (set -e; cmd_down) || rc=1; fi
  rm -rf "$rig_tmp"
  exit "$rc"
}
trap cleanup EXIT

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '    %s\n' "$*"; }
red() { printf '\033[1;33m    RED (as designed) %s\033[0m\n' "$*"; }
fail() { printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }
redact() { sed -u -E 's/^([[:space:]]*password:[[:space:]]*).+$/\1[redacted]/'; }
if command jq -b -n 1 >/dev/null 2>&1; then jq() { command jq -b "$@"; }; fi
k() { kubectl --kubeconfig "$kubeconfig" --context "$kube_context" "$@"; }
kn() { k -n "$namespace" "$@"; }
mq() { kn exec "$device_pod" -- "$@"; }

# ---------------------------------------------------------------------------
# The judges. Pure: a record in, a verdict out, one VIOLATION line when it is red.
# ---------------------------------------------------------------------------

violation() { printf 'VIOLATION: %s\n' "$*"; return 1; }

# j_switch <on|off> <accepts: true|false> <device-management's number> <event-management's number>
j_switch() {
  case "$1" in
    on)
      [[ "$2" == true ]] || { violation "the instance does not accept replays"; return; }
      [[ "$3" =~ ^[1-9][0-9]*$ ]] || { violation "device-management has no switch number ('$3')"; return; }
      [[ "$3" == "$4" ]] || { violation "the two services hold different switch numbers ($3 and $4)"; return; }
      ;;
    off)
      [[ "$2" == false ]] || { violation "the instance still accepts replays"; return; }
      [[ "${3:-0}" == 0 && "${4:-0}" == 0 ]] || { violation "a service still holds a switch number ($3 and $4)"; return; }
      ;;
    *) violation "unknown state '$1'"; return ;;
  esac
}

# j_failed <failedEvents results> <stored readings>
j_failed() {
  jq -e 'length == 1 and .[0].reason == "INVALID" and .[0].suppressed == 0 and .[0].overflow == false' >/dev/null 2>&1 <<<"$1" ||
    { violation "wanted exactly one INVALID failure, got: $1"; return; }
  [[ "$2" == 0 ]] || { violation "$2 reading(s) were stored for the failed event"; return; }
}

# j_replay <finished job> <wanted status> <wanted detail, or - for any> <stored> <wanted stored>
j_replay() {
  jq -e --arg s "$2" --arg d "$3" '.complete and (.items | length == 1) and .items[0].status == $s
    and ($d == "-" or .items[0].detailCode == $d)' >/dev/null 2>&1 <<<"$1" ||
    { violation "wanted one event $2 ($3), got: $1"; return; }
  [[ "$4" == "$5" ]] || { violation "$4 reading(s) stored, wanted $5"; return; }
}

# j_gone <"table count" lines>
j_gone() {
  [[ "$(sed '/^$/d' <<<"$1" | wc -l | tr -d ' ')" == "$(wc -w <<<"$tenant_tables" | tr -d ' ')" ]] ||
    { violation "not every table was read: $1"; return; }
  local left
  left="$(awk '$2 != "0"' <<<"$1" | sed '/^$/d' | tr '\n' ' ')"
  [[ -z "$left" ]] || { violation "rows are left: $left"; return; }
}
tenant_tables="events measurement_events failed_event_records replay_jobs replay_items replay_budgets replay_receipts
  replay_quota_accounts replay_quota_reservations replay_quota_registrations
  replay_coverage_inventories replay_coverage_owners replay_coverage_routes replay_coverage_proofs
  replay_coverage_replicas replay_coverage_replica_routes"

# j_tables <purge catalogue>: every replay table the tenant purge knows is one R6 counts.
purge_catalogue="$repo_root/backend/tools/migrationdiff/purge_coverage_area_event_management_test.go"
j_tables() {
  local t known missing=""
  known="$(sed -nE 's/^[[:space:]]*\{"event-management\.(replay_[a-z_]+)".*"tenant_id = \?".*/\1/p' <<<"$1")"
  [[ -n "$known" ]] || { violation "the purge catalogue names no replay table"; return; }
  for t in $known; do [[ " $(tr -s '\n ' ' ' <<<"$tenant_tables") " == *" $t "* ]] || missing+=" $t"; done
  [[ -z "$missing" ]] || { violation "R6 does not count:$missing"; return; }
}

# must_red <what> <judge> <args...>: the planted run must turn the judge red.
must_red() {
  local what="$1" out
  shift
  if out="$("$@")"; then fail "CONTROL FAILED: $what was judged green"; fi
  red "$what: $out"
}
must_green() {
  local what="$1" out
  shift
  out="$("$@")" || fail "$what: $out"
  note "PASS $what"
}

cmd_selftest() {
  local one='[{"reason":"INVALID","suppressed":0,"overflow":false}]' job gone t
  job() { printf '{"complete":%s,"items":[{"status":"%s","detailCode":"%s"}]}' "$1" "$2" "$3"; }
  say "judges on recorded evidence (no cluster)"
  must_green "on" j_switch on true 7 7
  must_red "refusing replays" j_switch on false 7 7
  must_red "no number" j_switch on true "" ""
  must_red "two numbers" j_switch on true 7 8
  must_green "off" j_switch off false 0 0
  must_red "off but accepting" j_switch off true 0 0
  must_red "off with a number left" j_switch off false 0 7
  must_green "one failure" j_failed "$one" 0
  must_red "no failure" j_failed '[]' 0
  must_red "another reason" j_failed "${one/INVALID/DEVICE_NOT_FOUND}" 0
  must_red "a reading stored" j_failed "$one" 1
  must_green "replayed" j_replay "$(job true REPLAYED STORED)" REPLAYED - 1 1
  must_red "unfinished" j_replay "$(job false REPLAYED STORED)" REPLAYED - 1 1
  must_red "still failing" j_replay "$(job true STILL_FAILING RESOLUTION_FAILED)" REPLAYED - 0 1
  must_red "stored twice" j_replay "$(job true DUPLICATE RECOVERY_RECEIPT)" DUPLICATE - 2 1
  must_red "another cause" j_replay "$(job true NOT_REPLAYABLE ARCHIVE_MISMATCH)" NOT_REPLAYABLE SOURCE_COVERAGE_UNVERIFIED 0 0
  must_red "no answer" j_replay "" REPLAYED - 1 1
  gone=""; for t in $tenant_tables; do gone+="$t 0"$'\n'; done
  must_green "all rows gone" j_gone "$gone"
  must_red "a row left" j_gone "${gone/replay_budgets 0/replay_budgets 1}"
  must_red "a table not read" j_gone "${gone/replay_budgets 0/}"
  must_red "a quota account left" j_gone "${gone/replay_quota_accounts 0/replay_quota_accounts 1}"
  must_red "a coverage proof left" j_gone "${gone/replay_coverage_proofs 0/replay_coverage_proofs 1}"
  must_green "R6 counts every replay table that is purged" j_tables "$(cat "$purge_catalogue")"
  must_red "a purged table R6 does not count" j_tables '    {"event-management.replay_new_table", `"event-management".replay_new_table`, "tenant_id = ?", 1},'
  must_red "an unreadable purge catalogue" j_tables ""
  say "SELFTEST PASS"
}

# ---------------------------------------------------------------------------
# up / down
# ---------------------------------------------------------------------------

cluster_exists() {
  grep -Fxq -- "$cluster" <<<"${1//$'\r'/}"
}

cmd_up() {
  mkdir -p "$state_dir"
  need kind; need kubectl; need docker; need jq; need ko; need go; need openssl
  local free
  free="$(df -Pk "$HOME" | awk 'NR==2 {printf "%d", $4/1024/1024}')"
  [[ "$free" -ge "$min_free_gb" ]] || fail "only ${free} GB free; this rig needs $min_free_gb (DC_REPLAY_RIG_MIN_FREE_GB)"
  rig_registry_prepare "$cluster"
  say "creating kind cluster $cluster (kubeconfig $kubeconfig, http on 127.0.0.1:$http_port)"
  cat >"$rig_tmp/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://$cluster-registry:5000"]
nodes:
  - role: control-plane
    kubeadmConfigPatches:
      - |
        kind: InitConfiguration
        nodeRegistration:
          kubeletExtraArgs:
            node-labels: "ingress-ready=true"
    extraPortMappings:
      - containerPort: 80
        hostPort: $http_port
        listenAddress: "127.0.0.1"
        protocol: TCP
EOF
  kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config "$rig_tmp/kind.yaml" --wait 120s --retain
  if [[ "$rig_cmd" == all ]]; then down_on_exit=1; fi
  rig_registry_start "$cluster" "$repo_root"
  rig_registry_attach "$cluster"
  rig_registry_load "$cluster"
  say "building dcctl"
  [[ -n "${DC_RIG_STAMPED_CLI:-}" ]] || make -C "$repo_root/backend/cli" build >/dev/null
  [[ -x "$dcctl" ]] || fail "dcctl was not built at $dcctl"
  local tag
  local image_args=(--registry "$rig_registry_ref")
  tag="replay-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)"
  if [[ -n "${DC_RIG_STAMPED_CLI:-}" ]]; then
    tag="${DC_RIG_STAMPED_TAG:?}"
    image_args=()
  else
    rig_registry_build "$repo_root" "$tag"
  fi
  printf '%s\n' "$tag" >"$state_dir/image-tag"
  say "installing the cluster prerequisites and bootstrapping $instance with images $tag built from this tree"
  "$dcctl" install local --yes --cluster "$cluster" --no-monitoring "${image_args[@]}" --version "$tag" 2>&1 | redact
  (cd "$repo_root" && "$dcctl" bootstrap local "$instance" --yes --no-escrow --no-tls --cluster "$cluster" --host "$host" "${image_args[@]}" --version "$tag" 2>&1 | redact)
  say "UP COMPLETE"
}

cmd_down() (
  need docker
  local registry
  registry="$(rig_registry_owned "$cluster")"
  trap 'rig_registry_remove "$cluster" "$registry" || exit 1' EXIT
  need kind; need kubectl
  local clusters_list
  clusters_list="$(kind get clusters)"
  if cluster_exists "$clusters_list"; then
    local uid
    uid="$(k get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null)" ||
      fail "kind cluster $cluster exists but $kubeconfig does not reach it: not this rig's; refusing to delete it"
    local rec="${HOME:?}/.devicechain/instances/$instance/instance.json" recctx
    if [[ -f "$rec" ]]; then
      recctx="$(jq -r '.kubeContext // empty' "$rec")"
      [[ "$recctx" == "$kube_context" ]] || fail "$rec names '$recctx', not $kube_context: not this rig's; refusing to destroy it"
      if [[ -x "$dcctl" ]]; then
        say "destroying instance $instance"
        "$dcctl" destroy local "$instance" --yes 2>&1 | redact || note "destroy exited non-zero; deleting the cluster anyway"
      fi
    fi
    say "deleting kind cluster $cluster"
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
    local dir clusters="${HOME:?}/.devicechain/clusters"
    [[ -z "$uid" ]] || rm -rf "${clusters:?}/$uid"
    for dir in "$clusters"/*/; do
      [[ -f "$dir/cluster.json" ]] || continue
      [[ "$(jq -r '.kubeContext // empty' "$dir/cluster.json" 2>/dev/null || true)" != "$kube_context" ]] || rm -rf "${dir:?}"
    done
  fi
  rm -f "$state_dir/kubeconfig" "$state_dir/image-tag"
)

# ---------------------------------------------------------------------------
# API, store and device helpers
# ---------------------------------------------------------------------------

gql() {
  local url="$1" token="$2" query="$3" vars="${4:-}" body resp
  [[ -n "$vars" ]] || vars='{}'
  body="$(jq -n --arg q "$query" --argjson v "$vars" '{query: $q, variables: $v}')"
  if [[ "$token" == "-" ]]; then
    resp="$(curl -s "${host_header[@]}" -X POST "$url" -H 'Content-Type: application/json' -d "$body")"
  else
    resp="$(curl -s "${host_header[@]}" -X POST "$url" -H 'Content-Type: application/json' -H "Authorization: Bearer $token" -d "$body")"
  fi
  if [[ -z "$resp" ]] || ! jq -e . >/dev/null 2>&1 <<<"$resp"; then
    echo "transport: no GraphQL response from $url: ${resp:0:200}" >&2
    return 1
  fi
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then jq -c '.errors' <<<"$resp" >&2; return 1; fi
  jq -c '.data' <<<"$resp"
}

tolerate_exists() {
  local out
  if out="$("$@" 2>&1)"; then printf '%s\n' "$out"; return 0; fi
  if grep -qi 'conflict\|already' <<<"$out"; then note "already present; continuing"; return 0; fi
  printf '%s\n' "$out" >&2
  return 1
}

admin_token=""; tenant_token=""; member_password=""
adm() { gql "$um/admin/graphql" "$admin_token" "$@"; }
dmq() { gql "$dm/graphql" "$tenant_token" "$@"; }
emq() { gql "$em/graphql" "$tenant_token" "$@"; }

admin_login() {
  local pw
  pw="$(k -n "$namespace" get secret "dci-$instance-superuser" -o jsonpath='{.data.password}' | base64 -d)"
  [[ -n "$pw" ]] || fail "Secret $namespace/dci-$instance-superuser holds no superuser password"
  admin_token="$(gql "$um/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "superuser@devicechain.local" --arg p "$pw" '{e:$e,p:$p}')" | jq -r '.login.identityToken')"
  [[ -n "$admin_token" && "$admin_token" != null ]] || fail "could not sign in as the superuser"
}

tenant_login() {
  local ident
  ident="$(gql "$um/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$member_email" --arg p "$member_password" '{e:$e,p:$p}')" | jq -r '.login.identityToken')"
  tenant_token="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$tenant" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tenant_token" && "$tenant_token" != null ]] || fail "could not enter tenant $tenant"
}

setup_tenant() {
  say "creating tenant $tenant and a member"
  admin_login
  local tier out
  tier="$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')"
  [[ -n "$tier" && "$tier" != null ]] || fail "the instance has no tenant tier"
  tolerate_exists adm 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$tenant" --arg tier "$tier" '{r:{token:$t,name:"Replay rig",tierToken:$tier}}')" >/dev/null
  member_password="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  if ! out="$(adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$member_email" --arg p "$member_password" '{e:$e,p:$p}')" 2>&1)"; then
    grep -qi 'conflict\|in use' <<<"$out" || fail "could not create the member: $out"
    adm 'mutation($e:String!,$p:String!){setPassword(email:$e,password:$p){email}}' \
      "$(jq -n --arg e "$member_email" --arg p "$member_password" '{e:$e,p:$p}')" >/dev/null || fail "member password reset failed"
  fi
  tolerate_exists adm 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$member_email" --arg t "$tenant" '{e:$e,t:$t}')" >/dev/null
  tenant_login
}

# The event store is this instance's own.
event_db=""
psql_at() { kn exec dc-tsdb-1 -c postgres -- psql -q -U postgres -d "$1" -v ON_ERROR_STOP=1 -tA -c "$2" | tr -d '\r'; }
sql() { psql_at "$event_db" "SET search_path TO \"event-management\", public; $1"; }
find_event_db() {
  local d dbs
  dbs="$(psql_at postgres "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'")"
  for d in $dbs; do
    if [[ "$(psql_at "$d" "SELECT to_regclass('\"event-management\".replay_cutoffs') IS NOT NULL")" == t ]]; then event_db="$d"; return; fi
  done
  fail "no database on dc-tsdb-1 holds the replay tables"
}

metric="temperature"
setup_model() {
  say "a profile whose $metric accepts at most 50, and its device type"
  dmq 'mutation($r:DeviceProfileCreateRequest){createDeviceProfile(request:$r){token}}' '{"r":{"token":"rp","name":"rp"}}' >/dev/null
  dmq 'mutation($r:MetricDefinitionCreateRequest){createMetricDefinition(request:$r){token}}' \
    "$(jq -n --arg k "$metric" '{r:{token:"rp-metric",deviceProfileToken:"rp",metricKey:$k,name:$k,dataType:"DOUBLE",maxValue:50}}')" >/dev/null
  publish
  dmq 'mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}' '{"r":{"token":"rt","name":"rt","profileToken":"rp"}}' >/dev/null
}
publish() { dmq 'mutation{publishDeviceProfile(token:"rp"){version}}' >/dev/null || fail "could not publish the profile"; }
accept_up_to() {
  dmq 'mutation($r:MetricDefinitionUpdateRequest!){updateMetricDefinition(token:"rp-metric",request:$r){token}}' \
    "$(jq -n --argjson m "$1" '{r:{maxValue:$m}}')" >/dev/null || fail "could not correct the metric"
  publish
  note "the metric now accepts up to $1"
}

# device <token>: a device with an MQTT login of its own.
device() {
  dmq 'mutation($r:DeviceCreateRequest){createDevice(request:$r){token}}' \
    "$(jq -n --arg t "$1" '{r:{token:$t,name:$t,deviceTypeToken:"rt"}}')" >/dev/null || fail "createDevice $1"
  mkdir -p "$secrets_dir"
  openssl rand -hex 24 | tr -d '\n' >"$secrets_dir/$1"
  dmq 'mutation($r:DeviceCredentialCreateRequest){createDeviceCredential(request:$r){token}}' \
    "$(jq -n --arg d "$1" --rawfile s "$secrets_dir/$1" \
      '{r:{token:($d+"-mqtt"),deviceToken:$d,credentialType:"MQTT_BASIC",credentialId:$d,credentialValue:$s,enabled:true}}')" >/dev/null ||
    fail "createDeviceCredential $1"
}

broker_host=""; mqtt_port=""

start_device_pod() {
  kn delete pod "$device_pod" --ignore-not-found --wait=true >/dev/null
  kn run "$device_pod" --image="$device_image" --restart=Never --labels=app.kubernetes.io/name=replayrig-device \
    --command -- /bin/sleep infinity >/dev/null
  kn wait --for=condition=Ready "pod/$device_pod" --timeout=180s >/dev/null || fail "the device pod did not start"
  local ca
  ca="$(kn get secret -o json | jq -r '[.items[] | select(.metadata.name | endswith("nats-tls")) | .data["ca.crt"] // empty][0] // empty')"
  mq sh -c "printf '%s' '$ca' | base64 -d >/tmp/broker-ca.pem"
  mq sh -c 'grep -q "BEGIN CERTIFICATE" /tmp/broker-ca.pem' || fail "no *nats-tls secret with a ca.crt in $namespace: the broker's CA cannot be read"
}

find_broker() {
  local svc
  svc="$(kn get svc -o json | jq -r '[.items[] | select(.spec.type == "ClusterIP" and .spec.clusterIP != "None")
    | . as $s | .spec.ports[]? | select(.name == "mqtt") | "\($s.metadata.name) \(.port)"][0] // empty')"
  [[ -n "$svc" ]] || fail "no Service in $namespace names an mqtt port"
  read -r broker_host mqtt_port <<<"$svc"
}

# publish_reading <device> <value>: one QoS 1 publish on the device's own connection. The listener's
# certificate names the instance and not the Service, so the CA is checked and the name is not.
publish_reading() {
  mq timeout 25 mosquitto_pub --cafile /tmp/broker-ca.pem --insecure -h "$broker_host" -p "$mqtt_port" -V mqttv311 \
    -i "$instance:$tenant:$1" -u "$tenant:$1" -P "$(cat "$secrets_dir/$1")" -q 1 -t "$instance/$tenant/devices/$1/events" \
    -m "$(jq -cn --arg d "$1" --arg k "$metric" --arg v "$2" '{device:$d,eventType:"Measurement",payload:{entries:[{measurements:{($k):$v}}]}}')" ||
    fail "$1 could not publish"
}

stored() { sql "SELECT count(*) FROM measurement_events WHERE tenant_id = '$tenant' AND device_token = '$1'"; }
failures() {
  emq 'query($c:FailedEventSearchCriteria!){failedEvents(criteria:$c){results{id reason suppressed overflow}}}' \
    "$(jq -n --arg d "$1" '{c:{pageNumber:1,pageSize:10,deviceToken:$d}}')" | jq -c '.failedEvents.results'
}
# explain <device>: where its event went, for a run that is about to fail. The cluster is deleted next.
explain() {
  local area
  note "readings of $1 stored: $(stored "$1" 2>&1); failure query: $(failures "$1" 2>&1)"
  note "failure rows of the tenant: $(sql "SELECT source_area, reason, device_token, principal_kind, failure_stage, left(error, 200) FROM failed_event_records WHERE tenant_id = '$tenant'" 2>&1)"
  for area in event-sources device-management event-management; do
    note "last warnings of $area:"
    kn logs "deploy/$area" --all-containers --since=10m 2>&1 | grep -E '"level":"(warn|error|fatal)"' | tail -n 12 | cut -c1-500 | redact || true
  done
}
# settle <device> <failures|stored>: waits for a first row, then long enough for a wrong second one.
# A refused reading is recorded only at its fifth delivery, one minute apart, so after four minutes.
settle() {
  local n=0
  for _ in $(seq 1 240); do
    if [[ "$2" == stored ]]; then n="$(stored "$1")"; else n="$(failures "$1" | jq length)"; fi
    [[ "$n" -ge 1 ]] && { sleep 5; return; }
    sleep 2
  done
  explain "$1"
  fail "$1 has no $2 row after eight minutes"
}
# send_refused <device> <value>: a new device sends a reading the metric does not accept.
send_refused() { device "$1"; publish_reading "$1" "$2"; settle "$1" failures; tenant_login; }

replay_job() {
  local input id job
  input="$(jq -n --arg id "$(failures "$1" | jq -r '.[0].id')" --arg r "$(openssl rand -hex 12)" '{i:{ids:[$id],requestId:$r}}')"
  id="$(emq 'mutation($i:ReplayFailedEventsInput!){replayFailedEvents(input:$i){id}}' "$input" | jq -r '.replayFailedEvents.id')" || return 1
  for _ in $(seq 1 45); do
    job="$(emq 'query($i:ID!){failedEventReplay(id:$i){complete items{status detailCode}}}' "$(jq -n --arg i "$id" '{i:$i}')" | jq -c '.failedEventReplay')"
    if [[ "$(jq -r .complete <<<"$job")" == true ]]; then break; fi
    sleep 2
  done
  printf '%s\n' "$job"
}

switch_number() {
  kn get deploy "$1" -o json | jq -r '[.spec.template.spec.containers[].env[]? | select(.name == "DC_FAILED_REPLAY_ACTIVATION") | .value][0] // "0"'
}
# read_switch sets accepts, dm_number and em_number.
read_switch() {
  accepts="$(emq '{failedEventReplayAvailable}' | jq -r .failedEventReplayAvailable)"
  dm_number="$(switch_number device-management)"; em_number="$(switch_number event-management)"
}
switch() {
  say "dcctl upgrade --failed-event-replay=$1"
  (cd "$repo_root" && "$dcctl" upgrade local "$instance" --yes --version "$(cat "$state_dir/image-tag")" "--failed-event-replay=$1" 2>&1 | redact)
  tenant_login
}

# ---------------------------------------------------------------------------
# test
# ---------------------------------------------------------------------------

cmd_test() {
  need kubectl; need jq; need curl; need openssl
  local accepts dm_number em_number job first out
  setup_tenant; setup_model; start_device_pod; find_broker; find_event_db

  read_switch
  must_red "R1 planted, before the switch" j_switch on "$accepts" "$dm_number" "$em_number"
  switch true
  read_switch; first="$dm_number"
  must_green "R1 replay is on in both services" j_switch on "$accepts" "$dm_number" "$em_number"

  say "R2: a reading of 99 where at most 50 is accepted"
  device good; publish_reading good 20; settle good stored
  must_red "R2 planted, a reading in range" j_failed "$(failures good)" "$(stored good)"
  send_refused d1 99
  must_green "R2 the reading is a failure and is not stored" j_failed "$(failures d1)" "$(stored d1)"

  say "R3: replay"
  job="$(replay_job d1)"
  must_red "R3 planted, the metric not corrected" j_replay "$job" REPLAYED - "$(stored d1)" 1
  accept_up_to 200; sleep 10
  job="$(replay_job d1)"
  must_green "R3 the reading is stored once" j_replay "$job" REPLAYED - "$(stored d1)" 1
  [[ "$(sql "SELECT value::float8 FROM measurement_events WHERE tenant_id = '$tenant' AND device_token = 'd1'")" == 99 ]] ||
    fail "R3: the stored value is not 99"

  say "R4: replay it again"
  job="$(replay_job d1)"
  must_green "R4 the second replay is a duplicate" j_replay "$job" DUPLICATE - "$(stored d1)" 1
  forget_replays
  job="$(replay_job d1)"
  must_green "R4 the stored event alone makes it a duplicate" j_replay "$job" DUPLICATE - "$(stored d1)" 1
  forget_replays
  sql "DELETE FROM measurement_events WHERE tenant_id = '$tenant' AND device_token = 'd1'; DELETE FROM events WHERE tenant_id = '$tenant' AND device_token = 'd1'"
  job="$(replay_job d1)"
  must_red "R4 planted, the stored event removed" j_replay "$job" DUPLICATE - "$(stored d1)" 1

  say "R5: off, and on again"
  send_refused d2 300
  must_red "R5 planted, replay not switched off yet" j_switch off "$accepts" "$dm_number" "$em_number"
  switch false
  read_switch
  must_green "R5 replay is off in both services" j_switch off "$accepts" "$dm_number" "$em_number"
  if out="$(replay_job d2 2>&1)"; then fail "R5: a replay was accepted while replay is off: $out"; fi
  grep -qF "Failed-event replay is off on this instance" <<<"$out" || fail "R5: the replay was refused for another reason: $out"
  note "PASS R5 a replay is refused while replay is off"
  switch true
  read_switch
  must_green "R5 replay is on again" j_switch on "$accepts" "$dm_number" "$em_number"
  [[ "$dm_number" != "$first" ]] || fail "R5: switching on again reused the number $first"
  send_refused d3 500
  accept_up_to 600; sleep 10
  job="$(replay_job d2)"
  must_green "R5 a failure from before is refused" j_replay "$job" NOT_REPLAYABLE SOURCE_COVERAGE_UNVERIFIED "$(stored d2)" 0
  job="$(replay_job d3)"
  must_green "R5 a new failure is replayed" j_replay "$job" REPLAYED - "$(stored d3)" 1
  sql "UPDATE replay_cutoffs SET last_sequence = 0 WHERE route <> 'activation'"
  job="$(replay_job d2)"
  must_red "R5 planted, the cutoff moved back" j_replay "$job" NOT_REPLAYABLE SOURCE_COVERAGE_UNVERIFIED "$(stored d2)" 0

  say "R6: delete the tenant"
  must_red "R6 planted, before the deletion" j_gone "$(rows_left)"
  delete_tenant
  must_green "R6 nothing of the tenant is left" j_gone "$(rows_left)"
  sql "INSERT INTO replay_budgets (tenant_id) VALUES ('$tenant')"
  must_red "R6 planted, a row put back" j_gone "$(rows_left)"
  sql "DELETE FROM replay_budgets WHERE tenant_id = '$tenant'"
  say "PASS: R1-R6 green, and each shown red on its planted defect"
}

# forget_replays removes what replay itself recorded, and leaves the stored event.
forget_replays() { sql "DELETE FROM replay_items WHERE tenant_id = '$tenant'; DELETE FROM replay_jobs WHERE tenant_id = '$tenant'; DELETE FROM replay_receipts WHERE tenant_id = '$tenant'"; }
rows_left() {
  local t
  for t in $tenant_tables; do printf '%s %s\n' "$t" "$(sql "SELECT count(*) FROM $t WHERE tenant_id = '$tenant'")"; done
}
# delete_tenant: a tenant with members cannot be deleted, so the rig's own member goes first.
delete_tenant() {
  local line=""
  admin_login
  adm 'mutation($e:String!,$t:String!){removeMembership(email:$e,tenant:$t){email}}' \
    "$(jq -n --arg e "$member_email" --arg t "$tenant" '{e:$e,t:$t}')" >/dev/null || fail "removeMembership"
  adm 'mutation($t:String!){deleteTenant(token:$t)}' "$(jq -n --arg t "$tenant" '{t:$t}')" >/dev/null || fail "deleteTenant"
  for _ in $(seq 1 120); do
    line="$(adm 'query($t:String!){tenantDeletion(token:$t){erased blockedBy}}' "$(jq -n --arg t "$tenant" '{t:$t}')" | jq -c .tenantDeletion)" || admin_login
    [[ "$(jq -r '.erased // false' <<<"$line")" != true ]] || return 0
    sleep 15
  done
  fail "the tenant was not erased in 30 minutes: $line"
}

case "$rig_cmd" in
  up) export KUBECONFIG="$kubeconfig"; cmd_up ;;
  test) export KUBECONFIG="$kubeconfig"; cmd_test ;;
  down) export KUBECONFIG="$kubeconfig"; cmd_down ;;
  all) export KUBECONFIG="$kubeconfig"; cmd_up; cmd_test ;;
  selftest) cmd_selftest ;;
  *) fail "usage: $0 up|test|down|all|selftest" ;;
esac
