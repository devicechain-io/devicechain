#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Service-token ceiling validation on a throwaway kind cluster. The live
# controls are mandatory for run and all. Evidence stays in .run/tokceil-rig.
# S4 samples the fresh leg. S5/S6 supply the fixtures and drivers for fresh
# and refresh. S7/S8 supply the enforce and skew legs.
set -euo pipefail
shopt -s inherit_errexit
umask 077

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
support="$root/hack/tokceil"
exempt="$support/exempt.json"
legacy_grant_images='{}'
legacy_mode_image=''

say() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
stage_begin() { say "STAGE $*"; }
green() { printf '    PASS %s\n' "$*"; }
need() { command -v "$1" >/dev/null || fail "$1 is required"; }
# jq for Windows ends every output line with CRLF unless told otherwise, and a CR in a pod
# name, a replica count or a key breaks whatever reads it.
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) jq() { command jq -b "$@"; } ;; esac
winpath() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
pod_list() { jq -L "$(winpath "$support")" -c 'include "metrics"; pods' "$1"; }

# Offline interface. Each batch holds the pod inventory, capture time, and
# one Prometheus response per running workload container. Keep the raw
# scrapes alongside the judge input so a missing pod can be investigated.
write_record() {
  local out="$1" leg="$2" start="$3" dir pods pod name at end inventory
  local -a times=()
  shift 3
  (( $# > 0 )) || fail 'record needs at least one scrape batch'
  inventory="$(dirname "$1")/pod-inventory.json"
  for dir in "$@"; do times+=("$dir/at"); done
  end="$(jq -s 'max' "${times[@]}")" || return
  {
    for dir in "$@"; do
      at="$(cat "$dir/at")" || return
      pods="$(pod_list "$dir/pods.json")" || return
      while IFS= read -r pod; do
        [[ -n "$pod" ]] || continue
        name="$(jq -er '.pod' <<<"$pod")" || return
        [[ -s "$dir/$name.prom" ]] || continue
        jq -L "$(winpath "$support")" -c --argjson at "$at" --rawfile metrics "$(winpath "$dir/$name.prom")" \
          --argjson legacy "$legacy_grant_images" --arg legacy_um "$legacy_mode_image" '
            include "metrics";
            . + {at: $at} | sample($metrics;
              .image == $legacy[.area]; .area == "user-management" and .image == $legacy_um)
          ' <<<"$pod" || return
      done <<<"$pods"
    done
  } >"$out.samples"
  jq -s --arg name "$leg" --argjson start "$start" --argjson end "$end" \
    --argjson inventory "$(if [[ -s "$inventory" ]]; then cat "$inventory"; else echo '{}'; fi)" '
    {required_legs: [$name], legs: [{name: $name, start: $start, mode: "observe", workflows: {}, samples: .,
      pod_inventory: ($inventory | .pods = [(.pods // [])[] | .at = $end])}]}
  ' "$out.samples" >"$out"
}

judge_json() {
  python3 -I "$(winpath "$support/judge.py")" "$@"
}

show_judgement() {
  local report rc=0
  report="$(judge_json "$@")" || rc=$?
  printf '%s\n' "$report"
  case "$rc:$(jq -r '.verdict' <<<"$report")" in
    0:PASS) echo 'TOKCEIL RIG PASS' ;;
    1:FAIL) echo 'TOKCEIL RIG FAIL' ;;
    2:GAP)  echo 'TOKCEIL RIG GAP' ;;
    *) fail 'judge returned an invalid verdict or exit status' ;;
  esac
  return "$rc"
}

judge_run() {
  local fresh="$1" record="$2"
  shift 2
  jq '.required_legs = ["fresh", "refresh"]' "$fresh" >"$record" || fail 'cannot write final judge input'
  show_judgement "$record" "$@"
}

usage() {
  cat <<EOF
Usage: $0 up | run | controls [--offline] | enforce | skew | down | all
       $0 drive   (seed, then one unjudged driver pass: for debugging a driver)
       $0 record OUT LEG START BATCH_DIR...
       $0 judge RECORD MINT_SITES [EXEMPTIONS]
       $0 judge --run FRESH_RECORD OUT MINT_SITES [EXEMPTIONS]
Live state uses DC_TOKCEIL_RIG_STATE, DC_TOKCEIL_RIG_CLUSTER and
DC_TOKCEIL_RIG_INSTANCE. The interval defaults to 10 s (DC_TOKCEIL_RIG_INTERVAL).
skew starts with a fresh rig instance and uses DC_BASELINE_TAG (latest stable tag
by default). It reuses the baseline installer from upgrade-rig and builds HEAD.
EOF
}

case "${1:-}" in
  record) (( $# >= 5 )) || { usage >&2; exit 2; }; shift; write_record "$@"; exit ;;
  judge)
    shift
    if [[ "${1:-}" == --run ]]; then shift; judge_run "$@"; else show_judgement "$@"; fi
    exit ;;
  controls)
    if [[ "${2:-}" == --offline && $# == 2 ]]; then
      bash "$support/test-rig.sh"
      python3 -I "$(winpath "$support/test_judge.py")"
      exit
    fi ;;
  up|run|down|all|drive|enforce|skew) ;;
  -h|--help) usage; exit ;;
  *) usage >&2; exit 2 ;;
esac
[[ $# == 1 ]] || { usage >&2; exit 2; }
cd "$root"

cluster="${DC_TOKCEIL_RIG_CLUSTER:-dc-tokceil}"
instance="${DC_TOKCEIL_RIG_INSTANCE:-tokceil}"
[[ "$cluster" =~ ^dc-tokceil(-[a-z0-9]+)*$ ]] || fail 'use dc-tokceil or a dc-tokceil-* cluster name'
[[ "$instance" =~ ^[a-z0-9]+(-[a-z0-9]+)*$ ]] || fail 'instance must be a DNS label'
namespace="dci-$instance"
context="kind-$cluster"
https_port="${DC_TOKCEIL_RIG_HTTPS_PORT:-19643}"
interval="${DC_TOKCEIL_RIG_INTERVAL:-10}"
[[ "$interval" =~ ^[1-9][0-9]*$ ]] || fail 'sampling interval must be a positive number of seconds'
[[ "$https_port" =~ ^[0-9]{1,5}$ ]] || fail 'invalid HTTPS port'
state="$root/.run/tokceil-rig"
[[ "$cluster" == dc-tokceil ]] || state+="-$cluster"
state="${DC_TOKCEIL_RIG_STATE:-$state}"
mkdir -p "$state"
state="$(cd "$state" && pwd)"
kubeconfig="$(winpath "$state/kubeconfig")"
export KUBECONFIG="$kubeconfig"
exe=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) exe=.exe ;; esac
dcctl="${DC_RIG_STAMPED_CLI:-$root/backend/cli/build/dcctl$exe}"
rec="${HOME:?}/.devicechain/instances/$instance/instance.json"
python_image="python:3.12-slim@sha256:aa943ce411423c7582288f18707ff66eddcbaeb510502d747a72aeb34f30d159"
mosquitto_image="eclipse-mosquitto:2@sha256:860aeb5d63ce509508f6dcfb2bc8a1c1dd2bc60555b562b45ce90e52d8dabb0f"

# Reuse the existing curl pin and output scrubbing conventions.
# shellcheck source=lib/area-rig.sh
source "$root/hack/lib/area-rig.sh"
# shellcheck source=lib/rig-registry.sh
source "$root/hack/lib/rig-registry.sh"
# shellcheck source=lib/instance-storage-receipt.sh
source "$root/hack/lib/instance-storage-receipt.sh"
k() { MSYS_NO_PATHCONV=1 kubectl --kubeconfig "$kubeconfig" --context "$context" "$@"; }
ns() { k -n "$namespace" "$@"; }
cluster_uid() { k --request-timeout=10s get ns kube-system -o jsonpath='{.metadata.uid}'; }
cluster_exists() { grep -Fxq -- "$cluster" <<<"${1//$'\r'/}"; }
own_cluster() {
  local uid
  [[ -s "$state/cluster-uid" && -s "$state/kubeconfig" ]] || fail 'missing rig private cluster identity'
  uid="$(cluster_uid)"
  [[ -n "$uid" && "$uid" == "$(cat "$state/cluster-uid")" ]] || fail 'private cluster UID differs from rig state'
}
own_instance() {
  [[ -f "$rec" ]] && jq -e --arg context "$context" '.kubeContext == $context' "$rec" >/dev/null ||
    fail "dcctl instance record for $instance does not name $context"
}
head_commit() { git -C "$root" rev-parse HEAD; }
# What the images are built from. A commit that touches only hack/ (a driver) keeps it, so a
# driver can be fixed without rebuilding the instance; anything under backend or deploy does not.
build_inputs() {
  git -C "$root" rev-parse HEAD:backend HEAD:deploy HEAD:go.work HEAD:go.work.sum | git hash-object --stdin
}

deploy_sink() {
  k apply -f - <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: tokceil-sink
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: echo
  namespace: tokceil-sink
spec:
  replicas: 1
  selector:
    matchLabels: {app: tokceil-sink}
  template:
    metadata:
      labels: {app: tokceil-sink}
    spec:
      automountServiceAccountToken: false
      containers:
        - name: echo
          image: $python_image
          ports: [{name: http, containerPort: 8080}]
          readinessProbe:
            httpGet: {path: /readyz, port: http}
          command: [python3, -I, -u, -c]
          args:
            - |
              import json
              import re
              from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

              receipts = set()

              class Sink(BaseHTTPRequestHandler):
                  def log_message(self, *_):
                      pass

                  def do_GET(self):
                      if self.path == "/readyz":
                          self.send_response(200)
                          self.end_headers()
                      elif self.path.startswith("/ai-receipt/"):
                          receipt = self.path.removeprefix("/ai-receipt/")
                          self.send_response(200 if receipt in receipts else 404)
                          self.end_headers()
                      else:
                          self.receive()

                  def receive(self):
                      size = int(self.headers.get("Content-Length", "0"))
                      if not 0 <= size <= 1024 * 1024:
                          self.send_error(413)
                          return
                      body = self.rfile.read(size)
                      if self.path.startswith("/ai/"):
                          if self.command == "POST" and len(body) == size:
                              receipts.update(re.findall(r"\[tokceil-receipt:([0-9a-f]{32})\]", body.decode(errors="replace")))
                          self.send_response(500)
                          self.end_headers()
                          return
                      print(json.dumps({"method": self.command, "path": self.path,
                                        "body": body.decode(errors="replace")}))
                      self.send_response(200)
                      self.end_headers()
                      self.wfile.write(body)

                  do_POST = do_PUT = do_PATCH = receive

              ThreadingHTTPServer(("0.0.0.0", 8080), Sink).serve_forever()
---
apiVersion: v1
kind: Service
metadata:
  name: echo
  namespace: tokceil-sink
spec:
  selector: {app: tokceil-sink}
  ports: [{name: http, port: 8080, targetPort: http}]
EOF
  k -n tokceil-sink rollout status deployment/echo --timeout=180s
}

init_cluster() {
  local uid
  rig_registry_prepare "$cluster"
  [[ ! -e "$rec" ]] || fail "dcctl already has a record for $instance; pick another instance name"
  kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config - --wait 120s --retain <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://$cluster-registry:5000"]
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 443
        hostPort: $https_port
        listenAddress: "127.0.0.1"
EOF
  uid="$(cluster_uid)"
  [[ -n "$uid" ]] || fail 'cannot identify the new cluster'
  printf '%s
' "$uid" >"$state/cluster-uid"
  rig_registry_start "$cluster" "$root"
  rig_registry_attach "$cluster"
  rig_registry_load "$cluster"
}

stage_fixtures() {
  deploy_sink

  sed "s|@IMAGE@|$mosquitto_image|" "$root/hack/conformance/mosquitto.yaml" | k apply -f -
  k -n conformance-broker rollout status deployment/mosquitto --timeout=180s ||
    { k -n conformance-broker describe pods >&2; k -n conformance-broker logs deployment/mosquitto >&2 || true; fail "the Sparkplug broker did not start"; }
  cat >"$state/sparkplug.json" <<'EOF'
[{"tenant":"tokceil","hostId":"tokceil-host","broker":{"url":"tcp://mosquitto.conformance-broker.svc.cluster.local:1883"},
  "groups":["tokceil"],"deviceTypeToken":"tokceil-type","autoRegister":true,
  "commands":{"enabled":true,"hostRole":"primary","writableMetrics":["Outputs/*"]}}]
EOF
  # One LwM2M identity bound to the rig tenant: without one lwm2m-ingest stays inert and never
  # opens a leadership term, so neither of its grant sets could mint.
  [[ -s "$state/lwm2m-identities.json" ]] ||
    jq -n --arg psk "$(openssl rand -base64 24)" '[{identity: "tokceil-lwm2m", psk: $psk, tenant: "tokceil",
      externalId: "tokceil-lwm2m", deviceTypeToken: "tokceil-type", autoRegister: true}]' >"$state/lwm2m-identities.json"
  cat >"$state/values.yaml" <<'EOF'
functionalAreas:
  user-management:
    serviceTokenCeilingMode: observe
    replicas: 1
  event-management:
    config:
      anchorSweepIntervalSeconds: 60
      calculatedBackfill:
        enabled: true
  outbound-connectors:
    config:
      lpwanDownlink:
        enabled: true
  dashboard-management:  # tokceil:share-links
    shareLinks:          # tokceil:share-links
      tenants: [tokceil] # tokceil:share-links
EOF
}

sink_ip() {
  local ip
  ip="$(k -n tokceil-sink get svc echo -o jsonpath='{.spec.clusterIP}')"
  [[ "$ip" =~ ^[0-9]+(\.[0-9]+){3}$ ]] || fail 'sink Service has no IPv4 ClusterIP'
  printf '%s\n' "$ip"
}

cmd_up() {
  local tool commit tag ip rc=0 attempt
  for tool in kind kubectl docker jq ko go make git openssl; do need "$tool"; done
  commit="$(build_inputs)"
  [[ -z "$(git -C "$root" status --porcelain --untracked-files=all -- backend deploy go.work go.work.sum)" ]] ||
    fail 'commit the instance build inputs before bringing up this rig'
  init_cluster
  [[ -n "${DC_RIG_STAMPED_CLI:-}" ]] || make -C "$(winpath "$root/backend/cli")" build >/dev/null
  # shellcheck disable=SC2154 # assigned by lib/rig-registry.sh
  local image_args=(--registry "$rig_registry_ref")
  tag="tc-$(head_commit | cut -c1-8)-$(date -u +%Y%m%dT%H%M%SZ)"
  if [[ -n "${DC_RIG_STAMPED_CLI:-}" ]]; then
    tag="${DC_RIG_STAMPED_TAG:?}"
    image_args=()
  else
    rig_registry_build "$root" "$tag"
  fi
  "$dcctl" install local --yes --cluster "$cluster" --no-monitoring "${image_args[@]}" --version "$tag" 2>&1 | scrub
  stage_fixtures
  ensure_clients
  ip="$(sink_ip)"
  for attempt in 1 2; do
    rc=0
    "$dcctl" bootstrap local "$instance" --yes --no-escrow --cluster "$cluster" --host "$instance.devicechain.test" \
      "${image_args[@]}" --version "$tag" --profile full --enable-area lwm2m-ingest,sparkplug-ingest,ai-inference,outbound-connectors \
      --values "$(winpath "$root/hack/lib/rig-small-node-values.yaml")" \
      --values "$(winpath "$state/values.yaml")" --sparkplug-source "$(winpath "$state/sparkplug.json")"       --lwm2m-identities "$(winpath "$state/lwm2m-identities.json")" \
      --dev-allow-egress "$ip" 2>&1 | scrub | tee "$state/bootstrap.log" || rc=$?
    (( rc != 0 )) || break
    if [[ "$attempt" == 1 ]] && grep -Fq 'changed while the values overlay was being recorded' "$state/bootstrap.log"; then
      continue
    fi
    fail "dcctl bootstrap exited with status $rc"
  done
  printf '%s\n' "$tag" >"$state/image-tag"
  printf '%s\n' "$commit" >"$state/commit"
  say "UP COMPLETE: sink http://echo.tokceil-sink.svc.cluster.local:8080 (/ai/ for provider calls)"
}

cmd_down() (
  need docker
  local registry
  registry="$(rig_registry_owned "$cluster")"
  trap 'rig_registry_remove "$cluster" "$registry" || exit 1' EXIT
  local clusters
  need kind; need kubectl; need jq
  clusters="$(kind get clusters)"
  if cluster_exists "$clusters"; then
    own_cluster
    if [[ -f "$rec" ]]; then
      own_instance
      if [[ -x "$dcctl" ]]; then
        "$dcctl" destroy local "$instance" --yes 2>&1 | scrub || say 'destroy failed; deleting the cluster anyway'
      fi
    fi
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
  fi
  rm -f "$state/cluster-uid" "$state/kubeconfig" "$state/commit" "$state/image-tag" "$state/lwm2m-identities.json"
  green 'cluster removed'
)

out="" sites="" area_json="" batch_root="" leg_start="" sampler_pid="" probe_job="" scaled_from=""
watch_pid="" watch_marker="" overlap_restore=""
# share_links=0 only while skew's dashboard-management runs a baseline without share links: the
# seed then skips share_links_ready and the drivers skip the share-link path. share_links=refused
# only on skew's K2 (HEAD dashboard-management, baseline identity without the share issuer): the
# drivers then expect issuing to be refused.
share_links=1
declare -a stopped_callers=() caller_replicas=()
judged_status=""

cleanup() {
  local rc=$?
  if [[ -n "$sampler_pid" ]]; then
    touch "$batch_root/stop"
    wait "$sampler_pid" || rc=1
  fi
  if [[ -n "$watch_pid" ]]; then kill "$watch_pid" 2>/dev/null || true; fi
  if [[ -n "$overlap_restore" ]]; then restore_overlap_rollout || rc=1; fi
  restore_callers || rc=1
  if [[ -n "$probe_job" ]]; then
    ns delete job "$probe_job" --ignore-not-found --wait=false >/dev/null || rc=1
  fi
  if [[ -n "$scaled_from" ]]; then
    ns scale deploy/update-management --replicas="$scaled_from" >/dev/null || rc=1
  fi
  if (( rc != 0 )) && [[ "$rc" != "$judged_status" ]]; then
    printf 'TOKCEIL RIG FAIL\nEvidence %s\n' "$out" >&2
    rc=1
  fi
  exit "$rc"
}

prepare_evidence() {
  local tool
  for tool in kubectl jq python3 git go; do need "$tool"; done
  [[ -z "$(git -C "$root" status --porcelain --untracked-files=all -- backend deploy go.work go.work.sum)" ]] ||
    fail 'instance build inputs differ from HEAD'
  out="$(mktemp -d "$state/run.XXXXXX")"
  sites="$out/sites.json"
  trap cleanup EXIT
  trap 'exit 1' INT TERM
  (cd "$root/backend/core" && DC_MINT_SITES_OUT="$(winpath "$sites")" go test ./test -run '^TestServiceMintSitesDump$' -count=1)
  area_json="$(jq -ce 'map(.caller) | unique | select(length > 0) | . + ["automation", "mcp"]' "$sites")"
}

prepare() {
  local commit tag
  own_cluster
  own_instance
  commit="$(build_inputs)"
  [[ -s "$state/image-tag" && -s "$state/commit" && "$(cat "$state/commit")" == "$commit" ]] ||
    fail 'instance build inputs differ from HEAD; use down then up'
  rig_registry_load "$cluster"
  prepare_evidence
  tag="$(cat "$state/image-tag")"
  ns get deploy -o json | jq -e --argjson areas "$area_json" --arg tag "$tag" '
    .items as $deployments |
    all($areas[]; . as $area | any($deployments[]; .metadata.name == $area and
      any(.spec.template.spec.containers[]; .name == $area and (.image | split("@")[0] | endswith(":" + $tag)))))
  ' >/dev/null || fail 'caller deployments do not match the rig build'
}

timestamp() { jq -n 'now'; }

scrape_pod() {
  local pod="$1" dir="$2" name port current
  name="$(jq -er '.pod' <<<"$pod")"
  port="$(jq -er '.port' <<<"$pod")"
  if k --request-timeout=10s get --raw "/api/v1/namespaces/$namespace/pods/$name:$port/proxy/metrics" >"$dir/$name.prom"; then
    current="$(ns --request-timeout=10s get pod "$name" --ignore-not-found -o json)"
    if [[ -n "$current" ]] && jq -e -L "$(winpath "$support")" --argjson listed "$pod" '
      include "metrics";
      select(.metadata.deletionTimestamp == null) | {items: [.]}
      | any(pods; . == $listed)
    ' <<<"$current" >/dev/null; then
      return 0
    fi
  fi
  rm -f "$dir/$name.prom"
  printf 'No verified metrics sample for pod %s\n' "$name" >&2
}

scrape() {
  local dir pods pod pid
  local -a scrapers=()
  dir="$(mktemp -d "$batch_root/batch.XXXXXX")"
  ns --request-timeout=10s get pods -l "devicechain.io/instance=$instance" -o json |
    jq --argjson areas "$area_json" '
      .items |= map(select(.metadata.labels["devicechain.io/functional-area"] as $a | $areas | index($a)))
    ' \
      >"$dir/pods.json"
  pods="$(pod_list "$dir/pods.json")"
  while IFS= read -r pod; do
    [[ -n "$pod" ]] || continue
    if [[ "${rollout_scrape:-}" == 1 ]]; then
      scrape_pod "$pod" "$dir" &
      scrapers+=("$!")
    else
      scrape_pod "$pod" "$dir"
    fi
  done <<<"$pods"
  local rc=0
  for pid in "${scrapers[@]}"; do wait "$pid" || rc=1; done
  (( rc == 0 )) || fail 'rollout metrics scrape failed'
  timestamp >"$dir/at"
  printf '%s\n' "$dir"
}

begin_record() {
  local request="/api/v1/namespaces/$namespace/pods?labelSelector=devicechain.io%2Finstance%3D$instance"
  batch_root="$out/$1"
  mkdir "$batch_root"
  k --request-timeout=10s get --raw "$request" >"$batch_root/initial-pods.json"
  leg_start="$(timestamp)"
  watch_marker="$1-$(date +%s)-$RANDOM"
  MSYS_NO_PATHCONV=1 python3 -I "$(winpath "$support/podwatch.py")" \
    "$(winpath "$batch_root/initial-pods.json")" "$area_json" "$watch_marker" "$request" \
    kubectl --kubeconfig "$kubeconfig" --context "$context" >"$batch_root/pod-inventory.json" &
  watch_pid=$!
}

start_sampler() {
  rm -f "$batch_root/stop"
  (
    local next delay
    while [[ ! -e "$batch_root/stop" ]]; do
      next=$((SECONDS + interval))
      scrape >/dev/null
      delay=$((next - SECONDS))
      if [[ ! -e "$batch_root/stop" ]] && (( delay > 0 )); then sleep "$delay"; fi
    done
  ) &
  sampler_pid=$!
}

stop_sampler() {
  touch "$batch_root/stop"
  wait "$sampler_pid"
  sampler_pid=""
}

finish_record() {
  local marker_pod deadline
  marker_pod="$(ns --request-timeout=10s get pods -l devicechain.io/functional-area=user-management -o json | jq -r '
    [.items[] | select(.metadata.deletionTimestamp == null) | .metadata.name] | first // empty')"
  if [[ -n "$marker_pod" ]]; then
    ns --request-timeout=10s annotate "pod/$marker_pod" "devicechain.io/tokceil-watch-end=$watch_marker" --overwrite >/dev/null || true
  fi
  deadline=$((SECONDS + 15))
  while kill -0 "$watch_pid" 2>/dev/null && (( SECONDS < deadline )); do sleep 1; done
  if kill -0 "$watch_pid" 2>/dev/null; then kill "$watch_pid" 2>/dev/null || true; fi
  wait "$watch_pid" || true
  watch_pid=""
  write_record "$1" "${2:-fresh}" "$leg_start" "$batch_root"/batch.*
}

expect_red() {
  local id="$1" want="$2" record="$3" exemptions="$4" rc=0 verdict reason
  shift 4
  judge_json "$record" "$sites" "$exemptions" >"$out/$id.judge.json" || rc=$?
  verdict="$(jq -er '.verdict' "$out/$id.judge.json")"
  [[ "$want:$verdict:$rc" == 'FAIL:FAIL:1' || "$want:$verdict:$rc" == 'GAP:GAP:2' ]] ||
    fail "$id expected $want, got $verdict (exit $rc)"
  for reason in "$@"; do
    jq -e --arg reason "$reason" 'any(.reasons[]; . == $reason)' "$out/$id.judge.json" >/dev/null ||
      fail "$id did not turn its named check red: $reason"
  done
  printf '    RED (as designed) %s %s\n' "$id" "$want"
}

mint_probe() {
  local subject="$1" authority="$2" evidence="${4:-}" secret_name port report
  secret_name="$(ns get deploy user-management -o json |
    jq -er '.spec.template.spec.volumes[] | select(.name == "instance-config") | .secret.secretName')"
  port="$(ns get svc user-management -o json |
    jq -er '.spec.ports[] | select(.name == "internal-auth") | .port')"
  probe_job="tokceil-probe-$(basename "$out" | tr '[:upper:]' '[:lower:]' | tr . -)-${3,,}"
  ns create -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: $probe_job
