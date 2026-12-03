#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Build & push the DeviceChain service + operator images to a registry.
#
# Decoupled from bring-up on purpose: dcctl bootstrap's image model is
# "pull by reference from the registry, never side-load" (ADR-032 §image-model),
# so populating the registry is a separate, upstream step -- run this directly,
# before the Helm install. CI/release publishes to ghcr the same way.
#
# Uses ko (the repo's image tool — services use local 'replace' directives that
# Dockerfiles can't resolve) with --bare so each image is named EXACTLY what the
# Helm chart pulls: {REGISTRY}/{area}:{TAG}  (chart's devicechain.image helper).
# The operator image is {REGISTRY}/operator:{TAG}.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"

REGISTRY=${REGISTRY:-localhost:5000}
# Default tag from the repo VERSION file (single source of truth).
TAG=${TAG:-$(cat "$ROOT/VERSION" 2>/dev/null || echo dev)}
PLATFORM=${PLATFORM:-linux/amd64}

# Network mode for the FRONTEND docker build, and the reason it is not the default.
#
# 🔴 LOCAL DEVELOPMENT ONLY. Nothing in CI or the release pipeline reads this — they
# build the same Dockerfile on their own runners with ordinary bridge networking and
# have never hit the problem below.
#
# On at least one WSL2 host here, `npm ci` inside a container on docker's default
# BRIDGE network fails with ECONNRESET, reproducibly — 3/3 attempts, not a flake.
# The same `npm ci` succeeds on the host with a cold cache, and succeeds in a
# container with `--network=host`. MTU (uniform 1500), conntrack (181/262144) and
# npm socket concurrency (`--maxsockets 1` fails identically) were each measured and
# ruled out, so this is the bridge and not the network beyond it.
#
# 🔑 IT LOOKED LIKE A REGRESSION AND WAS NOT. The defect was always there; what
# changed is that a PR edited frontend/packages/widgets/package.json, which the
# Dockerfile COPYs immediately before `RUN npm ci`. That invalidated a cached layer
# which had been quietly satisfying the install for months. A build that never runs
# `npm ci` cannot fail in `npm ci`.
#
# Override with DOCKER_BUILD_NET=default to get docker's ordinary networking back —
# useful on Docker Desktop, where build-time host networking needs an entitlement the
# classic path does not.
#
# 🔴 ON NATIVE WINDOWS OR macOS (Docker Desktop) SET DOCKER_BUILD_NET=default. The `host`
# default exists for the WSL2 bridge defect above; Docker Desktop's engine runs in a VM, so
# `--network=host` there is the VM's network, not your machine's, and the frontend build
# fails or stalls on it. The default stays `host` because dcctl's Go path and a test pin
# the same value, and Linux/WSL2 hosts are what it was chosen for. 🔴 `default`, NOT `bridge`: buildkit accepts only default|host|none
# and rejects `bridge` outright with "network mode ... not supported by buildkit". The
# obvious spelling is the one that does not work, which is why it is named here.
#
# THREE LOCAL-DEVELOPMENT PLACES BUILD THIS IMAGE and all three read this variable
# under this name: here, bounce.sh, and dcctl's own --build path
# (bootstrap.dockerBuildNetwork). Local-development is the scope, per the paragraph
# above: release.yml builds the same Dockerfile through docker/build-push-action on
# a GitHub runner and reads nothing here, which is why "all three" is not "all four".
# dcctl's was added late -- it passed no --network at all, so the shell bring-up
# worked on the host below while `dcctl bootstrap --dev` died in `npm ci`. If you
# change what this defaults to, change it in the Go too, or that split comes back;
# a test in backend/cli/bootstrap reads THIS FILE to check the two still agree.
DOCKER_BUILD_NET=${DOCKER_BUILD_NET:-host}
export KO_CONFIG_PATH="$ROOT/.ko.yaml"   # pins the chainguard distroless base

# color-aware output (honours NO_COLOR and non-TTY / dumb terminals)
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != "dumb" ]; then
  G=$'\e[1;32m'; B=$'\e[1m'; C=$'\e[36m'; Y=$'\e[33m'; R=$'\e[0m'
else G=""; B=""; C=""; Y=""; R=""; fi
log()  { printf '\n%s==>%s %s%s%s\n' "$G" "$R" "$B" "$1" "$R"; }
step() { printf '%s  - %s%s\n' "$C" "$1" "$R"; }

command -v ko >/dev/null 2>&1 || {
  printf '%s❌ ko not found%s — install: go install github.com/google/ko@latest\n' "$Y" "$R" >&2
  exit 1
}

# ko build --bare: image name = $KO_DOCKER_REPO exactly (no import path appended).
build_one() { # <module-dir> <image-name> [VAR=value ...]  extra environment for this build only
  step "🏗️  $2:$TAG"
  local dir="$1" repo="$2"
  shift 2
  ( cd "$dir" && env "$@" KO_DOCKER_REPO="$repo" "$ROOT/hack/ko-build.sh" --bare --tags "$TAG" --platform "$PLATFORM" ./ >/dev/null )
}

log "📦 Building images → $REGISTRY (tag=$TAG)"

# Services: enumerate the same way CI does (any backend/services/* with main.go).
for d in "$ROOT"/backend/services/*/; do
  [ -f "${d}main.go" ] || continue
  area="$(basename "$d")"
  build_one "$d" "$REGISTRY/$area"
done

# Operator (backend/k8s) — deployed by 'make deploy IMG=...'.
build_one "$ROOT/backend/k8s" "$REGISTRY/operator"

# The broker administrator, which the chart runs as its pre-install/pre-upgrade hook Job and
# pulls as {REGISTRY}/dc-broker-admin:{TAG} (devicechain.brokerAdminImage). Without it every
# install and upgrade from this registry fails its hook on an image that is not there, before a
# single service rolls.
build_one "$ROOT/backend/admin/dc-broker-admin" "$REGISTRY/dc-broker-admin"
# The broker: DeviceChain's nats-server build, which the OpenTofu nats module pulls as
# {REGISTRY}/dc-nats-server:{TAG} (dcctl passes nats_server_image_repository/_tag). Without it
# the broker sits in ImagePullBackOff and the infrastructure apply times out waiting for it.
# Built from its own go.mod and with no VCS stamp, as the release builds it, so the same source
# gives the same image (see .github/workflows/release.yml).
build_one "$ROOT/backend/broker/dc-nats-server" "$REGISTRY/dc-nats-server" GOWORK=off GOFLAGS=-buildvcs=false

build_one "$ROOT/backend/broker/dc-mqtt5-frontend" "$REGISTRY/dc-mqtt5-frontend"

# Web console (frontend) — a static nginx SPA, so docker (not ko) builds it. The
# chart deploys it by default at {REGISTRY}/frontend:{TAG}.
step "🏗️  $REGISTRY/frontend:$TAG"
docker build --network="$DOCKER_BUILD_NET" -t "$REGISTRY/frontend:$TAG" "$ROOT/frontend" >/dev/null
docker push "$REGISTRY/frontend:$TAG" >/dev/null

log "✅ Done — images pushed to $REGISTRY"
