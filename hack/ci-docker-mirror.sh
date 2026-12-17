#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Point the Docker daemon on a GitHub-hosted Linux runner at mirror.gcr.io for docker.io pulls.
#
# Docker Hub rate-limits the hosted runners' shared IP pool (HTTP 429 from auth.docker.io/token),
# which fails anything that pulls a docker.io image anonymously: kind's node image, postgres,
# timescaledb. A registry mirror is consulted first for docker.io references -- including digest
# pins -- and the daemon falls back to Docker Hub when the mirror misses. Pin what you pull by
# digest: for a digest the client verifies the bytes whichever registry served them, for a bare
# tag the mirror would be trusted for content.
#
# The merge is built in a temp file, validated, and swapped in atomically; the original is put back
# if the daemon will not restart, or does not come back listing the mirror. Existing mirrors keep
# their order and ours is appended. The daemon restart kills running containers, so the script
# REFUSES to run while any container is up (a job with a `services:` container must not use it).
# Must run before the first step that pulls. No-op (with a notice) off Linux.
set -euo pipefail

mirror="${DC_DOCKER_MIRROR:-https://mirror.gcr.io}"
cfg="${DC_DOCKER_DAEMON_JSON:-/etc/docker/daemon.json}"

case "$mirror" in
  https://*) ;;
  *) echo "::error::DC_DOCKER_MIRROR must be an https:// URL, got '${mirror}'" >&2; exit 2 ;;
esac

if [ "$(uname -s)" != "Linux" ]; then
  echo "::notice::not a Linux runner; leaving the Docker daemon alone"
  exit 0
fi

if [ -n "$(docker ps -q 2>/dev/null || true)" ]; then
  echo "::error::containers are running; restarting the Docker daemon would kill them" >&2
  exit 1
fi

tmp="$(mktemp)"
backup="$(mktemp)"
trap 'rm -f "$tmp" "$backup" "${cfg}.new" 2>/dev/null || sudo rm -f "${cfg}.new"' EXIT

had_cfg=0
if sudo test -e "$cfg"; then
  had_cfg=1
  sudo cat "$cfg" | tee "$backup" >/dev/null
  # An empty or whitespace-only daemon.json is valid to the daemon and means "no settings".
  if ! grep -q '[^[:space:]]' "$backup"; then echo '{}' >"$backup"; fi
else
  echo '{}' >"$backup"
fi

# Append, keeping first occurrences in their existing order (no `unique`, which sorts).
jq --arg m "$mirror" '
  ."registry-mirrors" = (((."registry-mirrors" // []) + [$m])
    | reduce .[] as $x ([]; if any(.[]; . == $x) then . else . + [$x] end))
' "$backup" >"$tmp"
jq -e 'type == "object"' "$tmp" >/dev/null

if sudo sh -c 'command -v dockerd' >/dev/null 2>&1; then
  sudo "$(sudo sh -c 'command -v dockerd')" --validate --config-file "$tmp"
fi

install_cfg() { # $1 = source file
  sudo mkdir -p "$(dirname "$cfg")"
  sudo install -m 0644 "$1" "${cfg}.new"
  sudo mv -f "${cfg}.new" "$cfg"
}

rollback() {
  echo "::error::$1; restoring ${cfg}" >&2
  if [ "$had_cfg" = 1 ]; then install_cfg "$backup"; else sudo rm -f "$cfg"; fi
  sudo systemctl restart docker || true
  exit 1
}

install_cfg "$tmp"
sudo systemctl restart docker || rollback "docker failed to restart with the mirror configured"

up=0
for _ in $(seq 1 30); do
  if docker info >/dev/null 2>&1; then up=1; break; fi
  sleep 1
done
[ "$up" = 1 ] || rollback "docker did not come back after the restart"

if ! docker info --format '{{json .RegistryConfig.Mirrors}}' | jq -e --arg m "${mirror}" 'any(.[]; rtrimstr("/") == $m)' >/dev/null; then
  docker info 2>&1 | sed -n '/Registry Mirrors/,+5p' >&2 || true
  rollback "docker info does not list the registry mirror ${mirror}"
fi
echo "Docker registry mirrors: $(docker info --format '{{json .RegistryConfig.Mirrors}}')"