spec:
  backoffLimit: 0
  activeDeadlineSeconds: 120
  ttlSecondsAfterFinished: 300
  template:
    spec:
      automountServiceAccountToken: false
      restartPolicy: Never
      securityContext: {runAsUser: 1000, runAsGroup: 1000, fsGroup: 1000}
      volumes:
        - name: header
          emptyDir: {medium: Memory}
      initContainers:
        - name: header
          image: $python_image
          env:
            - name: INSTANCE_RUNTIME
              valueFrom:
                secretKeyRef: {name: $secret_name, key: instance-runtime}
          command: [python3, -I, -c]
          args:
            - |
              import json
              import os

              try:
                  secret = json.loads(os.environ["INSTANCE_RUNTIME"])["infrastructure"]["serviceAuth"]["secret"]
                  if not secret or not secret.isascii() or not secret.isalnum():
                      raise ValueError()
                  fd = os.open("/probe/header", os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o400)
                  with os.fdopen(fd, "w") as f:
                      f.write("X-DC-Service-Secret: " + secret + "\n")
              except (KeyError, OSError, TypeError, ValueError, AttributeError):
                  raise SystemExit("cannot prepare service-auth header")
          volumeMounts: [{name: header, mountPath: /probe}]
        - name: request
          image: $AREA_RIG_CURL_IMAGE
          command: [sh, -ec]
          args:
            - |
              umask 077
              curl --silent --show-error --max-time 15 --max-filesize 65536 \
                --output /probe/body --write-out '%{http_code}' \
                --header @/probe/header --header 'Content-Type: application/json' \
                --data '{"subject":"$subject","authorities":["$authority"]}' \
                'http://user-management:$port/auth/service-token' >/probe/status
          volumeMounts: [{name: header, mountPath: /probe}]
      containers:
        - name: probe
          image: $python_image
          command: [python3, -I, -c]
          args:
            - |
