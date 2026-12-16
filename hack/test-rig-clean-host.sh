#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Exercise just the startup functions without running either rig's command dispatcher.
# shellcheck disable=SC2016 # the stub bodies are written literally, not expanded here
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
# shellcheck source=/dev/null
source <(sed -n '/^minio_up() {/,/^}/p' dr-rig.sh)
# shellcheck source=/dev/null
source <(sed -n '/^ensure_registry() {/,/^}/p; /^deploy_sinks() {/,/^}/p' harborpulse-rig.sh)

repo_root="$(mktemp -d)"
trap 'rm -rf "$repo_root"' EXIT
mkdir -p "$repo_root/hack" "$repo_root/backend/sims/dc-simulator"
printf '%s\n' '#!/usr/bin/env bash' 'echo "$1"' >"$repo_root/hack/docker-pull.sh"
printf '%s\n' '#!/usr/bin/env bash' '[[ $registry_running == true && $connected == true ]]' >"$repo_root/hack/ko-"build.sh
chmod +x "$repo_root"/hack/*.sh

say() { :; }
fail() { echo "$*" >&2; exit 1; }
need() { :; }
git() { echo deadbeef; }
k() { :; }
write_credentials() { :; }
wait_for_minio() { :; }
assert_bucket_empty() { :; }

export minio_network=kind minio_container=minio minio_volume=data minio_env_file=env minio_image=image
export bucket_rdb=rdb bucket_tsdb=tsdb sink_ns=sinks
network=false
export registry_running=missing connected=false
docker() {
  case "$*" in
    ps\ *|exec\ *) ;;
    'network inspect kind') [[ $network == true ]] ;;
    'network create kind') [[ $network == false ]]; network=true ;;
    run\ *'--name minio --network kind '*) [[ $network == true ]] || fail 'MinIO started before kind network creation' ;;
    inspect*State.Running*kind-registry) echo "$registry_running" ;;
    inspect*NetworkSettings.Networks*kind-registry) echo "$connected" ;;
    run\ *'127.0.0.1:5000:5000 --name kind-registry registry:3.1.2@sha256:'*)
      [[ $registry_running == missing ]]
      registry_running=true ;;
    'start kind-registry') [[ $registry_running == false ]]; registry_running=true ;;
    'network connect kind kind-registry')
      [[ $network == true && $registry_running == true && $connected == false ]]
      connected=true ;;
    *) fail "unexpected docker command: $*" ;;
  esac
}

minio_up
minio_up # A new store on a host where the network already exists.
deploy_sinks
deploy_sinks # A running registry already connected to kind.
registry_running=false connected=false
deploy_sinks # Reuse a stopped registry and reconnect it.
echo 'Clean-host and repeat startup checks passed'
