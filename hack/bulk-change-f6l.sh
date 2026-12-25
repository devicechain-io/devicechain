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

# Only a finished bundle has a manifest. Hash the original files without
# rewriting them, including both reports when HTTP load is enabled.
seal() {
  local files=(overlap.json snapshot.json change.json pods-overlap.json converged.json finished.json)
  local side request_hash
  for side in baseline treatment; do
    files+=("$side/summary.json" "$side/raw/report-mqtt.json")
    if ((http > 0)); then files+=("$side/raw/report-http.json"); fi
  done
  request_hash="$(sha256sum <"$request")"
  (cd "$out" && sha256sum "${files[@]}") | jq -Rn --arg req "${request_hash%% *}" '
    [inputs | split("  ") | {key:.[1],value:.[0]}] | from_entries + {request:$req}' >"$out/manifest.tmp"
  mv "$out/manifest.tmp" "$out/manifest.json"
}

judge() { "$probe" bulkchange f6l --phase judge --dir "$out" --expect "$request"; }

self_test() {
  local revision candidate previous side start drive p99 mismatch
  self_tmp="$(mktemp -d)"
  trap 'rm -rf -- "$self_tmp"' EXIT
  out="$self_tmp/evidence" request="$self_tmp/request.json" http=0
  revision="$("$probe" bulkchange f6l --phase revision)"
  mismatch="$("$probe" codes | sed -n 's/^APIPROBE_EXIT_MISMATCH=//p')"
  [[ $mismatch =~ ^[1-9][0-9]*$ ]] || die "missing apiprobe mismatch exit code"
  candidate="sha256:$(printf '%064d' 1)" previous="sha256:$(printf '%064d' 2)"
  mkdir -p "$out"/{baseline,treatment}/raw
  local load="$out/treatment/raw/report-mqtt.json"
  local good='{"Token":"gate","Targets":100000,"Committed":100000,"SealNS":59999999999,"PostNS":333333333333,"Key":"mode","ContractDigest":"sealed","MaxPostsPerSecond":400,"SettleDeadlineSeconds":3600,"StartedAt":"1970-01-01T00:13:21Z","PostedAt":"1970-01-01T00:20:00Z"}'
  jq -n --arg commit "$revision" --arg c "$candidate" --arg p "$previous" '
    {commit:$commit, runID:"gate", platform:"gke", namespace:"dci-test", context:"test", key:"mode",
     image:"dm:new", imageDigest:$c, previous:"dm:v1.18.0", previousDigest:$p, mqtt:1000, http:0, durationSeconds:420, issuedUnix:1}' >"$request"
  echo '{"startActivated":false}' >"$out/overlap.json"
  echo '{"token":"gate-snap","complete":true,"deviceCount":100000}' >"$out/snapshot.json"
  jq -n --arg d "$candidate" '[{uid:"new",image:"dm:new",imageID:$d,ready:true,restarts:0,forwarded:true}]' >"$out/converged.json"
  cp "$out/converged.json" "$out/finished.json"
  jq --arg d "$previous" '. + [{uid:"old",image:"dm:v1.18.0",imageID:$d,ready:true,restarts:0,previous:true}]' "$out/converged.json" >"$out/pods-overlap.json"
  for side in baseline treatment; do
    start=100 drive=10 p99=100
    if [[ $side == treatment ]]; then start=800 drive=700 p99=110; fi
    jq -n --arg arm "$side" --argjson start "$start" '
      {meta:{arm:$arm,namespace:"dci-test",context:"test",windowStartUnix:$start,durationS:420,offeredMqtt:1000,offeredHttp:0},
       verdict:{passed:true},excluded:null,metrics:{"rate.achieved_eps":1000}}' >"$out/$side/summary.json"
    jq -n --argjson drive "$drive" --argjson p99 "$p99" '
      {tenant:"mqtt",startedAt:($drive|todate),finishedAt:(($drive+650)|todate),invariants:[{name:"puback-durability",passed:true}],
       transport:{qos:1},drive:{targetRatePerSec:1000,holdSeconds:600,pubacked:600000,ackLatency:{count:600000,p99Ms:$p99}}}' >"$out/$side/raw/report-mqtt.json"
  done
  cp "$load" "$self_tmp/load.json"
  plant() {
    local reason="$1" change="$2" latency="$3"
    jq "$change" <<<"$good" >"$out/change.json"
    jq "$latency" "$self_tmp/load.json" >"$load"
    seal
    rejected "$reason"
  }
  rejected() {
    local reason="$1" rc=0
    judge >"$out/result" 2>&1 || rc=$?
    if [[ $rc != "$mismatch" ]] || ! grep -Fq "$reason" "$out/result"; then
      cat "$out/result" >&2
      die "control did not fail for $reason"
    fi
    echo "KILLED $reason"
  }
  echo "$good" >"$out/change.json"
  seal
  judge
  plant 'seal time' '.SealNS=60000000000' .
  plant 'committed posts' '.PostNS=334000000000 | .Attempts=120000' .
  plant 'missing targets' '.Targets-=1' .
  plant 'PUBACK regression' . '.drive.ackLatency.p99Ms=110.01'
  plant 'missing PUBACK samples' . 'del(.drive.ackLatency.count)'
  echo "$good" >"$out/change.json"
  cp "$self_tmp/load.json" "$load"
  cp "$out/pods-overlap.json" "$self_tmp/overlap.json"
  jq --arg d "$candidate" '.[1].imageID=$d' "$self_tmp/overlap.json" >"$out/pods-overlap.json"
  seal
  rejected 'wrong build'
  cp "$self_tmp/overlap.json" "$out/pods-overlap.json"
  jq --arg d "$previous" '.[0].imageID=$d' "$out/converged.json" >"$out/finished.json"
  seal
  rejected 'wrong build'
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
: "${F6L_COMMIT:?}" "${F6L_IMAGE_DIGEST:?}" "${F6L_PREVIOUS_DIGEST:?}"
[[ $("$probe" bulkchange f6l --phase revision) == "$F6L_COMMIT" ]] || die "wrong build: apiprobe revision differs from F6L_COMMIT"
[[ $F6L_IMAGE_DIGEST =~ ^sha256:[0-9a-f]{64}$ && $F6L_PREVIOUS_DIGEST =~ ^sha256:[0-9a-f]{64}$ &&
   $F6L_IMAGE_DIGEST != "$F6L_PREVIOUS_DIGEST" ]] || die "need distinct expected runtime image digests"
# Candidate jobs supply both verified indexes. Nightly and dispatch preserve
# their local fixture inputs when there is no stamped candidate session.
if [[ -n "${F6L_WRITER_REF:-}${F6L_BRIDGE_WRITER_REF:-}" ]]; then
  [[ "${F6L_WRITER_REF:?}" != "${F6L_BRIDGE_WRITER_REF:?}" ]] || die "candidate and bridge writer indexes must differ"
  bash "$root/hack/stamped-candidate.sh" writer "${F6L_WRITER_REF:?}" "$F6L_IMAGE_DIGEST"
  bash "$root/hack/stamped-candidate.sh" writer "${F6L_BRIDGE_WRITER_REF:?}" "$F6L_PREVIOUS_DIGEST"
fi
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
token="f6l-$(openssl rand -hex 12)"
context="$(k config current-context)"
duration=420
request="$out.request.json"
# Keep the request separately from observed evidence. Never derive the
# expected digests from the pods being measured or overwrite a prior request.
(set -o noclobber; jq -n --arg run "$token" --arg commit "$F6L_COMMIT" --arg platform "$platform" \
  --arg namespace "$F6L_NAMESPACE" --arg context "$context" --arg key "$F6L_KEY" \
  --arg image "$F6L_IMAGE" --arg digest "$F6L_IMAGE_DIGEST" --arg previous "$F6L_PREVIOUS" --arg prevDigest "$F6L_PREVIOUS_DIGEST" \
  --argjson mqtt "$mqtt" --argjson http "$http" --argjson duration "$duration" --argjson issued "$(date -u +%s)" '
  {runID:$run,commit:$commit,platform:$platform,namespace:$namespace,context:$context,key:$key,
   image:$image,imageDigest:$digest,previous:$previous,previousDigest:$prevDigest,
   mqtt:$mqtt,http:$http,durationSeconds:$duration,issuedUnix:$issued}' >"$request")
old="" forward="" perf=""
cleanup() {
  if [[ -n $perf ]]; then kill "$perf" 2>/dev/null || true; fi
  if [[ -n $forward ]]; then kill "$forward" 2>/dev/null || true; fi
  if [[ -n $old ]]; then k delete deployment "$old" --ignore-not-found; fi
}
trap cleanup EXIT
# As in upgrade-rig oldpods, keep the labels selected by network policy,
# but give the previous writer its own deployment and unique selector.
[[ $F6L_PREVIOUS =~ :v?1\.18\.(0|[1-9][0-9]*)$ && $F6L_IMAGE != "$F6L_PREVIOUS" ]] || die "need a v1.18 release and a distinct candidate"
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
pods() {
  k get pods -l "$selector" -o json | jq --arg candidate "$candidate" --arg token "$token" '
    [.items[] | .spec.containers[0] as $app | [.status.containerStatuses[]? | select(.name==$app.name)][0] as $status
      | {uid:.metadata.uid, image:$app.image,
      imageID:$status.imageID, ready:($status.ready and .metadata.deletionTimestamp == null),
      restarts:$status.restartCount, forwarded:(.metadata.name==$candidate),
      previous:(.metadata.labels["devicechain.io/oldpod"]==$token)}]'
}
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
pods >"$out/pods-overlap.json"
k delete deployment "$old" --cascade=foreground --wait --timeout=180s
old=""
pods >"$out/converged.json"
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
    --console-host "$F6L_SERVER" --sim-prefix f6l --mqtt-rate "$mqtt" --http-rate "$http" --duration "$duration"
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
pods >"$out/finished.json"
seal
if verdict="$(judge 2>"$out/judge.log")"; then
  printf '%s\n' "$verdict" | tee "$out/verdict.json"
else
  cat "$out/judge.log" >&2
  die "judge rejected $out"
fi
