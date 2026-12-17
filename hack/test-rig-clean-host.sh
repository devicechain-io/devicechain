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
# Split the wrapper name so check-ko-base-used.sh doesn't count this stub as a caller.
printf '%s\n' '#!/usr/bin/env bash' 'echo sink >>"$calls"' \
  '[[ $own_cluster == 0 || ( $registry_running == true && $connected == true ) ]]' >"$repo_root/hack/ko-"build.sh
chmod +x "$repo_root"/hack/*.sh

say() { :; }
fail() { echo "$*" >&2; exit 1; }
need() { echo "need-$1" >>"$calls"; }
git() { echo deadbeef; }
k() { :; }
write_credentials() { :; }
wait_for_minio() { :; }
assert_bucket_empty() { :; }

export minio_network=kind minio_container=minio minio_volume=data minio_env_file=env minio_image=image
export bucket_rdb=rdb bucket_tsdb=tsdb sink_ns=sinks
# Include calls made in command substitutions and by the sink build subprocess.
export calls="$repo_root/calls"
expect_calls() {
  local got
  got="$(paste -sd ' ' "$calls")"
  [[ $got == "$*" ]] || fail "expected [$*], got [$got]"
  : >"$calls"
}

network=false
export own_cluster=1 registry_running=missing connected=false
registry_pin='registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2'
docker() {
  case "$*" in
    ps\ *|exec\ *) ;;
    'network inspect kind') [[ $network == true ]] ;;
    'network create kind')
      [[ $network == false ]] || fail 'kind network already exists'
      echo create >>"$calls"
      network=true ;;
    run\ *'--name minio --network kind '*)
      [[ $network == true ]] || fail 'MinIO started before kind network creation'
      echo minio >>"$calls" ;;
    inspect*State.Running*kind-registry)
      echo state >>"$calls"
      [[ $registry_running != missing ]] || return 1
      echo "$registry_running" ;;
    inspect*NetworkSettings.Networks*kind-registry)
      echo networks >>"$calls"
      [[ $registry_running != missing ]] || return 1
      if [[ $connected == true ]]; then echo true; fi ;;
    run\ *'127.0.0.1:5000:5000 --name kind-registry '"$registry_pin")
      [[ $registry_running == missing ]] || fail 'registry already exists'
      echo run >>"$calls"
      registry_running=true ;;
    'start kind-registry')
      [[ $registry_running == false ]] || fail 'registry is not stopped'
      echo start >>"$calls"
      registry_running=true ;;
    'network connect kind kind-registry')
      [[ $network == true && $registry_running == true && $connected == false ]] || fail 'invalid registry connection'
      echo connect >>"$calls"
      connected=true ;;
    *) fail "unexpected docker command: $*" ;;
  esac
}

minio_up
expect_calls create minio
minio_up # A new store on a host where the network already exists.
expect_calls minio

deploy_sinks
expect_calls need-ko need-docker state run networks connect sink
deploy_sinks # A running registry already connected to kind.
expect_calls need-ko need-docker state networks sink
connected=false
deploy_sinks # Reconnect without restarting.
expect_calls need-ko need-docker state networks connect sink
registry_running=false connected=false
deploy_sinks
expect_calls need-ko need-docker state start networks connect sink
registry_running=false
deploy_sinks # Docker restored the connection on start.
expect_calls need-ko need-docker state start networks sink

own_cluster=0 registry_running=missing connected=false
deploy_sinks # Existing instance supplies its own registry.
expect_calls need-ko sink
echo 'Clean-host and repeat startup checks passed'
