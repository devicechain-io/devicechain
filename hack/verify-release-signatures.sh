#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Verify that every artifact a DeviceChain release publishes to a container registry was
# signed by THIS repository's release workflow -- and prove the check can fail.
#
#   hack/verify-release-signatures.sh <tag> [options]
#   hack/verify-release-signatures.sh --self-test
#
# For each of the release images and Helm charts it checks:
#   1. the cosign keyless SIGNATURE, bound to the workflow identity (certificate identity
#      + OIDC issuer) -- not merely "signed by somebody";
#   2. for images, the signed SPDX SBOM ATTESTATION (cosign verify-attestation);
#   3. the SLSA build PROVENANCE attestation (gh attestation verify, which checks it against
#      GitHub's attestation store and the same workflow identity), naming this artifact's
#      repository and digest together in one subject;
#   4. for charts, the Helm name and version in the manifest and in the config blob, and the
#      bytes of both blobs a pull downloads, against the digests in the signed manifest.
# Then it runs the NEGATIVE CONTROLS (below) so a green run means the verifier discriminates,
# and last it resolves every chart tag again: a tag that moved meanwhile fails the run. The
# verdict prints each chart as oci://...@sha256:...; only that reference is fixed, since a tag
# can still move later.
#
# Self-contained on purpose: a user can download this one file next to a release. The image
# and chart lists are embedded and checked against release.yml by backend/k8s/functionalarea's
# release contract test, so it cannot drift from what the release publishes.
#
# Options
#   --registry R            default ghcr.io/devicechain-io
#   --repo OWNER/REPO       default devicechain-io/devicechain (the workflow's home)
#   --workflow FILE         default release.yml (the workflow that signs)
#   --identity-regexp RE    replaces the derived certificate identity regexp entirely
#                           (the signing dry run uses it; a release verification must not)
#   --source-ref REF        git ref the provenance must name (default refs/tags/<tag>)
#   --issuer URL            default https://token.actions.githubusercontent.com
#   --image NAME            verify only this image (repeatable); default every image
#   --foreign-image REF     image NOT signed by the workflow for this tag, for negative
#                           control B (default: the v0.23.0 operator image BY DIGEST --
#                           ours, on the same registry as everything else checked here, so
#                           the control cannot fail over a third-party registry's outage;
#                           released before signing existed, and never signed for any
#                           newer tag in any case)
#   --skip-provenance       do not run `gh attestation verify` (explicit, never implicit)
#   --with-chart            with --image, verify the release's charts too
#   --skip-chart            do not verify charts
#   --list-images           print the release image names, one per line, and exit (the evidence
#                           pack builds its per-image SBOM list from this, so there is one list)
#
# Needs: cosign >= 3, jq, oras and sha256sum for charts, and (unless --skip-provenance)
# an authenticated gh.
#
# NEGATIVE CONTROLS. A verifier that only ever sees good input has never been shown to
# reject anything -- "cosign verify" returning 0 is worth exactly as much as the identity
# it was told to demand. So after the real checks:
#   A. the SAME signed image is verified against an identity that cannot match; this must
#      FAIL, with cosign's identity-mismatch error (proves the identity binding bites);
#   B. a FOREIGN image is verified against the real identity; this must FAIL with a
#      no-signature / identity error, not a pull error (a registry 404 "fails" too, for
#      the wrong reason, and would make this control pass over nothing).
set -euo pipefail

# Git Bash on Windows (MSYS) rewrites arguments that look like POSIX paths when it starts a
# native program such as cosign.exe or gh.exe, which mangles the identities and references
# passed below. Turn that conversion off for every command this script runs.
case "$(uname -s)" in
  MINGW* | MSYS*) export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*' ;;
esac

SELF="$(basename "$0")"
REGISTRY="ghcr.io/devicechain-io"
REPO="devicechain-io/devicechain"
WORKFLOW="release.yml"
ISSUER="https://token.actions.githubusercontent.com"
IDENTITY_RE=""
SOURCE_REF=""
FOREIGN=""
SKIP_PROV=0
SKIP_CHART=0
WITH_CHART=0
ONLY=()

