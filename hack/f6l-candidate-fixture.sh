#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

die() { echo "F6-L fixture: $*" >&2; exit 1; }

mode="${1:-}" sha="${2:-}"
repo=ghcr.io/devicechain-io/device-management
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "a full lowercase commit SHA is required"
[[ "$(git rev-parse HEAD)" == "$sha" ]] || die "checkout is from another commit"
status="$(git status --porcelain --untracked-files=all)"
[[ -z "$status" ]] || die "checkout is dirty"

tag_image() {
  local release="$1" ref="$2" before after
  [[ "$release" =~ ^v2\.0\.0-rc\.(0|[1-9][0-9]*)$ && "${ref%@*}" == "$repo" &&
     "${ref##*@}" =~ ^sha256:[0-9a-f]{64}$ ]] || die "expected an RC tag and its pushed writer ref"
  tmp="$(mktemp -d)"
  trap 'rm -f -- "$tmp/expected" "$tmp/resolve"; rmdir -- "$tmp"' EXIT
  printf '%s\n' "$ref" >"$tmp/expected"
  bash hack/verify-release-signatures.sh "$release" --image device-management \
    --source-digest "$sha" --expect-refs "$tmp/expected"
  if before="$(oras resolve "$repo:$sha" 2>"$tmp/resolve")"; then
    [[ "$before" == "${ref##*@}" ]] || die "SHA tag already points to another digest"
  else
    # Only a missing manifest permits creation. Auth and transport failures are fatal.
    [[ "$(<"$tmp/resolve")" == "Error response from registry: failed to resolve digest: $repo:$sha: not found" ]] ||
      { cat "$tmp/resolve" >&2; die "cannot resolve SHA tag"; }
    oras tag "$ref" "$sha"
  fi
  after="$(oras resolve "$repo:$sha")" || die "cannot read back SHA tag"
  [[ "$after" == "${ref##*@}" ]] || die "SHA tag digest changed"
  printf 'Fixture image: %s:%s@%s\n' "$repo" "$sha" "${ref##*@}"
}

if [[ "$mode" == tag && $# == 4 ]]; then
  tag_image "$3" "$4"
  exit
fi
platform="${3:-}"
[[ "$platform" == kind || "$platform" == gke ]] || die "expected kind or gke"
runner_dir="${4:?expected an absolute F6L fixture directory}"
[[ "$runner_dir" == /* ]] || die "expected an absolute F6L fixture directory"
fixture="$runner_dir/$platform/$sha"

check_images() {
  local candidate bridge
  [[ "$F6L_IMAGE" == "$repo:$sha" && "$F6L_PREVIOUS" =~ :v?1\.18\.(0|[1-9][0-9]*)$ ]] ||
    die "expected the candidate SHA tag and a v1.18 bridge tag"
  candidate="$(oras resolve "$F6L_IMAGE")" || die "cannot resolve candidate tag"
  bridge="$(oras resolve "$F6L_PREVIOUS")" || die "cannot resolve bridge tag"
  [[ "$candidate" == "${F6L_WRITER_REF##*@}" ]] || die "candidate tag digest changed"
  [[ "$bridge" == "${F6L_BRIDGE_WRITER_REF##*@}" ]] || die "bridge tag digest changed"
  [[ "$candidate" != "$bridge" && "$F6L_IMAGE_DIGEST" != "$F6L_PREVIOUS_DIGEST" ]] ||
    die "candidate and bridge digests must differ"
}

k() { kubectl --kubeconfig "${F6L_KUBECONFIG:?}" -n "${F6L_NAMESPACE:?}" "$@"; }

stamp() {
  local hashes uid
  hashes="$(cd "$fixture" && sha256sum receipt.json tenant.env)" || return
  uid="$(k get namespace kube-system -o jsonpath='{.metadata.uid}')" || return
  [[ -n "$uid" ]] || die "missing fixture cluster UID"
  jq -cn --arg sha "$sha" --arg platform "$platform" --arg cluster "$uid" \
    --arg namespace "$F6L_NAMESPACE" --arg instance "${F6L_INSTANCE:?}" \
    --arg server "${F6L_SERVER:?}" --arg scheme "${F6L_SCHEME:-https}" \
    --arg image "$F6L_IMAGE" --arg digest "$F6L_IMAGE_DIGEST" --arg writer "$F6L_WRITER_REF" \
    --arg bridge "$F6L_PREVIOUS" --arg bridgeDigest "$F6L_PREVIOUS_DIGEST" --arg bridgeWriter "$F6L_BRIDGE_WRITER_REF" \
    --arg hashes "$hashes" \
    '{$sha,$platform,$cluster,$namespace,$instance,$server,$scheme,$image,$digest,$writer,$bridge,$bridgeDigest,$bridgeWriter,$hashes}'
}

case "$mode:$#" in
  seed:5)
    # shellcheck source=/dev/null
    source "$runner_dir/$platform.env"
    probe="${F6L_PROBE:?set F6L_PROBE to an absolute path to the candidate apiprobe}"
    [[ "$probe" == /* && "$("$probe" bulkchange f6l --phase revision)" == "$sha" ]] ||
      die "apiprobe must be built from this clean commit"
    check_images
    bash hack/stamped-candidate.sh writer "$F6L_WRITER_REF" "$F6L_IMAGE_DIGEST"
    bash hack/stamped-candidate.sh writer "$F6L_BRIDGE_WRITER_REF" "$F6L_PREVIOUS_DIGEST"
    # Seed only once the already-provisioned instance actually runs the expected writer.
    k get pods -l devicechain.io/functional-area=device-management -o json |
      jq -e --arg image "$F6L_IMAGE" --arg digest "$F6L_IMAGE_DIGEST" '
        (.items | length > 0) and all(.items[];
          .spec.containers[0] as $writer | $writer.image == $image and
          any(.status.containerStatuses[]?; .name == $writer.name and .ready and
            (.imageID | split("/") | last | split("@") | last) == $digest))' >/dev/null ||
      die "fixture pods do not run the expected candidate digest"
    umask 077
    mkdir -p "$runner_dir/$platform"
    mkdir "$fixture"
    (cd "$fixture" && "$probe" bulkchange f6l-fixture --tenant "$5" --instance "$F6L_INSTANCE" \
      --server "$F6L_SERVER" --scheme "${F6L_SCHEME:-https}" --receipt receipt.json --env tenant.env)
    check_images
    expected="$(stamp)"
    printf '%s\n' "$expected" >"$fixture/stamp.json"
    printf 'Ready: %s\n' "$fixture"
    ;;
  check:4)
    [[ -s "$fixture/stamp.json" && -s "$fixture/receipt.json" && -s "$fixture/tenant.env" ]] ||
      die "missing completed $platform fixture for $sha"
    [[ "$(jq -er .sha "$fixture/stamp.json")" == "$sha" ]] || die "fixture is from another commit"
    check_images
    expected="$(stamp)"
    [[ "$(<"$fixture/stamp.json")" == "$expected" ]] || die "fixture receipt, runtime digests or target changed"
    ;;
  *) die "expected tag SHA RC WRITER_REF, seed SHA PLATFORM F6L_DIR TENANT, or check SHA PLATFORM F6L_DIR" ;;
esac
