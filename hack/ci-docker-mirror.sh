#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Point the Docker daemon on a GitHub-hosted Linux runner at mirror.gcr.io for docker.io pulls.
#
# Docker Hub rate-limits the hosted runners' shared IP pool (HTTP 429 from auth.docker.io/token),
# which fails anything that pulls a docker.io image anonymously: kind's node image, postgres,
# timescaledb. A registry mirror is consulted first for docker.io references -- including digest
# pins -- and the daemon falls back to Docker Hub when the mirror misses, so nothing is lost.
#
# Must run before the first step that pulls. No-op (with a notice) off Linux or without sudo.
set -euo pipefail

mirror="${DC_DOCKER_MIRROR:-https://mirror.gcr.io}"
cfg=/etc/docker/daemon.json

if [ "$(uname -s)" != "Linux" ]; then
  echo "::notice::not a Linux runner; leaving the Docker daemon alone"
  exit 0
fi

sudo mkdir -p /etc/docker
current='{}'
if [ -s "$cfg" ]; then current="$(sudo cat "$cfg")"; fi
printf '%s' "$current" | jq --arg m "$mirror" \
  '."registry-mirrors" = ((."registry-mirrors" // []) + [$m] | unique)' |
  sudo tee "$cfg" >/dev/null

sudo systemctl restart docker

for _ in $(seq 1 30); do
  docker info >/dev/null 2>&1 && break
  sleep 1
done

if ! docker info 2>/dev/null | grep -qF "${mirror}"; then
  echo "::error::docker info does not list the registry mirror ${mirror}" >&2
  docker info 2>&1 | sed -n '/Registry Mirrors/,+3p' >&2 || true
  exit 1
fi
docker info 2>/dev/null | sed -n '/Registry Mirrors/,+2p'
