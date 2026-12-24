#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck disable=SC2034 # the rigs read the resolved endpoints

# Host pushes use Docker's assigned port. Pod refs stay identical across CI jobs.
rig_registry_ref=localhost:5000
rig_registry_label=io.devicechain.rig.cluster

rig_registry_find() {
  local id
  id="$(MSYS_NO_PATHCONV=1 docker ps -aq --no-trunc --filter "name=^/$1-registry$" "${@:2}")" || return
  printf '%s\n' "${id%$'\r'}"
}

rig_registry_owned() {
  rig_registry_find "$1" --filter "label=$rig_registry_label=$1"
}

rig_registry_id() {
  local id
  id="$(rig_registry_owned "$1")" || return
  [[ -n "$id" ]] || fail "missing registry $1-registry with label $rig_registry_label=$1"
  printf '%s\n' "$id"
}

# Check the registry before listing clusters. Any replacement after that lookup
# has a different ID, so deleting an orphan cannot remove the replacement.
rig_registry_prepare() {
  local name="$1" existing owned clusters
  existing="$(rig_registry_find "$name")" || return
  if [[ -n "$existing" ]]; then
    owned="$(rig_registry_owned "$name")" || return
    [[ "$existing" == "$owned" ]] ||
      fail "registry name $name-registry is occupied without label $rig_registry_label=$name"
  fi
  clusters="$(kind get clusters)" || return
  if grep -Fxq -- "$name" <<<"${clusters//$'\r'/}"; then
    fail "kind cluster $name already exists; use a different cluster or run its down first"
  fi
  if [[ -n "$existing" ]]; then docker rm -fv "$existing" >/dev/null; fi
}

# Create the kind cluster with --retain before starting the registry. The node
# name reserves the run and --retain keeps a losing create from deleting it.
rig_registry_start() {
  local name="$1" root="$2" image
  image="$("$root/hack/docker-pull.sh" registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2)" || return
  docker run -d --restart=unless-stopped --publish 127.0.0.1::5000 \
    --name "$name-registry" --label "$rig_registry_label=$name" "$image" >/dev/null
}

rig_registry_load() {
  local id binding
  id="$(rig_registry_id "$1")" || return
  binding="$(docker port "$id" 5000/tcp)" || return
  [[ "${binding%$'\r'}" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || fail "invalid registry port: $binding"
  rig_registry_host="localhost:${BASH_REMATCH[1]}"
}

rig_registry_attach() {
  local id
  id="$(rig_registry_id "$1")" || return
  docker network connect kind "$id"
}

rig_registry_remove() {
  local id
  id="$(rig_registry_owned "$1")" || return
  # Teardown can span cluster deletion. Leave a replacement started during it alone.
  if [[ -n "$id" && "$id" == "${2-$id}" ]]; then docker rm -fv "$id" >/dev/null; fi
}

rig_registry_export() {
  local id
  id="$(rig_registry_id "$1")" || return
  MSYS_NO_PATHCONV=1 docker cp "$id:/var/lib/registry/docker" -
}

rig_registry_import() {
  local id
  id="$(rig_registry_id "$1")" || return
  MSYS_NO_PATHCONV=1 docker cp - "$id:/var/lib/registry/"
}

# Match dcctl's source build (including its rate-limit-only ko retries).
rig_registry_build() {
  PLATFORM=linux/amd64 DC_CI_KO_RETRY=1 CI_RETRY_ATTEMPTS=3 \
    CI_RETRY_TRANSIENT='rate exceeded|toomanyrequests|too many requests' \
    REGISTRY="$rig_registry_host" TAG="$2" "$1/deploy/local/build-images.sh"
}
