# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Sourced, not run. Records the verified control-plane snapshot receipt that `dcctl install`
# requires before it switches an existing cluster's Instance CRD from v1beta1 to v1 storage,
# for a rig that installs this tree over a cluster an earlier release installed.
#
# The receipt is EARNED, not written by hand: the kind control plane's etcd is snapshotted, the
# snapshot is copied off the node, copied back and restored into a scratch data directory, and
# only then is the ConfigMap written. A rig that cannot do that fails rather than faking it, so
# the install's refusal is never satisfied by a receipt nothing stands behind.
#
# CALLER CONTRACT: k (kubectl bound to the rig's cluster) and fail. Needs docker and jq, a kind
# cluster with ONE etcd member, and the node container name equal to the pod's nodeName (kind).

# instance_storage_etcd <etcd-pod> <etcdctl args...>
instance_storage_etcd() {
  local pod="$1"
  shift
  k -n kube-system exec "$pod" -- etcdctl --endpoints=https://127.0.0.1:2379 \
    --cacert=/etc/kubernetes/pki/etcd/ca.crt --cert=/etc/kubernetes/pki/etcd/healthcheck-client.crt \
    --key=/etc/kubernetes/pki/etcd/healthcheck-client.key "$@"
}

# instance_storage_etcd_pod prints the single kind etcd pod, or fails.
instance_storage_etcd_pod() {
  k -n kube-system get pods -l component=etcd -o json |
    jq -er '.items | select(length == 1) | .[0].metadata.name'
}

# instance_storage_operator_namespace <repo-root>
instance_storage_operator_namespace() {
  awk '$1 == "namespace:" { print $2; exit }' "$1/backend/k8s/config/default/kustomization.yaml"
}

# instance_storage_rendered <repo-root> prints the storage version the tree's CRD declares.
instance_storage_rendered() {
  awk '/^    name: /{n=$2} /^    storage: true/{print n}' \
    "$1/backend/k8s/config/crd/bases/core.devicechain.io_instances.yaml"
}

# record_instance_storage_snapshot <etcd-pod> <operator-ns> <workdir>
record_instance_storage_snapshot() (
  local pod="$1" ns="$2" work="$3" crd=instances.core.devicechain.io node uid snapshot remote host
  umask 077
  node="$(k -n kube-system get pod "$pod" -o jsonpath='{.spec.nodeName}')" || fail "could not find the etcd node"
  uid="$(k get crd "$crd" -o jsonpath='{.metadata.uid}')" || fail "could not read the Instance CRD UID"
  [[ -n "$uid" && -n "$node" ]] || fail "the snapshot needs the live CRD UID and the etcd node"
  mkdir -p "$work" || fail "could not create $work"
  snapshot="$work/instance-storage-$(date +%s)-$$.db"
  remote="/var/lib/etcd/${snapshot##*/}"
  trap 'MSYS_NO_PATHCONV=1 docker exec "$node" rm -rf -- "$remote" "$remote.restore" "$remote.restore2" >/dev/null 2>&1 || true' EXIT
  # docker is a native program on Windows: give it a native host path, since the in-node paths
  # beside it must not be converted.
  host="$snapshot"
  if command -v cygpath >/dev/null 2>&1; then host="$(cygpath -m "$snapshot")"; fi
  MSYS_NO_PATHCONV=1 instance_storage_etcd "$pod" snapshot save "$remote" || fail "could not snapshot the kind control plane"
  MSYS_NO_PATHCONV=1 docker cp "$node:$remote" "$host" || fail "could not save the snapshot outside kind"
  chmod 600 "$snapshot" || fail "could not restrict the saved snapshot"
  MSYS_NO_PATHCONV=1 docker cp "$host" "$node:$remote" || fail "could not return the saved snapshot for the restore check"
  # etcd 3.5 images (kind's default node) ship etcdctl but not etcdutl; etcdctl's restore is
  # deprecated there but still the same offline restore. Each gets its own scratch directory, so
  # a failed first attempt cannot leave the second a directory that already exists.
  MSYS_NO_PATHCONV=1 k -n kube-system exec "$pod" -- etcdutl snapshot restore "$remote" --data-dir "$remote.restore" ||
    MSYS_NO_PATHCONV=1 k -n kube-system exec "$pod" -- etcdctl snapshot restore "$remote" --data-dir "$remote.restore2" ||
    fail "the saved control-plane snapshot did not restore to a scratch directory"
  k -n "$ns" create configmap dc-instance-storage-snapshot --from-literal="snapshotRef=$snapshot" \
    --from-literal="crdUID=$uid" --from-literal=restoreVerified=true --dry-run=client -o yaml |
    k apply -f - || fail "could not record the verified control-plane snapshot"
)

# ensure_instance_storage_receipt <repo-root> <workdir>
#
# Records the receipt only when the install about to run is a storage flip: this tree renders
# v1 storage and the live CRD still stores v1beta1. Otherwise (a fresh cluster, a cluster this
# tree already installed) it does nothing, as the install itself needs nothing.
ensure_instance_storage_receipt() {
  local root="$1" work="$2" live pod
  [[ "$(instance_storage_rendered "$root")" == v1 ]] || return 0
  live="$(k get crd instances.core.devicechain.io -o 'jsonpath={.spec.versions[?(@.storage==true)].name}' 2>/dev/null)" || return 0
  [[ "$live" == v1beta1 ]] || return 0
  pod="$(instance_storage_etcd_pod)" || fail "the Instance storage receipt needs a single kind etcd member"
  record_instance_storage_snapshot "$pod" "$(instance_storage_operator_namespace "$root")" "$work"
}
