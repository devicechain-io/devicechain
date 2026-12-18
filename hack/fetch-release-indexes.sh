#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Fetch the exact image index bytes of every pushed image record, anonymously and by digest,
# into the record's own directory (ref-<artifact>/index.json), for
# `releasemanifest generate --require-indexes` to check their hash, platform descriptors and
# correspondence to the complete sign matrix.
#
#   SIGN=<sign matrix JSON> REGISTRY=ghcr.io/devicechain-io hack/fetch-release-indexes.sh <release-refs dir>
#
# Used by release.yml twice: by the release-indexes job, which every immutable publication
# (npm, NuGet, the CLI Release) waits for, and by the cli job that stamps the manifest.
set -euo pipefail

refs="${1:?usage: fetch-release-indexes.sh <release-refs dir>}"
: "${REGISTRY:?REGISTRY must name the release registry}"
host="${REGISTRY%%/*}"
# Refuse a missing or empty image inventory before making any registry requests.
images="$(jq -er '.[] | select(.kind == "image") | .artifact' <<<"$SIGN")"
for dir in "$refs"/ref-*; do
  artifact="${dir##*/ref-}"
  grep -Fxq -- "$artifact" <<<"$images" || continue
  ref="$(head -n1 "$dir/ref.txt")"
  if [[ "${ref%@*}" != "$REGISTRY/$artifact" || ! "${ref#*@}" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "::error::Invalid pushed image record for $artifact"
    exit 1
  fi
  path="${REGISTRY#*/}/$artifact"
  # Anonymously, as a kubelet pulls: a package first pushed private fails here.
  if ! token="$(curl -fsSL --retry 3 "https://$host/token?service=$host&scope=repository:$path:pull" | jq -er .token)" ||
    ! curl -fsSL --retry 3 -o "$dir/index.json" \
      -H "Authorization: Bearer $token" \
      -H "Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json" \
      "https://$host/v2/$path/manifests/${ref#*@}"; then
    echo "::error::Cannot fetch the pushed index for $artifact anonymously: the package may be private, or the digest absent"
    exit 1
  fi
done
