#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The PUBLIC SHARE-LINK rig: the three claims about share links (Preview) that only a real cluster can
# judge, each paired with planted defects that must turn its own check red. The in-repo halves (the
# endpoint's own header and log tests, the viewer's Playwright gate) are unit tests; what they cannot
# see is the DEPLOYED path: the ingress in front, the nginx that serves the viewer, every pod's log, and
# a rolling upgrade from the release before share links.
#
#   S-LOG   the credential never appears in a log. Three links are issued (the one opened, a revoked
#           twin, a twin whose link budget is spent). The link is opened through the shipped frontend
#           and ingress (/dash/share.html#<credential>) in headless Chromium, then the rig sends one
#           200 read, one 404 (the revoked twin), one 429 (the spent twin) and one 400 (a document
#           that is not one of the three). It captures the browser (console, page errors, every
#           response, the final address), Traefik's access and error log, the frontend's nginx log, and
#           the logs of dashboard-management and its peers (user-management, device-management,
#           event-management). GREEN when every source was captured and is non-empty, every request
#           has a correlated ingress line (method, path, status, start time, one client address) whose
#           upstream is a pod whose log was captured, dashboard-management's log shows share links
#           enabled, the viewer's reads answered, and NO form of ANY of the three credentials (whole;
#           base64url body; standard base64; hex; the body's first 20 characters) is in any file.
#             N1  Traefik keeps request headers in its access log (fields.headers.defaultMode keep)
#             N2  a dashboard-management build that logs r.Header on a refused public request
#           Each must turn the leak judge red BY FINDING THE CREDENTIAL, over a capture whose sources
#           and correlation are first shown green (so the red is a finding, not an empty read).
#   S-HDR   the deployed viewer and API send their headers. Through the ingress: /dash/share.html
#           carries the whole nginx policy (CSP with frame-ancestors 'none', script-src 'self' and
#           default-src 'none'; X-Frame-Options DENY; Referrer-Policy no-referrer; nosniff;
#           Cache-Control no-store). The public endpoint answers 200, 400, 404, 405, 429 (link budget),
#           429 (source) and 503 (event-management scaled to zero), and EACH carries exactly one
#           Cache-Control: no-store, Referrer-Policy no-referrer, nosniff, a CSP with default-src 'none'
#           and frame-ancestors 'none', X-Robots-Tag noindex and no Expires or Age (an ingress that adds
#           or replaces a cache header is red), and each 429 a Retry-After.
#             N3  a frontend image whose nginx runs its stock config, not frontend/deploy/nginx.conf
#             N4  a dashboard-management build that sets the headers only after the credential parses
#                 (the 400 and the 405 go bare: two expectations, each marked on its own)
#   S-ROLL  a live v1.13 to v1.14 rollout with sharing off, then on. It needs an instance INSTALLED BY
#           THE PREVIOUS RELEASE, which is hack/upgrade-rig.sh's subject, so it runs there as the
#           `sharelinks-seed` and `sharelinks` phases (see that file); `roll` below drives it. Its
#           planted defects are N5 (the opt-in put in the shared instance document: the v1.13 pod must
#           not become Ready) and N6 (OpenShareLink without its ShareSince comparison: the documented
#           hazard, a v1.13 pod re-saving the audience, no longer ends the link).
#
# WHY TWO SCRIPTS AND ONE VERDICT. S-LOG and S-HDR judge THIS tree on a fresh instance; S-ROLL judges an
# upgrade, and the upgrade drill already owns installing a release from its tag, carrying its values
# forward and keeping a baseline pod beside the new ones. Rebuilding that here would be a second copy to
# drift. The judges, the stage/control tables, the marks and the verdict live in ONE place,
# hack/lib/sharelink-rig.sh, which both scripts source; every mark is written to the same directory and
# tied to the commit it was recorded at, and `verdict` here reads them all.
#
#   hack/sharelink-rig.sh up        kind cluster dc-sharerig (its own kubeconfig, ingress on 127.0.0.1:18711),
#                                   `dcctl bootstrap` from images built from THIS tree, share links enabled
#                                   for the rig's tenant by `dcctl upgrade --values` (dcctl derives
#                                   trustedProxies from the node pod ranges), a customer acme owning one
#                                   device, a published dashboard shared with acme, and Traefik's access
#                                   log turned on
#   hack/sharelink-rig.sh run       S-LOG and S-HDR, clean: every judge must be GREEN
#   hack/sharelink-rig.sh control   N1-N4 planted in turn: every expectation must go RED
#   hack/sharelink-rig.sh roll      S-ROLL through hack/upgrade-rig.sh (up, sharelinks-seed, upgrade,
#                                   sharelinks) on the v1.13.0 baseline (DC_BASELINE_TAG overrides)
#   hack/sharelink-rig.sh verdict   refuses unless all three stages passed and every expectation of N1-N6
#                                   went red, all recorded at the CURRENT commit
#   hack/sharelink-rig.sh all       up, run, control, down, roll, verdict (one kind cluster at a time)
#   hack/sharelink-rig.sh down      destroy the instance and delete the cluster
#   hack/sharelink-rig.sh selftest  NO cluster: each judge fed recorded good and bad evidence, the tables,
#                                   the marks and the verdict, and every planted defect checked to still
#                                   apply to this tree's source
#
# 🔴 WHAT THE SPEC SAID AND WHAT THE PLATFORM CAN SHOW. The rc.1 plan asks for "at least one correlated
# line per request from ingress AND dashboard-management". dashboard-management writes NO line per request
# (no service does: core's HTTP server has no access log), so a per-request DM line cannot be required of
# a clean build. What the rig requires instead ties each request to a DM log that was READ: the ingress
# line names the upstream pod address that answered, that address must be one of the dashboard-management
# pods whose WHOLE log (from its start, a superset of the window) is in the capture, and that log must
# show share links enabled. The peers' logs are captured whole for the same reason. N2 shows the capture
# reads what a DM pod writes: its planted log line is found.
#
# 🔴 THE ACCESS LOG IS SET ON THE CONTROLLER, IN JSON. The shipped Traefik module has the access log off
# (traefik_access_log_enabled; dcctl does not expose it). The rig turns it on with the controller's own
# flags, in the JSON format, because only JSON carries header fields: in the common format N1's
# `headers.defaultMode keep` has nowhere to put the header, so N1 could never go red there. Clean runs
# set headers.defaultMode drop (Traefik's default), so the only difference N1 makes is that one flag.
#
# NOT YET RUN ON A CLUSTER when it landed (the drill VM was held while a GKE round used the quota): the
# judges, the tables, the verdict and the planted sources are proven by `selftest`; the cluster stages
# are pending the rc.1 rig run, and anything they find wrong in this script is fixed in the same run.
#
# ISOLATION. Its own kind cluster and kubeconfig under .run/sharelink-rig; never touches another
# context, never runs a host-wide docker kill, stop or prune. The credentials it issues are throwaway,
# kept at mode 0600 under the state directory, and never printed (every printed line goes through the
# scrub in the lib). A capture that a planted defect made LEAK holds a credential: it stays under the
# state directory, and the link it opens is revoked before the stage ends.
#
# Requires (cluster): kind, kubectl, docker, jq, curl, go, ko, perl, node with frontend/ installed
# (`npm ci` in frontend/, and `npx playwright install chromium`), `tofu` or `terraform`. `selftest` needs
# bash, jq, perl, base64, od and git only. NOT RUN IN CI. Run it on dc-drill-vm, and on every release
# candidate while share links are Preview.