# Keep in step with the release: every backend/services/<dir> with a main.go, the operator
# (backend/k8s), the edge agent (backend/edge/dc-edge-agent), the broker administrator and the
# broker (backend/admin/dc-broker-admin, backend/broker/dc-nats-server) and the console. The release
# contract test (backend/k8s/functionalarea) fails the build if this array and release.yml
# disagree. Helm charts are separate OCI artifacts with no image SBOM.
RELEASE_IMAGES=(
  ai-inference automation command-delivery dashboard-management device-management device-state
  event-management event-processing event-sources lwm2m-ingest mcp
  notification-management outbound-connectors sparkplug-ingest update-management
  user-management
  operator dc-edge-agent dc-broker-admin dc-nats-server frontend
)
RELEASE_CHARTS=(charts/devicechain charts/devicechain-fleet)
# Semantic versioning with a leading v: no leading zeros, no empty prerelease part. The
# release workflow's guard job holds the same expression (the release contract test compares them).
RELEASE_TAG_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?$'
DEFAULT_FOREIGN="ghcr.io/devicechain-io/operator@sha256:c3106468ae919b9f129fcf86b659808db10f9fdc49af3300d0cae71db35374dc"

die() { echo "error: $*" >&2; exit 2; }

# Escape regexp metacharacters so a tag / path matches literally. Slash is not special in
# ERE, so it is left alone (and sed's own delimiter is '#', not '/').
re_escape() { printf '%s' "$1" | sed -E 's#[].^$*+?(){}|\\[]#\\&#g'; }

derive_identity_re() { # <tag>
  printf '^https://github\.com/%s/\.github/workflows/%s@refs/tags/%s$' \
    "$(re_escape "$REPO")" "$(re_escape "$WORKFLOW")" "$(re_escape "$1")"
}

# verify_sig <ref> <identity-regexp>  -> prints the verified digest; cosign's stderr -> $ERR
verify_sig() {
  cosign verify \
    --certificate-identity-regexp "$2" \
    --certificate-oidc-issuer "$ISSUER" \
    "$1" 2>"$ERR" | jq -j '.[0].critical.image."docker-manifest-digest"'
}

verify_sbom() { # <ref> <identity-regexp>
  cosign verify-attestation --type spdxjson \
    --certificate-identity-regexp "$2" \
    --certificate-oidc-issuer "$ISSUER" \
    "$1" >/dev/null 2>"$ERR"
}

verify_prov() { # <repository> <digest> <tag>
  gh attestation verify "oci://$1@$2" --repo "$REPO" \
    --signer-workflow "$REPO/.github/workflows/$WORKFLOW" \
    --source-ref "${SOURCE_REF:-refs/tags/$3}" --format json >"$work/provenance" 2>"$ERR" || return 1
  # gh matches the digest and ignores the subject's name, and one attestation can carry many
  # subjects. Require this repository and this digest on the SAME subject.
  jq -e --arg name "$1" --arg sha "${2#sha256:}" '
    any(.[].verificationResult.statement.subject[]; .name == $name and .digest.sha256 == $sha)' \
    <"$work/provenance" >/dev/null 2>"$ERR" && return 0
  echo "no verified attestation has a subject named $1 with digest $2" >>"$ERR"
  return 1
}

fail_count=0
note_fail() { echo "  FAIL  $1"; sed -n '1,8s/^/        /p' "$ERR"; fail_count=$((fail_count + 1)); }

# The error a REAL rejection carries. A pull error / 404 / auth error is deliberately not
# in this list: it would make a control pass over a broken registry.
REJECTION_RE='no signatures found|no matching signatures|none of the expected identities matched|no matching attestations|expected SAN|certificate identity'

