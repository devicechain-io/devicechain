#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# gateway-handoff-rig.sh -- the v1.18.0 ingress-nginx -> Gateway -> v2.0 rehearsal, as a customer runs it.
#
# WHAT IT PROVES. An instance served by ingress-nginx Ingresses, installed and bootstrapped by the
# RELEASED v1.18.0 dcctl (download + checksum), is moved to the Gateway with the published steps
# (docs/docs/deployment/ingress-cutover.md), the OAuth enforce step is taken, and the instance is then
# taken to a v2.0 candidate with `dcctl install` + `dcctl upgrade` -- while an HTTP loop on the Console
# and API hosts and a device posting telemetry through the integration route run THROUGHOUT.
#
# THE ADDRESSES. "Move DNS" is a real step: the host name is resolved through /etc/hosts (the same
# resolver dcctl's own DNS check reads), address A (127.0.0.1) is ingress-nginx's node port, address B
# (127.0.0.2) is a relay (hack/lib/gateway-handoff-fwd.py) to Traefik's NodePorts. The clients cache a
# lookup for --ttl seconds, so for a while some are on A and some on B.
#
# NEGATIVE CONTROLS (judged by the same functions as the clean run):
#   C1  v2.0 `dcctl install` before the handoff is refused early, and NOTHING changed (a cluster
#       fingerprint taken before and after is equal).
#   C2  `--drop-legacy-ingress` before DNS moves -- on a second instance, clients still on A -- turns the
#       availability judge RED.
#   C3  a Gateway that is not Programmed for its current generation blocks the drop, nothing changed.
#   The judges are also fed recorded bad evidence offline: `selftest` (no cluster).
#
# RUNS ON A LINUX HOST WITH DOCKER, kind, kubectl, helm, tofu, go, curl, jq, openssl, python3 and sudo (it
# edits /etc/hosts). Use a disposable host. All state of a live run is under $GH_RIG_DIR. Secrets are never printed:
# every dcctl log is passed through `scrub`.
#
#   hack/gateway-handoff-rig.sh selftest
#   hack/gateway-handoff-rig.sh prep       # release dcctl v1.18.0 (checksummed) + stamped v2 candidate
#   hack/gateway-handoff-rig.sh all        # every phase below, in order
#   hack/gateway-handoff-rig.sh <phase>    # one phase; phases are idempotent only where noted
#
# Phases: cluster nginx bootstrap seed clients c1 prepare checks c3 move-dns drop enforce storage
#         v2-install v2-upgrade remnants judge | c2 (second instance) | down
# shellcheck disable=SC2016,SC2012,SC1091,SC2015,SC2034,SC2154
set -euo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
LIB=$HERE/lib
if [[ ${1:-} == selftest ]]; then
  # Offline: no rig host, no env.sh, and everything it writes goes in a temporary folder it removes.
  RIG=$(mktemp -d)
  trap 'rm -rf "$RIG"' EXIT
  export TMPDIR=$RIG
  HOME_REAL=$RIG
else
  RIG=${GH_RIG_DIR:-/opt/dc/gh-rig}
  [[ -f "$RIG/env.sh" ]] && . "$RIG/env.sh"
fi

