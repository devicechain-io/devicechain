# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash

: "${hack_dir:?source from provider-console-rig.sh}"
# shellcheck source=hack/lib/provider-console-fixtures.sh
source "$hack_dir/lib/provider-console-fixtures.sh"
# shellcheck source=hack/lib/rig-browser.sh
source "$hack_dir/lib/rig-browser.sh"
# shellcheck source=hack/lib/provider-console-teardown.sh
source "$hack_dir/lib/provider-console-teardown.sh"

say() { echo "provider-console: $*" >&3; }
fail() { say "$1"; exit 1; }
k() { kubectl --kubeconfig "$KUBECONFIG" --context "kind-$cluster" "$@"; }

# Never use a context recovered from the user's kubeconfig. Reissue from the
# exact node we created, including for teardown after an interrupted run.
owned_node() {
  local id
  provider_tmp_is_ours "$rig_tmp"
  [[ -f "$rig_tmp/cluster" && ! -L "$rig_tmp/cluster" && -f "$rig_tmp/node" && ! -L "$rig_tmp/node" ]]
  cluster=$(<"$rig_tmp/cluster")
  [[ $cluster =~ ^(provider|cells-[ab])-[a-f0-9]{16}$ ]]
  id=$(docker inspect --format '{{.Id}}' "$cluster-control-plane")
  [[ $id =~ ^[a-f0-9]{64}$ && $id == "$(<"$rig_tmp/node")" ]]
  provider_write_kubeconfig "$KUBECONFIG" "$cluster"
  [[ $(kubectl config current-context) == "kind-$cluster" ]]
}

provider_down() {
  owned_node
  say "deleting $cluster"
  kind delete cluster --name "$cluster" --kubeconfig "$KUBECONFIG"
  # Only what the rig created: anything else in the directory stays and is named.
  provider_remove_tmp "${rig_tmp:?}"
}

provider_up() {
  cp "$cli" "$rig_tmp/dcctl"
  cluster="provider-$(openssl rand -hex 8)"
  echo "$cluster" >"$rig_tmp/cluster"
  provider_kind_config 443 >"$rig_tmp/kind.yaml"
  [[ ! -e $KUBECONFIG && ! -L $KUBECONFIG ]]
  kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --config "$rig_tmp/kind.yaml" --wait 180s
  docker inspect --format '{{.Id}}' "$cluster-control-plane" >"$rig_tmp/node"
  owned_node
  say "installing prerequisites and both instances with stamped dcctl"
  "$cli" install local --cluster "$cluster" --compact --no-tls=false --yes
  local instance
  # The cluster stage enrolls this cluster, which needs an escrow of every instance on it.
  openssl rand -hex 24 >"$rig_tmp/instance-passphrase"
  for instance in rig-managed rig-ordinary; do
    "$cli" bootstrap local "$instance" --cluster "$cluster" --host "$instance.provider.test" \
      --escrow-passphrase-file "$rig_tmp/instance-passphrase" --yes
  done
  "$cli" fleet-manager install --kube-context "kind-$cluster" --namespace dc-fleet
  k -n dc-fleet rollout status deployment/devicechain-fleet-manager --timeout=300s
  provider_private_pki dc-fleet
  provider_install_oidc "https://${provider_console_host:?}"
  provider_gateway_manifest dc-fleet >"$rig_tmp/gateway.yaml"
  sha256sum "$cli" "$rig_tmp/dcctl" >"$rig_tmp/up"
}

