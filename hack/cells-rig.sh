#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# cells-rig.sh -- two independent clusters ("cells"), one instance on each, and one of them down.
#
# WHAT IT PROVES. While cell A's node is paused, a customer of cell B signs in with a password, reads
# their own device and stores a new reading; nothing A's clients send reaches B, and none of A's
# readings is in B's event store. Both cells hold the SAME tenant and device tokens, so a request that
# reached the wrong cell would find something there.
#
# Everything observed is judged by one function per property in hack/lib/cells_rig.py. The clean run
# and the planted runs call the same ones, and `selftest` feeds each of them good evidence and
# single-field defects with no cluster.
#
#   hack/cells-rig.sh selftest   no cluster, no Docker: the judges, the recorder and the teardown
#   hack/cells-rig.sh up         build this tree, two kind clusters, one instance on each, seeded
#   hack/cells-rig.sh run        the outages, on what `up` made
#   hack/cells-rig.sh all        up, run, and down whatever the outcome
#   hack/cells-rig.sh down       delete what this rig created and name anything it did not
#
# Needs Linux, Docker, kind, kubectl, helm, tofu, go, ko, jq, curl, openssl and python3, and about
# 60 GB of free disk. DC_CELLS_RIG_DIR (absolute) is the rig's private directory; `up` creates it and
# refuses one that exists.
# shellcheck disable=SC2034,SC2154 # names shared with the sourced libraries, and rc inside a trap
set +x
set -euo pipefail
umask 077

hack_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
self="$hack_dir/cells-rig.sh"
root="$(dirname "$hack_dir")"
rig="${DC_CELLS_RIG_DIR:-${TMPDIR:-/tmp}/cells-rig-$UID}"
driver="$hack_dir/lib/cells_rig.py"
min_free_gb=60

# Each cell has its own loopback address, so its host name is served on the ordinary port 443.
cell_address() { case "$1" in a) echo 127.77.0.1 ;; b) echo 127.77.0.2 ;; esac; }

# shellcheck source=hack/lib/provider-console-live.sh
source "$hack_dir/lib/provider-console-live.sh"
# shellcheck source=hack/lib/rig-registry.sh
source "$hack_dir/lib/rig-registry.sh"
# shellcheck source=hack/lib/gateway-handoff-api.sh
source "$hack_dir/lib/gateway-handoff-api.sh"

# These replace the console rig's own names for the shared functions sourced above.
say() { echo "cells-rig: $*"; }
note() { say "  $*"; }
fail() { say "FAIL: $*" >&2; exit 1; }
provider_owned_name() {
  case "$1" in
    # a cell's directory
    cluster | node | kind.yaml | kubeconfig | kubeconfig.?????? | ca.crt | member.cred | tenant.tok | int.tok | passphrase) ;;
    .cache | .config | .docker | .kube | .local | .devicechain | .terraform | .terraform.d) ;;
    # the rig's own directory
    bin | registry | tag | evidence | *.log) ;;
    *) return 1 ;;
  esac
}

# Work on one cell in this process: its directory, kubeconfig, names and address.
use_cell() {
  cell=$1 rig_tmp="$rig/$1"
  export KUBECONFIG="$rig_tmp/kubeconfig"
  INST="cell-$cell" HOST="cell-$cell.cells.test" TENANT=handoff W="$rig_tmp" CA="$rig_tmp/ca.crt"
  DEVICE_NAME="marker of cell $cell"
  gql_connect=(--noproxy '*' --connect-to "$HOST:443:$(cell_address "$cell"):443")
}

disk_guard() {
  local free
  free=$(df -Pk "$rig" | awk 'NR==2 {printf "%d", $4/1024/1024}')
  ((free >= min_free_gb)) || fail "$free GB free, $min_free_gb needed"
}

cell_cluster() {
  use_cell "$1"
  local address
  address=$(cell_address "$cell")
  provider_claim_tmp "$rig_tmp"
  cluster="cells-$cell-$(openssl rand -hex 8)"
  echo "$cluster" >"$rig_tmp/cluster"
  {
    provider_kind_config 443 "$address"
    cat <<EOF
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."$rig_registry_ref"]
      endpoint = ["http://$(<"$rig/registry")-registry:5000"]
EOF
  } >"$rig_tmp/kind.yaml"
  kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --config "$rig_tmp/kind.yaml" --wait 180s
  docker inspect --format '{{.Id}}' "$cluster-control-plane" >"$rig_tmp/node"
  owned_node
}