# GraphQL documents are single-quoted on purpose: their $variables are GraphQL's, not the shell's.
# shellcheck disable=SC2016
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck disable=SC2034 # read by the lib as it is sourced
sl_repo_root="$repo_root"
# shellcheck source=lib/sharelink-rig.sh
. "$repo_root/hack/lib/sharelink-rig.sh"

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$(sl_scrub_str "$*")"; }
note() { printf '    %s\n' "$(sl_scrub_str "$*")"; }
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$(sl_scrub_str "$*")" >&2; }
fail() {
  printf '\n\033[1;31mFAIL: %s\033[0m\n' "$(sl_scrub_str "$*")" >&2
  exit 1
}
need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }
jq() { sl_jq "$@"; }

cluster="${DC_SHARE_RIG_CLUSTER:-dc-sharerig}"
kube_context="kind-$cluster"
instance="${DC_SHARE_RIG_INSTANCE:-sharerig}"
namespace="dci-$instance"
host="${DC_SHARE_RIG_HOST:-$instance.localhost}"
http_port="${DC_SHARE_RIG_HTTP_PORT:-18711}"
tenant="${DC_SHARE_RIG_TENANT:-shrig}"
member_email="share-admin-$tenant@$instance.example"
# shellcheck disable=SC2154 # set by hack/lib/sharelink-rig.sh
state_dir="$sl_state"
[[ "$cluster" != devicechain ]] || fail "refusing: DC_SHARE_RIG_CLUSTER=devicechain is the shared developer cluster"

winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
exe=""
if [[ "${1:-}" != selftest ]]; then exe="$(go env GOEXE 2>/dev/null || true)"; fi
dcctl="$repo_root/backend/cli/build/dcctl$exe"
kubeconfig="$(winpath "$state_dir/kubeconfig")"

api="http://localhost:$http_port"
host_header=(-H "Host: $host")
um="$api/api/user-management"
dm="$api/api/device-management"
dash="$api/api/dashboard-management"
public_path="/api/dashboard-management/public/graphql"

# The model. The device's readings are posted by the rig over event-sources' HTTP ingress.
customer="acme"
ctype="sl-customers"
rtype="sl-owns"
profile="sl-profile"
dtype="sl-type"
device="sl-dev-1"
board="sl-board"
# How long device-management delays a new owner's readability (MaxEventFutureSkewSeconds, default 300):
# a reading is shown only when dated at or after the ownership edge plus this.
skew_seconds="${DC_SHARE_RIG_SKEW_SECONDS:-300}"
slack_ms=4000

rig_tmp=""
cleanup_fns=()
on_exit() {
  local rc=$? f
  trap - EXIT
  set +e
  for f in "${cleanup_fns[@]}"; do "$f"; done
  [[ -z "$rig_tmp" ]] || rm -rf "$rig_tmp"
  exit "$rc"
}
trap on_exit EXIT

if [[ "${1:-}" != selftest ]]; then
  mkdir -p "$state_dir"
  chmod 700 "$state_dir"
  rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-share-rig.XXXXXX")"
  exec > >(sl_scrub | tee -a "$state_dir/run-$(date -u +%Y%m%dT%H%M%SZ).log") 2>&1
fi

k() { kubectl --kubeconfig "$kubeconfig" --context "$kube_context" "$@"; }
kn() { MSYS_NO_PATHCONV=1 k -n "$namespace" "$@"; }
now_ms() { date +%s%3N; }

# ---------------------------------------------------------------------------
# up / down
# ---------------------------------------------------------------------------

cluster_exists() { grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; }

build_dcctl() {
  say "building dcctl"
  make -C "$repo_root/backend/cli" build >/dev/null
  [[ -x "$dcctl" ]] || fail "dcctl was not built at $dcctl"
}

cmd_up() {
  need kind; need kubectl; need docker; need jq; need ko; need go; need curl; need openssl
  if ! cluster_exists; then
    say "creating kind cluster $cluster (kubeconfig $kubeconfig, ingress on 127.0.0.1:$http_port)"
    cat >"$rig_tmp/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://kind-registry:5000"]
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
    kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config "$(winpath "$rig_tmp/kind.yaml")" --wait 120s
  else
    k get ns kube-system >/dev/null 2>&1 || fail "kind cluster $cluster exists but is not in $kubeconfig: not this rig's"
  fi
  if k get ns "$namespace" >/dev/null 2>&1; then
    note "instance $instance already exists; reusing it"
  else
    [[ ! -e "${HOME:?}/.devicechain/instances/$instance" ]] ||
      fail "$HOME/.devicechain/instances/$instance exists but the instance is not on $cluster: it belongs to something else; pick DC_SHARE_RIG_INSTANCE"
    build_dcctl
    local tag
    tag="sl-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)"
    printf '%s\n' "$tag" >"$state_dir/image-tag"
    say "installing the cluster prerequisites and bootstrapping $instance with images $tag built from this tree"
    "$dcctl" install local --yes --cluster "$cluster" --no-monitoring --build --version "$tag"
    (cd "$repo_root" && "$dcctl" bootstrap local "$instance" --yes --no-escrow --no-tls --cluster "$cluster" --host "$host" --build --version "$tag")
  fi
  setup_tenant
  enable_share_links
  setup_model
  traefik_access_log drop
  say "UP COMPLETE: run 'hack/sharelink-rig.sh run'"
}

