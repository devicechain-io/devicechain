#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Run during a v1.17 -> v1.18 rollout with the scope rule set to enforce. Both
# named pods must be Ready in the same instance. Supply a test service-account
# secret on stdin and an allowed resource as an argument.
# Usage: bash hack/oauth-scope-rollout-test.sh CONTEXT NAMESPACE OLD_POD NEW_POD RESOURCE CLIENT_ID
set -euo pipefail

if [[ $# != 6 ]]; then
  echo "Usage: $0 CONTEXT NAMESPACE OLD_POD NEW_POD RESOURCE CLIENT_ID" >&2
  exit 2
fi
kube=(kubectl --context "$1" --namespace "$2")
old=$3 new=$4 resource=$5 client_id=$6
IFS= read -r secret || [[ -n "$secret" ]]
[[ -n "$secret" ]]
authorization=$(printf '%s:%s' "$client_id" "$secret" | base64 | tr -d '\r\n')
unset secret

tmp=$(mktemp -d)
pids=()
cleanup() {
  local pid
  for pid in "${pids[@]}"; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  rm -f -- "$tmp"/*
  rmdir "$tmp"
}
trap cleanup EXIT

snapshot() {
  "${kube[@]}" get pod "$old" "$new" -o json | jq -er --arg old "$old" --arg new "$new" '
    def serving($name; $tag):
      .items[] | select(.metadata.name == $name and .metadata.deletionTimestamp == null)
      | select(.metadata.labels["devicechain.io/functional-area"] == "user-management")
      | select(any(.status.conditions[]; .type == "Ready" and .status == "True"))
      | {uid: .metadata.uid, instance: .metadata.labels["devicechain.io/instance"],
         port: (.spec.containers[] | select(.image | test($tag))
               | .ports[] | select(.name == "graphql") | .containerPort)};
    serving($old; "/user-management:v?1\\.17\\.[0-9]+([@-]|$)") as $oldPod
    | serving($new; "/user-management:v?1\\.18\\.[0-9]+([@-]|$)") as $newPod
    | select($oldPod.instance != null and $oldPod.instance == $newPod.instance)
    | [$oldPod.uid, $newPod.uid, $oldPod.port, $newPod.port] | @tsv'
}

start_forward() {
  local pod=$1 port=$2 log=$3
  "${kube[@]}" port-forward --address 127.0.0.1 "pod/$pod" ":$port" >"$log" 2>&1 &
  pids+=("$!")
}

forward_port() {
  local log=$1 port i
  for ((i = 0; i < 100; i++)); do
    port=$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> .*/\1/p' "$log")
    if [[ -n "$port" ]]; then
      printf '%s\n' "$port"
      return
    fi
    sleep 0.1
  done
  cat "$log" >&2
  return 1
}

request_token() {
  local port=$1
  shift
  printf 'Authorization: Basic %s\n' "$authorization" | curl --silent --show-error --max-time 10 \
    --noproxy '*' --header @- --output "$tmp/response" --write-out '%{http_code}' \
    --data grant_type=client_credentials --data-urlencode "resource=$resource" "$@" \
    "http://127.0.0.1:$port/oauth/token"
}

before=$(snapshot) || { echo 'Need two Ready user-management pods from v1.17 and v1.18 in one instance' >&2; exit 1; }
read -r -a pod_snapshot <<<"$before"
start_forward "$old" "${pod_snapshot[2]}" "$tmp/old"
start_forward "$new" "${pod_snapshot[3]}" "$tmp/new"
old_port=$(forward_port "$tmp/old")
new_port=$(forward_port "$tmp/new")

status=$(request_token "$old_port")
if [[ "$status" != 200 ]] || ! jq -e '.access_token | strings | length > 0' "$tmp/response" >/dev/null; then
  echo "v1.17 should issue a token for the unscoped request (HTTP $status)" >&2
  exit 1
fi
status=$(request_token "$new_port")
if [[ "$status" != 400 ]] || ! jq -e '.error == "invalid_scope" and (.access_token // "") == ""' "$tmp/response" >/dev/null; then
  echo "v1.18 should refuse the same request with invalid_scope (HTTP $status)" >&2
  exit 1
fi
status=$(request_token "$new_port" --data-urlencode 'scope=read-only')
if [[ "$status" != 200 ]] || ! jq -e '.access_token | strings | length > 0' "$tmp/response" >/dev/null; then
  echo "v1.18 should issue a token once the request carries a scope (HTTP $status)" >&2
  exit 1
fi
after=$(snapshot)
[[ "$after" == "$before" ]] || { echo 'The two Ready pods changed during the probe' >&2; exit 1; }
echo 'Both pods served the documented results during the overlap'