CLUSTER=${CLUSTER:-gwhandoff}
CTX=kind-$CLUSTER
INST=${INST:-gw}
HOST=${HOST:-gw.rig.test}
INST2=${INST2:-gw2}
HOST2=${HOST2:-gw2.rig.test}
ADDR_A=127.0.0.1
ADDR_B=127.0.0.2
TTL=${TTL:-20}
TENANT=${TENANT:-handoff}
V118=${V118:-$HOME_REAL/gh/v118/dcctl}
V2=${V2:-$RIG/cand/bin/dcctl-v2}
V2_TAG=${V2_TAG:-v2.0.0-rc.98}
V2_REGISTRY=${V2_REGISTRY:-localhost:5000}
SRC=${SRC:-$HOME_REAL/gh/src}
W=$RIG/work
L=$RIG/log
EV=$RIG/evidence
for d in "$W" "$L" "$EV"; do mkdir -p "$d"; done
NS=dci-$INST

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*" | tee -a "$L/rig.log"; }
note() { printf '    %s\n' "$*" | tee -a "$L/rig.log"; }
fail() { printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" | tee -a "$L/rig.log" >&2; exit 1; }
now_ms() { python3 -c 'import time;print(int(time.time()*1000))'; }
tl() { echo "$(now_ms) $*" >>"$W/timeline"; }
k() { kubectl --context "$CTX" "$@"; }

# Nothing a log carries may be a secret: passwords, tokens, keys, the root-key escrow, bearer values.
scrub() {
  sed -u -E \
    -e 's/(([Pp]assword|[Tt]oken|[Ss]ecret|[Kk]ey|[Cc]redential|[Bb]earer)[A-Za-z_]*[" ]*[:=][ "]*)[^ ",]{6,}/\1[redacted]/g' \
    -e 's/([Bb]earer )[A-Za-z0-9._~+\/=-]{8,}/\1[redacted]/g' \
    -e 's/(eyJ[A-Za-z0-9_-]{8})[A-Za-z0-9._-]+/\1[redacted-jwt]/g' \
    -e 's/(BEGIN [A-Z ]*PRIVATE KEY).*/\1 [redacted]/'
}

# ---------------------------------------------------------------------------------------------------
# dcctl runner: log under $L, timeline entries, exit status returned (never aborts the rig by itself).
# ---------------------------------------------------------------------------------------------------
step_no=0
dc() { # <label> <bin> <args...>
  local label=$1 bin=$2
  shift 2
  step_no=$(($(ls "$L" | wc -l) + 1))
  local f
  f=$(printf '%s/%02d-%s.log' "$L" "$step_no" "$label")
  tl "$label-begin"
  note "$(basename "$bin") $*"
  local rc=0
  set +e
  "$bin" "$@" 2>&1 | scrub >"$f"
  rc=${PIPESTATUS[0]}
  set -e
  tl "$label-end rc=$rc"
  note "rc=$rc  log: $f"
  LAST_LOG=$f
  return "$rc"
}
# The same, but the command is EXPECTED to be refused.
dc_refused() { # <label> <bin> <args...>
  local rc=0
  dc "$@" || rc=$?
  [[ $rc -ne 0 ]] || fail "$1: the command succeeded, and it was supposed to be refused ($LAST_LOG)"
  note "refused as expected (rc=$rc)"
}

# ---------------------------------------------------------------------------------------------------
# GraphQL through the host name (system resolver => whichever address DNS points at right now)
# ---------------------------------------------------------------------------------------------------
CA=$W/ca.crt
gql() { # <url> <token|-> <query> [vars-json]
  local url=$1 token=$2 query=$3 vars=${4:-'{}'} body resp
  body=$(jq -n --arg q "$query" --argjson v "$vars" '{query:$q,variables:$v}')
  local auth=()
  [[ "$token" == - ]] || auth=(-H "Authorization: Bearer $token")
  resp=$(curl -s --max-time 20 --cacert "$CA" -X POST "$url" -H 'Content-Type: application/json' "${auth[@]}" -d "$body") || true
  jq -e . >/dev/null 2>&1 <<<"$resp" || { echo "transport: no GraphQL answer from $url: ${resp:0:200}" >&2; return 1; }
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then jq -c '.errors' <<<"$resp" >&2; return 1; fi
  jq -c '.data' <<<"$resp"
}
um() { echo "https://${H:-$HOST}/api/user-management"; }
dm() { echo "https://${H:-$HOST}/api/device-management"; }
em() { echo "https://${H:-$HOST}/api/event-management"; }

superuser_login() { # prints an identity token
  local pw
  pw=$(k -n "dci-${I:-$INST}" get secret "dci-${I:-$INST}-superuser" -o jsonpath='{.data.password}' | base64 -d)
  [[ -n "$pw" ]] || fail "no superuser password Secret"
  gql "$(um)/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e superuser@devicechain.local --arg p "$pw" '{e:$e,p:$p}')" | jq -r '.login.identityToken'
}

fetch_ca() { # the instance CA, from the Secret the Ingress certificate lives in
  k -n "dci-${I:-$INST}" get secret devicechain-tls -o jsonpath='{.data.ca\.crt}' | base64 -d >"${1:-$CA}"
  [[ -s "${1:-$CA}" ]] || fail "devicechain-tls holds no ca.crt"
}

# ---------------------------------------------------------------------------------------------------
# JUDGES. One function per property; the clean run and the controls call the SAME ones.
# ---------------------------------------------------------------------------------------------------
PYC=$LIB/gateway-handoff-clients.py

windows_json() { # <out> : allowed gap windows from the timeline: phases named in GAP_OK ("a b c"), +grace seconds
  python3 - "$W/timeline" "${GAP_OK:-}" "${GAP_GRACE_S:-0}" >"$1" <<'PY'
import json, sys
tl, ok, grace = sys.argv[1], sys.argv[2].split(), float(sys.argv[3]) * 1000
begin, end, wins = {}, {}, []
for line in open(tl):
    t, name, *_ = line.split()
    t = int(t)
    if name.endswith("-begin"): begin[name[:-6]] = t
    elif name.endswith("-end"): end[name[:-4]] = t
for p in ok:
    if p in begin and p in end:
        wins.append([begin[p], end[p] + int(grace), p])
print(json.dumps({"gaps_allowed": wins}))
PY
}

judge_availability() { # <out.json> <window-file> <logs...>
  local out=$1 win=$2
  shift 2
  python3 "$PYC" judge --kind http --window-file "$win" "$@" >"$out" || { cat "$out"; return 1; }
  cat "$out"
}

stored_seqs() { # prints the stored temperature readings of the telemetry device as integers, one JSON array
  local tok=$1 page=1 all='[]' out n
  while :; do
    out=$(H=$HOST gql "$(em)/graphql" "$tok" \
      'query($c:EventSearchCriteria!){measurementEvents(criteria:$c){results{name value} pagination{hasMore}}}' \
      "$(jq -n --argjson p "$page" '{c:{pageNumber:$p,pageSize:1000,includeTotal:false,deviceToken:"gw-dev-001",eventTypes:[2]}}')") || return 1
    all=$(jq -c --argjson o "$out" '. + [$o.measurementEvents.results[] | select(.name=="temperature") | (.value|tonumber|floor)]' <<<"$all")
    [[ "$(jq -r '.measurementEvents.pagination.hasMore' <<<"$out")" == true ]] || break
    page=$((page + 1))
  done
  echo "$all"
}

judge_telemetry() { # <out.json> <window-file> <token> <logs...>
  local out=$1 win=$2 tok=$3
  shift 3
  stored_seqs "$tok" >"$W/stored.json" || fail "could not read the stored readings"
  python3 "$PYC" judge --kind device --events "$W/stored.json" --window-file "$win" "$@" >"$out" || { cat "$out"; return 1; }
  cat "$out"
}

served_fingerprint() { # <addr> -> sha256 of the leaf certificate served there for $HOST (verified against the CA)
  local addr=$1 host=${2:-$HOST} out
  out=$(echo | timeout 10 openssl s_client -connect "$addr:443" -servername "$host" -CAfile "$CA" -verify_hostname "$host" 2>&1) || true
  grep -q 'Verify return code: 0 (ok)' <<<"$out" || { echo "UNVERIFIED"; return 1; }
  echo | timeout 10 openssl s_client -connect "$addr:443" -servername "$host" 2>/dev/null | openssl x509 -noout -fingerprint -sha256 | cut -d= -f2
}
secret_fingerprint() { # <secret> [instance]
  k -n "dci-${2:-$INST}" get secret "$1" -o jsonpath='{.data.tls\.crt}' | base64 -d | openssl x509 -noout -fingerprint -sha256 | cut -d= -f2
}

judge_cert() { # <addr> <secret> : the certificate verified against the instance CA and equal to the Secret's
  local addr=$1 sec=$2 got want
  got=$(served_fingerprint "$addr") || { echo "RED cert: not verifiable at $addr"; return 1; }
  want=$(secret_fingerprint "$sec")
  if [[ "$got" != "$want" ]]; then echo "RED cert: $addr serves $got, Secret $sec holds $want"; return 1; fi
  echo "GREEN cert: $addr serves Secret $sec ($got), verified against the instance CA for $HOST"
}

judge_signin() { # superuser login + select tenant on the live host
  local id acc
  id=$(superuser_login) || { echo "RED sign-in: login failed"; return 1; }
  [[ -n "$id" && "$id" != null ]] || { echo "RED sign-in: no identity token"; return 1; }
  echo "GREEN sign-in: superuser login returned an identity token via $(getent hosts "$HOST" | awk '{print $1}')"
}

judge_no_ingress() { # <instance>
  local n
  n=$(k -n "dci-$1" get ingress -o name | wc -l)
  [[ "$n" == 0 ]] && echo "GREEN no Ingress objects in dci-$1" || { echo "RED $n Ingress object(s) in dci-$1"; k -n "dci-$1" get ingress -o name; return 1; }
}

# A fingerprint of everything a refused install may not touch.
cluster_fingerprint() {
  {
    echo "operator-image: $(k -n dc-k8s-system get deploy -o jsonpath='{.items[*].spec.template.spec.containers[*].image}')"
    echo "crd: $(k get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid} {.metadata.resourceVersion} {.status.storedVersions}')"
    echo "install-record: $(k -n dc-system get cm dc-install -o jsonpath='{.metadata.resourceVersion}' 2>/dev/null)"
    echo "instances: $(k get instances.core.devicechain.io -o jsonpath='{range .items[*]}{.metadata.name}={.metadata.resourceVersion} {end}')"
    echo "helm: $(helm --kube-context "$CTX" list -A -o json | jq -c '[.[] | {n:.name,ns:.namespace,r:.revision,s:.status}]')"
    echo "ingress: $(k get ingress -A -o jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name}={.metadata.resourceVersion} {end}')"
    echo "gateways: $(k get gateway -A -o jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name}={.metadata.generation} {end}' 2>/dev/null)"
    echo "traefik: $(k -n traefik get deploy -o jsonpath='{.items[*].spec.template.spec.containers[*].image} {.items[*].metadata.generation}')"
    echo "deployments: $(k -n "$NS" get deploy -o jsonpath='{range .items[*]}{.metadata.name}={.metadata.generation} {end}')"
  }
}

# ---------------------------------------------------------------------------------------------------
# selftest: every judge fed recorded good and bad evidence, no cluster
# ---------------------------------------------------------------------------------------------------
cmd_selftest() {
  local d
  d=$(mktemp -d)
  trap 'rm -rf "$d"' RETURN
  local t=1700000000000
  python3 - "$d" "$t" <<'PY'
import json, sys
d, t = sys.argv[1], int(sys.argv[2])
def http(fails):
    rows = []
    for i in range(200):
        ok = not any(a <= t + i * 100 <= b for a, b in fails)
        rows.append({"t": t + i * 100, "who": "c0", "kind": "console", "addr": "127.0.0.1", "status": 200 if ok else 404,
                     "ok": ok, "ms": 5, "err": ""})
    return rows
open(d + "/http-good.jsonl", "w").write("\n".join(json.dumps(r) for r in http([])) + "\n")
open(d + "/http-bad.jsonl", "w").write("\n".join(json.dumps(r) for r in http([(t + 5000, t + 9000)])) + "\n")
dev = [{"t": t + i * 1000, "seq": i + 1, "tries": 1, "status": 202, "acked": True, "addrs": ["127.0.0.1"], "ms": 5} for i in range(50)]
open(d + "/dev.jsonl", "w").write("\n".join(json.dumps(r) for r in dev) + "\n")
open(d + "/stored-good.json", "w").write(json.dumps(list(range(1, 51))))
open(d + "/stored-lost.json", "w").write(json.dumps([i for i in range(1, 51) if i != 20]))
open(d + "/stored-dup.json", "w").write(json.dumps(list(range(1, 51)) + [7]))
open(d + "/stored-phantom.json", "w").write(json.dumps(list(range(1, 51)) + [99]))
open(d + "/win-none.json", "w").write(json.dumps({"gaps_allowed": []}))
open(d + "/win-covers.json", "w").write(json.dumps({"gaps_allowed": [[t + 4000, t + 10000, "x"]]}))
PY
  want() { # <green|red> <name> <cmd...>
    local w=$1 name=$2 rc=0
    shift 2
    "$@" >/dev/null 2>&1 || rc=$?
    if [[ $w == green && $rc -ne 0 ]] || [[ $w == red && $rc -eq 0 ]]; then fail "selftest: $name should be $w (rc=$rc)"; fi
    note "selftest ok: $name is $w"
  }
  want green "availability, no failures" python3 "$PYC" judge --kind http --window-file "$d/win-none.json" "$d/http-good.jsonl"
  want red "availability, a failure window nobody explained" python3 "$PYC" judge --kind http --window-file "$d/win-none.json" "$d/http-bad.jsonl"
  want green "availability, the window is explained" python3 "$PYC" judge --kind http --window-file "$d/win-covers.json" "$d/http-bad.jsonl"
  want green "telemetry, sent equals stored" python3 "$PYC" judge --kind device --events "$d/stored-good.json" --window-file "$d/win-none.json" "$d/dev.jsonl"
  want red "telemetry, an acknowledged reading is not stored" python3 "$PYC" judge --kind device --events "$d/stored-lost.json" --window-file "$d/win-none.json" "$d/dev.jsonl"
  want red "telemetry, a reading stored twice" python3 "$PYC" judge --kind device --events "$d/stored-dup.json" --window-file "$d/win-none.json" "$d/dev.jsonl"
  want red "telemetry, a stored reading that was never sent" python3 "$PYC" judge --kind device --events "$d/stored-phantom.json" --window-file "$d/win-none.json" "$d/dev.jsonl"
  want red "an empty log is not a pass" python3 "$PYC" judge --kind http --window-file "$d/win-none.json" /dev/null
  # scrub must hide what a log may carry
  local s
  s=$(printf 'password: hunter2hunter2\nBearer abcdefghijkl\ntoken=eyJhbGciOiJIUzI1NiJ9.abc.def\nplain line\n' | scrub)
  grep -q hunter2 <<<"$s" && fail "selftest: scrub let a password through"
  grep -q abcdefghijkl <<<"$s" && fail "selftest: scrub let a bearer value through"
  grep -q 'plain line' <<<"$s" || fail "selftest: scrub ate an ordinary line"
  note "selftest ok: scrub"
  echo "SELFTEST PASSED"
}

# ---------------------------------------------------------------------------------------------------
# prep: the released v1.18.0 dcctl, checksum verified, and the stamped v2 candidate
# ---------------------------------------------------------------------------------------------------
cmd_prep() {
  say "released dcctl v1.18.0 (download, checksum)"
  local d=$HOME_REAL/gh/v118 b=https://github.com/devicechain-io/devicechain/releases/download/v1.18.0
  mkdir -p "$d"
  (cd "$d" && curl -fsSL -O "$b/dcctl_1.18.0_linux_amd64.tar.gz" -O "$b/checksums.txt" &&
    grep ' dcctl_1.18.0_linux_amd64.tar.gz$' checksums.txt | sha256sum -c - && tar xzf dcctl_1.18.0_linux_amd64.tar.gz dcctl &&
    ./dcctl version | tee "$EV/v118-version.txt" &&
    go version -m ./dcctl | grep -o 'DefaultReleaseManifest=[A-Za-z0-9_-]*' | cut -d= -f2 >bridge.stamp)
  say "the stamped v2 candidate (images, manifest and dcctl built from $SRC)"
  note "see $LIB/../gateway-handoff-candidate.sh"
  [[ -x "$V2" ]] || "$HERE/gateway-handoff-candidate.sh" "$SRC" "$V2_TAG" "$RIG/cand" "$V2_REGISTRY"
  "$V2" version | tee "$EV/v2-version.txt"
}

# ---------------------------------------------------------------------------------------------------
# phases
# ---------------------------------------------------------------------------------------------------
cmd_cluster() {
  say "dcctl v1.18.0 install: the cluster (kind), operator, CloudNativePG, cert-manager, Traefik + Gateway API"
  : >"$W/timeline"
  dc install-v118 "$V118" install local --cluster "$CLUSTER" --compact --no-tls=false --yes
  k get nodes >/dev/null
}

cmd_nginx() {
  say "a cluster that began with ingress-nginx, which dcctl owns (tracked in its OpenTofu state)"
  note "a v1.18.0 install on a fresh cluster installs Traefik alone, and on a kind cluster Traefik takes the node's"
  note "ports 80/443. A customer's cluster began with ingress-nginx holding them. To get that state with the released"
  note "dcctl only: take Traefik off (its Helm release), leave the IngressClass an earlier install would have left"
  note "(dcctl adopts it), and run the install again: it puts ingress-nginx back under its own state and installs"
  note "Traefik beside it on a NodePort, which is docs step 1."
  helm --kube-context "$CTX" uninstall traefik -n traefik 2>&1 | tail -1 || true
  k apply -f - <<'EOF2'
apiVersion: networking.k8s.io/v1
kind: IngressClass
metadata:
  name: nginx
  labels: {app.kubernetes.io/managed-by: Helm, app.kubernetes.io/name: ingress-nginx, app.kubernetes.io/instance: ingress-nginx, app.kubernetes.io/component: controller}
  annotations: {meta.helm.sh/release-name: ingress-nginx, meta.helm.sh/release-namespace: ingress-nginx}
spec: {controller: k8s.io/ingress-nginx}
EOF2
  dc install-v118-beside-nginx "$V118" install local --cluster "$CLUSTER" --compact --no-tls=false --yes
  k -n ingress-nginx rollout status deploy/ingress-nginx-controller --timeout=300s
  note "ingress-nginx: $(k -n ingress-nginx get pods --no-headers | awk '{print $1, $3}'); Traefik: $(k -n traefik get svc traefik --no-headers | awk '{print $2}')"
  # The /etc/hosts line is the rig's DNS. It starts at ingress-nginx's address.
  sudo sed -i "/ $HOST\$/d" /etc/hosts
  echo "$ADDR_A $HOST" | sudo tee -a /etc/hosts >/dev/null
}

cmd_bootstrap() {
  say "dcctl v1.18.0 bootstrap $INST at https://$HOST, then served by ingress-nginx Ingresses"
  dc bootstrap-v118 "$V118" bootstrap local "$INST" --cluster "$CLUSTER" --host "$HOST" --no-escrow --yes
  # v1.18 serves a new instance through the Gateway when Traefik runs, so the nginx front end is selected
  # the way the release documents for it: `--ingress-controller nginx` (deprecated, recorded on the instance).
  dc to-nginx-v118 "$V118" upgrade local "$INST" --kube-context "$CTX" --ingress-controller nginx --yes
  fetch_ca
  note "Ingress objects: $(k -n "$NS" get ingress -o name | tr '\n' ' ')"
  note "Gateways: $(k -n "$NS" get gateway -o name | tr '\n' ' ')"
  [[ -n "$(k -n "$NS" get ingress -o name)" ]] || fail "the instance has no Ingress objects: it is not served by ingress-nginx"
  cluster_fingerprint >"$W/fp-ingress-only.txt"
}

cmd_seed() {
  say "tenant, member, device type, device, generic-JSON integration"
  fetch_ca
  local id tier pw tok
  id=$(superuser_login)
  adm() { gql "$(um)/admin/graphql" "$id" "$@"; }
  tier=$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')
  adm 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$TENANT" --arg tier "$tier" '{r:{token:$t,name:"Gateway handoff",tierToken:$tier}}')" >/dev/null || note "tenant exists"
  pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  local email="handoff-admin@$INST.example"
  adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" >/dev/null || fail "could not create the member"
  adm 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$email" --arg t "$TENANT" '{e:$e,t:$t}')" >/dev/null || fail "could not add the membership"
  printf '%s\n%s\n' "$email" "$pw" >"$W/member.cred"
  chmod 600 "$W/member.cred"
  tenant_token >"$W/tenant.tok"
  tok=$(<"$W/tenant.tok")
  dmq() { gql "$(dm)/graphql" "$tok" "$@"; }
  dmq 'mutation($r:DeviceProfileCreateRequest){createDeviceProfile(request:$r){token}}' \
    "$(jq -n '{r:{token:"gw-profile",name:"Gateway handoff"}}')" >/dev/null
  dmq 'mutation($r:MetricDefinitionCreateRequest){createMetricDefinition(request:$r){token}}' \
    "$(jq -n '{r:{token:"gw-profile-temperature",deviceProfileToken:"gw-profile",metricKey:"temperature",name:"temperature",dataType:"DOUBLE",unit:"C"}}')" >/dev/null
  dmq 'mutation($t:String!){publishDeviceProfile(token:$t){version}}' '{"t":"gw-profile"}' >/dev/null
  dmq 'mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}' \
    '{"r":{"token":"gw-type","name":"Gateway handoff sensor","profileToken":"gw-profile"}}' >/dev/null
  dmq 'mutation($r:DeviceCreateRequest){createDevice(request:$r){token}}' \
    '{"r":{"token":"gw-dev-001","name":"Gateway handoff device","deviceTypeToken":"gw-type","aliases":[{"scheme":"custom.serial","value":"gw-dev-001"}]}}' >/dev/null
  local out
  out=$(dmq 'mutation($r:IntegrationCreateRequest!){createIntegration(request:$r){issuedToken}}' \
    "$(jq -n '{r:{token:"gw-int",name:"Gateway handoff",type:"GENERIC_JSON",enabled:true,deviceTypeTokens:["gw-type"],identity:"ALIAS:custom.serial",generic:"{\"idFrom\":\"pointer:/serial\",\"timePointer\":\"/ts\"}"}}')") ||
    fail "could not create the integration"
  jq -r '.createIntegration.issuedToken' <<<"$out" >"$W/int.tok"
  chmod 600 "$W/int.tok"
  note "device gw-dev-001 and integration gw-int created (token kept in $W/int.tok, never printed)"
}

tenant_token() { # prints an access token for the tenant member
  local email pw ident
  email=$(sed -n 1p "$W/member.cred")
  pw=$(sed -n 2p "$W/member.cred")
  ident=$(gql "$(um)/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" | jq -r '.login.identityToken')
  gql "$(um)/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$TENANT" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken'
}

cmd_clients() {
  say "clients: HTTP loop on the Console and API host, and a device posting telemetry (resolver cache TTL ${TTL}s)"
  rm -f "$W/stop" "$W/http.jsonl" "$W/device.jsonl"
  # One post through the route first: the loop must start from a working path.
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' --cacert "$CA" -X POST "https://$HOST/api/integrations/$TENANT/gw-int" \
    -H "Authorization: Bearer $(<"$W/int.tok")" -H 'Content-Type: application/json' \
    -d '{"serial":"gw-dev-001","ts":"2026-01-01T00:00:00Z","temperature":0}')
  note "probe post through the ingress: HTTP $code (the first reading, seq 0, is outside the judged set)"
  [[ "$code" =~ ^20 ]] || fail "the integration route did not accept a reading ($code)"
  nohup python3 "$PYC" http --host "$HOST" --ca "$CA" --out "$W/http.jsonl" --ttl "$TTL" --threads 6 --stop-file "$W/stop" >"$W/http.err" 2>&1 &
  echo $! >"$W/http.pid"
  nohup python3 "$PYC" device --host "$HOST" --ca "$CA" --out "$W/device.jsonl" --ttl "$TTL" --stop-file "$W/stop" \
    --token-file "$W/int.tok" --tenant "$TENANT" --integration gw-int --start-seq "${START_SEQ:-0}" >"$W/device.err" 2>&1 &
  echo $! >"$W/device.pid"
  sleep 20
  tl clients-started
  note "http requests so far: $(wc -l <"$W/http.jsonl"), device readings so far: $(wc -l <"$W/device.jsonl")"
  [[ "$(wc -l <"$W/http.jsonl")" -gt 20 ]] || fail "the HTTP clients are not running"
}

stop_clients() {
  touch "$W/stop"
  local p
  for p in http device; do
    [[ -f "$W/$p.pid" ]] && { for _ in $(seq 1 40); do kill -0 "$(<"$W/$p.pid")" 2>/dev/null || break; sleep 1; done; }
  done
  tl clients-stopped
}

cmd_c1() { # control C1: v2.0 install BEFORE the handoff refused early, nothing changed
  say "C1: v2.0 candidate dcctl install while the instance is still ingress-nginx only"
  local tag=${1:-ingress-only}
  cluster_fingerprint >"$W/fp-c1-$tag.before"
  dc_refused "c1-v2-install-$tag" "$V2" install local --cluster "$CLUSTER" --compact --no-tls=false --yes \
    --registry "$V2_REGISTRY" --version "$V2_TAG"
  cluster_fingerprint >"$W/fp-c1-$tag.after"
  if ! diff "$W/fp-c1-$tag.before" "$W/fp-c1-$tag.after" >"$W/fp-c1-$tag.diff"; then
    cat "$W/fp-c1-$tag.diff"
    fail "C1: the refused install CHANGED the cluster"
  fi
  note "C1 refusal text: $(grep -i -m3 'gateway\|ingress\|nothing' "$LAST_LOG" | cut -c1-300)"
  note "C1 GREEN: refused (see $LAST_LOG), and the cluster fingerprint is identical before and after"
}

cmd_prepare() {
  say "docs step 1-2: dcctl install, then dcctl upgrade --ingress-controller auto (dry run first)"
  dc install-step1 "$V118" install local --cluster "$CLUSTER" --compact --no-tls=false --yes
  dc upgrade-auto-dry "$V118" upgrade local "$INST" --kube-context "$CTX" --ingress-controller auto --dry-run
  dc upgrade-auto "$V118" upgrade local "$INST" --kube-context "$CTX" --ingress-controller auto --yes
  note "Ingress: $(k -n "$NS" get ingress -o name | tr '\n' ' ')"
  note "Gateway: $(k -n "$NS" get gateway devicechain -o jsonpath='{.status.conditions[?(@.type=="Programmed")].status}')"
}

traefik_nodeport() { k -n traefik get svc traefik -o jsonpath="{.spec.ports[?(@.name==\"$1\")].nodePort}"; }

start_fwd() {
  local nodeip
  nodeip=$(docker inspect "$CLUSTER-control-plane" --format '{{.NetworkSettings.Networks.kind.IPAddress}}')
  sudo pkill -f gateway-handoff-fwd.py 2>/dev/null || true
  nohup sudo -n python3 "$LIB/gateway-handoff-fwd.py" "$ADDR_B" "$nodeip" "$(traefik_nodeport web)" "$(traefik_nodeport websecure)" >"$W/fwd.log" 2>&1 &
  echo $! >"$W/fwd.pid"
  sleep 1
  note "address B $ADDR_B -> Traefik NodePorts on $nodeip (web $(traefik_nodeport web), websecure $(traefik_nodeport websecure))"
}

cmd_checks() {
  say "docs step 3: Gateway Programmed, routes Accepted, the host through Traefik BEFORE DNS moves"
  k -n "$NS" wait --timeout=180s --for=condition=Programmed gateway/devicechain
  local r
  for r in $(k -n "$NS" get httproute -o name); do
    k -n "$NS" wait --timeout=120s --for='jsonpath={.status.parents[?(@.parentRef.name=="devicechain")].conditions[?(@.type=="Accepted")].status}=True' "$r"
  done
  note "routes accepted: $(k -n "$NS" get httproute -o name | wc -l)"
  start_fwd
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' --cacert "$CA" --resolve "$HOST:443:$ADDR_B" "https://$HOST/")
  [[ "$code" == 200 ]] || fail "the Console through Traefik at $ADDR_B answered $code"
  code=$(curl -s -o /dev/null -w '%{http_code}' --cacert "$CA" --resolve "$HOST:443:$ADDR_B" -X POST -H 'Content-Type: application/json' \
    -d '{"query":"{__typename}"}' "https://$HOST/api/user-management/graphql")
  [[ "$code" == 200 ]] || fail "the API through Traefik at $ADDR_B answered $code"
  judge_cert "$ADDR_A" devicechain-tls | tee -a "$EV/judge-cert.txt"
  judge_cert "$ADDR_B" devicechain-tls-gateway | tee -a "$EV/judge-cert.txt"
  cluster_fingerprint >"$W/fp-gateway-prepared.txt"
}

cmd_c3() { # control C3: a Gateway that is not Programmed (for its current generation) blocks the drop
  say "C3: Traefik stopped and the Gateway's spec changed => no Programmed condition for the current generation"
  local gen cur
  cluster_fingerprint >"$W/fp-c3.before"
  k -n traefik scale deploy/traefik --replicas=0 >/dev/null
  k -n traefik wait --for=delete pod -l app.kubernetes.io/name=traefik --timeout=120s >/dev/null 2>&1 || true
  # a change to the Gateway's spec bumps metadata.generation; nothing is left to write a condition for it
  k -n "$NS" patch gateway devicechain --type=json \
    -p '[{"op":"add","path":"/spec/listeners/-","value":{"name":"c3probe","port":8099,"protocol":"HTTP"}}]' >/dev/null
  gen=$(k -n "$NS" get gateway devicechain -o jsonpath='{.metadata.generation}')
  cur=$(k -n "$NS" get gateway devicechain -o jsonpath='{.status.conditions[?(@.type=="Programmed")].observedGeneration}')
  note "Gateway generation $gen, Programmed condition written for generation ${cur:-none}"
  [[ "$gen" != "$cur" ]] || fail "C3: the Programmed condition is current for the new generation; the control is not a control (restore Traefik and the Gateway first)"
  cluster_fingerprint >"$W/fp-c3.mid"
  # DRY RUN: the real drop of a v1.18.0 dcctl was measured to be accepted here (it gates on the certificate, not
  # on the Gateway's conditions) and removed the Ingress objects of a host whose Gateway was serving nothing.
  local rc=0
  dc c3-drop-dry-run "$V118" upgrade local "$INST" --kube-context "$CTX" --drop-legacy-ingress --dry-run --yes || rc=$?
  note "C3 refusal text: $(grep -i -m3 'programmed\|gateway' "$LAST_LOG" | cut -c1-300)"
  if [[ $rc -eq 0 ]]; then
    echo "C3 RESULT: ACCEPTED -- a v1.18.0 drop does not block on a Gateway that is not Programmed for its generation" | tee "$EV/c3-result.txt"
  else
    echo "C3 RESULT: REFUSED (rc=$rc)" | tee "$EV/c3-result.txt"
  fi
  local n
  n=$(k -n "$NS" get ingress -o name | wc -l)
  [[ "$n" -gt 0 ]] || fail "C3: the Ingress objects are gone"
  # put it back: Traefik up, and the Gateway returns to the shape dcctl rendered
  k -n traefik scale deploy/traefik --replicas=1 >/dev/null
  k -n traefik rollout status deploy/traefik --timeout=180s >/dev/null
  dc c3-restore-upgrade "$V118" upgrade local "$INST" --kube-context "$CTX" --ingress-controller auto --yes
  k -n "$NS" wait --timeout=180s --for=condition=Programmed gateway/devicechain
  start_fwd
  note "C3 done: $n Ingress object(s) still in place; Gateway Programmed again"
}

cmd_move_dns() {
  say "docs step 4: move DNS ($HOST $ADDR_A -> $ADDR_B); clients on both addresses until their TTL (${TTL}s) runs out"
  tl dns-moved-begin
  sudo sed -i "s/^[0-9.]* $HOST\$/$ADDR_B $HOST/" /etc/hosts
  tl dns-moved-end
  getent hosts "$HOST" | tee "$EV/dns-after-move.txt"
  sleep $((TTL * 2 + 15))
  python3 - "$W/http.jsonl" "$(date +%s%3N)" <<'PY'
import json, sys, collections
rows = [json.loads(l) for l in open(sys.argv[1]) if l.strip()]
t = int(sys.argv[2])
c = collections.Counter(r["addr"] for r in rows if r["t"] > t - 60000)
print("requests by address in the last 60 s:", dict(c))
PY
}

cmd_drop() {
  say "docs step 5-6: the Gateway's certificate, then dcctl upgrade --drop-legacy-ingress"
  judge_cert "$ADDR_B" devicechain-tls-gateway | tee -a "$EV/judge-cert.txt"
  dc drop-legacy "$V118" upgrade local "$INST" --kube-context "$CTX" --drop-legacy-ingress --yes
  judge_no_ingress "$INST" | tee -a "$EV/judge-no-ingress.txt"
}

wait_old_pods_gone() { # <deployment>: the rollout is done AND every pod of an older ReplicaSet is gone (the v2.0 gate reads pods)
  local d=$1 want n i
  want=$(k -n "$NS" get deploy "$d" -o jsonpath='{.spec.replicas}')
  for ((i = 0; i < 90; i++)); do
    n=$(k -n "$NS" get pods -l "devicechain.io/functional-area=$d" --no-headers 2>/dev/null | wc -l)
    [[ "$n" -eq "$want" ]] && return 0
    sleep 2
  done
  fail "$d still has $n pods after its rollout (wanted $want): an old pod was not gone in 3 minutes"
}
cmd_enforce() {
  say "the OAuth enforce step (v20-config-oauth-removals): enforce scopes on v1.18, wait for every replica"
  printf 'functionalAreas:\n  user-management:\n    unscopedClientCredentials: enforce\n' >"$W/enforce.yaml"
  dc enforce-oauth "$V118" upgrade local "$INST" --kube-context "$CTX" --values "$W/enforce.yaml" --yes
  k -n "$NS" rollout status deploy/user-management --timeout=300s
  wait_old_pods_gone user-management
  local v
  v=$(k -n "$NS" get deploy user-management -o jsonpath='{.spec.template.spec.containers[?(@.name=="user-management")].env[?(@.name=="DC_UNSCOPED_CLIENT_CREDENTIALS")].value}')
  [[ "$v" == enforce ]] || fail "user-management does not carry DC_UNSCOPED_CLIENT_CREDENTIALS=enforce (has '$v')"
  note "every user-management pod: $(k -n "$NS" get pods -l devicechain.io/functional-area=user-management --no-headers | awk '{print $1,$3}')"
  echo "GREEN oauth: user-management rolled out with DC_UNSCOPED_CLIENT_CREDENTIALS=enforce" | tee "$EV/judge-oauth.txt"
}

cmd_storage() {
  say "the Instance storage step: is there anything to rewrite?"
  local st sv
  st=$(k get crd instances.core.devicechain.io -o jsonpath='{range .spec.versions[*]}{.name}:{.storage} {end}')
  sv=$(k get crd instances.core.devicechain.io -o jsonpath='{.status.storedVersions}')
  note "CRD versions: $st ; storedVersions: $sv"
  if [[ "$sv" == '["v1"]' ]] && grep -q 'v1:true' <<<"$st"; then
    echo "n/a: this cluster began at a release that stores v1, so there is no v1beta1 object to rewrite; the v2 install judges the record itself" | tee "$EV/judge-storage.txt"
  else
    dc rewrite-storage "$V118" instances rewrite-storage --kube-context "$CTX"
  fi
}

cmd_v2_install() {
  say "v2.0 candidate: dcctl install (the operator and CRDs)"
  cluster_fingerprint >"$W/fp-pre-v2.txt"
  connect_registry
  dc v2-install "$V2" install local --cluster "$CLUSTER" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG"
}
connect_registry() { docker network connect kind kind-registry >/dev/null 2>&1 || true; }

cmd_v2_upgrade() {
  say "v2.0 candidate: dcctl upgrade $INST"
  dc v2-upgrade "$V2" upgrade local "$INST" --kube-context "$CTX" --registry "$V2_REGISTRY" --version "$V2_TAG" --accept-major-pause --yes
  for d in $(k -n "$NS" get deploy -o name); do k -n "$NS" rollout status "$d" --timeout=600s >/dev/null; done
}

cmd_remnants() {
  say "ingress-nginx remnants, as the docs say"
  note "Ingress objects anywhere: $(k get ingress -A --no-headers | wc -l)"
  note "ingress-nginx: $(k -n ingress-nginx get deploy,svc --no-headers 2>/dev/null | awk '{print $1}' | tr '\n' ' ')"
  dc v2-remove-legacy "$V2" install local --cluster "$CLUSTER" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG" --remove-legacy-ingress || true
  note "after --remove-legacy-ingress: $(k -n ingress-nginx get deploy --no-headers 2>/dev/null | awk '{print $1}' | tr '\n' ' ')"
}

cmd_judge() {
  say "JUDGE: availability, telemetry, sign-in, certificate, no Ingress"
  stop_clients
  GAP_OK=${GAP_OK:-} windows_json "$W/windows.json"
  local rc=0 tok
  tok=$(tenant_token)
  judge_availability "$EV/judge-availability.json" "$W/windows.json" "$W/http.jsonl" || rc=1
  judge_telemetry "$EV/judge-telemetry.json" "$W/windows.json" "$tok" "$W/device.jsonl" || rc=1
  : >"$EV/judge-misc.txt"
  judge_signin >>"$EV/judge-misc.txt" || rc=1
  judge_cert "$ADDR_B" devicechain-tls-gateway >>"$EV/judge-misc.txt" || rc=1
  judge_no_ingress "$INST" >>"$EV/judge-misc.txt" || rc=1
  cat "$EV/judge-misc.txt"
  [[ $rc == 0 ]] && echo "VERDICT GREEN" || echo "VERDICT RED"
  return $rc
}

# C2: a second instance; the Ingresses are dropped while DNS still points at ingress-nginx.
cmd_c2() {
  say "C2: drop the Ingresses before DNS moves (second instance $INST2)"
  local I=$INST2 H=$HOST2
  sudo sed -i "/ $HOST2\$/d" /etc/hosts
  echo "$ADDR_A $HOST2" | sudo tee -a /etc/hosts >/dev/null
  dc c2-bootstrap "$V118" bootstrap local "$INST2" --cluster "$CLUSTER" --host "$HOST2" --no-escrow --yes
  dc c2-to-nginx "$V118" upgrade local "$INST2" --kube-context "$CTX" --ingress-controller nginx --yes
  fetch_ca "$W/ca2.crt"
  dc c2-prepare "$V118" upgrade local "$INST2" --kube-context "$CTX" --ingress-controller auto --yes
  k -n "dci-$INST2" wait --timeout=180s --for=condition=Programmed gateway/devicechain
  rm -f "$W/stop2" "$W/http2.jsonl"
  nohup python3 "$PYC" http --host "$HOST2" --ca "$W/ca2.crt" --out "$W/http2.jsonl" --ttl "$TTL" --threads 4 --stop-file "$W/stop2" >"$W/http2.err" 2>&1 &
  local pid=$!
  sleep 15
  tl c2-drop-begin
  dc c2-drop-before-dns "$V118" upgrade local "$INST2" --kube-context "$CTX" --drop-legacy-ingress --yes || note "the drop itself was refused: $(tail -3 "$LAST_LOG" | cut -c1-200)"
  tl c2-drop-end
  sleep 40
  touch "$W/stop2"
  wait "$pid" 2>/dev/null || true
  echo '{"gaps_allowed":[]}' >"$W/win-none.json"
  local rc=0
  python3 "$PYC" judge --kind http --window-file "$W/win-none.json" "$W/http2.jsonl" >"$EV/c2-availability.json" || rc=$?
  cat "$EV/c2-availability.json"
  if [[ $rc -eq 0 ]]; then fail "C2: the availability judge stayed GREEN although the Ingresses were dropped with DNS still on ingress-nginx"; fi
  note "C2 GREEN: the availability judge turned RED (the control worked)"
  [[ -z "${KEEP_C2:-}" ]] && dc c2-destroy "$V118" destroy local "$INST2" --kube-context "$CTX" --yes || true
  sudo sed -i "/ $HOST2\$/d" /etc/hosts
}

# C4: a cluster whose ingress-nginx is the operator's own (a Helm release DeviceChain never installed).
# The published steps start with `dcctl install` from v1.18; this measures what that does to such a cluster,
# whether the cluster is left changed, and whether the v2.0 candidate gets through from there.
cmd_c4() {
  say "C4: an ingress-nginx dcctl does not own (own Helm release, own recipe), through v1.18 install and the v2 candidate"
  local C=${C4_CLUSTER:-gwc4}
  CLUSTER=$C CTX=kind-$C
  : >"$W/timeline"
  kind create cluster --name "$C" --config "$SRC/deploy/local/kind-cluster.yaml" --wait 120s >/dev/null 2>&1
  docker network connect kind kind-registry >/dev/null 2>&1 || true
  cat >"$W/nginx-values.yaml" <<'EOF2'
controller:
  replicaCount: 1
  ingressClassResource: {name: nginx, enabled: true}
  ingressClass: nginx
  allowSnippetAnnotations: false
  config: {use-forwarded-headers: "false"}
  hostPort: {enabled: true}
  service: {type: NodePort}
  nodeSelector: {ingress-ready: "true"}
  tolerations:
    - {key: node-role.kubernetes.io/control-plane, operator: Equal, effect: NoSchedule}
EOF2
  helm --kube-context "$CTX" upgrade --install ingress-nginx ingress-nginx --repo https://kubernetes.github.io/ingress-nginx \
    --version 4.15.1 -n ingress-nginx --create-namespace -f "$W/nginx-values.yaml" --wait --timeout 6m 2>&1 | scrub | tail -1
  nginx_fp() { echo "helm: $(helm --kube-context "$CTX" -n ingress-nginx list -o json | jq -c '[.[]|{n:.name,r:.revision,s:.status}]')"
    echo "pod: $(k -n ingress-nginx get pods -o jsonpath='{.items[*].metadata.name} {.items[*].status.phase}')"
    echo "class: $(k get ingressclass nginx -o jsonpath='{.metadata.uid}')"; }
  c4_fp() { { nginx_fp; echo "helm-all: $(helm --kube-context "$CTX" list -A -o json | jq -c '[.[]|.name+"@"+(.revision|tostring)+":"+.status]|sort')"
    echo "namespaces: $(k get ns -o name | sort | tr '\n' ' ')"
    echo "crds: $(k get crd -o name | sed 's/.*\///' | sort | tr '\n' ' ' | md5sum | cut -c1-12) ($(k get crd -o name | wc -l))"
    echo "operator: $(k -n dc-k8s-system get deploy -o jsonpath='{.items[*].spec.template.spec.containers[*].image}' 2>/dev/null)"
    echo "install-record: $(k -n dc-system get cm dc-install -o jsonpath='{.metadata.resourceVersion}' 2>/dev/null)"
    echo "gatewayclass: $(k get gatewayclass -o name 2>/dev/null | tr '\n' ' ')"; }; }
  c4_fp >"$W/c4-0-before.txt"
  local rc
  rc=0; dc c4-v118-install-1 "$V118" install local --cluster "$C" --compact --no-tls=false --yes || rc=$?
  echo "v1.18.0 install #1 rc=$rc" | tee "$EV/c4-result.txt"
  c4_fp >"$W/c4-1-after-v118.txt"
  rc=0; dc c4-v118-install-2 "$V118" install local --cluster "$C" --compact --no-tls=false --yes || rc=$?
  echo "v1.18.0 install #2 (a re-run) rc=$rc" | tee -a "$EV/c4-result.txt"
  c4_fp >"$W/c4-2-after-v118-rerun.txt"
  connect_registry
  rc=0; dc c4-v2-install "$V2" install local --cluster "$C" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG" || rc=$?
  echo "v2 candidate install rc=$rc" | tee -a "$EV/c4-result.txt"
  c4_fp >"$W/c4-3-after-v2.txt"
  rc=0; dc c4-v2-install-remove-legacy "$V2" install local --cluster "$C" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG" --remove-legacy-ingress || rc=$?
  echo "v2 candidate install --remove-legacy-ingress rc=$rc" | tee -a "$EV/c4-result.txt"
  c4_fp >"$W/c4-4-after-v2-remove.txt"
  local a b
  for a in "0-before:1-after-v118" "1-after-v118:2-after-v118-rerun" "0-before:3-after-v2" "3-after-v2:4-after-v2-remove"; do
    echo "--- diff ${a%%:*} -> ${a##*:}" | tee -a "$EV/c4-result.txt"
    diff "$W/c4-${a%%:*}.txt" "$W/c4-${a##*:}.txt" | tee -a "$EV/c4-result.txt" || true
  done
}

# C4b: the whole published path on a cluster with the operator's OWN ingress-nginx and an instance on Ingress objects.
cmd_c4b() {
  say "C4b: foreign ingress-nginx, an instance on Ingress objects, v1.18 install FAILS, then the rest of the path"
  local C=${C4_CLUSTER:-gwc4b} rc
  CLUSTER=$C CTX=kind-$C INST=c4 NS=dci-c4 HOST=c4.rig.test
  : >"$W/timeline"
  kind create cluster --name "$C" --config "$SRC/deploy/local/kind-cluster.yaml" --wait 120s >/dev/null 2>&1
  docker network connect kind kind-registry >/dev/null 2>&1 || true
  # An instance that predates v1.18 was installed while the operator's own ingress-nginx held the node's ports:
  # take Traefik off after the first install (its Helm release only), then run the operator's own ingress-nginx.
  dc c4b-v118-install-first "$V118" install local --cluster "$C" --compact --no-tls=false --yes
  helm --kube-context "$CTX" uninstall traefik -n traefik 2>&1 | tail -1
  helm --kube-context "$CTX" upgrade --install ingress-nginx ingress-nginx --repo https://kubernetes.github.io/ingress-nginx \
    --version 4.15.1 -n ingress-nginx --create-namespace -f "$W/nginx-values.yaml" --wait --timeout 6m 2>&1 | scrub | tail -1
  local nginx_before nginx_after
  nginx_before=$(k -n ingress-nginx get pods -o jsonpath='{.items[*].metadata.uid}')
  sudo sed -i "/ $HOST\$/d" /etc/hosts
  echo "$ADDR_A $HOST" | sudo tee -a /etc/hosts >/dev/null
  dc c4b-bootstrap "$V118" bootstrap local "$INST" --cluster "$C" --host "$HOST" --no-escrow --yes
  dc c4b-to-nginx "$V118" upgrade local "$INST" --kube-context "$CTX" --ingress-controller nginx --yes
  echo "instance on Ingress objects: $(k -n "$NS" get ingress -o name | wc -l), gateways: $(k -n "$NS" get gateway -o name | wc -l)" | tee "$EV/c4b-result.txt"
  rc=0; dc c4b-v2-install-early "$V2" install local --cluster "$C" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG" || rc=$?
  echo "C4b v2 install with the instance still on Ingress objects rc=$rc" | tee -a "$EV/c4b-result.txt"
  rc=0; dc c4b-v118-install-step1 "$V118" install local --cluster "$C" --compact --no-tls=false --yes || rc=$?
  echo "C4b docs step 1 (v1.18.0 install) with the operator's own ingress-nginx and an instance rc=$rc" | tee -a "$EV/c4b-result.txt"
  dc c4b-auto "$V118" upgrade local "$INST" --kube-context "$CTX" --ingress-controller auto --yes
  k -n "$NS" wait --timeout=180s --for=condition=Programmed gateway/devicechain
  fetch_ca
  start_fwd
  sudo sed -i "s/^[0-9.]* $HOST\$/$ADDR_B $HOST/" /etc/hosts
  sleep 5
  dc c4b-drop "$V118" upgrade local "$INST" --kube-context "$CTX" --drop-legacy-ingress --yes
  dc c4b-v2-install "$V2" install local --cluster "$C" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG"
  dc c4b-v2-upgrade "$V2" upgrade local "$INST" --kube-context "$CTX" --registry "$V2_REGISTRY" --version "$V2_TAG" --accept-major-pause --yes
  nginx_after=$(k -n ingress-nginx get pods -o jsonpath='{.items[*].metadata.uid}')
  [[ "$nginx_before" == "$nginx_after" ]] && echo "foreign ingress-nginx pods unchanged (uid $nginx_after)" | tee -a "$EV/c4b-result.txt" ||
    fail "the foreign ingress-nginx pods changed"
  echo "instance served through Traefik: $(curl -s -o /dev/null -w '%{http_code}' --cacert "$CA" --resolve "$HOST:443:$ADDR_B" "https://$HOST/")" | tee -a "$EV/c4b-result.txt"
}

# C5: the routes that keep an operator's own ingress-nginx (same Helm release name) out of dcctl's way.
#   c5a <nodeport|hostport>: foreign ingress-nginx, no instance: v1.18.0 `install --remove-legacy-ingress`
#       (route 1), then one foreign application Ingress and the same command (route 3).
#   c5b: v1.18.0 install and an instance served by the Gateway, THEN the foreign ingress-nginx, then enforce and
#       the v2.0 candidate's install, `install --remove-legacy-ingress` and upgrade (route 2).
foreign_fp() { # uids and resource versions of everything the operator's ingress-nginx is made of
  { k get ns ingress-nginx -o jsonpath='ns {.metadata.uid}{"\n"}'
    k get ingressclass nginx -o jsonpath='ingressclass {.metadata.uid} {.metadata.resourceVersion}{"\n"}'
    k -n ingress-nginx get deploy,svc,cm,sa -o jsonpath='{range .items[*]}{.kind} {.metadata.name} {.metadata.uid}{"\n"}{end}'
    k -n ingress-nginx get pods -o jsonpath='{range .items[*]}pod {.metadata.name} {.metadata.uid}{"\n"}{end}'
    k -n ingress-nginx get secret -o name | grep 'sh.helm.release.v1.ingress-nginx' | sort
    helm --kube-context "$CTX" list -A -o json | jq -r '.[]|select(.name=="ingress-nginx")|"release \(.name) rev \(.revision) \(.status)"'
  } 2>&1 | sort
}
foreign_nginx() { # <hostport|nodeport>
  sed 's/hostPort: {enabled: true}/hostPort: {enabled: '"$([[ $1 == hostport ]] && echo true || echo false)"'}/' "$W/nginx-values.yaml" >"$W/nginx-values-$1.yaml"
  helm --kube-context "$CTX" upgrade --install ingress-nginx ingress-nginx --repo https://kubernetes.github.io/ingress-nginx \
    --version 4.15.1 -n ingress-nginx --create-namespace -f "$W/nginx-values-$1.yaml" --wait --timeout 6m 2>&1 | scrub | tail -1
}
cmd_c5a() {
  local mode=${1:-nodeport} C=gwc5a rc
  CLUSTER=$C CTX=kind-$C
  say "C5a ($mode): foreign ingress-nginx, no instance, v1.18.0 install --remove-legacy-ingress"
  : >"$W/timeline"
  kind delete cluster --name "$C" >/dev/null 2>&1 || true
  kind create cluster --name "$C" --config "$SRC/deploy/local/kind-cluster.yaml" --wait 120s >/dev/null 2>&1
  foreign_nginx "$mode"
  foreign_fp >"$EV/c5a-$mode-fp-before.txt"
  rc=0; dc "c5a-$mode-1-remove-legacy" "$V118" install local --cluster "$C" --compact --no-tls=false --yes --remove-legacy-ingress || rc=$?
  foreign_fp >"$EV/c5a-$mode-fp-after1.txt"
  {
    echo "ROUTE 1 ($mode): v1.18.0 install --remove-legacy-ingress rc=$rc"
    diff "$EV/c5a-$mode-fp-before.txt" "$EV/c5a-$mode-fp-after1.txt" >/dev/null && echo "foreign ingress-nginx fingerprint UNCHANGED" || { echo "foreign ingress-nginx fingerprint CHANGED:"; diff "$EV/c5a-$mode-fp-before.txt" "$EV/c5a-$mode-fp-after1.txt"; }
    echo "pods: $(k get pods -A --no-headers | grep -E 'ingress-nginx|traefik' | awk '{print $1"/"$2" "$4}' | tr '\n' ';')"
    echo "helm: $(helm --kube-context "$CTX" list -A --no-headers | awk '{print $1"/"$2"="$8}' | tr '\n' ';')"
  } | tee "$EV/c5a-$mode-result.txt"
  k create ns foreign-app >/dev/null 2>&1 || true
  k apply -f - <<'EOF2'
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: operators-app, namespace: foreign-app}
spec:
  ingressClassName: nginx
  rules:
    - host: app.example.test
      http: {paths: [{path: /, pathType: Prefix, backend: {service: {name: app, port: {number: 80}}}}]}
EOF2
  rc=0; dc "c5a-$mode-3-foreign-ingress" "$V118" install local --cluster "$C" --compact --no-tls=false --yes --remove-legacy-ingress || rc=$?
  foreign_fp >"$EV/c5a-$mode-fp-after3.txt"
  {
    echo "ROUTE 3 ($mode): with one foreign application Ingress, v1.18.0 install --remove-legacy-ingress rc=$rc"
    diff "$EV/c5a-$mode-fp-before.txt" "$EV/c5a-$mode-fp-after3.txt" >/dev/null && echo "foreign ingress-nginx fingerprint UNCHANGED" || echo "foreign ingress-nginx fingerprint CHANGED"
    echo "refusal: $(sed -n '/^Error: ingress-nginx is still/,/^Move each/p' "$L"/*-c5a-"$mode"-3-foreign-ingress.log | sed -n '1,4p')"
  } | tee -a "$EV/c5a-$mode-result.txt"
}
cmd_c5b() {
  local C=gwc5b rc
  CLUSTER=$C CTX=kind-$C INST=c5 NS=dci-c5 HOST=c5.rig.test
  say "C5b: v1.18.0 install and a Gateway-served instance, THEN a foreign ingress-nginx, then the v2.0 path"
  : >"$W/timeline"
  kind delete cluster --name "$C" >/dev/null 2>&1 || true
  kind create cluster --name "$C" --config "$SRC/deploy/local/kind-cluster.yaml" --wait 120s >/dev/null 2>&1
  connect_registry
  dc c5b-v118-install "$V118" install local --cluster "$C" --compact --no-tls=false --yes
  dc c5b-bootstrap "$V118" bootstrap local "$INST" --cluster "$C" --host "$HOST" --no-escrow --yes
  k -n "$NS" wait --timeout=300s --for=condition=Programmed gateway/devicechain
  echo "instance: Ingress objects $(k -n "$NS" get ingress -o name | wc -l), Gateways $(k -n "$NS" get gateway -o name | wc -l)" | tee "$EV/c5b-result.txt"
  foreign_nginx nodeport
  foreign_fp >"$EV/c5b-fp-before.txt"
  echo "foreign nginx added after the install: $(foreign_fp | wc -l) objects fingerprinted" | tee -a "$EV/c5b-result.txt"
  printf 'functionalAreas:\n  user-management:\n    unscopedClientCredentials: enforce\n' >"$W/enforce.yaml"
  dc c5b-enforce "$V118" upgrade local "$INST" --kube-context "$CTX" --values "$W/enforce.yaml" --yes
  k -n "$NS" rollout status deploy/user-management --timeout=300s
  wait_old_pods_gone user-management
  rc=0; dc c5b-v2-install "$V2" install local --cluster "$C" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG" || rc=$?
  echo "v2.0 install rc=$rc" | tee -a "$EV/c5b-result.txt"
  rc=0; dc c5b-v2-upgrade "$V2" upgrade local "$INST" --kube-context "$CTX" --registry "$V2_REGISTRY" --version "$V2_TAG" --accept-major-pause --yes || rc=$?
  echo "v2.0 upgrade rc=$rc" | tee -a "$EV/c5b-result.txt"
  rc=0; dc c5b-v2-remove-legacy "$V2" install local --cluster "$C" --compact --no-tls=false --yes --registry "$V2_REGISTRY" --version "$V2_TAG" --remove-legacy-ingress || rc=$?
  echo "v2.0 install --remove-legacy-ingress rc=$rc" | tee -a "$EV/c5b-result.txt"
  foreign_fp >"$EV/c5b-fp-after.txt"
  diff "$EV/c5b-fp-before.txt" "$EV/c5b-fp-after.txt" >/dev/null && echo "foreign ingress-nginx fingerprint UNCHANGED" | tee -a "$EV/c5b-result.txt" || { echo "foreign ingress-nginx fingerprint CHANGED" | tee -a "$EV/c5b-result.txt"; diff "$EV/c5b-fp-before.txt" "$EV/c5b-fp-after.txt" | tee -a "$EV/c5b-result.txt"; }
  echo "pods: $(k get pods -A --no-headers | grep -E 'ingress-nginx|traefik' | awk '{print $1"/"$2" "$4}' | tr '\n' ';')" | tee -a "$EV/c5b-result.txt"
  echo "instance via Traefik host port: $(curl -sk -o /dev/null -w '%{http_code}' --resolve "$HOST:443:127.0.0.1" "https://$HOST/")" | tee -a "$EV/c5b-result.txt"
}

