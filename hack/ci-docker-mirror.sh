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
# if the daemon will not restart on the result. Existing mirrors keep their order and ours is
# appended. The daemon is restarted, which kills running containers: never use this in a job
# with a `services:` container. Must run before the first step that pulls. No-op (with a notice) off Linux.
set -euo pipefail

mirror="${DC_DOCKER_MIRROR:-https://mirror.gcr.io}"
cfg="${DC_DOCKER_DAEMON_JSON:-/etc/docker/daemon.json}"

if [ "$(uname -s)" != "Linux" ]; then
  echo "::notice::not a Linux runner; leaving the Docker daemon alone"
  exit 0
fi

tmp="$(mktemp)"
backup="$(mktemp)"
trap 'rm -f "$tmp" "$backup"' EXIT

had_cfg=0
if sudo test -s "$cfg"; then
  had_cfg=1
  sudo cat "$cfg" | tee "$backup" >/dev/null
else
  echo '{}' >"$backup"
fi

# Append, keeping first occurrences in their existing order (no `unique`, which sorts).
jq --arg m "$mirror" '
  ."registry-mirrors" = (((."registry-mirrors" // []) + [$m])
    | reduce .[] as $x ([]; if index($x) then . else . + [$x] end))
' "$backup" >"$tmp"

if command -v dockerd >/dev/null 2>&1; then
  dockerd --validate --config-file "$tmp"
fi

sudo mkdir -p "$(dirname "$cfg")"
sudo install -m 0644 "$tmp" "${cfg}.new"
sudo mv -f "${cfg}.new" "$cfg"

if ! sudo systemctl restart docker; then
  echo "::error::docker failed to restart with the mirror configured; restoring ${cfg}" >&2
  if [ "$had_cfg" = 1 ]; then
    sudo install -m 0644 "$backup" "${cfg}.new"
    sudo mv -f "${cfg}.new" "$cfg"
  else
    sudo rm -f "$cfg"
  fi
  sudo systemctl restart docker || true
  exit 1
fi

for _ in $(seq 1 30); do
  docker info >/dev/null 2>&1 && break
  sleep 1
done

info="$(docker info 2>&1 || true)"
if ! grep -qF "${mirror}" <<<"$info"; then
  echo "::error::docker info does not list the registry mirror ${mirror}" >&2
  exit 1
fi
sed -n '/Registry Mirrors/,+2p' <<<"$info"