$(sed 's/^/              /' "$support/probe.py")
          volumeMounts: [{name: header, mountPath: /probe, readOnly: true}]
EOF
  wait_job "$probe_job" 130 || fail "mint probe $3 failed"
  report="$(ns logs "job/$probe_job" -c probe)"
  if [[ -n "$evidence" ]]; then
    jq -e '.status | numbers' <<<"$report" >/dev/null || fail 'missing mint probe status'
    printf '%s\n' "$report" >"$evidence"
  else
    jq -e '.status == 200 and .token_present == true' <<<"$report" >/dev/null ||
      fail 'mint probe did not measure HTTP 200 with a token'
  fi
  ns delete job "$probe_job" --wait=false >/dev/null
  probe_job=""
}

tag_probe() {
  jq --arg caller "$3" --arg verdict "$4" --argjson start "$5" --argjson end "$6" '
    .legs[0].plants = [{caller: $caller, verdict: $verdict, start: $start, end: $end, count: 1}]
  ' "$1" >"$2"
}

probe_control() {
  local id="$1" subject="$2" authority="$3" caller="$4" verdict="$5" before after
  stage_begin "$id $verdict for $caller"
  begin_record "$id"
  before="$(scrape)"
  start_sampler
  mint_probe "$subject" "$authority" "$id"
  stop_sampler
  after="$(scrape)"
  finish_record "$out/$id.json"
  expect_red "$id" FAIL "$out/$id.json" "$exempt" "fresh: $verdict for $caller: 1 unplanted check(s)"
  tag_probe "$out/$id.json" "$out/$id-tagged.json" "$caller" "$verdict" "$(cat "$before/at")" "$(cat "$after/at")"
  conserved "$id-tagged" "$out/$id-tagged.json"
}