cmd_down() {
  need kind; need kubectl; need jq
  local uid="" rec="${HOME:?}/.devicechain/instances/$instance/instance.json" recctx dir clusters="${HOME:?}/.devicechain/clusters"
  if cluster_exists; then
    uid="$(k get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null)" ||
      fail "kind cluster $cluster exists but $kubeconfig does not reach it: not this rig's; refusing to delete it"
    if [[ -f "$rec" ]]; then
      recctx="$(jq -r '.kubeContext // empty' "$rec")"
      [[ "$recctx" == "$kube_context" ]] || fail "$rec names '$recctx', not $kube_context: not this rig's; refusing to destroy it"
      [[ -x "$dcctl" ]] || build_dcctl
      say "destroying instance $instance"
      "$dcctl" destroy local "$instance" --yes || warn "dcctl destroy exited non-zero; deleting the cluster anyway"
    fi
    say "deleting kind cluster $cluster"
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
  fi
  [[ -z "$uid" ]] || rm -rf "${clusters:?}/$uid"
  if [[ -d "$clusters" ]]; then
    for dir in "$clusters"/*/; do
      [[ -f "$dir/cluster.json" ]] || continue
      [[ "$(jq -r '.kubeContext // empty' "$dir/cluster.json" 2>/dev/null || true)" != "$kube_context" ]] || rm -rf "${dir:?}"
    done
  fi
  # The marks stay: they are the record `verdict` reads. Everything else of the instance goes.
  rm -rf "${state_dir:?}/kubeconfig" "${state_dir:?}/image-tag" "${state_dir:?}/secrets" "${state_dir:?}/model" "${state_dir:?}/traefik-args.json"
}

# ---------------------------------------------------------------------------
# The platform's APIs
# ---------------------------------------------------------------------------

gql() {
  local url="$1" token="$2" query="$3" vars="${4:-}" body resp
  [[ -n "$vars" ]] || vars='{}'
  body="$(jq -n --arg q "$query" --argjson v "$vars" '{query: $q, variables: $v}')"
  if [[ "$token" == "-" ]]; then
    resp="$(curl -s --max-time 60 "${host_header[@]}" -X POST "$url" -H 'Content-Type: application/json' --data-binary "$body")"
  else
    resp="$(curl -s --max-time 60 "${host_header[@]}" -X POST "$url" -H 'Content-Type: application/json' -H "Authorization: Bearer $token" --data-binary "$body")"
  fi
  if [[ -z "$resp" ]] || ! jq -e . >/dev/null 2>&1 <<<"$resp"; then
    echo "transport: no GraphQL response from $url" >&2
    return 1
  fi
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then jq -c '[.errors[] | {message, code: .extensions.code}]' <<<"$resp" >&2; return 1; fi
  jq -c '.data' <<<"$resp"
}

tolerate_exists() {
  local out
  if out="$("$@" 2>&1)"; then printf '%s\n' "$out"; return 0; fi
  if grep -qi 'conflict\|already' <<<"$out"; then note "already present; continuing"; return 0; fi
  printf '%s\n' "$out" >&2
  return 1
}

admin_token="" tenant_token="" member_password=""
adm() { gql "$um/admin/graphql" "$admin_token" "$@"; }
dmq() { gql "$dm/graphql" "$tenant_token" "$@"; }
dashq() { gql "$dash/graphql" "$tenant_token" "$@"; }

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
  [[ -n "$member_password" ]] || member_password="$(cat "$state_dir/secrets/member-password" 2>/dev/null || true)"
  [[ -n "$member_password" ]] || fail "no member password saved; run 'up' first"
  ident="$(gql "$um/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$member_email" --arg p "$member_password" '{e:$e,p:$p}')" | jq -r '.login.identityToken')"
  tenant_token="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$tenant" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tenant_token" && "$tenant_token" != null ]] || fail "could not enter tenant $tenant"
}

# The member holds tenant-admin: dashboard:write and member:write, unscoped, a person (not an agent),
# which is what creating a share link requires.
setup_tenant() {
  say "tenant $tenant and its administrator"
  admin_login
  local tier out
  tier="$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')"
  [[ -n "$tier" && "$tier" != null ]] || fail "the instance has no tenant tier"
  tolerate_exists adm 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$tenant" --arg tier "$tier" '{r:{token:$t,name:"Share-link rig",tierToken:$tier}}')" >/dev/null
  mkdir -p "$state_dir/secrets"
  chmod 700 "$state_dir/secrets"
  member_password="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  (umask 077 && printf '%s' "$member_password" >"$state_dir/secrets/member-password")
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

# The opt-in, as an operator writes it: the chart value, through `dcctl upgrade --values`. It renders
# DC_DASHBOARD_SHARE_LINK_TENANTS on dashboard-management alone (never a key of the shared document).
enable_share_links() {
  local f="$rig_tmp/sharelinks.yaml"
  printf 'functionalAreas:\n  dashboard-management:\n    shareLinks:\n      tenants: [%s]\n' "$tenant" >"$f"
  say "dcctl upgrade: share links enabled for tenant $tenant"
  [[ -x "$dcctl" ]] || build_dcctl
  (cd "$repo_root" && "$dcctl" upgrade local "$instance" --yes --version "$(cat "$state_dir/image-tag")" --values "$(winpath "$f")") ||
    fail "the upgrade that enables share links failed"
  kn rollout status deploy/"$(area_deploy dashboard-management)" --timeout=300s >/dev/null || fail "dashboard-management did not settle"
  tenant_login
}

area_deploy() { kn get deploy -l "devicechain.io/functional-area=$1" -o jsonpath='{.items[0].metadata.name}'; }
area_image() { kn get deploy "$(area_deploy "$1")" -o jsonpath='{.spec.template.spec.containers[0].image}'; }
area_ips() { kn get pods -l "devicechain.io/functional-area=$1" --field-selector=status.phase=Running -o jsonpath='{range .items[*]}{.status.podIP}{" "}{end}'; }

# The dashboard definition: a label, a latest card on temperature, a gauge on humidity and a chart on
# both, all on one explicit device of the customer. Two series in the manifest.
board_definition() {
  jq -cn --arg d "$1" '{schemaVersion: 3, title: "Share-link rig",
    canvas: {grid: {columns: 12}, breakpoints: {base: 0}},
    widgets: [
      {id: "w-label", type: "label", layout: {base: {mode: "grid", col: 0, row: 0, cols: 12, rows: 1}}, options: {text: "Share-link rig"}},
      {id: "w-temp", type: "latest-card", layout: {base: {mode: "grid", col: 0, row: 1, cols: 4, rows: 2}},
       datasource: {kind: "device", deviceToken: $d, measurements: ["temperature"]}, options: {measurement: "temperature", unit: "C", precision: 1}},
      {id: "w-hum", type: "gauge", layout: {base: {mode: "grid", col: 4, row: 1, cols: 4, rows: 2}},
       datasource: {kind: "device", deviceToken: $d, measurements: ["humidity"]}, options: {measurement: "humidity", min: 0, max: 100}},
      {id: "w-chart", type: "timeseries-chart", layout: {base: {mode: "grid", col: 0, row: 3, cols: 12, rows: 4}},
       datasource: {kind: "device", deviceToken: $d, measurements: ["temperature", "humidity"]}, options: {title: "Both"}}
    ]}'
}

setup_model() {
  say "the model: customer $customer owning $device (tracked edge), a published dashboard shared with $customer"
  local cred_id version out
  mkdir -p "$state_dir/model"
  tolerate_exists dmq 'mutation($r:CustomerTypeCreateRequest){createCustomerType(request:$r){token}}' \
    "$(jq -n --arg t "$ctype" '{r:{token:$t,name:$t}}')" >/dev/null
  tolerate_exists dmq 'mutation($r:CustomerCreateRequest){createCustomer(request:$r){token}}' \
    "$(jq -n --arg t "$customer" --arg ct "$ctype" '{r:{token:$t,name:"Acme",customerTypeToken:$ct}}')" >/dev/null
  tolerate_exists dmq 'mutation($r:EntityRelationshipTypeCreateRequest!){createEntityRelationshipType(request:$r){token}}' \
    "$(jq -n --arg t "$rtype" '{r:{token:$t,name:$t,tracked:true}}')" >/dev/null
  tolerate_exists dmq 'mutation($r:DeviceProfileCreateRequest!){createDeviceProfile(request:$r){token}}' \
    "$(jq -n --arg t "$profile" '{r:{token:$t,name:$t}}')" >/dev/null
  for m in temperature humidity; do
    tolerate_exists dmq 'mutation($r:MetricDefinitionCreateRequest!){createMetricDefinition(request:$r){token}}' \
      "$(jq -n --arg t "$profile-$m" --arg p "$profile" --arg k "$m" '{r:{token:$t,deviceProfileToken:$p,metricKey:$k,name:$k,dataType:"DOUBLE"}}')" >/dev/null
  done
  dmq 'mutation($t:String!){publishDeviceProfile(token:$t){version}}' "$(jq -n --arg t "$profile" '{t:$t}')" >/dev/null || fail "could not publish $profile"
  tolerate_exists dmq 'mutation($r:DeviceTypeCreateRequest!){createDeviceType(request:$r){token}}' \
    "$(jq -n --arg t "$dtype" --arg p "$profile" '{r:{token:$t,name:$t,profileToken:$p}}')" >/dev/null
  tolerate_exists dmq 'mutation($r:DeviceCreateRequest!){createDevice(request:$r){token}}' \
    "$(jq -n --arg t "$device" --arg ty "$dtype" '{r:{token:$t,name:$t,deviceTypeToken:$ty}}')" >/dev/null
  cred_id="sl-cred-$(openssl rand -hex 8)"
  dmq 'mutation($r:DeviceCredentialCreateRequest!){createDeviceCredential(request:$r){token}}' \
    "$(jq -n --arg t "$cred_id" --arg d "$device" '{r:{token:$t,deviceToken:$d,credentialType:"ACCESS_TOKEN",credentialId:$t,enabled:true}}')" >/dev/null ||
    fail "could not create the device's credential"
  (umask 077 && printf '%s' "$cred_id" >"$state_dir/secrets/device-credential")
  if [[ ! -s "$state_dir/model/edge-ms" ]]; then
    dmq 'mutation($r:EntityRelationshipCreateRequest!){createEntityRelationship(request:$r){token}}' \
      "$(jq -n --arg d "$device" --arg c "$customer" --arg rt "$rtype" '{r:{token:"sl-owns-1",sourceType:"device",source:$d,targetType:"customer",target:$c,relationshipType:$rt}}')" >/dev/null ||
      fail "could not make $customer the owner of $device"
    now_ms >"$state_dir/model/edge-ms"
  fi
  tolerate_exists dashq 'mutation($r:DashboardCreateRequest!){createDashboard(request:$r){token}}' \
    "$(jq -n --arg t "$board" --arg d "$(board_definition "$device")" '{r:{token:$t,name:"Share-link rig",definition:$d}}')" >/dev/null
  out="$(dashq 'mutation($t:String!){publishDashboard(token:$t){version{version}}}' "$(jq -n --arg t "$board" '{t:$t}')")" || fail "could not publish $board"
  version="$(jq -r '.publishDashboard.version.version' <<<"$out")"
  sl_is_num "$version" || fail "the publish of $board returned no version"
  printf '%s\n' "$version" >"$state_dir/model/version"
  dashq 'mutation($t:String!,$a:[ScopeAnchorInput!]!){shareDashboard(token:$t,anchors:$a){token}}' \
    "$(jq -n --arg t "$board" --arg c "$customer" '{t:$t,a:[{kind:"CUSTOMER",token:$c}]}')" >/dev/null || fail "could not share $board with $customer"
}

# post_readings posts the device's readings over event-sources' HTTP ingress (in-cluster; port-forwarded),
# after the ownership edge is old enough for them to be readable. The LAST values are what S-LOG's and
# S-ROLL's latest reads must return.
pf_pid=""
stop_forward() {
  [[ -n "$pf_pid" ]] || return 0
  kill "$pf_pid" >/dev/null 2>&1 || true
  wait "$pf_pid" 2>/dev/null || true
  pf_pid=""
}
cleanup_fns+=(stop_forward)
post_readings() {
  local edge wait_s port=18712 i t value_t value_h code cred
  edge="$(cat "$state_dir/model/edge-ms")"
  wait_s=$(((edge + (skew_seconds + 5) * 1000 - $(now_ms)) / 1000))
  if ((wait_s > 0)); then
    note "waiting ${wait_s}s: a reading is readable only when dated at least ${skew_seconds}s after the ownership edge"
    sleep "$wait_s"
  fi
  cred="$(cat "$state_dir/secrets/device-credential")"
  kn port-forward "deploy/$(area_deploy event-sources)" "$port:8081" >"$rig_tmp/es-forward.log" 2>&1 &
  pf_pid=$!
  for i in $(seq 1 30); do (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && break; sleep 1; done
  for i in 1 2 3; do
    t="$(date -u -d "-$((4 - i)) seconds" +%Y-%m-%dT%H:%M:%SZ)"
    value_t="$(awk -v i="$i" 'BEGIN { print (i == 3) ? 21.5 : 19 + i }')"
    value_h="$(awk -v i="$i" 'BEGIN { print (i == 3) ? 40 : 36 + i }')"
    code="$(jq -cn --arg d "$device" --arg c "$cred" --arg t "$t" --argjson vt "$value_t" --argjson vh "$value_h" \
      '{device: $d, eventType: "Measurement", occurredTime: $t, credentialType: "ACCESS_TOKEN", credentialId: $c,
        payload: {entries: [{measurements: {temperature: $vt, humidity: $vh}, occurredTime: $t}]}}' |
      curl -s -o /dev/null -w '%{http_code}' --max-time 20 -X POST -H 'Content-Type: application/json' --data-binary @- \
        "http://127.0.0.1:$port/$instance/$tenant/events")" || code=""
    [[ "$code" == 2?? ]] || fail "event-sources refused reading $i with '$code'"
  done
  stop_forward
  sleep 5
}

# ---------------------------------------------------------------------------
# Share links: issue, revoke, read through the ingress
# ---------------------------------------------------------------------------

# issue <name>: creates a fresh link and writes its credential, as an Authorization header file, to
# $walk/<name>.auth (mode 0600), and its id to $walk/<name>.id. The credential is never printed.
issue() {
  local name="$1" out
  out="$(dashq 'mutation($i:DashboardShareLinkInput!){createDashboardShareLink(input:$i){link{id} credential}}' \
    "$(jq -n --arg b "$board" --arg c "$customer" --argjson v "$(cat "$state_dir/model/version")" \
      '{i:{dashboardToken:$b,customerToken:$c,version:$v,expiresInSeconds:3600}}')")" || fail "could not issue the $name link"
  (
    umask 077
    jq -r '.createDashboardShareLink.credential' <<<"$out" >"$walk/$name.cred"
    printf 'Authorization: Bearer %s\n' "$(cat "$walk/$name.cred")" >"$walk/$name.auth"
  )
  cat "$walk/$name.cred" >>"$walk/credentials"
  jq -r '.createDashboardShareLink.link.id' <<<"$out" >"$walk/$name.id"
  [[ "$(cat "$walk/$name.cred")" == dcsl1_?* ]] || fail "the $name link came back without a credential"
}
revoke() {
  dashq 'mutation($id:ID!){revokeDashboardShareLink(id:$id){revokedAt}}' "$(jq -n --arg id "$(cat "$walk/$1.id")" '{id:$id}')" >/dev/null ||
    fail "could not revoke the $1 link"
}
revoke_all() { [[ -z "${walk:-}" ]] || dashq 'mutation($t:String!){revokeDashboardShareLinks(token:$t)}' "$(jq -n --arg t "$board" '{t:$t}')" >/dev/null || true; }

# pub <out name> <auth name or -> <body or -> [<method>] sends one request to the public endpoint through
# the ingress, keeps the response headers and body as $walk/<out>.hdr/.body, records it for correlation
# and prints the status.
pub() {
  local out="$1" auth="$2" body="$3" method="${4:-POST}" t code args=()
  [[ "$auth" == - ]] || args+=(-H "@$walk/$auth.auth")
  [[ "$body" == - ]] || args+=(-H 'Content-Type: application/json' --data-binary "$body")
  t="$(now_ms)"
  code="$(curl -s --max-time 30 "${host_header[@]}" -X "$method" -D "$walk/$out.hdr" -o "$walk/$out.body" -w '%{http_code}' \
    ${args[@]+"${args[@]}"} "$api$public_path")" || code=""
  printf '%s %s %s %s %s dashboard-management\n' "$out" "$t" "$method" "$public_path" "${code:-000}" >>"$walk/all-requests"
  printf '%s' "${code:-000}"
}
record() { grep -E "^$1 " "$walk/all-requests" | tail -n 1 >>"$walk/requests"; }
op_body() {
  case "$1" in
  board) printf '{"id":"sharedDashboard"}' ;;
  latest) jq -cn --argjson s "$2" '{id: "sharedLatest", variables: {seriesIds: $s}}' ;;
  history) jq -cn --argjson s "$2" '{id: "sharedHistory", variables: {seriesIds: $s, preset: "HOUR"}}' ;;
  bad) printf '{"query":"{ __schema { types { name } } }"}' ;;
  esac
}
series_of() { jq -c '[.data.sharedDashboard.series[].id]' "$walk/$1.body"; }

# spend <link name>: spends the link's per-minute budget (300 units; a history read of two series costs 12)
# inside one minute, and leaves the first 429 as $walk/<link>-429.*. Prints the units spent before it.
# Starts only in the first half of a minute, so the window cannot turn over during the spend, and after a
# rest, so the per-source allowance (a burst of 60) is full and cannot be what refuses.
spend() {
  local link="$1" s code n=0 spent=1 sec line
  sec="$(date -u +%S)"
  if ((10#$sec > 25)); then sleep $((61 - 10#$sec)); fi
  [[ "$(pub "$link-board" "$link" "$(op_body board)")" == 200 ]] || fail "the $link link does not open (wanted 200)"
  s="$(series_of "$link-board")"
  while ((n < 40)); do
    code="$(pub "$link-spend" "$link" "$(op_body history "$s")")"
    if [[ "$code" == 429 ]]; then
      cp "$walk/$link-spend.hdr" "$walk/$link-429.hdr"
      line="$(grep -E "^$link-spend " "$walk/all-requests" | tail -n 1)"
      printf '%s
' "$link-429 ${line#* }" >>"$walk/all-requests"
      printf '%s' "$spent"
      return 0
    fi
    [[ "$code" == 200 ]] || fail "spending the $link link: HTTP $code before its budget ran out"
    n=$((n + 1)) spent=$((spent + 12))
  done
  fail "the $link link was never refused after $n history reads ($spent units)"
}

# ---------------------------------------------------------------------------
# Traefik's access log, and the other planted configurations
# ---------------------------------------------------------------------------

traefik_where() { k get deploy -A -l app.kubernetes.io/name=traefik -o jsonpath='{.items[0].metadata.namespace} {.items[0].metadata.name}'; }

# traefik_access_log <drop|keep>: the controller's original arguments (saved once) plus the access log in
# JSON, with request headers dropped (clean) or kept (N1).
traefik_access_log() {
  local mode="$1" ns name args
  read -r ns name <<<"$(traefik_where)"
  [[ -n "$ns" && -n "$name" ]] || fail "no Traefik controller found (label app.kubernetes.io/name=traefik)"
  [[ -s "$state_dir/traefik-args.json" ]] ||
    k -n "$ns" get deploy "$name" -o json | jq -c '.spec.template.spec.containers[0].args // []' >"$state_dir/traefik-args.json"
  jq -e 'map(select(startswith("--accesslog"))) | length == 0' "$state_dir/traefik-args.json" >/dev/null ||
    fail "the controller's saved arguments already carry access-log flags; the rig cannot tell its own from the install's"
  args="$(jq -c --arg m "$mode" '. + ["--accesslog=true", "--accesslog.format=json", "--accesslog.fields.defaultmode=keep",
    "--accesslog.fields.headers.defaultmode=\($m)"]' "$state_dir/traefik-args.json")"
  MSYS_NO_PATHCONV=1 k -n "$ns" patch deploy "$name" --type=json \
    -p "[{\"op\":\"replace\",\"path\":\"/spec/template/spec/containers/0/args\",\"value\":$args}]" >/dev/null ||
    fail "could not set Traefik's access log ($mode)"
  k -n "$ns" rollout status deploy/"$name" --timeout=300s >/dev/null || fail "Traefik did not roll out with the access log ($mode)"
  wait_ingress
  note "Traefik access log on, JSON, request headers: $mode"
}

wait_ingress() {
  local i code
  for i in $(seq 1 60); do
    code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "${host_header[@]}" "$api/dash/share.html")" || code=""
    [[ "$code" == 200 ]] && return 0
    sleep 2
  done
  fail "the ingress does not serve /dash/share.html (last $code)"
}

# set_area_image <area> <image>: rolls the area's Deployment onto an image and waits until only its pods
# serve (the replaced ones gone, not terminating).
set_area_image() {
  local area="$1" image="$2" deploy i
  deploy="$(area_deploy "$area")"
  kn set image "deploy/$deploy" "$(kn get deploy "$deploy" -o jsonpath='{.spec.template.spec.containers[0].name}')=$image" >/dev/null
  kn rollout status "deploy/$deploy" --timeout=300s >/dev/null || fail "$area did not roll to $image"
  for i in $(seq 1 90); do
    [[ "$(kn get pods -l "devicechain.io/functional-area=$area" -o json | jq '[.items[] | select(.metadata.deletionTimestamp != null)] | length')" == 0 ]] && break
    sleep 2
  done
  wait_ingress
}

image_repo() { local r="${1%@*}"; printf '%s' "${r%:*}"; }
image_tag() { local r="${1%@*}"; printf '%s' "${r##*:}"; }

# The N3 frontend: the shipped image with nginx's STOCK default.conf put back over frontend/deploy/nginx.conf.
# The stock file comes from the very base image frontend/Dockerfile names, so the only change is the config.
build_stock_frontend() {
  local live="$1" out="$2" stock d
  stock="$(sed -n 's/^FROM \(nginxinc\/nginx-unprivileged[^ ]*\).*/\1/p' "$repo_root/frontend/Dockerfile" | sed -n '1p')"
  [[ -n "$stock" ]] || fail "frontend/Dockerfile names no nginx-unprivileged base image"
  d="$rig_tmp/n3"
  mkdir -p "$d"
  printf 'FROM %s AS stock\nFROM %s\nCOPY --from=stock /etc/nginx/conf.d/default.conf /etc/nginx/conf.d/default.conf\n' "$stock" "$live" >"$d/Dockerfile"
  docker build -q -t "$out" "$d" >/dev/null || fail "the N3 frontend did not build"
  docker push -q "$out" >/dev/null || fail "the N3 frontend could not be pushed to the local registry"
  note "built the N3 frontend (stock nginx config) as $out"
}

