#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Push a packaged Helm chart to an OCI registry, and finish the push when the registry is slow to
# show what it has just stored.
#
#   hack/push-chart.sh <registry/path/chart> <version> <chart.tgz> [--plain-http]
#
# `helm push` stores the manifest by digest, reads it back, and then tags it. ghcr can answer that
# read with a 404 for a manifest it HAS stored, and helm stops with
#   failed to perform "Tag" on destination: sha256:...: not found
# leaving the chart in the registry with no tag. Only for that error, this waits until the digest
# resolves and gives it the tag: the same bytes, no second push. Any other error fails at once, and
# a digest that does not appear within DC_CHART_TAG_WAIT seconds (default 90) fails too.
#
# Prints helm's own output, and always a "Digest: sha256:..." line on success.
# Needs: helm, logged in to the registry, and oras, which reuses helm's login.
set -euo pipefail

[ $# -ge 3 ] || { echo "usage: $0 <registry/path/chart> <version> <chart.tgz> [--plain-http]" >&2; exit 2; }
repo="$1" version="$2" tgz="$3"
shift 3
command -v oras >/dev/null || { echo "error: oras is required" >&2; exit 2; }

log="$(mktemp)"
trap 'rm -f "$log"' EXIT
rc=0
helm push "$tgz" "oci://${repo%/*}" "$@" >"$log" 2>&1 || rc=$?
cat "$log"
[ "$rc" -ne 0 ] || exit 0

digest="$(sed -nE 's/.*failed to perform "Tag" on destination: (sha256:[0-9a-f]{64}): not found.*/\1/p' "$log" | tail -n1)"
[ -n "$digest" ] || exit "$rc"

config="$(helm env HELM_REGISTRY_CONFIG)"
deadline=$((SECONDS + ${DC_CHART_TAG_WAIT:-90}))
echo "waiting for $repo@$digest to resolve"
# oras tag reads the digest and then writes the tag, so it cannot tag before the digest resolves.
until oras tag --registry-config "$config" "$@" "$repo@$digest" "$version" >"$log" 2>&1; do
  cat "$log"
  grep -qi 'not found' "$log" || { echo "error: could not tag $repo@$digest" >&2; exit 1; }
  [ "$SECONDS" -lt "$deadline" ] || { echo "error: $repo@$digest did not resolve in time" >&2; exit 1; }
  sleep "${DC_CHART_TAG_INTERVAL:-3}"
done
echo "Pushed: $repo:$version"
echo "Digest: $digest"