# A control with the defect removed must have neither a FAIL nor a conservation
# gap. Missing drivers still give pair-coverage gaps in S4.
conserved() {
  local id="$1" rc=0
  judge_json "$2" "$sites" "$exempt" >"$out/$id.judge.json" || rc=$?
  (( rc == 0 || rc == 2 )) || fail "$id had unexpected failures"
  jq -e 'all(.reasons[]; contains("conservation mismatch") | not)' "$out/$id.judge.json" >/dev/null ||
    fail "$id could not account for all mints and checks"
}

wait_update_zero() {
  local deadline=$((SECONDS + 120)) pods
  until (( SECONDS >= deadline )); do
    pods="$(ns get pods -l devicechain.io/functional-area=update-management -o json)"
    if jq -e '.items | length == 0' <<<"$pods" >/dev/null; then return; fi
    sleep 2
  done
  fail 'update-management pods did not drain'
}

scale_control() {
  local reasons
  stage_begin 'N4 absent update-management'
  scaled_from="$(ns get deploy update-management -o json | jq -er '.spec.replicas | select(. > 0)')"
  ns scale deploy/update-management --replicas=0 >/dev/null
  wait_update_zero
  stop_callers update-management
  begin_record N4
  scrape >/dev/null
  start_sampler
  start_callers
  stop_sampler
  wait_update_zero
  scrape >/dev/null
  finish_record "$out/N4.json"
  jq -e 'all(.legs[0].samples[]; .area != "update-management")' "$out/N4.json" >/dev/null ||
    fail 'N4 observed update-management during the scaled-to-zero leg'
  reasons="$(jq -r '[.[] | select(.caller == "update-management") | .grant] | unique |
    if length == 0 then error("update-management has no required pairs") else .[] end |
    "fresh: update-management {\(.)} has no successful mint"' "$sites")"
  local -a missing
  mapfile -t missing <<<"$reasons"
  expect_red N4 GAP "$out/N4.json" "$exempt" "${missing[@]}"
  ns scale deploy/update-management --replicas="$scaled_from" >/dev/null
  scaled_from=""
  ns rollout status deploy/update-management --timeout=300s
}