# ---------------------------------------------------------------------------
# The headless viewer
# ---------------------------------------------------------------------------

open_viewer() { # <auth name>: opens the link in Chromium; writes $walk/browser.log and records its requests
  local cred_file="$walk/$1.cred" script="$rig_tmp/open-share.mjs"
  [[ -d "$repo_root/frontend/node_modules/@playwright/test" ]] ||
    fail "frontend/node_modules has no @playwright/test: run 'npm ci' in frontend/ and 'npx playwright install chromium'"
  cat >"$script" <<'JS'
// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import { createRequire } from 'node:module';
import { readFileSync, writeFileSync } from 'node:fs';
const [frontendDir, base, host, credFile, outFile] = process.argv.slice(2);
const { chromium } = createRequire(`${frontendDir}/package.json`)('@playwright/test');
const cred = readFileSync(credFile, 'utf8').trim();
const lines = [];
const rec = (o) => lines.push(JSON.stringify(o));
const started = new Map();
const ok = new Set();
const browser = await chromium.launch({ args: [`--host-resolver-rules=MAP ${host} 127.0.0.1`] });
try {
  const page = await browser.newPage();
  page.on('console', (m) => rec({ kind: 'console', type: m.type(), text: m.text() }));
  page.on('pageerror', (e) => rec({ kind: 'pageerror', text: String(e) }));
  page.on('request', (q) => started.set(q, Date.now()));
  page.on('response', (r) => {
    const q = r.request();
    let op = '';
    try { op = (q.postDataJSON() || {}).id || ''; } catch { op = ''; }
    rec({ kind: 'response', ms: started.get(q) ?? Date.now(), method: q.method(), path: new URL(r.url()).pathname, status: r.status(), op });
    if (r.status() === 200 && op) ok.add(op);
  });
  await page.goto(`${base}/dash/share.html#${cred}`, { waitUntil: 'load' });
  const deadline = Date.now() + 30000;
  while (Date.now() < deadline && !(ok.has('sharedDashboard') && ok.has('sharedLatest'))) await page.waitForTimeout(250);
  await page.waitForTimeout(1500);
  rec({ kind: 'final', url: page.url(), ops: [...ok] });
} finally {
  writeFileSync(outFile, `${lines.join('\n')}\n`);
  await browser.close();
}
JS
  node "$(winpath "$script")" "$(winpath "$repo_root/frontend")" "http://$host:$http_port" "$host" "$(winpath "$cred_file")" "$(winpath "$walk/browser.log")" ||
    fail "the headless viewer did not run"
  # The page load and the viewer's API reads join the correlation.
  jq -r --arg p "$public_path" 'select(.kind == "response" and (.path == "/dash/share.html" or .path == $p))
    | "browser-\(if .op == "" then "page" else .op end) \(.ms) \(.method) \(.path) \(.status) \(if .path == $p then "dashboard-management" else "frontend" end)"' \
    "$walk/browser.log" >>"$walk/requests"
}