provider_build() (
  cd "$hack_dir/../backend/cli" || exit 1
  local src=${PWD%/*}/fleet/provider/install_database.go
  local helper=./internal/providerrig
  export CGO_ENABLED=0
  grep -Fxq $'\tif pending {' "$src"
  sed 's/^\tif pending {$/\tif false \&\& pending {/' "$src" >"$rig_tmp/mutant.go"
  jq -n --arg from "$src" --arg to "$rig_tmp/mutant.go" '{Replace:{($from):$to}}' >"$rig_tmp/overlay.json"
  go build -p 2 -o "$rig_tmp/check" "$helper"
  go build -p 2 -overlay "$rig_tmp/overlay.json" -o "$rig_tmp/mutant" "$helper"
)

# Database and Dex settings are supplied by provider-console-fixtures.sh.
# shellcheck disable=SC2154
provider_run() {
  owned_node
  sha256sum --check "$rig_tmp/up"
  cmp "$cli" "$rig_tmp/dcctl"
  mkdir "$rig_tmp/started"
  say "building the product database verifier and its pending-check control"
  provider_build
  local uid mode db host
  uid=$(k get namespace kube-system -o jsonpath='{.metadata.uid}')
  for mode in clean control; do
    db=$provider_fleet_db host=dc-rdb-rw.dc-system.svc.cluster.local
    if [[ $mode == control ]]; then db=$provider_control_db host=dc-tsdb-rw.dci-rig-managed.svc.cluster.local; fi
    jq -n --arg uid "$uid" --arg id "$provider_identity_db" --arg fleet "$db" --arg host "$host" \
      --arg dex "$dex_issuer" --arg client "$dex_client" --arg issuer "https://$provider_issuer_host" \
      --arg callback "https://$provider_console_host/auth/callback/builtin" \
      '{ClusterUID:$uid, Namespace:"dc-fleet", Project:"a", First:"alice@provider.test", Managed:[],
        Issuer:$issuer, Client:"fleet", Callback:$callback, ExternalIssuer:$dex, ExternalClient:$client,
        Identity:{Host:"dc-rdb-rw.dc-system.svc.cluster.local",Port:5432,Database:$id},
        Fleet:{Host:$host,Port:5432,Database:$fleet}}' >"$rig_tmp/$mode.json"
    "$cli" fleet-manager provider plan --kube-context "kind-$cluster" --namespace dc-fleet \
      --plan "$rig_tmp/$mode.json" >"$rig_tmp/$mode.plan"
    awk '$1=="Realm" {print $2}' "$rig_tmp/$mode.plan" >"$rig_tmp/$mode.realm"
    provider_db_fixture "$mode" "$(<"$rig_tmp/$mode.realm")" dci-rig-managed dc-tsdb
  done
  export cluster rig_tmp
  python3 -B "$hack_dir/lib/provider_console.py" >&3
  jq -e --arg session "$session" --arg archive "sha256:$archive_sha" --arg manifest "$manifest" \
    '. + {session:$session, archive:$archive, manifest:$manifest}' "$rig_tmp/verdict.json" >"$rig_tmp/companion.json"
  jq -es -L "$hack_dir/lib" --arg session "$session" -f "$hack_dir/lib/provider-console-receipt.jq" \
    "$rig_tmp/companion.json" >/dev/null
  ln "$rig_tmp/companion.json" "$base/provider-console.json"
}

provider_stamp() {
  local commit
  commit=$(git -C "$hack_dir" rev-parse HEAD)
  archive_sha=${PROVIDER_ARCHIVE_SHA:?}
  manifest=${PROVIDER_MANIFEST:?}
  GITHUB_REF_NAME=$DC_RIG_STAMPED_TAG GITHUB_SHA=$commit CANDIDATE_SHA=$archive_sha \
    CANDIDATE_MANIFEST=$manifest bash "$hack_dir/release-cli-candidate.sh" verify-stamp
  session="manual $DC_RIG_STAMPED_TAG $commit"
  if [[ ${DC_UPGRADE_CANDIDATE:-0} == 1 ]]; then
    session=$(bash "$hack_dir/stamped-candidate.sh" session)
    [[ $session == "${PROVIDER_SESSION:?}" && $DC_RIG_STAMPED_TAG == "$GITHUB_REF_NAME" ]]
  fi
  [[ -n ${PROVIDER_REFS:?} && ! -e "$base/provider-console.json" ]]
}

provider_live() {
  exec 3>&1
  [[ $(uname -s) == Linux ]] || fail "Linux required"
  local base=${RUNNER_TEMP:?} cli=${DC_RIG_STAMPED_CLI:-} session archive_sha manifest
  rig_tmp="$base/provider-console-$UID"
  [[ $base == /* && $(realpath "$base") == "$base" ]]
  export KUBECONFIG="$rig_tmp/kubeconfig"
  if [[ $1 == down ]]; then provider_down; return; fi
  [[ $cli == /* && -x $cli && ${DC_RIG_STAMPED_TAG:-} =~ ^v[23]\.[0-9]+\.0-rc\.[0-9]+$ ]]
  provider_stamp
  export GOPATH="${GOPATH:-$HOME/go}" GOCACHE="${GOCACHE:-$HOME/.cache/go-build}"
  if [[ $1 != run ]]; then provider_claim_tmp "$rig_tmp"; else owned_node; fi
  export DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}" HOME="$rig_tmp" TMPDIR="$rig_tmp"
  exec >>"$rig_tmp/private.log" 2>&1
  set -E
  trap 'say "failed at line $LINENO (diagnostics remain private)"' ERR
  if [[ $1 == all ]]; then trap 'if [[ -s "$rig_tmp/node" ]]; then provider_down; fi' EXIT; fi
  if [[ $1 != run ]]; then provider_up; fi
  if [[ $1 != up ]]; then provider_run; fi
  say "$1 passed"
}
