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
  '[[ $own_cluster == 0 || ( $registry_state == running && $registry_connected == true ) ]]' >"$repo_root/hack/ko-"build.sh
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
export own_cluster=1 registry_state='' registry_connected=false
registry_pin='registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2'
event=''
image_ref="$registry_pin"
binding=127.0.0.1:5000
# shellcheck disable=SC2329 # called by the scripts under test
docker() {
  case "$*" in
    'ps -a --format {{.Names}}'|'exec minio mkdir -p /data/rdb /data/tsdb') ;;
    'network inspect kind') [[ $network == true ]] ;;
    'network create kind')
      [[ $network == false ]] || fail 'kind network already exists'
      echo create >>"$calls"
      network=true ;;
    run\ *'--name minio --network kind '*)
      [[ $network == true ]] || fail 'MinIO started before kind network creation'
      echo minio >>"$calls" ;;
    'ps -a --filter name=^/kind-registry$ --format {{.State}}')
      echo state >>"$calls"
      [[ $event != lookup ]] || { echo 'lookup failed' >&2; return 1; }
      if [[ $event == conflict && ! -f $repo_root/conflict ]]; then return 0; fi
      echo "$registry_state" ;;
    'inspect -f {{.Config.Image}} {{.Image}}{{range index .HostConfig.PortBindings "5000/tcp"}} {{.HostIp}}:{{.HostPort}}{{end}} kind-registry')
      echo config >>"$calls"
      [[ $event != config ]] || { echo 'config failed' >&2; return 1; }
      echo "$image_ref sha256:abc $binding" ;;
    'image inspect -f {{range .RepoDigests}}{{println .}}{{end}} sha256:abc')
      echo digests >>"$calls"
      if [[ $event == mirror ]]; then echo "mirror/registry@${registry_pin#*@}"; else echo 'mirror/registry@sha256:wrong'; fi ;;
    'inspect -f {{if index .NetworkSettings.Networks "kind"}}true{{end}} kind-registry')
      echo networks >>"$calls"
      if [[ $event == recheck && -f $repo_root/attached ]]; then echo 'recheck failed' >&2; return 1; fi
      [[ $event != inspect ]] || { echo 'inspect failed' >&2; return 1; }
      [[ $registry_state == running || -f $repo_root/ran ]] || fail 'registry is not running'
      if [[ $registry_connected == true || -f $repo_root/attached ]]; then echo true; fi ;;
    run\ *'127.0.0.1:5000:5000 --name kind-registry '"$registry_pin")
      echo run >>"$calls"
      [[ -z $registry_state || $event == conflict ]] || fail 'registry already exists'
      [[ $event != run ]] || { echo 'run failed' >&2; return 1; }
      if [[ $event == conflict ]]; then
        touch "$repo_root/conflict"
        echo 'Conflict. The container name "/kind-registry" is already in use by container "abc".' >&2
        return 125
      fi
      touch "$repo_root/ran" ;;
    'start kind-registry')
      [[ $registry_state == exited || $registry_state == created ]] || fail 'registry is not stopped'
      echo start >>"$calls"
      [[ $event != start ]] || { echo 'start failed' >&2; return 1; }
      registry_state=running ;;
    'network connect kind kind-registry')
      if [[ -f $repo_root/ran ]]; then registry_state=running; rm "$repo_root/ran"; fi
      echo connect >>"$calls"
      [[ $network == true && $registry_state == running && $registry_connected == false ]] || fail 'invalid registry connection'
      [[ $event != connect ]] || { echo 'connect failed' >&2; return 1; }
      if [[ $event == attached || $event == recheck ]]; then : >"$repo_root/attached"; return 1; fi
      registry_connected=true ;;
    *) fail "unexpected docker command: $*" ;;
  esac
}

minio_up
expect_calls create minio
minio_up # A new store on a host where the network already exists.
expect_calls minio

network=true
deploy_sinks
expect_calls need-ko need-docker state run networks connect sink
deploy_sinks # A running registry already connected to kind.
expect_calls need-ko need-docker state config networks sink
registry_connected=false
deploy_sinks # Reconnect without restarting.
expect_calls need-ko need-docker state config networks connect sink
registry_state=exited registry_connected=false
deploy_sinks
expect_calls need-ko need-docker state config start networks connect sink
registry_state=created
deploy_sinks # Docker restored the connection on start.
expect_calls need-ko need-docker state config start networks sink

reject_registry() {
  local expected=$1
  shift
  if (deploy_sinks) 2>"$repo_root/error"; then fail "accepted registry despite $expected"; fi
  grep -Fq -- "$expected" "$repo_root/error" || fail "expected $expected, got $(cat "$repo_root/error")"
  expect_calls need-ko need-docker state "$@"
}
for state in paused dead restarting; do
  registry_state=$state reject_registry "$state"