# ---------------------------------------------------------------------------
# S-LOG
# ---------------------------------------------------------------------------

walk=""
new_walk() {
  walk="$state_dir/walks/$1-$(date -u +%Y%m%dT%H%M%SZ)"
  mkdir -p "$walk/capture"
  chmod 700 "$walk"
  : >"$walk/requests"
  : >"$walk/all-requests"
  : >"$walk/credentials"
  chmod 600 "$walk/credentials"
}
cleanup_fns+=(revoke_all)

capture_logs() {
  local cap="$walk/capture" ns name a
  read -r ns name <<<"$(traefik_where)"
  k -n "$ns" logs "deploy/$name" --all-containers --timestamps --tail=-1 >"$cap/traefik.log" 2>/dev/null || true
  # The access log's JSON lines alone, for the correlation (kubectl's timestamp prefix stripped).
  sed -E 's/^[0-9TZ:.+-]+ //' "$cap/traefik.log" | grep '^{' >"$walk/access.json" || true
  kn logs -l devicechain.io/functional-area=frontend --all-containers --prefix --timestamps --tail=-1 --max-log-requests 20 >"$cap/frontend.log" 2>/dev/null || true
  for a in dashboard-management user-management device-management event-management; do
    kn logs -l "devicechain.io/functional-area=$a" --all-containers --prefix --timestamps --tail=-1 --max-log-requests 20 >"$cap/$a.log" 2>/dev/null || true
  done
  cp "$walk/browser.log" "$cap/browser.log"
}

