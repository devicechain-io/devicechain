#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# bash hack/bulk-change-f6l.sh --self-test | kind OUT | gke OUT
# Run on a fresh isolated A/B rig BEFORE raising the writer floor. The runner
# supplies the candidate instance, an idle entitled tenant (apiprobe receipt),
# and a group of 100k devices declaring the same STRING key. Use a separate
# fixture per round. Never pass a shared cluster or an ambient kubeconfig.
# `apiprobe bulkchange f6l-fixture --tenant <fresh> --instance I --receipt R --env E`
# provisions that tenant, tier, key and group and writes F6L_RECEIPT/GROUP/KEY to E.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
probe="${F6L_PROBE:-apiprobe}"
die() { echo "F6-L: $*" >&2; exit 1; }

# Send each defect through the actual CLI. In particular 120k attempts in
# 334 seconds would pass at 359/s, but the committed 100k must fail.
judge() { "$probe" bulkchange f6l --phase judge --dir "$out" --mqtt-rate "$mqtt"; }
self_test() {
  out="$(mktemp -d)"
  trap 'rm -rf -- "$out"' EXIT
  mqtt=1000
  mkdir -p "$out"/{baseline,treatment}/raw
  local base="$out/baseline/raw/report-mqtt.json" load="$out/treatment/raw/report-mqtt.json"
  local good='{"Token":"gate","Targets":100000,"Committed":100000,"SealNS":59999999999,"PostNS":333333333333}'
  echo '{"tenant":"mqtt","transport":{"qos":1},"drive":{"targetRatePerSec":1000,"holdSeconds":600,"pubacked":600000,"ackLatency":{"count":600000,"p99Ms":100}}}' >"$base"
  plant() {
    local reason="$1" change="$2" latency="$3"
    jq "$change" <<<"$good" >"$out/change.json"
    jq "$latency" "$base" >"$load"
    if judge >"$out/result" 2>&1 || ! grep -Fq "$reason" "$out/result"; then
      cat "$out/result" >&2
      die "control did not fail for $reason"
    fi
    echo "KILLED $reason"
  }
  echo "$good" >"$out/change.json"
  jq '.drive.ackLatency.p99Ms=110' "$base" >"$load"
  judge
  plant 'seal time' '.SealNS=60000000000' .
  plant 'committed posts' '.PostNS=334000000000 | .Attempts=120000' .
  plant 'missing targets' '.Targets-=1' .
  plant 'PUBACK regression' . '.drive.ackLatency.p99Ms=110.01'
  plant 'missing PUBACK samples' . 'del(.drive.ackLatency.count)'
}

case "${1:-}" in
  --self-test) self_test; exit ;;
  kind|gke) platform="$1" ;;
  *) die "expected --self-test or kind|gke OUT" ;;
esac
out="${2:?fresh evidence directory required}"
mkdir -m 700 "$out"
: "${F6L_KUBECONFIG:?}" "${F6L_NAMESPACE:?}" "${F6L_INSTANCE:?}" "${F6L_SERVER:?}" "${F6L_RECEIPT:?}"
: "${F6L_GROUP:?}" "${F6L_KEY:?}" "${F6L_BIN_DIR:?}" "${F6L_IMAGE:?}" "${F6L_PREVIOUS:?}"
mqtt=1000 http=500
k() { kubectl --kubeconfig "$F6L_KUBECONFIG" -n "$F6L_NAMESPACE" "$@"; }
nodes="$(k get nodes -o json)"
if [[ $platform == gke ]]; then
  jq -e '(.items|length)>0 and all(.items[]; .metadata.labels["cloud.google.com/gke-nodepool"] != null)' <<<"$nodes" >/dev/null
  # Release engineering supplies the currently supported profile. Never
  # silently substitute the much smaller local A/B defaults on GKE.
  mqtt="${F6L_SUPPORTED_MQTT:?}" http="${F6L_SUPPORTED_HTTP:?}"
  [[ $mqtt =~ ^[1-9][0-9]*$ && $http =~ ^(0|[1-9][0-9]*)$ ]] && ((http % 5 == 0)) || die "invalid ingest profile"
else
  jq -e '(.items|length)>0 and all(.items[]; .spec.providerID | startswith("kind://"))' <<<"$nodes" >/dev/null
fi