drop_control() {
  local before after retired at tagged="$out/N5-intact.json" dropped="$out/N5.json"
  stage_begin 'N5 drop the terminal user-management scrape'
  begin_record N5
  before="$(scrape)"
  mint_probe event-sources device:write n5
  after="$(scrape)"
  at="$(cat "$after/at")"
  retired="$(pod_list "$after/pods.json" | jq -ers '[.[] | select(.area == "user-management")] |
    if length == 1 then .[0].uid else error("N5 requires one user-management pod") end')"
  finish_record "$out/N5-raw.json"
  tag_probe "$out/N5-raw.json" "$tagged" event-sources over_ceiling "$(cat "$before/at")" "$at"
  conserved N5-intact "$tagged"
  jq --arg uid "$retired" --argjson at "$at" '
    del(.legs[0].samples[] | select(.uid == $uid and .at == $at))
  ' "$tagged" >"$dropped"
  local rc=0 mismatch
  judge_json "$dropped" "$sites" "$exempt" >"$out/N5-observed.json" || rc=$?
  [[ "$rc" == 2 ]] || fail 'N5 did not yield GAP'
  mismatch="$(jq -er '.reasons[] | select(test("^fresh: conservation mismatch: mints=[0-9]+, checks=[0-9]+$")) |
    select(capture("mints=(?<m>[0-9]+), checks=(?<c>[0-9]+)") | (.m | tonumber) > (.c | tonumber))' "$out/N5-observed.json")"
  expect_red N5 GAP "$dropped" "$exempt" "$mismatch" "fresh: missing terminal sample for pod $retired"
}

