#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The device replacement rig: swap a device's hardware on a real cluster and prove that the old unit's
# work never reaches the new unit. It owns one kind cluster and builds every image from a PATCHED COPY
# of this tree with the feature switched on; the repository's own source stays off.
#
#   hack/unit-swap-rig.sh selftest   judges, planted defects and verdict against recorded evidence (CI)
#   hack/unit-swap-rig.sh up         cluster and instance, from the patched copy
#   hack/unit-swap-rig.sh prepare    the device pod again, on an instance that is already up
#   hack/unit-swap-rig.sh run        the clean swap, then the planted swaps P1 and P2 (about an hour)
#   hack/unit-swap-rig.sh verdict    passes only a complete run at this tree
#   hack/unit-swap-rig.sh all        up, run, verdict
#   hack/unit-swap-rig.sh down       destroy the instance and the cluster
#
# Before the swap: a queued command, a sent but unanswered command, a planned campaign element, an open
# firmware assignment and an absence rule's command. device-management is killed in the middle, both
# owners are made to answer their close twice, and the swap is resumed. The logic, the judges and what
# each planted defect must turn red are in hack/lib/unit_swap.py.
#
# A stage whose piece is not in this tree is BLOCKED, and so is any run that used one of the rig's
# stand-ins for wiring the tree lacks. BLOCKED exits 3 and is never a pass. A skipped stage fails.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
logic() { python3 -I "$repo_root/hack/lib/unit_swap.py" "$@"; }

[[ "${1:-}" != selftest ]] || { logic selftest; exit; }

cluster="${DC_SWAP_RIG_CLUSTER:-dc-swaprig}"
instance="${DC_SWAP_RIG_INSTANCE:-swaprig}"
host="$instance.devicechain.test"
state_dir="${DC_SWAP_RIG_STATE_DIR:-${TMPDIR:-/tmp}/dc-unit-swap-rig}"
namespace="dci-$instance"
src="$state_dir/src"
registry=localhost:5000
device_image="eclipse-mosquitto:2@sha256:860aeb5d63ce509508f6dcfb2bc8a1c1dd2bc60555b562b45ce90e52d8dabb0f"
export RIG_STATE="$state_dir" RIG_INSTANCE="$instance" RIG_HOST="$host" RIG_CONTEXT="kind-$cluster"
export RIG_PORT="${DC_SWAP_RIG_HTTPS_PORT:-18743}" KUBECONFIG="$state_dir/kubeconfig" GOFLAGS="${GOFLAGS:-} -buildvcs=false"
umask 077
mkdir -p "$state_dir"

say() { printf '\n==> %s\n' "$*"; }
fail() { printf '\nFAIL: %s\n' "$*" >&2; exit 1; }
kn() { kubectl --context "$RIG_CONTEXT" -n "$namespace" "$@"; }
redact() { sed -u -E 's/^([[:space:]]*password:[[:space:]]*).+$/\1[redacted]/'; }
[[ "$cluster" != devicechain ]] || fail "devicechain is the shared developer cluster"
cluster_exists() { grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; }

# The tree as it stands, uncommitted files included, and the identity its results are recorded under.
tree() { (cd "$repo_root" && git ls-files -coz --exclude-standard | tar --null --sort=name --mtime=@0 --owner=0 --group=0 --ignore-failed-read -cf - -T -); }
tree_id() { tree | sha256sum | cut -c1-20; }
patched_copy() { # [control]
  rm -rf "${src:?}"
  mkdir -p "$src"
  tree | (umask 022 && tar -x -C "$src") # the images copy these files with their modes
  logic patch "$src" "$@"
  git init -q "$src" # ko-build.sh finds its root through git
}

cmd_up() {
  local tool free
  for tool in kind kubectl docker ko go openssl python3; do command -v "$tool" >/dev/null || fail "$tool is required"; done
  logic ready || exit 3
  free="$(df -Pk "$state_dir" | awk 'NR==2 {printf "%d", $4/1024/1024}')"
  ((free >= ${DC_SWAP_RIG_MIN_FREE_GB:-60})) || fail "only $free GB free"
  ! cluster_exists || fail "kind cluster $cluster already exists; run 'down' first"
  [[ ! -e "$HOME/.devicechain/instances/$instance" ]] || fail "$HOME/.devicechain/instances/$instance belongs to something else"
  say "kind cluster $cluster"
  kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --wait 120s --config - <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://kind-registry:5000"]
nodes:
  - role: control-plane
    labels: {ingress-ready: "true"}
    extraPortMappings:
      - {containerPort: 443, hostPort: $RIG_PORT, listenAddress: "127.0.0.1", protocol: TCP}
YAML
  say "a patched copy of this tree, with replacement switched on, built as a stamped release"
  tree_id >"$state_dir/built"
  patched_copy
  echo "v1.19.0-swap.$(date -u +%Y%m%d%H%M%S)" >"$state_dir/tag"
  docker inspect kind-registry >/dev/null 2>&1 || docker run -d --restart=always -p 127.0.0.1:5000:5000 --name kind-registry \
    "$("$repo_root/hack/docker-pull.sh" registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2)" >/dev/null
  docker network connect kind kind-registry 2>/dev/null || true
  REGISTRY="$registry" TAG="$(cat "$state_dir/tag")" "$src/deploy/local/build-images.sh" >"$state_dir/images.log" 2>&1 ||
    fail "the images did not build: $(tail -5 "$state_dir/images.log")"
  # shellcheck disable=SC2012,SC2046 # one word per area
  stamp clean operator dc-broker-admin dc-nats-server frontend $(cd "$src/backend/services" && ls -- */main.go | cut -d/ -f1)
  echo '{"claimReadinessCensus": {"enabled": true}}' >"$state_dir/census.json"
  "$state_dir/dcctl-clean" install local --yes --cluster "$cluster" --no-monitoring --registry "$registry" 2>&1 | redact
  "$state_dir/dcctl-clean" bootstrap local "$instance" --yes --no-escrow --cluster "$cluster" --host "$host" --registry "$registry" \
    --values "$state_dir/census.json" 2>&1 | redact
  cmd_prepare
}