selector=devicechain.io/functional-area=device-management
token="f6l-$(date +%s)-$$"
old="" forward="" perf=""
cleanup() {
  if [[ -n $perf ]]; then kill "$perf" 2>/dev/null || true; fi
  if [[ -n $forward ]]; then kill "$forward" 2>/dev/null || true; fi
  if [[ -n $old ]]; then k delete deployment "$old" --ignore-not-found; fi
}
trap cleanup EXIT
# As in upgrade-rig oldpods, keep the labels selected by network policy,
# but give the previous writer its own deployment and unique selector.
[[ $F6L_PREVIOUS =~ :v?1\.16\.[0-9]+$ && $F6L_IMAGE != "$F6L_PREVIOUS" ]] || die "need a v1.16 release and a distinct candidate"
live="$(k get deployment -l "$selector" -o json | jq -e --arg image "$F6L_IMAGE" '
  select((.items|length)==1) | .items[0] | select(.spec.template.spec.containers[0].image==$image)')"
jq --arg name "$token" --arg prev "$F6L_PREVIOUS" '
  {apiVersion:"apps/v1",kind:"Deployment",metadata:{name:$name},spec:{
    replicas:1,selector:{matchLabels:{"devicechain.io/oldpod":$name}},template:.spec.template}}
  | .spec.template.metadata.labels["devicechain.io/oldpod"]=$name
  | .spec.template.spec.containers[0].image=$prev' <<<"$live" | k create -f -
old="$token"
k rollout status "deployment/$old" --timeout=180s
candidate="$(k get pod -l "$selector" -o json | jq -er --arg image "$F6L_IMAGE" '
  first(.items[] | select(.spec.containers[0].image==$image and .status.containerStatuses[0].ready) | .metadata.name)')"
k port-forward "pod/$candidate" :8080 --address 127.0.0.1 >"$out/forward.log" 2>&1 &
forward=$!
for _ in {1..30}; do
  grep -q 'Forwarding from' "$out/forward.log" && break
  sleep 1
done
port="$(sed -n 's/^Forwarding from 127.0.0.1:\([0-9]*\) .*/\1/p' "$out/forward.log")"
api=(--server "$F6L_SERVER" --scheme "${F6L_SCHEME:-https}" --receipt "$F6L_RECEIPT" --url "http://127.0.0.1:${port:?}/graphql")
phase() { "$probe" bulkchange f6l "${api[@]}" --token "$token" --phase "$@"; }
phase overlap >"$out/overlap.json"
k get pod -l "devicechain.io/oldpod=$old" -o json | jq -e --arg prev "$F6L_PREVIOUS" '
  .items[0] | select(.spec.containers[0].image==$prev and .status.containerStatuses[0].ready)
  | {previous:.spec.containers[0].image,uid:.metadata.uid}' >"$out/previous.json"
k delete deployment "$old" --cascade=foreground --wait --timeout=180s
old=""
k get pod -l "$selector" -o json | jq -e --arg image "$F6L_IMAGE" '
  select((.items|length)>0 and all(.items[]; .spec.containers[0].image==$image and .status.containerStatuses[0].ready))
  | {candidate:$image,pods:[.items[].metadata.uid]}' >"$out/converged.json"
# Pod termination precedes writer convergence. Reuse the same snapshot
# token if the response was lost. Never proceed on a timeout.
for attempt in {1..30}; do
  if phase capture --group "$F6L_GROUP" >"$out/snapshot.json"; then break; fi
  if ((attempt == 30)); then die "no activated 100k snapshot after convergence"; fi
  sleep 5
done

arm() {
  bash "$root/hack/perf-ab.sh" --arm "$1" --out "$out" --kubeconfig "$F6L_KUBECONFIG" \
    --namespace "$F6L_NAMESPACE" --instance "$F6L_INSTANCE" --bin-dir "$F6L_BIN_DIR" \
    --console-host "$F6L_SERVER" --sim-prefix f6l --mqtt-rate "$mqtt" --http-rate "$http" --duration 420
}
arm baseline
arm treatment >"$out/treatment.log" 2>&1 &
perf=$!
until grep -Fxq 'perf-ab: window open' "$out/treatment.log"; do
  kill -0 "$perf" || die "ingest stopped before measurement"
  sleep 1
done
timeout 419 "$probe" bulkchange f6l "${api[@]}" --phase run --key "$F6L_KEY" --token "$token" >"$out/change.json"
wait "$perf"
perf=""
for side in baseline treatment; do
  jq -e --argjson m "$mqtt" --argjson h "$http" '
    .verdict.passed and (.excluded|not) and .meta.offeredMqtt==$m and .meta.offeredHttp==$h
    and .metrics["rate.achieved_eps"] >= 0.97*($m+$h)' "$out/$side/summary.json" >/dev/null
done
judge | tee "$out/verdict.json"