negative_controls() { # <identity-re> <tag> <image>
  local re="$1" tag="$2" img="$3" ref bogus foreign
  # A: right image, wrong identity.
  ref="$REGISTRY/$img:$tag"
  bogus='^https://github\.com/not-the-devicechain-repo/nothing/\.github/workflows/nope\.yml@refs/heads/main$'
  if verify_sig "$ref" "$bogus" >/dev/null; then
    echo "  CONTROL A FAILED: $ref verified against an identity that cannot match -- the verifier does not bind identity."
    fail_count=$((fail_count + 1))
  elif grep -qiE "$REJECTION_RE" "$ERR"; then
    echo "  ok    control A: a signed image is REJECTED under a wrong identity"
  else
    echo "  CONTROL A INCONCLUSIVE: it failed, but not with an identity/signature error:"
    head -5 "$ERR" | sed 's/^/        /'
    fail_count=$((fail_count + 1))
  fi
  # B: foreign image, real identity.
  foreign="${FOREIGN:-$DEFAULT_FOREIGN}"
  if verify_sig "$foreign" "$re" >/dev/null; then
    echo "  CONTROL B FAILED: $foreign verified under the release identity -- it must not."
    fail_count=$((fail_count + 1))
  elif grep -qiE "$REJECTION_RE" "$ERR"; then
    echo "  ok    control B: a foreign / unsigned image ($foreign) is REJECTED"
  else
    echo "  CONTROL B INCONCLUSIVE ($foreign): it failed, but not with an identity/signature error:"
    head -5 "$ERR" | sed 's/^/        /'
    fail_count=$((fail_count + 1))
  fi
}

# oras against $REGISTRY: plain http only for a registry on this machine.
oras_fetch() { # <manifest|blob> <reference>
  case "$REGISTRY" in
    localhost:* | 127.0.0.1:*) oras "$1" fetch --plain-http --output - "$2" ;;
    *) oras "$1" fetch --output - "$2" ;;
  esac
}
sha256_of() { printf 'sha256:%s' "$(sha256sum <"$1" | cut -d' ' -f1)"; }

# fetch_chart_blob <path> <what> <repository> <digest> <file>: one blob of a chart, which must
# hash to the digest the signed manifest gives it.
fetch_chart_blob() {
  local actual
  if ! oras_fetch blob "$3@$4" >"$5" 2>"$ERR"; then
    note_fail "$1  $2 fetch  ($4)"
    return 1
  fi
  actual="$(sha256_of "$5")"
  if [ "$actual" != "$4" ]; then
    note_fail "$1  $2 digest mismatch  (expected $4, got $actual)"
    return 1
  fi
}

# Charts that passed every check, as "<path> <digest>".
VERIFIED_CHARTS=()

# Resolve the tag, hash the raw manifest bytes, then use that digest for BOTH evidence checks.
# The chart's config and archive have digests of their own inside the manifest.
verify_chart() { # <path> <tag> <identity-re>
  local path="$1" tag="$2" re="$3" repo="$REGISTRY/$1" version="${2#v}"
  local digest pinned signed fields config layer
  if ! oras_fetch manifest "$repo:$version" >"$work/manifest" 2>"$ERR"; then
    note_fail "$path  manifest  ($repo:$version)"
    return
  fi
  digest="$(sha256_of "$work/manifest")"
  pinned="$repo@$digest"
  # Both charts have the SAME signing identity. Helm stamps their immutable
  # title and version into the manifest, so reject a cross-chart or cross-tag copy.
  if ! fields="$(jq -ej --arg name "${path##*/}" --arg version "$version" '
    if .config.mediaType != "application/vnd.cncf.helm.config.v1+json" or
       (.layers | length) != 1 or .layers[0].mediaType != "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
    then error("expected one Helm chart layer")
    elif .annotations["org.opencontainers.image.title"] != $name then "wrong chart"
    elif .annotations["org.opencontainers.image.version"] != $version then "wrong version"
    else .config.digest + " " + .layers[0].digest end' <"$work/manifest" 2>"$ERR")"; then
    note_fail "$path  invalid Helm manifest"
    return
  fi
  case "$fields" in
    "wrong chart"|"wrong version") note_fail "$path  $fields  ($pinned)"; return ;;
  esac
  if ! [[ "$fields" =~ ^sha256:[0-9a-f]{64}\ sha256:[0-9a-f]{64}$ ]]; then
    note_fail "$path  invalid config or layer digest"
    return
  fi
  config="${fields% *}" layer="${fields#* }"
  if ! signed="$(verify_sig "$pinned" "$re")"; then
    if grep -qiE "$REJECTION_RE" "$ERR"; then
      note_fail "$path  signature rejected  ($pinned)"
    else
      note_fail "$path  signature check failed  ($pinned)"
    fi
    return
  fi
  if [ "$signed" != "$digest" ]; then
    note_fail "$path  signature digest mismatch  ($pinned)"
    return
  fi
  echo "  ok    $path  signature  $digest"
  if [ "$SKIP_PROV" -eq 0 ]; then
    if ! verify_prov "$repo" "$digest" "$tag"; then
      note_fail "$path  provenance  ($pinned)"
      return
    fi
    echo "  ok    $path  provenance  $digest"
  fi
  # Helm downloads the config as well as the archive, and takes the chart's name from it.
  fetch_chart_blob "$path" config "$repo" "$config" "$work/config" || return 0
  if ! jq -e --arg name "${path##*/}" --arg version "$version" '.name == $name and .version == $version' \
       <"$work/config" >/dev/null 2>"$ERR"; then
    note_fail "$path  config is not ${path##*/} $version  ($config)"
    return
  fi
  echo "  ok    $path  config  $config"
  fetch_chart_blob "$path" layer "$repo" "$layer" "$work/layer" || return 0
  echo "  ok    $path  layer  $layer"
  VERIFIED_CHARTS+=("$path $digest")
}