# A dcctl stamped with the digests of the images just pushed. An enforcing owner enrols only from a pod whose
# image is in the installed release's catalogue, so a planted image needs a catalogue, and a dcctl, of its own.
stamp() { # <name> <image...>
  local name="$1" tag refs="$state_dir/refs-$1" manifest p=github.com/devicechain-io/dcctl
  shift
  tag="$(cat "$state_dir/tag")"
  rm -rf "$refs"
  [[ "$name" == clean ]] || cp -r "$state_dir/refs-clean" "$refs"
  logic catalogue "$refs" "$registry" "$tag" "$@" >"$state_dir/sign.json"
  (
    cd "$src/backend/cli"
    manifest="$(go run ./releasemanifest/cmd/releasemanifest generate --release "$tag" --registry "$registry" \
      --sign "$(cat "$state_dir/sign.json")" --refs "$refs" --require-indexes 2>"$state_dir/stamp.log" | sed -n 's/^DC_RELEASE_MANIFEST=//p')" ||
      fail "no release manifest for $name: $(tail -2 "$state_dir/stamp.log")"
    CGO_ENABLED=0 go build -o "$state_dir/dcctl-$name" -ldflags "-X $p/cmd.Version=${tag#v} -X $p/bootstrap.DefaultImageVersion=$tag -X $p/bootstrap.DefaultReleaseManifest=$manifest" .
  )
}

cmd_prepare() { # the device pod, and what the stand-ins need
  kn delete pod swap-device --ignore-not-found --wait >/dev/null
  # mosquitto_sub holds its lines back unless it writes to a terminal, so the pod has one: its log.
  kn apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: {name: swap-device}
spec:
  restartPolicy: Never
  containers: [{name: swap-device, image: "$device_image", tty: true, command: [/bin/sleep, infinity]}]
YAML
  kn wait --for=condition=Ready pod/swap-device --timeout=180s >/dev/null || fail "the device pod did not start"
  for _ in 1 2 3 4 5; do # kubectl exec can lose its stdin
    kn exec swap-device -- test -s /tmp/ca.pem && break
    kn get secret -o json | python3 -Ic 'import base64, json, sys
print(next(base64.b64decode(s["data"]["ca.crt"]).decode() for s in json.load(sys.stdin)["items"] if s["metadata"]["name"].endswith("nats-tls")))' |
      kn exec -i swap-device -- sh -c 'cat >/tmp/ca.pem'
  done
  kn exec swap-device -- test -s /tmp/ca.pem || fail "the device pod did not get the broker's CA"
  if [[ -f "$src/backend/services/device-management/unit_swap_standin.go" ]]; then
    kn set env deploy/device-management "DC_SWAP_RIG_ROSTER=$(logic roster)" \
      DC_SWAP_RIG_UPDATES_URL=http://update-management:8080/graphql >/dev/null
    kn rollout status deploy/device-management --timeout=300s
  fi
}

roll() { # <name>: the instance onto that stamped set of images
  "$state_dir/dcctl-$1" upgrade local "$instance" --yes --kube-context "$RIG_CONTEXT" --registry "$registry" >"$state_dir/upgrade.log" 2>&1 ||
    fail "the upgrade to $1 failed: $(redact <"$state_dir/upgrade.log" | tail -5)"
  cmd_prepare
}

cmd_run() {
  local id control d areas
  id="$(tree_id)"
  [[ "$(cat "$state_dir/built" 2>/dev/null)" == "$id" ]] || fail "the instance was not built from this tree; run 'down' and 'up'"
  roll clean
  say "the clean swap"
  logic live clean "$id"
  for control in P1 P2; do
    say "the planted swap $control"
    patched_copy "$control"
    read -ra areas <<<"$(logic images "$control")"
    for d in "${areas[@]}"; do
      (cd "$src/backend/services/$d" && KO_DOCKER_REPO="$registry/$d" "$src/hack/ko-build.sh" --bare --tags "$(cat "$state_dir/tag")" --platform linux/amd64 ./ >/dev/null) ||
        fail "the planted $d ($control) did not build"
    done
    stamp "$control" "${areas[@]}"
    roll "$control"
    logic live "$control" "$id"
  done
  roll clean
}

cmd_down() {
  if cluster_exists; then
    kubectl --context "$RIG_CONTEXT" get ns kube-system >/dev/null || fail "$KUBECONFIG does not reach $cluster: it is not this rig's"
    ("$state_dir/dcctl-clean" destroy local "$instance" --yes 2>&1 | redact) || echo "dcctl destroy failed; deleting the cluster anyway"
    kind delete cluster --name "$cluster" --kubeconfig "$KUBECONFIG"
  fi
  logic forget # the records dcctl keeps of this cluster, when destroy could not remove them
  rm -rf "${state_dir:?}"
}

case "${1:-}" in
  up | prepare | run | down) "cmd_$1" ;;
  verdict) logic verdict "$state_dir/marks.json" "$(tree_id)" ;;
  all) cmd_up; cmd_run; logic verdict "$state_dir/marks.json" "$(tree_id)" ;;
  *) echo "usage: hack/unit-swap-rig.sh selftest|up|run|verdict|all|down" >&2; exit 2 ;;
esac
