#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Install the pinned OpenTofu for a CI job: ci-setup-tofu.sh pin <version> | install
#
# Replaces opentofu/setup-opentofu, which hung for 14m49s on a GitHub outage (2026-12-18) with no
# bound of its own. Here every network read is bounded, the archive comes from the Actions cache
# when it can, and the SHA-256 is checked on EVERY path (cache hit or download). The version and
# checksum are read from the one place the fleet image already pins them
# (backend/fleet/tofurun/image/Dockerfile), and a requested version that is not that pin is
# refused: a pin that moves without its checksum is not a pin.
set -euo pipefail

dockerfile="${TOFU_DOCKERFILE:-$(dirname "${BASH_SOURCE[0]}")/../backend/fleet/tofurun/image/Dockerfile}"

pin() {
  local want="$1" version sha
  version="$(sed -n 's/^ARG TOFU_VERSION=//p' "$dockerfile")"
  sha="$(sed -n 's/^ARG TOFU_SHA256_AMD64=//p' "$dockerfile")"
  if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ || ! "$sha" =~ ^[0-9a-f]{64}$ ]]; then
    echo "::error::no usable OpenTofu pin in $dockerfile" >&2
    return 1
  fi
  if [[ "$want" != "$version" ]]; then
    echo "::error::tofu_version $want is not the pinned $version; move the pin and its checksum in the Dockerfile together" >&2
    return 1
  fi
  printf 'version=%s\nsha256=%s\n' "$version" "$sha"
}

install() {
  : "${TOFU_VERSION:?}" "${TOFU_SHA256:?}" "${TOFU_ARCHIVE:?}" "${TOFU_BIN_DIR:?}"
  local base="${TOFU_BASE_URL:-https://github.com/opentofu/opentofu/releases/download}"
  if [[ "${TOFU_OS_ARCH:-$RUNNER_OS-$RUNNER_ARCH}" != Linux-X64 ]]; then
    echo "::error::the pinned OpenTofu archive is linux/amd64 only" >&2
    return 1
  fi
  if [[ ! -s "$TOFU_ARCHIVE" ]]; then
    # Bounded: 4 attempts of at most 60s plus 5s between them is 255s, inside the step's 5 minutes.
    curl -fsSL --retry "${TOFU_CURL_RETRY:-3}" --retry-delay 5 --connect-timeout 10 --max-time "${TOFU_CURL_MAX_TIME:-60}" \
      -o "$TOFU_ARCHIVE" "$base/v${TOFU_VERSION}/tofu_${TOFU_VERSION}_linux_amd64.zip"
  fi
  if ! printf '%s  %s\n' "$TOFU_SHA256" "$TOFU_ARCHIVE" | sha256sum -c - >/dev/null; then
    # A cached or downloaded archive that does not match is never installed, and never kept.
    rm -f "$TOFU_ARCHIVE"
    echo "::error::OpenTofu $TOFU_VERSION archive does not match its pinned SHA-256" >&2
    return 1
  fi
  mkdir -p "$TOFU_BIN_DIR"
  unzip -q -o "$TOFU_ARCHIVE" tofu -d "$TOFU_BIN_DIR"
  if [[ -n "${GITHUB_PATH:-}" ]]; then echo "$TOFU_BIN_DIR" >> "$GITHUB_PATH"; fi
}

case "${1:-}" in
  pin) pin "${2:?version}" ;;
  install) install ;;
  *) echo "usage: $0 pin <version> | install" >&2; exit 2 ;;
esac
