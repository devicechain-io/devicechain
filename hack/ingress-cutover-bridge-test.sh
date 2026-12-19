#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run on a disposable local v1.18.0 instance with active ingress-nginx Ingresses,
# a Gateway, and HTTP enabled. Use a working kubeconfig and the v1.18.0 dcctl that
# installed the cluster. Changes the instance's HTTP host and drops its Ingresses.
# Usage: hack/ingress-cutover-bridge-test.sh <v1.18-dcctl> <context> <instance> <new-host>
set -euo pipefail

if [[ $# != 4 ]]; then
  echo "usage: $0 <v1.18-dcctl> <context> <instance> <new-host>" >&2
  exit 2
fi
dcctl=$1 context=$2 instance=$3 host=$4
namespace=dci-$instance
kube=(kubectl --context "$context")
upgrade=("$dcctl" upgrade local "$instance" --kube-context "$context")

version=$("$dcctl" version)
grep -Eq '(^|[[:space:]])v?1\.18\.0([[:space:]]|$)' <<<"$version"
old_host=$("${kube[@]}" get "instances.core.devicechain.io/$instance" -o jsonpath='{.spec.host}')
[[ -n "$old_host" && "$old_host" != "$host" ]]
[[ -n "$("${kube[@]}" -n "$namespace" get ingress -o name)" ]]

patch=$(jq -n --arg host "$host" '{spec:{host:$host}}')
"${kube[@]}" patch "instances.core.devicechain.io/$instance" --type merge -p "$patch"
"${upgrade[@]}" --ingress-controller auto
[[ -n "$("${kube[@]}" -n "$namespace" get ingress -o name)" ]]
# The retained Ingresses carry the NEW host too: the first upgrade changed it everywhere, so the drop
# below hands a host that already answers on the Gateway to the Gateway alone.
"${kube[@]}" -n "$namespace" get ingress -o json | jq -e --arg host "$host" \
  '(.items | length > 0) and all(.items[]; (.spec.rules | length > 0) and all(.spec.rules[]; .host == $host))' >/dev/null

"${kube[@]}" -n "$namespace" wait --timeout=120s --for=condition=Programmed gateway/devicechain
[[ "$("${kube[@]}" -n "$namespace" get gateway devicechain -o jsonpath='{.spec.listeners[?(@.name=="http")].hostname}')" == "$host" ]]
routes=$("${kube[@]}" -n "$namespace" get httproute -o name)
[[ -n "$routes" ]]
while IFS= read -r route; do
  "${kube[@]}" -n "$namespace" wait --timeout=120s \
    --for='jsonpath={.status.parents[?(@.parentRef.name=="devicechain")].conditions[?(@.type=="Accepted")].status}=True' "$route"
done <<< "$routes"
"${kube[@]}" -n "$namespace" get httproute -o json | jq -e --arg host "$host" \
  '(.items | length > 0) and all(.items[]; .spec.hostnames == [$host])' >/dev/null

"${upgrade[@]}" --drop-legacy-ingress
[[ -z "$("${kube[@]}" -n "$namespace" get ingress -o name)" ]]
[[ "$("${kube[@]}" -n "$namespace" get gateway devicechain -o jsonpath='{.spec.listeners[?(@.name=="http")].hostname}')" == "$host" ]]
echo "v1.18 changed the host before dropping the Ingresses"