cell_instance() {
  use_cell "$1"
  owned_node
  local tag
  tag=$(<"$rig/tag")
  export DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}" HOME="$rig_tmp"
  openssl rand -hex 24 >"$rig_tmp/passphrase"
  "$rig/bin/dcctl" install local --cluster "$cluster" --compact --no-tls=false --mqtt-gateway --yes \
    --registry "$rig_registry_ref" --version "$tag"
  "$rig/bin/dcctl" bootstrap local "$INST" --cluster "$cluster" --profile telemetry --yes \
    --host "$HOST" --mqtt-exposure gateway --mqtt-host "mqtt.$HOST" \
    --escrow-passphrase-file "$rig_tmp/passphrase" --registry "$rig_registry_ref" --version "$tag"
  handoff_seed
}

build() {
  CGO_ENABLED=0 make -C "$root/backend/cli" build BUILDDIR="$rig/bin"
  rig_registry_load "$(<"$rig/registry")"
  rig_registry_build "$root" "$(<"$rig/tag")"
}

# Run one step per argument side by side, each in a process of its own with a log of its own.
together() {
  local step pid failed=0
  local -A pids=()
  for step in "$@"; do
    bash "$self" "_$step" >"$rig/$step.log" 2>&1 &
    pids[$step]=$!
  done
  for step in "$@"; do
    pid=${pids[$step]}
    if wait "$pid"; then note "$step done"; else note "$step FAILED, see $rig/$step.log"; failed=1; fi
  done
  return "$failed"
}