done
# Make creation/connection possible if an error is mistaken for absence.
event=lookup registry_state='' reject_registry 'lookup failed'
event=config reject_registry 'config failed' config
event=run registry_state='' reject_registry 'run failed' run
event=start registry_state=exited reject_registry 'start failed' config start
event=inspect registry_connected=false reject_registry 'inspect failed' config networks
event=connect registry_connected=false reject_registry 'connect failed' config networks connect networks
binding=127.0.0.1:5050 reject_registry '127.0.0.1:5000' config
image_ref=registry@${registry_pin#*@} deploy_sinks
expect_calls need-ko need-docker state config networks sink
image_ref=foreign registry_state=exited reject_registry "$registry_pin" config
image_ref=${registry_pin%@*} reject_registry "$registry_pin" config digests
image_ref=${registry_pin%@*} event=mirror deploy_sinks
expect_calls need-ko need-docker state config digests networks sink

event=conflict registry_state='' reject_registry 'already in use' run state
rm "$repo_root/conflict"
event=conflict registry_state=created ensure_registry
expect_calls state run state config start networks
event=recheck registry_connected=false reject_registry 'recheck failed' config networks connect networks
rm "$repo_root/attached"
event=attached registry_connected=false ensure_registry
expect_calls state config networks connect networks

own_cluster=0 registry_state='' registry_connected=false
deploy_sinks # Existing instance supplies its own registry.
expect_calls need-ko sink
echo 'Clean-host and repeat startup checks passed'

# Two clusters publish identical tags to a fake daemon.
# shellcheck source=lib/rig-registry.sh
source lib/rig-registry.sh
# shellcheck source=/dev/null
source <(sed -n '/^client_registry=/p; /^client_ref() {/,/^}/p; /^ensure_clients() {/,/^}/p' tokceil-rig.sh)
root="$repo_root"
winpath() { printf '%s\n' "$1"; }
kind() { [[ "$*" == 'get clusters' ]] && printf '%s\n' "${live_cluster:-}"; }
docker() {
  local id name label ref="${*: -1}" tag="${4:-}"
  case "$1" in
    run)
      [[ "$*" == *'--publish 127.0.0.1::5000'* && "$6" == --name && "$8" == --label ]] ||
        fail "unexpected registry arguments: $*"
      mkdir "$root/$7" "$root/localhost-5000$lane"
      printf '%s\n' "$lane" "${9#*=}" >"$root/$7/container" ;;
    ps)
      name="${5#name=^/}"; name="${name%\$}"
      [[ -f "$root/$name/container" ]] || return 0
      { read -r id; read -r label; } <"$root/$name/container"
      # shellcheck disable=SC2154 # assigned by lib/rig-registry.sh
      if [[ $# == 5 || "$7" == "label=$rig_registry_label=$label" ]]; then printf '%s\r\n' "$id"; fi ;;
    port) printf '127.0.0.1:5000%s\n' "$2" ;;
    build) tag="${tag//:/-}"; printf '%s\n' "$bytes" >"$root/${tag//\//-}" ;;
    push) ref="${ref//:/-}"; cp "$root/${ref//\//-}" "$root/$ref" ;;
    cp)
      if [[ "$2" == - ]]; then cat >"$root/localhost-5000${ref%%:*}/dc-tokceil-tahu-local"
      else cat "$root/localhost-5000${2%%:*}/dc-tokceil-tahu-local"; fi ;;
    rm)
      for name in "$root"/*-registry/container; do
        read -r id <"$name"
        if [[ "$ref" == "$id" ]]; then
          rm -rf "${name%/container}" "$root/localhost-5000$id"
          return
        fi
      done
      fail "no registry with ID $ref" ;;
    *) fail "unexpected private registry command: $*" ;;
  esac
}
curl() {
  local ref="${!#}"
  ref="${ref#http://}"; ref="${ref//:/-}"; ref="${ref/\/v2\//\/}"
  ref="${ref/\/manifests\//-}"
  [[ -s "$root/$ref" ]] || fail "fake registry has no manifest at $ref"
  printf 'Docker-Content-Digest: sha256:%s\n' "$(<"$root/$ref")"
}
(lane=1 bytes=first; rig_registry_start one "$root"; rig_registry_load one; ensure_clients)
(lane=2 bytes=second; rig_registry_start two "$root"; rig_registry_load two; ensure_clients)
assert_client() {
  local actual
  rig_registry_load "$1"
  actual="$(client_ref tahu)" || return
  # shellcheck disable=SC2154 # client_registry comes from the sourced client_ref
  [[ "$actual" == "$client_registry/dc-tokceil-tahu@sha256:$2" ]] ||
    fail "cluster $1 read another registry's bytes: expected sha256:$2, got ${actual##*@}"
}
assert_client one first
assert_client two second
bytes=fresh ensure_clients
assert_client two fresh
rig_registry_export one >"$root/archive"
rig_registry_import two <"$root/archive"
actual="$(rig_registry_export two)"
[[ "$actual" == first ]] || fail "archive imported into the wrong registry: expected first in two, got $actual"

if (live_cluster=one rig_registry_prepare one) >"$root/refusal" 2>&1; then fail 'second up was allowed'; fi
[[ "$(<"$root/refusal")" == *'kind cluster one already exists'* ]] || fail 'second up did not refuse the live cluster'
assert_client one first
rig_registry_prepare one # Orphaned registry can be reclaimed at up.
[[ -z "$(rig_registry_owned one)" ]] || fail 'up left the orphaned registry behind'
rig_registry_remove two old-id
[[ "$(rig_registry_owned two)" == 2 ]] || fail 'old teardown removed its replacement'
rig_registry_remove two # Down can run after the cluster has gone.
[[ -z "$(rig_registry_owned two)" ]] || fail 'down left the registry behind'
rig_registry_remove two # Repeated down is harmless.
lane=3 rig_registry_start three "$root"
printf '3\nforeign\n' >"$root/three-registry/container"
if (rig_registry_prepare three) >"$root/refusal" 2>&1; then fail 'up accepted a foreign registry'; fi
[[ "$(<"$root/refusal")" == *'three-registry is occupied without label'* ]] || fail 'up did not explain the foreign registry'
if (rig_registry_export three) >"$root/refusal" 2>&1; then fail 'export accepted a foreign registry'; fi
rig_registry_remove three
[[ -d "$root/three-registry" ]] || fail 'cleanup removed a foreign registry'
echo 'Private registry isolation, fresh clients, archive handoff, and cleanup passed'