# slog_walk <tag>: issue, open, probe, capture. Leaves the evidence in $walk.
slog_walk() {
  new_walk "slog-$1"
  say "S-LOG ($1): three fresh links, the viewer, four probes, the capture"
  issue main
  issue revoked
  issue spent
  revoke revoked
  open_viewer main
  [[ "$(pub board main "$(op_body board)")" == 200 ]] || fail "the main link does not open (wanted 200)"
  record board
  [[ "$(pub revoked revoked "$(op_body board)")" == 404 ]] || fail "the revoked link does not answer 404"
  record revoked
  sleep 15
  spend spent >/dev/null
  record spent-429
  [[ "$(pub bad main "$(op_body bad)")" == 400 ]] || fail "a document that is not one of the three does not answer 400"
  record bad
  sleep 5
  capture_logs
}

slog_premise() { # <stage label>: the capture is real; a red leak judge over it is a finding
  local s="$1" ok
  sl_green "$s" "every source captured" sl_j_sources "capture" "$walk/capture" browser traefik frontend dashboard-management user-management device-management event-management
  sl_green "$s" "dashboard-management's captured log shows share links enabled" sl_j_text_has "DM log" "$(cat "$walk/capture/dashboard-management.log")" "Dashboard share links enabled"
  ok="$(jq -r 'select(.kind == "response" and .status == 200 and .op != "") | .op' "$walk/browser.log" | sort -u | wc -l | tr -d ' ')"
  sl_green "$s" "the viewer's reads answered" sl_j_count_ge "viewer operations answered 200" "$ok" 2
  sl_green "$s" "every request correlated" sl_j_correlated "correlation" "$walk/requests" "$walk/access.json" "$(area_ips dashboard-management)" "$slack_ms"
}