# Drain the old processes before opening the evidence window. Start their successors
# after the initial issuer scrape and the start of the watch.
stop_callers() {
  local excluded="${1:-}" names name targets deadline=$((SECONDS + 180))
  names="$(jq -er --arg excluded "$excluded" \
    'map(.caller) | unique | .[] | select(. != $excluded and . != "user-management")' "$sites")"
  while IFS= read -r name; do
    caller_replicas+=("$(ns get deploy "$name" -o jsonpath='{.spec.replicas}')")
    stopped_callers+=("$name")
  done <<<"$names"
  ns scale "${stopped_callers[@]/#/deploy/}" --replicas=0 >/dev/null
  targets="$(printf '%s\n' "${stopped_callers[@]}" | jq -Rn '[inputs]')"
  until (( SECONDS >= deadline )); do
    if ns get pods -l "devicechain.io/instance=$instance" -o json | jq -e --argjson targets "$targets" '
      all(.items[]; .metadata.labels["devicechain.io/functional-area"] as $a | ($targets | index($a)) == null)
    ' >/dev/null; then return 0; fi
    sleep 2
  done
  fail 'old caller pods did not retire before the leg'
}

restore_callers() {
  local i rc=0
  for i in "${!stopped_callers[@]}"; do
    ns scale "deploy/${stopped_callers[$i]}" --replicas="${caller_replicas[$i]}" >/dev/null || rc=1
  done
  return "$rc"
}

start_callers() {
  local name
  restore_callers
  for name in "${stopped_callers[@]}"; do ns rollout status "deploy/$name" --timeout=300s; done
  stopped_callers=() caller_replicas=()
}

# A fresh user-management, and its predecessor gone, before a leg begins.
restart_identity() {
  local old
  old="$(ns get pods -l devicechain.io/functional-area=user-management -o name)"
  ns rollout restart deploy/user-management
  ns rollout status deploy/user-management --timeout=300s
  if [[ -n "$old" ]]; then
    # shellcheck disable=SC2086 # one name per word
    ns wait --for=delete $old --timeout=180s
  fi
}

live_controls() {
  say 'NEGATIVE CONTROLS'
  probe_control N1 event-sources device:write event-sources over_ceiling
  probe_control N2 device-state '*' device-state wildcard
  probe_control N3 tokceil-probe tenant:read other unknown_caller
  scale_control
  drop_control
  stage_begin 'N6 refuse a drivable-pair exemption'
  jq '. + [{caller: "event-sources", grant: "tenant:read", class: "failure-only", reason: "planted N6 exemption"}]' \
    "$exempt" >"$out/N6-exempt.json"
  expect_red N6 FAIL "$out/N5-intact.json" "$out/N6-exempt.json" \
    'invalid record: mint exemption for event-sources {tenant:read}: drivable via a non-dead-letter site'
  green 'NEGATIVE CONTROLS N1-N6'
}

# ---------------------------------------------------------------- drivers (S5, S6)
#
# A driver is the cheapest real workflow that makes one (caller, grant set) pair query its
# peer. The pairs and their drivers (hack/tokceil/drivers.py unless noted):
#   ai-inference {tenant:read}                 inferRuleCandidate after a provider grant
#   command-delivery {device:read}             createCommand (the enqueue gate)
#   command-delivery {tenant:read}             the held-command ceiling of that accepted command
#   command-delivery {state:read}              the presence read when it is dispatched
#   command-delivery {device:read,tenant:read} the disabled-device sync (startup, then every 5 min)
#   command-delivery {device:read,location:installed:read}
#                                              a SOLAR campaign on a group of positioned devices
#   dashboard-management {tenant:read}/{device:read}   createDashboard / shareDashboard to a customer
#   dashboard-management {member:verify}/{share-link:read}
#                                              createDashboardShareLink, then a read of the link
#                                              through the public endpoint (share links are on for
#                                              the rig tenant: values.yaml, see share_links_ready)
#   device-management {device:read}/{tenant:read}      publishing a changed detection rule
#   device-state {device:read,tenant:read}     the orphan sweep (startup, then every 10 min)
#   event-management {device:read}             a deleted device repaired by the 60 s anchor sweep
#   event-management {tenant:read}             a measurementStream subscription (the tier allowance read)
#   event-processing {command:write}/{tenant:read}     the rule's sendCommand / httpCall firing
#   event-processing {device:read}             previewRule with a formula reading device.factor
#   event-processing {device:read,tenant:read} the DETECT fact reconcile (term start, every 5 min)
#   event-processing {ai:infer}                draftDetectionRuleFromText
#   event-sources {device:read}/{tenant:read}  an HTTP /events post with a device credential
#   event-sources {command:claim,device:read}  the HTTP command pull
#   event-sources {state:read,tenant:read}     the broker-presence reconcile (startup, every 5 min)
#   event-sources {command:wake}               a broker-asserted MQTT CONNECT
#   lwm2m-ingest (both)                        the term's presence layer; a Leshan registration (rig)
#   notification-management {tenant:read}/{alarm:read} the rule's alarm; the escalation sweep
#   outbound-connectors {tenant:read}          the rule's httpCall dispatch
#   outbound-connectors {device:read}/{command:claim}  a LoRaWAN downlink command
#   sparkplug-ingest (all three)               a Tahu node birth and data (rig), on a new node per leg
#   update-management {tenant:read}/{device:read}      createArtifact naming the rig profile
# The asynchronous ones (escalation, anchor sweep, campaign tick) land within the settle time.
settle="${DC_TOKCEIL_RIG_SETTLE:-180}"
refresh_wait="${DC_TOKCEIL_RIG_REFRESH_WAIT:-900}"
client_registry="localhost:5000"
# The two client images are built by this rig (ensure_clients) and addressed by the digest the
# local registry returned for that build, never by a tag, so a run uses exactly the bytes it built.
tahu_image=""
leshan_image=""
workflows_file=""

