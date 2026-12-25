#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

fail() { echo "Instance storage rewrite: $*" >&2; exit 1; }
judge() { jq -e -f hack/lib/instance-storage-rewrite.jq "$1" >/dev/null; }
plant_loss() { jq 'del(.after.objects[1])' "$1" >"$2"; }

check_evidence() {
  local evidence="$1" control="$2"
  judge "$evidence"
  plant_loss "$evidence" "$control"
  local rc=0
  judge "$control" 2>"$control.log" || rc=$?
  [[ "$rc" == 5 ]] && grep -Eq 'jq: error .*: INSTANCE_STORAGE_OBJECTS_CHANGED$' "$control.log" ||
    fail "the missing-Instance control was inconclusive"
  echo 'KILLED INSTANCE_STORAGE_OBJECTS_CHANGED'
}

selftest() (
  local tmp good=hack/testdata/instance-storage-rewrite.json defect
  tmp="$(mktemp -d)"
  trap 'rm -rf -- "$tmp"' EXIT
  check_evidence "$good" "$tmp/missing.json"
  for defect in '.cut.objects = .after.objects' '.cut.stored = ["v1"]' \
    '.after.checkpoint.rewriteID = "new-run"' '.after.objects[0].modRevision = 99' \
    '.after.objects[1].status = {}'; do
    jq "$defect" "$good" >"$tmp/defect.json"
    if judge "$tmp/defect.json" 2>/dev/null; then fail "accepted $defect"; fi
  done
  echo 'Instance storage rewrite recorded evidence passed'
)

# shellcheck source=hack/lib/instance-storage-receipt.sh
source "$root/hack/lib/instance-storage-receipt.sh"

k() { kubectl --context "$context" "$@"; }

capture() {
  local stage="$1" crd="$2" ns="$3" spec checkpoint='null'
  spec="$(k get crd "$crd" -o json | jq -ce \
    '{crdUID:.metadata.uid, generation:.metadata.generation,
      storage:[.spec.versions[] | select(.storage) | .name], stored:(.status.storedVersions | sort)}')"
  if [[ "$stage" == cut || "$stage" == after ]]; then
    checkpoint="$(k -n "$ns" get configmap dc-instance-storage-checkpoint -o json | jq -ce .data)"
  fi
  # API reads convert on the way out and cannot tell which version was stored.
  MSYS_NO_PATHCONV=1 instance_storage_etcd "$etcd" get "/registry/core.devicechain.io/instances/" \
    --prefix -w json |
    jq -e --argjson spec "$spec" --argjson cp "$checkpoint" '
      [.kvs[] | .mod_revision as $revision | (.value | @base64d | fromjson) + {modRevision:$revision}]
      | $spec + {checkpoint:$cp, objects:sort_by(.metadata.name)}' >"$work/$stage.json"
}

