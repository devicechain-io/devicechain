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

say() { printf '\n==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
stage_begin() { say "STAGE $*"; }
green() { printf '    PASS %s\n' "$*"; }
need() { command -v "$1" >/dev/null || fail "$1 is required"; }
winpath() { if command -v cygpath >/dev/null; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
pod_list() { jq -L "$(winpath "$support")" -c 'include "metrics"; pods' "$1"; }

# Offline interface. Each batch holds the pod inventory, capture time, and
# one Prometheus response per running workload container. Keep the raw
# scrapes alongside the judge input so a missing pod can be investigated.
write_record() {
  local out="$1" leg="$2" start="$3" dir pods pod name at
  shift 3
  (( $# > 0 )) || fail 'record needs at least one scrape batch'
  {
    for dir in "$@"; do
      at="$(cat "$dir/at")" || return
      pods="$(pod_list "$dir/pods.json")" || return
      while IFS= read -r pod; do
        [[ -n "$pod" ]] || continue
        name="$(jq -er '.pod' <<<"$pod")" || return
        jq -L "$(winpath "$support")" -c --argjson at "$at" --rawfile metrics "$(winpath "$dir/$name.prom")" \
          'include "metrics"; . + {at: $at} | sample($metrics)' <<<"$pod" || return
      done <<<"$pods"
    done
  } >"$out.samples"
  jq -s --arg name "$leg" --argjson start "$start" '
    {required_legs: [$name], legs: [{name: $name, start: $start, mode: "observe", workflows: {}, samples: .}]}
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
       $0 record OUT LEG START BATCH_DIR...
       $0 judge RECORD MINT_SITES [EXEMPTIONS]
       $0 judge --run FRESH_RECORD OUT MINT_SITES [EXEMPTIONS]
Live state uses DC_TOKCEIL_RIG_STATE, DC_TOKCEIL_RIG_CLUSTER and
DC_TOKCEIL_RIG_INSTANCE. The interval defaults to 10 s (DC_TOKCEIL_RIG_INTERVAL).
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
  enforce|skew) printf 'TODO %s leg\nTOKCEIL RIG GAP\n' "$1"; exit 2 ;;
  up|run|down|all) ;;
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
state="${DC_TOKCEIL_RIG_STATE:-$root/.run/tokceil-rig}"
mkdir -p "$state"
state="$(cd "$state" && pwd)"
kubeconfig="$(winpath "$state/kubeconfig")"
export KUBECONFIG="$kubeconfig"
exe=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) exe=.exe ;; esac
dcctl="$root/backend/cli/build/dcctl$exe"
rec="${HOME:?}/.devicechain/instances/$instance/instance.json"
python_image="python:3.12-slim@sha256:aa943ce411423c7582288f18707ff66eddcbaeb510502d747a72aeb34f30d159"
mosquitto_image="eclipse-mosquitto:2@sha256:860aeb5d63ce509508f6dcfb2bc8a1c1dd2bc60555b562b45ce90e52d8dabb0f"

# Reuse the existing curl pin and output scrubbing conventions.
# shellcheck source=lib/area-rig.sh
source "$root/hack/lib/area-rig.sh"
k() { MSYS_NO_PATHCONV=1 kubectl --kubeconfig "$kubeconfig" --context "$context" "$@"; }
ns() { k -n "$namespace" "$@"; }
cluster_uid() { k --request-timeout=10s get ns kube-system -o jsonpath='{.metadata.uid}'; }
cluster_exists() { grep -Fxq -- "$cluster" <<<"$1"; }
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
              from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

              class Sink(BaseHTTPRequestHandler):
                  def log_message(self, *_):
                      pass

                  def do_GET(self):
                      if self.path == "/readyz":
                          self.send_response(200)
                          self.end_headers()
                      else:
                          self.receive()

                  def receive(self):
                      size = int(self.headers.get("Content-Length", "0"))
                      if not 0 <= size <= 1024 * 1024:
                          self.send_error(413)
                          return
                      body = self.rfile.read(size)
                      print(json.dumps({"method": self.command, "path": self.path,
                                        "body": body.decode(errors="replace")}))
                      self.send_response(500 if self.path.startswith("/ai/") else 200)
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

cmd_up() {
  local tool clusters uid commit tag ip rc=0 attempt
  for tool in kind kubectl docker jq ko go make git; do need "$tool"; done
  commit="$(head_commit)"
  [[ -z "$(git -C "$root" status --porcelain --untracked-files=all -- backend deploy go.work go.work.sum)" ]] ||
    fail 'commit the instance build inputs before bringing up this rig'
  clusters="$(kind get clusters)"
  if cluster_exists "$clusters"; then
    own_cluster
    if k get ns "$namespace" >/dev/null 2>&1; then
      own_instance
      [[ -s "$state/image-tag" && -s "$state/commit" && "$(cat "$state/commit")" == "$commit" ]] ||
        fail 'existing instance is incomplete or belongs to another commit; use down then up'
      green "$instance already built from $commit"
      return
    fi
  else
    [[ ! -e "$rec" ]] || fail "dcctl already has a record for $instance; pick another instance name"
    cat >"$state/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://kind-registry:5000"]
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 443
        hostPort: $https_port
        listenAddress: "127.0.0.1"
EOF
    kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config "$(winpath "$state/kind.yaml")" --wait 120s
    uid="$(cluster_uid)"
    [[ -n "$uid" ]] || fail 'cannot identify the new cluster'
    printf '%s\n' "$uid" >"$state/cluster-uid"
  fi
  [[ ! -e "$rec" ]] || fail "dcctl already has a record for $instance"
  make -C "$(winpath "$root/backend/cli")" build >/dev/null
  tag="tc-${commit:0:8}-$(date -u +%Y%m%dT%H%M%SZ)"
  "$dcctl" install local --yes --cluster "$cluster" --no-monitoring --build --version "$tag" 2>&1 | scrub
  deploy_sink
  ip="$(k -n tokceil-sink get svc echo -o jsonpath='{.spec.clusterIP}')"
  [[ "$ip" =~ ^[0-9]+(\.[0-9]+){3}$ ]] || fail 'sink Service has no IPv4 ClusterIP'

  sed "s|@IMAGE@|$mosquitto_image|" "$root/hack/conformance/mosquitto.yaml" | k apply -f -
  k -n conformance-broker rollout status deployment/mosquitto --timeout=180s
  cat >"$state/sparkplug.json" <<'EOF'
[{"tenant":"tokceil","hostId":"tokceil-host","broker":{"url":"tcp://mosquitto.conformance-broker.svc.cluster.local:1883"},
  "groups":["tokceil"],"deviceTypeToken":"tokceil-type","autoRegister":true,
  "commands":{"enabled":true,"hostRole":"primary","writableMetrics":["Outputs/*"]}}]
EOF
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
EOF
  for attempt in 1 2; do
    rc=0
    "$dcctl" bootstrap local "$instance" --yes --no-escrow --cluster "$cluster" --host "$instance.devicechain.test" \
      --build --version "$tag" --profile full --enable-area lwm2m-ingest,sparkplug-ingest,ai-inference,outbound-connectors \
      --values "$(winpath "$state/values.yaml")" --sparkplug-source "$(winpath "$state/sparkplug.json")" \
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

cmd_down() {
  local clusters
  need kind; need kubectl; need jq
  clusters="$(kind get clusters)"
  if cluster_exists "$clusters"; then
    own_cluster
    if [[ -f "$rec" ]]; then
      own_instance
      [[ -x "$dcctl" ]] || fail 'built dcctl is required to destroy the instance'
      "$dcctl" destroy local "$instance" --yes 2>&1 | scrub
    fi
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
  fi
  rm -f "$state/cluster-uid" "$state/kubeconfig" "$state/commit" "$state/image-tag"
  green 'cluster removed'
}

out="" sites="" area_json="" batch_root="" leg_start="" sampler_pid="" probe_job="" scaled_from=""
judged_status=""

cleanup() {
  local rc=$?
  if [[ -n "$sampler_pid" ]]; then
    touch "$batch_root/stop"
    wait "$sampler_pid" || rc=1
  fi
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

prepare() {
  local tool commit tag
  for tool in kubectl jq python3 git go; do need "$tool"; done
  own_cluster
  own_instance
  commit="$(head_commit)"
  [[ -s "$state/image-tag" && -s "$state/commit" && "$(cat "$state/commit")" == "$commit" ]] ||
    fail 'instance build does not match HEAD; use down then up'
  [[ -z "$(git -C "$root" status --porcelain --untracked-files=all -- backend deploy go.work go.work.sum)" ]] ||
    fail 'instance build inputs differ from HEAD'
  out="$(mktemp -d "$state/run.XXXXXX")"
  sites="$out/sites.json"
  trap cleanup EXIT
  trap 'exit 1' INT TERM
  (cd "$root/backend/core" && DC_MINT_SITES_OUT="$(winpath "$sites")" go test ./test -run '^TestServiceMintSitesDump$' -count=1)
  area_json="$(jq -ce 'map(.caller) | unique | select(length > 0) | . + ["automation", "mcp"]' "$sites")"
  tag="$(cat "$state/image-tag")"
  ns get deploy -o json | jq -e --argjson areas "$area_json" --arg tag "$tag" '
    .items as $deployments |
    all($areas[]; . as $area | any($deployments[]; .metadata.name == $area and
      any(.spec.template.spec.containers[]; .name == $area and (.image | split("@")[0] | endswith(":" + $tag)))))
  ' >/dev/null || fail 'caller deployments do not match the rig build'
}

timestamp() { jq -n 'now'; }

scrape() {
  local dir pods pod name port current uid restarts area
  dir="$(mktemp -d "$batch_root/batch.XXXXXX")"
  ns --request-timeout=10s get pods -l "devicechain.io/instance=$instance" -o json |
    jq --argjson areas "$area_json" '
      .items |= map(select(.metadata.labels["devicechain.io/functional-area"] as $a | $areas | index($a)))
    ' \
      >"$dir/pods.json"
  pods="$(pod_list "$dir/pods.json")"
  while IFS= read -r pod; do
    [[ -n "$pod" ]] || continue
    name="$(jq -er '.pod' <<<"$pod")"
    port="$(jq -er '.port' <<<"$pod")"
    if ! k --request-timeout=10s get --raw "/api/v1/namespaces/$namespace/pods/$name:$port/proxy/metrics" >"$dir/$name.prom"; then
      # A rollout can retire or restart the workload between listing and proxying.
      # Retain every successful scrape. The judge checks for missing deltas.
      current="$(ns --request-timeout=10s get pod "$name" --ignore-not-found -o json)"
      uid="$(jq -er '.uid' <<<"$pod")"
      restarts="$(jq -er '.restarts' <<<"$pod")"
      area="$(jq -er '.area' <<<"$pod")"
      if [[ -n "$current" ]] && jq -e --arg uid "$uid" --arg area "$area" --argjson restarts "$restarts" '
        .metadata.uid == $uid and .metadata.deletionTimestamp == null and
        any(.status.containerStatuses[]; .name == $area and .state.running != null and .restartCount == $restarts)
      ' <<<"$current" >/dev/null; then
        fail "metrics scrape failed for running pod $name"
      fi
      jq --arg name "$name" 'del(.items[] | select(.metadata.name == $name))' "$dir/pods.json" >"$dir/current.json"
      mv "$dir/current.json" "$dir/pods.json"
      printf 'Pod changed during scrape: %s\n' "$name" >&2
    fi
  done <<<"$pods"
  timestamp >"$dir/at"
  printf '%s\n' "$dir"
}

begin_record() {
  batch_root="$out/$1"
  mkdir "$batch_root"
  leg_start="$(timestamp)"
}

start_sampler() {
  rm -f "$batch_root/stop"
  (
    while [[ ! -e "$batch_root/stop" ]]; do
      scrape >/dev/null
      if [[ ! -e "$batch_root/stop" ]]; then sleep "$interval"; fi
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
  write_record "$1" fresh "$leg_start" "$batch_root"/batch.*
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
  local subject="$1" authority="$2" secret_name port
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
      containers:
        - name: probe
          image: $AREA_RIG_CURL_IMAGE
          command: [sh, -ec]
          args:
            - |
              status=\$(curl --silent --show-error --max-time 15 --output /dev/null --write-out '%{http_code}' \
                --header @/probe/header --header 'Content-Type: application/json' \
                --data '{"subject":"$subject","authorities":["$authority"]}' \
                'http://user-management:$port/auth/service-token')
              printf 'HTTP %s\n' "\$status"
              test "\$status" = 200
          volumeMounts: [{name: header, mountPath: /probe, readOnly: true}]
EOF
  ns wait --for=condition=complete "job/$probe_job" --timeout=130s >/dev/null
  [[ "$(ns logs "job/$probe_job" -c probe)" == 'HTTP 200' ]] || fail 'mint probe did not measure HTTP 200'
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
  begin_record N4
  scrape >/dev/null
  start_sampler
  restart_callers update-management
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
  stage_begin 'N5 drop final scrape from a retired user-management pod'
  begin_record N5
  before="$(scrape)"
  mint_probe event-sources device:write n5
  after="$(scrape)"
  at="$(cat "$after/at")"
  retired="$(pod_list "$after/pods.json" | jq -ers '[.[] | select(.area == "user-management")] |
    if length == 1 then .[0].uid else error("N5 requires one user-management pod") end')"
  ns rollout restart deploy/user-management
  ns rollout status deploy/user-management --timeout=300s
  local old_pod
  old_pod="$(pod_list "$after/pods.json" | jq -er --arg uid "$retired" 'select(.uid == $uid) | .pod')"
  if [[ -n "$(ns get pod "$old_pod" --ignore-not-found -o name)" ]]; then
    ns wait --for=delete "pod/$old_pod" --timeout=120s
  fi
  scrape >/dev/null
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
  expect_red N5 GAP "$dropped" "$exempt" "$mismatch"
}

restart_callers() {
  local excluded="${1:-}" names name
  local -a targets=()
  names="$(jq -er --arg excluded "$excluded" 'map(.caller) | unique | .[] | select(. != $excluded)' "$sites")"
  while IFS= read -r name; do targets+=("deploy/$name"); done <<<"$names"
  ns rollout restart "${targets[@]}"
  for name in "${targets[@]}"; do ns rollout status "$name" --timeout=300s; done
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

driver_s5() { echo 'TODO S5 default-profile drivers and fixtures (skipped)'; }
driver_s6() { echo 'TODO S6 opt-in drivers and fixtures (skipped)'; }

cmd_run() {
  local rc=0
  prepare
  live_controls
  stage_begin 'fresh observe'
  begin_record fresh
  scrape >/dev/null
  start_sampler
  restart_callers
  stop_sampler
  scrape >/dev/null
  start_sampler
  driver_s5
  driver_s6
  stop_sampler
  scrape >/dev/null
  finish_record "$out/fresh.json"
  echo 'TODO refresh leg waits for S5/S6 drivers (skipped)'
  printf 'Evidence %s\n' "$out"
  judge_run "$out/fresh.json" "$out/record.json" "$sites" "$exempt" || rc=$?
  judged_status="$rc"
  return "$rc"
}

case "$1" in
  up) cmd_up ;;
  down) cmd_down ;;
  controls) prepare; live_controls; printf 'TOKCEIL RIG CONTROLS PASS\nEvidence %s\n' "$out" ;;
  run) cmd_run ;;
  all) cmd_up; cmd_run ;;
esac