# The checks above describe the digest each tag named when they started. Resolve the tags again
# as the LAST thing before the verdict, so a tag that moved meanwhile is not reported verified.
recheck_chart_tags() { # <tag>
  local entry path digest now
  for entry in ${VERIFIED_CHARTS[@]+"${VERIFIED_CHARTS[@]}"}; do
    path="${entry% *}" digest="${entry#* }"
    if ! oras_fetch manifest "$REGISTRY/$path:${1#v}" >"$work/manifest" 2>"$ERR"; then
      note_fail "$path  tag re-check  ($REGISTRY/$path:${1#v})"
      continue
    fi
    now="$(sha256_of "$work/manifest")"
    [ "$now" = "$digest" ] || note_fail "$path  tag moved during verification  (verified $digest, now $now)"
  done
}

charts_wanted() { [ "$SKIP_CHART" -eq 0 ] && { [ "${#ONLY[@]}" -eq 0 ] || [ "$WITH_CHART" -eq 1 ]; }; }

run_checks() { # <tag>
  local tag="$1" re="$IDENTITY_RE" name ref digest pinned
  [ -n "$re" ] || re="$(derive_identity_re "$tag")"
  echo "identity : $re"
  echo "issuer   : $ISSUER"
  echo "registry : $REGISTRY"
  echo

  local images=("${RELEASE_IMAGES[@]}")
  [ "${#ONLY[@]}" -eq 0 ] || images=("${ONLY[@]}")

  for name in "${images[@]}"; do
    ref="$REGISTRY/$name:$tag"
    if digest="$(verify_sig "$ref" "$re")" && [ -n "$digest" ]; then
      echo "  ok    $name  signature  $digest"
    else
      note_fail "$name  signature  ($ref)"
      continue
    fi
    # Everything else is verified against the DIGEST that was just verified, so a tag
    # moved between the checks cannot make them describe different bytes.
    pinned="$REGISTRY/$name@$digest"
    if verify_sbom "$pinned" "$re"; then echo "  ok    $name  sbom attestation"; else note_fail "$name  sbom attestation"; fi
    if [ "$SKIP_PROV" -eq 0 ]; then
      if verify_prov "$REGISTRY/$name" "$digest" "$tag"; then echo "  ok    $name  provenance"; else note_fail "$name  provenance"; fi
    fi
  done

  if charts_wanted; then
    for name in "${RELEASE_CHARTS[@]}"; do
      # Fleet first shipped as an OCI chart in v1.18, including its prereleases.
      if [[ "$name" == charts/devicechain-fleet && "$tag" =~ ^v(0\.[0-9]+|1\.([0-9]|1[0-7]))\. ]]; then
        echo "  skip  $name is not part of $tag"
        continue
      fi
      verify_chart "$name" "$tag" "$re"
    done
  fi

  echo
  negative_controls "$re" "$tag" "${images[0]}"
  recheck_chart_tags "$tag"

  echo
  if [ "$fail_count" -gt 0 ]; then
    echo "$SELF: $fail_count check(s) FAILED for $tag"
    return 1
  fi
  echo "$SELF: requested checks passed for $tag, including both negative controls."
  echo "Charts verified: ${#VERIFIED_CHARTS[@]}"
  for name in ${VERIFIED_CHARTS[@]+"${VERIFIED_CHARTS[@]}"}; do
    echo "  oci://$REGISTRY/${name% *}@${name#* }"
  done
}