up() {
  [[ $(uname -s) == Linux ]] || fail "Linux required"
  [[ $rig == /* ]] || fail "DC_CELLS_RIG_DIR must be absolute"
  local tool name
  for tool in docker kind kubectl helm tofu go ko jq curl openssl python3; do
    command -v "$tool" >/dev/null || fail "$tool is required"
  done
  provider_claim_tmp "$rig" || fail "$rig exists: run down first"
  disk_guard
  mkdir "$rig/evidence"
  name="cells-$(openssl rand -hex 8)"
  rig_registry_prepare "$name"
  echo "$name" >"$rig/registry"
  echo "v3.0.0-${name/-/.h}" >"$rig/tag"
  rig_registry_start "$name" "$root"
  say "building this tree and creating two clusters"
  together build cluster-a cluster-b
  rig_registry_attach "$name"
  say "installing one instance on each"
  together instance-a instance-b
  say "up passed"
}

run() {
  local c
  provider_tmp_is_ours "$rig" || fail "$rig is not this rig's: run up first"
  disk_guard
  for c in a b; do (use_cell "$c"; owned_node); done
  DC_CELLS_RIG_DIR="$rig" python3 -B "$driver" run
}

# Never stops at the first problem: what the rig owns in the other cell still goes, and every
# mismatch is named. Each cell is deleted by a process of its own, so a failed ownership check ends
# that cell's teardown (the shared functions rely on errexit, which a condition would switch off).
down() {
  local c failed=0
  provider_tmp_is_ours "$rig" || fail "$rig is not this rig's directory"
  for c in a b; do
    [[ ! -e "$rig/$c" ]] || bash "$self" "_down-$c" || { say "cell $c was not removed" >&2; failed=1; }
  done
  if [[ -f "$rig/registry" ]]; then
    rig_registry_remove "$(<"$rig/registry")" || failed=1
  fi
  ((failed == 0)) || return 1
  provider_remove_tmp "$rig"
}

cell_down() {
  use_cell "$1"
  # A cell that never got a node has nothing but its directory.
  if [[ ! -s "$rig_tmp/node" ]]; then
    [[ ! -f "$rig_tmp/cluster" ]] || ! docker inspect "$(<"$rig_tmp/cluster")-control-plane" >/dev/null 2>&1 ||
      fail "$(<"$rig_tmp/cluster") exists but its node was never recorded"
    provider_remove_tmp "$rig_tmp"
    return
  fi
  # A paused node cannot be deleted. Only the recorded one is ever unpaused.
  local id
  id=$(<"$rig_tmp/node")
  if [[ $(docker inspect --format '{{.Name}} {{.State.Paused}}' "$id") == "/$(<"$rig_tmp/cluster")-control-plane true" ]]; then
    docker unpause "$id" >/dev/null
  fi
  provider_down
}

# Teardown over a cell whose recorded node is not the one that carries its name now: nothing may be
# unpaused or deleted.
selftest_teardown() (
  scratch=$(mktemp -d)
  trap 'rm -rf -- "$scratch"' EXIT
  mkdir "$scratch/bin"
  cat >"$scratch/bin/docker" <<EOF
#!/usr/bin/env bash
echo "docker \$*" >>"$scratch/calls"
case "\$*" in
  *State.Paused*) echo "/\$(cat "$scratch/rig/a/cluster")-control-plane true" ;;
  inspect*) cat "$scratch/actual" ;;
esac
EOF
  cat >"$scratch/bin/kind" <<EOF
#!/usr/bin/env bash
echo "kind \$*" >>"$scratch/calls"
[[ "\$*" != get\ kubeconfig* ]] || echo "apiVersion: v1"
EOF
  cat >"$scratch/bin/kubectl" <<EOF
#!/usr/bin/env bash
echo "kind-\$(cat "$scratch/rig/a/cluster")"
EOF
  chmod +x "$scratch"/bin/*
  export PATH="$scratch/bin:$PATH" DC_CELLS_RIG_DIR="$scratch/rig"
  rig="$scratch/rig"
  plant() {
    rm -rf -- "$rig" "$scratch/calls"
    provider_claim_tmp "$rig"
    provider_claim_tmp "$rig/a"
    echo "${1:-cells-a-0123456789abcdef}" >"$rig/a/cluster"
    printf 'a%.0s' {1..64} >"$rig/a/node"
    cp "$rig/a/node" "$scratch/actual"
  }
  local label
  for label in "another node" "a name outside the rig"; do
    plant
    if [[ $label == "another node" ]]; then printf 'b%.0s' {1..64} >"$scratch/actual"; else echo devicechain >"$rig/a/cluster"; fi
    if bash "$self" down >"$scratch/out" 2>&1; then echo "selftest: teardown accepted $label" >&2; exit 1; fi
    if grep -q 'delete' "$scratch/calls"; then echo "selftest: teardown deleted $label" >&2; exit 1; fi
    [[ -f "$rig/a/node" ]] || { echo "selftest: teardown removed the record of $label" >&2; exit 1; }
    grep -q 'cell a was not removed' "$scratch/out" || { echo "selftest: teardown did not name $label" >&2; exit 1; }
  done
  plant
  bash "$self" down >/dev/null
  grep -q 'kind delete cluster --name cells-a-0123456789abcdef' "$scratch/calls"
  [[ ! -e "$rig" ]] || { echo "selftest: an owned teardown left its directory" >&2; exit 1; }
  echo "selftest: teardown deletes only the recorded node"
)

selftest() {
  local py=python3
  python3 -c '' 2>/dev/null || py=python
  "$py" -B "$driver" selftest
  if [[ $(uname -s) == Linux ]]; then selftest_teardown; else say "teardown selftest needs Linux: SKIPPED"; fi
  say "selftest passed"
}

main() {
  [[ $# == 1 ]] || set -- usage
  case "$1" in
    selftest | up | run | down) "$1" ;;
    all)
      trap 'rc=$?; trap - EXIT; bash "$self" down || rc=1; exit "$rc"' EXIT
      up
      run
      ;;
    _build) build ;;
    _cluster-[ab]) cell_cluster "${1#_cluster-}" ;;
    _instance-[ab]) cell_instance "${1#_instance-}" ;;
    _down-[ab]) cell_down "${1#_down-}" ;;
    *) echo "usage: hack/cells-rig.sh selftest | up | run | all | down" >&2; return 2 ;;
  esac
}

main "$@"