wf() { # <name> <ok|fail> [detail]
  printf '    WF %s %s %s\n' "$1" "$2" "${3:-}"
  printf '%s %s\n' "$1" "$2" >>"$workflows_file"
}

# wait_job <job> <timeout-seconds>: 0 when it completed, 1 when it failed or timed out.
wait_job() {
  local job="$1" deadline=$((SECONDS + $2)) status
  until (( SECONDS >= deadline )); do
    status="$(ns get job "$job" -o json | jq -r '
      [.status.conditions[]? | select(.status == "True") | .type] |
      if index("Complete") then "complete" elif index("Failed") then "failed" else "" end')"
    case "$status" in complete) return 0 ;; failed) return 1 ;; esac
    sleep 3
  done
  return 1
}

driver_job() { # <name> <args...>: run drivers.py in the cluster; its WF lines are the workflows
  local name="$1" job rc=0
  shift
  job="tokceil-$name-$(date -u +%H%M%S)"
  ns create configmap tokceil-drivers --from-file=drivers.py="$(winpath "$support/drivers.py")" \
    --dry-run=client -o yaml | ns apply -f - >/dev/null
  ns create -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: $job
spec:
  backoffLimit: 0
  activeDeadlineSeconds: 600
  ttlSecondsAfterFinished: 3600
  template:
    spec:
      automountServiceAccountToken: false
      restartPolicy: Never
      securityContext: {runAsUser: 1000, runAsGroup: 1000}
      volumes:
        - {name: drivers, configMap: {name: tokceil-drivers}}
        - {name: nats-ca, secret: {secretName: dc-nats-tls, items: [{key: ca.crt, path: ca.crt}]}}
      containers:
        - name: drivers
          image: $python_image
          command: [python3, -I, -u, /drivers/drivers.py]
          args: $(jq -cn '$ARGS.positional' --args "$@")
          env:
            - {name: DC_INSTANCE, value: "$instance"}
            - {name: NATS_CA, value: /nats/ca.crt}
            - {name: DC_TOKCEIL_SHARE_LINKS, value: "$share_links"}
            - name: SU_PASSWORD
              valueFrom: {secretKeyRef: {name: dci-$instance-superuser, key: password}}
          volumeMounts:
            - {name: drivers, mountPath: /drivers, readOnly: true}
            - {name: nats-ca, mountPath: /nats, readOnly: true}
EOF
  wait_job "$job" 620 || rc=1
  ns logs "job/$job" -c drivers 2>&1 | scrub >"$out/$job.log" || true
  grep -E '^(WF|DRIVERS) ' "$out/$job.log" | sed 's/^/    /' || true
  while read -r _ wname wstatus _; do
    printf '%s %s\n' "$wname" "$wstatus" >>"$workflows_file"
  done < <(grep '^WF ' "$out/$job.log" || true)
  grep -q '^DRIVERS .* OK$' "$out/$job.log" || rc=1
  (( rc == 0 )) || wf "driver-job-$name" fail "see $out/$job.log"
  return 0
}

# A Tahu node on a NEW node id per leg, sending data before its birth: the commands dispatcher drains a target only when the
# birth names a node it has not indexed, and NDATA charges the sample limiter.
tahu_node() {
  [[ -n "$tahu_image" ]] || tahu_image="$(client_ref tahu)"
  local suffix="$1" job="tokceil-tahu-$1"
  ns create -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: $job
spec:
  backoffLimit: 0
  activeDeadlineSeconds: 300
  ttlSecondsAfterFinished: 3600
  template:
    spec:
      automountServiceAccountToken: false
      restartPolicy: Never
      containers:
        - name: tahu
          image: $tahu_image
          args: [--scenario, sparkplug-node, --url, "tcp://mosquitto.conformance-broker.svc.cluster.local:1883",
                 --client-id, "tc-$suffix", --group, tokceil, --node, "n-$suffix", --host-id, tokceil-host,
                 --data-count, "3", --wait-state, "120", --data-first, "true"]
EOF
  if wait_job "$job" 320; then wf sp-tahu-node ok "n-$suffix"; else wf sp-tahu-node fail "see job $job"; fi
  ns logs "job/$job" 2>&1 | scrub >"$out/$job.log" || true
  # sparkplug-ingest {command:claim}: data before a birth makes the host ask command-delivery for the
  # grant to command a rebirth. The node saw that command.
  if grep -q '"rebirth-commanded"' "$out/$job.log"; then wf sp-rebirth ok; else wf sp-rebirth fail "see $job.log"; fi
}

# A Leshan client registering, updating and deregistering under the rig identity: the
# registrar's tenant lifecycle gate. OnFailure retries until the term's server is serving.
leshan_client() {
  [[ -n "$leshan_image" ]] || leshan_image="$(client_ref leshan)"
  local suffix="$1" job="tokceil-leshan-$1"
  ns create -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: $job
spec:
  backoffLimit: 6
  activeDeadlineSeconds: 300
  ttlSecondsAfterFinished: 3600
  template:
    spec:
      automountServiceAccountToken: false
      restartPolicy: OnFailure
      containers:
        - name: leshan
          image: $leshan_image
          env:
            - name: PSK
              valueFrom: {secretKeyRef: {name: tokceil-lwm2m-psk, key: psk}}
          args: [--server, "lwm2m-ingest.$namespace.svc:5684", --identity, tokceil-lwm2m,
                 --psk-b64, "\$(PSK)", --scenario, lifecycle]
EOF
  local done=0
  wait_job "$job" 290 || done=1
  ns logs "job/$job" 2>&1 | scrub >"$out/$job.log" || true
  if (( done == 0 )) && grep -q '"registered"' "$out/$job.log"; then
    wf lwm2m-register ok
  else
    wf lwm2m-register fail "see $out/$job.log"
  fi
}