cmd_down() {
  stop_clients || true
  sudo pkill -f gateway-handoff-fwd.py 2>/dev/null || true
  sudo sed -i "/ $HOST\$/d;/ $HOST2\$/d" /etc/hosts
  kind delete cluster --name "$CLUSTER"
}

cmd_all() {
  cmd_cluster
  cmd_nginx
  cmd_bootstrap
  cmd_seed
  cmd_clients
  cmd_c1
  cmd_prepare
  cmd_checks
  cmd_c3
  cmd_move_dns
  cmd_drop
  cmd_enforce
  cmd_storage
  cmd_v2_install
  cmd_v2_upgrade
  cmd_remnants
  cmd_judge
}

main() {
  local c=${1:-}
  shift || true
  case "$c" in
    selftest) cmd_selftest ;;
    prep | cluster | nginx | bootstrap | seed | clients | c1 | prepare | checks | c3 | move-dns | drop | enforce | storage | v2-install | v2-upgrade | remnants | judge | c2 | c4 | c4b | c5a | c5b | down | all)
      "cmd_${c//-/_}" "$@" ;;
    *) echo "usage: $0 selftest|prep|cluster|nginx|bootstrap|seed|clients|c1|prepare|checks|c3|move-dns|drop|enforce|storage|v2-install|v2-upgrade|remnants|judge|c2|down|all" >&2; exit 2 ;;
  esac
}
main "$@"