# --self-test: the pure parts, with no network. The cosign-facing parts are exercised by
# release-signing-dryrun.yml against a real (throwaway) signature.
self_test() {
  local bad=0 re good other
  re="$(derive_identity_re v1.2.3-rc.1)"
  [ "$re" = '^https://github\.com/devicechain-io/devicechain/\.github/workflows/release\.yml@refs/tags/v1\.2\.3-rc\.1$' ] \
    || { echo "FAIL derived identity: $re"; bad=1; }
  # The derived regexp must match its own tag and NOTHING else: not another tag, not a
  # branch, not a lookalike repo (the failure that makes identity binding worthless).
  good='https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/v1.2.3-rc.1'
  grep -qE "$re" <<<"$good" || { echo "FAIL regexp rejects its own identity"; bad=1; }
  for other in \
    'https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/v1.2.3-rc.10' \
    'https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/v1.2.3' \
    'https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/heads/main' \
    'https://github.com/devicechain-io/devicechain/.github/workflows/ci.yml@refs/tags/v1.2.3-rc.1' \
    'https://github.com/evil/devicechain/.github/workflows/release.yml@refs/tags/v1.2.3-rc.1' \
    'https://github.com/devicechain-io/devicechainX.github/workflows/release.yml@refs/tags/v1.2.3-rc.1' \
    'https://github.com/devicechain-io/devicechain/.github/workflows/releaseXyml@refs/tags/v1.2.3-rc.1'; do
    if grep -qE "$re" <<<"$other"; then echo "FAIL regexp accepted: $other"; bad=1; fi
  done
  [ "${#RELEASE_IMAGES[@]}" -ge 18 ] || { echo "FAIL image list suspiciously short"; bad=1; }
  if [ "$bad" -eq 0 ]; then echo "$SELF self-test: ok"; else echo "$SELF self-test: FAILED"; return 1; fi
}

tag=""
while [ $# -gt 0 ]; do
  case "$1" in
    --self-test) self_test; exit $? ;;
    --list-images) printf '%s
' "${RELEASE_IMAGES[@]}"; exit 0 ;;
    --registry) REGISTRY="${2:?}"; shift 2 ;;
    --repo) REPO="${2:?}"; shift 2 ;;
    --workflow) WORKFLOW="${2:?}"; shift 2 ;;
    --identity-regexp) IDENTITY_RE="${2:?}"; shift 2 ;;
    --source-ref) SOURCE_REF="${2:?}"; shift 2 ;;
    --issuer) ISSUER="${2:?}"; shift 2 ;;
    --image) ONLY+=("${2:?}"); shift 2 ;;
    --foreign-image) FOREIGN="${2:?}"; shift 2 ;;
    --skip-provenance) SKIP_PROV=1; shift ;;
    --with-chart) WITH_CHART=1; shift ;;
    --skip-chart) SKIP_CHART=1; shift ;;
    -*) die "unknown option $1" ;;
    *) [ -z "$tag" ] || die "one tag only"; tag="$1"; shift ;;
  esac
done
[ -n "$tag" ] || die "usage: $SELF <tag> [options]   (e.g. $SELF v1.0.0)"
[[ "$tag" =~ $RELEASE_TAG_RE ]] || die "'$tag' is not a release tag (vX.Y.Z[-pre])"
for t in cosign jq; do command -v "$t" >/dev/null || die "$t is required"; done
if [ "$SKIP_PROV" -eq 0 ]; then command -v gh >/dev/null || die "gh is required for provenance (or pass --skip-provenance)"; fi
if charts_wanted; then
  for t in oras sha256sum; do
    command -v "$t" >/dev/null || die "$t is required to verify the Helm charts (or pass --skip-chart to leave them unverified)"
  done
fi

work="$(mktemp -d)"
ERR="$work/errors"
trap 'rm -rf "$work"' EXIT
run_checks "$tag"