lwm2m_psk_secret() {
  local f="$state/lwm2m-psk"
  # jq on Windows ends its output with CRLF; a CR in the key is not base64.
  jq -er '.[0].psk' "$state/lwm2m-identities.json" | tr -d '\r\n' >"$f"
  ns create secret generic tokceil-lwm2m-psk --from-file=psk="$(winpath "$f")" --dry-run=client -o yaml |
    ns apply -f - >/dev/null
  rm -f "$f"
}

leg_suffix() { # <leg>: the drivers' per-leg name suffix
  printf '%s-%s\n' "$(basename "$out" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9' | tail -c 7)" "$1"
}

run_drivers() { # <leg>
  local leg="$1" suffix
  suffix="$(leg_suffix "$leg")"
  stage_begin "drivers for $leg"
  driver_job "drive-$leg" drive "$suffix"
  tahu_node "$suffix"
  leshan_client "$suffix"
  say "settling ${settle}s for the escalation sweep, the anchor sweep and the campaign tick"
  sleep "$settle"
}

# share_links_ready: dashboard-management wires its share-link peers ({member:verify},
# {share-link:read}) only when the instance names a share-link tenant, and refuses to start if it
# does while infrastructure.http.trustedProxies is empty (dcctl renders that from the cluster's
# pod range). Both are read off the running instance, so a values change that drops either one
# fails here by name instead of turning into a GAP for those two grant sets.
share_links_ready() {
  local tenants proxies
  if [[ "$share_links" != 1 ]]; then
    say "share links not checked: share_links=$share_links (a skew leg on a baseline without them)"
    return 0
  fi
  tenants="$(ns get deploy dashboard-management -o json | jq -r '
    [.spec.template.spec.containers[] | select(.name == "dashboard-management") | .env[]? |
     select(.name == "DC_DASHBOARD_SHARE_LINK_TENANTS") | .value][0] // ""')"
  [[ ",$tenants," == *",tokceil,"* ]] ||
    fail "dashboard-management does not name tokceil in DC_DASHBOARD_SHARE_LINK_TENANTS ('$tenants'): the share-link driver would reach no mint site"
  proxies="$(ns get secret -o json | instance_trusted_proxies "$namespace-config")"
  [[ "$proxies" =~ ^[1-9][0-9]*$ ]] ||
    fail "Secret $namespace-config has no infrastructure.http.trustedProxies ($proxies): enabled share links need them"
  green "share links on for tokceil ($tenants), $proxies trusted proxy range(s)"
}

seed_fixtures() {
  stage_begin 'seed the rig tenant and fixtures'
  share_links_ready
  lwm2m_psk_secret
  driver_job seed seed
  if grep -q ' fail$' "$workflows_file"; then fail "seeding failed; see $out"; fi
  : >"$workflows_file"
}

# workflows_json <file>: the last outcome of each workflow, as the judge's leg workflows map.
workflows_json() {
  jq -Rn '[inputs | split(" ") | {key: .[0], value: (.[1] == "ok")}] |
    group_by(.key) | map({key: .[0].key, value: all(.[]; .value)}) | from_entries' "$1"
}

# shellcheck disable=SC2154 # rig_registry_host is assigned by lib/rig-registry.sh
client_ref() { # <name>: the local registry's digest for the rig-built client image
  local digest
  digest="$(curl -fsSI \
      -H 'Accept: application/vnd.docker.distribution.manifest.v2+json' \
      -H 'Accept: application/vnd.oci.image.manifest.v1+json' \
      "http://$rig_registry_host/v2/dc-tokceil-$1/manifests/local" |
    tr -d '\r' | awk -F': ' 'tolower($1) == "docker-content-digest" { print $2 }')"
  [[ "$digest" == sha256:* ]] || fail "no digest for the rig-built $1 client image in $rig_registry_host"
  printf '%s/dc-tokceil-%s@%s' "$client_registry" "$1" "$digest"
}

ensure_clients() {
  local name dir
  for name in tahu leshan; do
    case "$name" in
      tahu) dir="$root/hack/conformance/client" ;;
      leshan) dir="$root/backend/services/lwm2m-ingest/interop/leshan-client" ;;
    esac
    docker build -q -t "$rig_registry_host/dc-tokceil-$name:local" "$(winpath "$dir")" >/dev/null
    docker push -q "$rig_registry_host/dc-tokceil-$name:local" >/dev/null
  done
  tahu_image="$(client_ref tahu)"
  leshan_image="$(client_ref leshan)"
}

cmd_run() {
  local rc=0 fresh_wf refresh_wf
  prepare
  workflows_file="$out/workflows.txt"
  : >"$workflows_file"
  live_controls
  seed_fixtures

  stage_begin 'fresh observe'
  restart_identity
  stop_callers
  begin_record fresh
  scrape >/dev/null
  start_callers
  start_sampler
  run_drivers fresh
  stop_sampler
  scrape >/dev/null
  finish_record "$out/fresh.json" fresh
  fresh_wf="$(workflows_json "$workflows_file")"
  : >"$workflows_file"

  stage_begin "refresh observe (same pods, ${refresh_wait}s past the fresh mints)"
  begin_record refresh
  scrape >/dev/null
  start_sampler
  sleep "$refresh_wait"
  run_drivers refresh
  stop_sampler
  scrape >/dev/null
  finish_record "$out/refresh.json" refresh
  refresh_wf="$(workflows_json "$workflows_file")"

  jq -s --argjson fw "$fresh_wf" --argjson rw "$refresh_wf" '
    {required_legs: ["fresh", "refresh"],
     legs: [(.[0].legs[0] | .workflows = $fw), (.[1].legs[0] | .workflows = $rw)]}
  ' "$out/fresh.json" "$out/refresh.json" >"$out/record.json"
  printf 'Evidence %s\n' "$out"
  show_judgement "$out/record.json" "$sites" "$exempt" || rc=$?
  judged_status="$rc"
  return "$rc"
}

# shellcheck source=tokceil/exercise.sh
source "$support/exercise.sh"
case "$1" in
  up) cmd_up ;;
  enforce) cmd_enforce ;;
  skew) cmd_skew ;;
  down) cmd_down ;;
  controls) prepare; live_controls; printf 'TOKCEIL RIG CONTROLS PASS\nEvidence %s\n' "$out" ;;
  run) cmd_run ;;
  drive)
    prepare
    workflows_file="$out/workflows.txt"
    : >"$workflows_file"
    seed_fixtures
    run_drivers "d$(date -u +%H%M%S)"
    workflows_json "$workflows_file"
    printf 'Evidence %s
' "$out" ;;
  all) cmd_up; cmd_run ;;
esac