stage_slog() {
  sl_clear_stage S-LOG
  slog_walk clean
  slog_premise S-LOG
  sl_green S-LOG "no credential in any log" sl_j_no_credential "leak" "$walk/capture" "$walk/credentials"
  revoke_all
  sl_mark stage-S-LOG
  say "S-LOG PASSED"
}

# ---------------------------------------------------------------------------
# S-HDR
# ---------------------------------------------------------------------------

page_dump() { curl -s --max-time 20 "${host_header[@]}" -D - -o /dev/null "$api/dash/share.html" || true; }

# shdr_walk: every status, its headers kept as $walk/<status>.hdr.
shdr_walk() {
  local spent em em_replicas i code
  new_walk "shdr-$1"
  say "S-HDR ($1): the viewer page and every status of the public endpoint"
  page_dump >"$walk/page.hdr"
  issue main
  issue revoked
  issue spent
  revoke revoked
  pub s200 main "$(op_body board)" >/dev/null
  pub s400 main "$(op_body bad)" >/dev/null
  pub s404 revoked "$(op_body board)" >/dev/null
  pub s405 - - GET >/dev/null
  sleep 15
  spent="$(spend spent)"
  cp "$walk/spent-429.hdr" "$walk/s429link.hdr"
  printf '%s' "$spent" >"$walk/spent-units"
  pub after-spend main "$(op_body board)" >"$walk/after-spend.status"
  # 503: event-management gone, a latest read through a live link.
  em="$(area_deploy event-management)"
  em_replicas="$(kn get deploy "$em" -o jsonpath='{.spec.replicas}')"
  kn scale "deploy/$em" --replicas=0 >/dev/null
  for i in $(seq 1 60); do [[ -z "$(area_ips event-management | xargs)" ]] && break; sleep 2; done
  pub s503 main "$(op_body latest "$(series_of s200)")" >/dev/null
  kn scale "deploy/$em" --replicas="$em_replicas" >/dev/null
  kn rollout status "deploy/$em" --timeout=300s >/dev/null || fail "event-management did not come back"
  # 429 from the per-source allowance: junk documents, no credential, until it refuses.
  sleep 15
  for i in $(seq 1 100); do
    code="$(pub junk - '{}')"
    if [[ "$code" == 429 ]]; then cp "$walk/junk.hdr" "$walk/s429source.hdr"; break; fi
  done
  [[ -s "$walk/s429source.hdr" ]] || fail "the per-source allowance never refused in 100 requests"
  sleep 15
}

shdr_judge_all() {
  local s="$1"
  sl_green "$s" "/dash/share.html" sl_j_headers "page" 200 "$(cat "$walk/page.hdr")" "${SL_PAGE_HEADERS[@]}"
  sl_green "$s" "200" sl_j_headers "200" 200 "$(cat "$walk/s200.hdr")" "${SL_API_HEADERS[@]}"
  sl_green "$s" "400" sl_j_headers "400" 400 "$(cat "$walk/s400.hdr")" "${SL_API_HEADERS[@]}"
  sl_green "$s" "404" sl_j_headers "404" 404 "$(cat "$walk/s404.hdr")" "${SL_API_HEADERS[@]}"
  sl_green "$s" "405" sl_j_headers "405" 405 "$(cat "$walk/s405.hdr")" "${SL_API_HEADERS[@]}"
  sl_green "$s" "429 (link budget)" sl_j_headers "429 link" 429 "$(cat "$walk/s429link.hdr")" "${SL_API_429_HEADERS[@]}"
  sl_green "$s" "the link budget was what refused" sl_j_count_ge "units spent before the 429" "$(cat "$walk/spent-units")" 289
  sl_green "$s" "the source allowance was not" sl_j_http "another link right after" "$(cat "$walk/after-spend.status")" 200
  sl_green "$s" "429 (source)" sl_j_headers "429 source" 429 "$(cat "$walk/s429source.hdr")" "${SL_API_429_HEADERS[@]}"
  sl_green "$s" "503" sl_j_headers "503" 503 "$(cat "$walk/s503.hdr")" "${SL_API_HEADERS[@]}"
}

stage_shdr() {
  sl_clear_stage S-HDR
  shdr_walk clean
  shdr_judge_all S-HDR
  revoke_all
  sl_mark stage-S-HDR
  say "S-HDR PASSED"
}

# ---------------------------------------------------------------------------
# run / control / verdict
# ---------------------------------------------------------------------------

prepare() {
  need kubectl; need jq; need curl; need node
  [[ -s "$state_dir/image-tag" ]] || fail "no instance: run 'up' first"
  tenant_login
  post_readings
}

cmd_run() {
  prepare
  stage_slog
  stage_shdr
  say "RUN COMPLETE: S-LOG and S-HDR green; now 'control'"
}