live() (
  local work="$1" cli="$2" cluster=dc-rc-storage-rewrite context=kind-dc-rc-storage-rewrite
  local crd=instances.core.devicechain.io beta=instances.v1beta1.core.devicechain.io
  local ns etcd name message clusters output='' rewrite_exit=0 resume_exit=0
  [[ "$work" == /* && -x "$cli" ]] || fail "need a fresh absolute evidence path and the stamped CLI"
  clusters="$(kind get clusters)"
  [[ -z "$clusters" ]] || fail "expected a clean kind runner"
  umask 077
  mkdir -m 700 "$work"
  export KUBECONFIG="$work/kubeconfig"
  trap 'kind delete cluster --name "$cluster"' EXIT
  kind create cluster --name "$cluster" --wait 120s
  ns="$(instance_storage_operator_namespace "$root")"
  k create namespace "$ns"
  k create -f backend/k8s/testdata/v1.15/core.devicechain.io_instances.yaml
  k wait --for=condition=Established --timeout=60s "crd/$crd"
  for name in a-rewrite b-rewrite; do
    jq -n --arg name "$name" --arg context "$context" \
      '{apiVersion:"core.devicechain.io/v1beta1",kind:"Instance",
        metadata:{name:$name,labels:{fixture:"storage-rewrite"},annotations:{sentinel:("keep-"+$name)}},
        spec:{provider:"local",cluster:$context,profile:"default",managed:false,imageVersion:"v1.15.0"}}' |
      k create -f -
    k patch "$beta" "$name" --subresource=status --type=merge \
      -p '{"status":{"version":{"requested":"v1.15.0"}}}'
  done
  etcd="$(instance_storage_etcd_pod)"
  capture before "$crd" "$ns"
  record_instance_storage_snapshot "$etcd" "$ns" "$work"
  # Reproduce the CRD state left by the bridge install in isolation, so no
  # controller is writing these sentinel objects while dcctl rewrites them.
  k apply --server-side --force-conflicts -f backend/k8s/config/crd/bases/core.devicechain.io_instances.yaml
  k wait --timeout=60s --for='jsonpath={.spec.versions[?(@.storage==true)].name}=v1' "crd/$crd"
  capture flipped "$crd" "$ns"

  # Fail the second UPDATE deterministically, after the first commit, without
  # changing the CLI or relying on a race between polling and killing it.
  message='fixture: interrupt the second Instance rewrite'
  k create -f - <<'YAML'
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: interrupt-instance-rewrite
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
      - apiGroups: ["core.devicechain.io"]
        apiVersions: ["v1"]
        operations: ["UPDATE"]
        resources: ["instances"]
  validations:
    - expression: >-
        object.metadata.name != "b-rewrite" ||
        !has(object.metadata.annotations) ||
        !("devicechain.io/storage-rewrite" in object.metadata.annotations)
      message: "fixture: interrupt the second Instance rewrite"
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: interrupt-instance-rewrite
spec:
  policyName: interrupt-instance-rewrite
  validationActions: [Deny]
YAML
  for _ in {1..30}; do
    output="$(k annotate instances.v1.core.devicechain.io b-rewrite devicechain.io/storage-rewrite=probe --dry-run=server 2>&1)" || true
    if [[ "$output" == *"$message"* ]]; then break; fi
    sleep 1
  done
  [[ "$output" == *"$message"* ]] || fail "interruption admission policy never took effect"

  "$cli" instances rewrite-storage --kube-context "$context" >"$work/interrupted.log" 2>&1 || rewrite_exit=$?
  grep -Fq "$message" "$work/interrupted.log" || fail "the rewrite exited without reaching the planted stop"
  capture cut "$crd" "$ns"
  k delete validatingadmissionpolicybinding interrupt-instance-rewrite
  # Admission discovery is cached. Wait for the removal to take effect before
  # running exactly the same command against the existing checkpoint.
  local ready=0
  for _ in {1..30}; do
    if k annotate instances.v1.core.devicechain.io b-rewrite devicechain.io/storage-rewrite=probe --dry-run=server >/dev/null 2>&1; then
      ready=1
      break
    fi
    sleep 1
  done
  [[ "$ready" == 1 ]] || fail "interruption admission policy is still active"
  "$cli" instances rewrite-storage --kube-context "$context" >"$work/resume.log" 2>&1 || resume_exit=$?
  capture after "$crd" "$ns"
  jq -n --slurpfile before "$work/before.json" --slurpfile flipped "$work/flipped.json" \
    --slurpfile cut "$work/cut.json" --slurpfile after "$work/after.json" \
    --argjson rewriteExit "$rewrite_exit" --argjson resumeExit "$resume_exit" \
    '{before:$before[0],flipped:$flipped[0],cut:$cut[0],after:$after[0],rewriteExit:$rewriteExit,resumeExit:$resumeExit}' \
    >"$work/evidence.json"
  check_evidence "$work/evidence.json" "$work/missing-instance.control.json"
)

case "${1:-}" in
  selftest) selftest ;;
  all) live "${2:?evidence directory}" "${3:?verified candidate CLI}" ;;
  *) fail "use selftest or all <evidence directory> <candidate CLI>" ;;
esac