cmd_control() {
  need docker; need ko; need go; need perl
  prepare
  local dm_live fe_live tag
  sl_marked stage-S-LOG && sl_marked stage-S-HDR || fail "run 'run' first: a control is judged against a stage that has passed at this commit"
  tag="$(cat "$state_dir/image-tag")"
  dm_live="$(area_image dashboard-management)"
  fe_live="$(area_image frontend)"
  restore_all() {
    set +e
    traefik_access_log drop >/dev/null 2>&1
    [[ "$(area_image dashboard-management)" == "$dm_live" ]] || set_area_image dashboard-management "$dm_live" >/dev/null 2>&1
    [[ "$(area_image frontend)" == "$fe_live" ]] || set_area_image frontend "$fe_live" >/dev/null 2>&1
    set -e
  }
  cleanup_fns+=(restore_all)

  say "N1: Traefik keeps the request headers in its access log"
  traefik_access_log keep
  slog_walk N1
  slog_premise "N1 premise"
  sl_expect_red N1 leak "the credential is in the ingress's log" sl_j_no_credential "leak" "$walk/capture" "$walk/credentials"
  revoke_all
  traefik_access_log drop

  say "N2: a dashboard-management that logs a refused request's headers"
  sl_plant_go_image dashboard-management backend/services/dashboard-management/model/public_share.go "$SL_PLANT_N2" \
    "localhost:5000/$(basename "$(image_repo "$dm_live")")" "$tag-n2"
  set_area_image dashboard-management "localhost:5000/$(basename "$(image_repo "$dm_live")"):$tag-n2"
  slog_walk N2
  slog_premise "N2 premise"
  sl_expect_red N2 leak "the credential is in a dashboard-management log" sl_j_no_credential "leak" "$walk/capture" "$walk/credentials"
  revoke_all
  set_area_image dashboard-management "$dm_live"

  say "N3: the frontend's nginx runs its stock configuration"
  new_walk "shdr-N3"
  build_stock_frontend "$fe_live" "localhost:5000/$(basename "$(image_repo "$fe_live")"):$tag-n3"
  set_area_image frontend "localhost:5000/$(basename "$(image_repo "$fe_live")"):$tag-n3"
  page_dump >"$walk/page.hdr"
  sl_need_http "N3 page status" "$(awk 'NR == 1 { print $2 }' "$walk/page.hdr")"
  sl_expect_red N3 page "the viewer page goes out without its policy" sl_j_headers "page" 200 "$(cat "$walk/page.hdr")" "${SL_PAGE_HEADERS[@]}"
  set_area_image frontend "$fe_live"

  say "N4: a dashboard-management that sets the headers only after the credential parses"
  sl_plant_go_image dashboard-management backend/services/dashboard-management/model/public_share.go "$SL_PLANT_N4" \
    "localhost:5000/$(basename "$(image_repo "$dm_live")")" "$tag-n4"
  set_area_image dashboard-management "localhost:5000/$(basename "$(image_repo "$dm_live")"):$tag-n4"
  new_walk "shdr-N4"
  issue main
  pub s400 main "$(op_body bad)" >/dev/null
  pub s405 - - GET >/dev/null
  pub s200 main "$(op_body board)" >/dev/null
  # The premise: the same build still sends them where the credential parsed, so the red below is the
  # planted ORDER, not a build that lost the headers everywhere.
  sl_green "N4 premise" "the 200 still carries its headers" sl_j_headers "200" 200 "$(cat "$walk/s200.hdr")" "${SL_API_HEADERS[@]}"
  sl_need_http "N4 400 status" "$(tr -d '\r' <"$walk/s400.hdr" | awk 'NR == 1 { print $2 }')"
  sl_need_http "N4 405 status" "$(tr -d '\r' <"$walk/s405.hdr" | awk 'NR == 1 { print $2 }')"
  sl_expect_red N4 s400 "the 400 goes bare" sl_j_headers "400" 400 "$(cat "$walk/s400.hdr")" "${SL_API_HEADERS[@]}"
  sl_expect_red N4 s405 "the 405 goes bare" sl_j_headers "405" 405 "$(cat "$walk/s405.hdr")" "${SL_API_HEADERS[@]}"
  revoke_all
  set_area_image dashboard-management "$dm_live"
  say "CONTROL COMPLETE: N1-N4 each turned their judge red"
}

cmd_roll() {
  local tag="${DC_BASELINE_TAG:-v1.13.0}"
  say "S-ROLL: hack/upgrade-rig.sh on baseline $tag (up, sharelinks-seed, upgrade, sharelinks)"
  export DC_BASELINE_TAG="$tag" DC_SHARELINK_RIG_STATE="$state_dir"
  "$repo_root/hack/upgrade-rig.sh" up
  "$repo_root/hack/upgrade-rig.sh" sharelinks-seed
  "$repo_root/hack/upgrade-rig.sh" upgrade
  "$repo_root/hack/upgrade-rig.sh" sharelinks
  if [[ "${DC_SHARE_RIG_ROLL_DOWN:-1}" == 1 ]]; then "$repo_root/hack/upgrade-rig.sh" down; fi
}

cmd_verdict() {
  local passed reds out s c k
  # shellcheck disable=SC2154 # sl_head is set by hack/lib/sharelink-rig.sh
  out="$(sl_j_marks_current "$sl_head" "$(sl_mark_lines)")" || fail "$out"
  note "$out"
  passed="$(sl_passed_from_marks)"
  reds="$(sl_reds_from_marks)"
  for s in "${SL_STAGES[@]}"; do
    note "$s: $([[ " $passed " == *" $s "* ]] && echo passed || echo 'NOT passed')"
    for c in ${SL_STAGE_CONTROLS[$s]}; do
      for k in ${SL_CONTROL_EXPECT[$c]}; do
        note "    $c/$k: $([[ " $reds " == *" $c:$k "* ]] && echo red || echo 'NEVER red')"
      done
    done
  done
  out="$(sl_j_verdict "$passed" "$reds")" || fail "$out"
  say "$out (at $(git -C "$repo_root" rev-parse --short=10 HEAD))"
}

cmd_selftest() {
  need jq; need perl
  sl_selftest
  # This file: LF only, a working shebang.
  [[ "$(tr -cd '\r' <"${BASH_SOURCE[0]}" | wc -c | tr -d ' ')" == 0 ]] || fail "selftest: ${BASH_SOURCE[0]} has CR characters"
  [[ "$(head -c 19 "${BASH_SOURCE[0]}")" == '#!/usr/bin/env bash' ]] || fail "selftest: ${BASH_SOURCE[0]} has no working shebang"
  local j n=0 m=0
  for j in "${SL_JUDGES[@]}"; do n=$((n + ${SL_ST_PASS[$j]})); m=$((m + ${SL_ST_FAIL[$j]})); done
  say "SELF-TEST PASSED: ${#SL_JUDGES[@]} judges, $n recorded passes and $m recorded fails; ${#SL_STAGES[@]} stages, ${#SL_CONTROL_EXPECT[@]} planted defects, every plant applies to this tree"
}

case "${1:-}" in
up) cmd_up ;;
run) cmd_run ;;
control) cmd_control ;;
roll) cmd_roll ;;
verdict) cmd_verdict ;;
down) cmd_down ;;
all)
  cmd_up
  cmd_run
  cmd_control
  cmd_down
  cmd_roll
  cmd_verdict
  ;;
selftest) cmd_selftest ;;
*)
  sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed -n 's/^#   hack/hack/p'
  exit 2
  ;;
esac
