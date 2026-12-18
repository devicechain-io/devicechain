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
#      repository and digest together in one subject, and with --source-digest the commit;
#   4. for charts, the Helm name and version in the manifest and in the config blob, and the
#      bytes of both blobs a pull downloads, against the digests in the signed manifest.
# None of that tells the artifact a tag names from an OLDER one of the same tag, which was signed
# and attested too: the release also passes --expect-refs, the digests its build jobs pushed.
# Then it runs the NEGATIVE CONTROLS (below) so a green run means the verifier discriminates,
# and last it reads every tag once more and fails on one that names something else by then.
#
# WHAT A PASS CLAIMS. It vouches for the DIGESTS it prints, and for nothing else. Tags are read
# one after another, so no number of reads can show that a tag stayed still, and any tag can move
# afterwards. Deploy the digests.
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
#   --source-digest SHA     commit the provenance must name, 40 hex digits (default: not checked,
#                           and the output says so)
#   --expect-refs FILE      the artifacts that were pushed, one REGISTRY/NAME@sha256:... a line;
#                           verify every chart under charts/ in FILE and require an exact match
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
#   --skip-chart            do not verify charts (not with --with-chart)
#   --list-images [TAG]     print the release image names, one per line, and exit (the evidence
#                           pack builds its per-image SBOM list from this, so there is one list)
#
# Needs: cosign >= 3, jq, oras, sha256sum and (unless --skip-provenance) an authenticated gh.
#
# NEGATIVE CONTROLS. A verifier that only ever sees good input has never been shown to
# reject anything -- "cosign verify" returning 0 is worth exactly as much as the identity
# it was told to demand. So after the real checks:
#   A. the SAME signed image, by digest, is verified against an identity that cannot match; this must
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
SOURCE_DIGEST=""
EXPECT_REFS=""
FOREIGN=""
SKIP_PROV=0
SKIP_CHART=0
WITH_CHART=0
ONLY=()

# Keep in step with the release: every backend/services/<dir> with a main.go, the operator
# (backend/k8s), the edge agent (backend/edge/dc-edge-agent), the broker administrator and the
# broker (backend/admin/dc-broker-admin, backend/broker/dc-nats-server), the fleet provider and the console. The release
# contract test (backend/k8s/functionalarea) fails the build if this array and release.yml
# disagree. Helm charts are separate OCI artifacts with no image SBOM.
RELEASE_IMAGES=(
  ai-inference automation command-delivery dashboard-management device-management device-state
  event-management event-processing event-sources lwm2m-ingest mcp
  notification-management outbound-connectors sparkplug-ingest update-management
  user-management
  operator dc-edge-agent dc-broker-admin dc-nats-server fleet-provider frontend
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
    --source-ref "${SOURCE_REF:-refs/tags/$3}" ${SOURCE_DIGEST:+--source-digest "$SOURCE_DIGEST"} \
    --format json >"$work/provenance" 2>"$ERR" || return 1
  # gh matches the digest and ignores the subject's name, and one attestation can carry many
  # subjects. Require this repository and this digest on the SAME subject.
  # Output jq cannot read is a check that was not made, not evidence that something is wrong.
  local named=""
  named="$(jq --arg name "$1" --arg sha "${2#sha256:}" '
    any(.[].verificationResult.statement.subject[]; .name == $name and .digest.sha256 == $sha)' \
    <"$work/provenance" 2>"$ERR")" || named=""
  case "$named" in
    true) return 0 ;;
    false) echo "no verified attestation has a subject named $1 with digest $2" >"$ERR" ;;
    *) echo "could not read the result of gh attestation verify" >>"$ERR" ;;
  esac
  return 1
}

fail_count=0
note_fail() { echo "  FAIL  $1"; sed -n '1,8s/^/        /p' "$ERR"; fail_count=$((fail_count + 1)); }

# The error a REAL rejection carries. A pull error / 404 / auth error is deliberately not
# in this list: it would make a control pass over a broken registry.
REJECTION_RE='no signatures found|no matching signatures|none of the expected identities matched|no matching attestations|expected SAN|certificate identity'
# The subset that says a signature WAS found and its identity is wrong.
IDENTITY_RE_ERR='none of the expected identities matched|expected SAN|certificate identity'
# The same distinction for gh: no attestation for the digest, or one that names something else.
# Only the attestation store's own 404 counts, not a registry's.
PROV_REJECTION_RE='HTTP 404: Not Found \([^ ]*/attestations/|no attestations found|expected SourceRepository(Ref|Digest) to be|verifying with issuer|no verified attestation has a subject named'
# reason <regexp>: "rejected" when $ERR is a verdict on the evidence, "check failed" when the check
# itself could not be made (a timeout, a 503, a registry error).
reason() { if grep -qiE "$1" "$ERR"; then echo rejected; else echo "check failed"; fi; }

negative_controls() { # <identity-re> <verified image reference, by digest>
  local re="$1" ref="$2" bogus foreign
  # A: right image, wrong identity. By digest: the tag can move to an image nobody signed, and
  # "no signature" would then say nothing about identity.
  bogus='^https://github\.com/not-the-devicechain-repo/nothing/\.github/workflows/nope\.yml@refs/heads/main$'
  if [ -z "$ref" ]; then
    echo "  CONTROL A NOT RUN: no image verified"
    fail_count=$((fail_count + 1))
  elif verify_sig "$ref" "$bogus" >/dev/null; then
    echo "  CONTROL A FAILED: $ref verified against an identity that cannot match -- the verifier does not bind identity."
    fail_count=$((fail_count + 1))
  elif grep -qiE "$IDENTITY_RE_ERR" "$ERR"; then
    echo "  ok    control A: a signed image is REJECTED under a wrong identity"
  else
    echo "  CONTROL A INCONCLUSIVE: it failed, but not with an identity error:"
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
# Images whose signature verified, in the same form.
SIGNED_IMAGES=()
# --expect-refs, in the same form.
EXPECTED=()

load_expected_refs() { # <file>
  local line name digest entry
  [ -r "$1" ] || die "cannot read $1"
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    [ -n "$line" ] || continue
    name="${line#"$REGISTRY/"}" digest="${line##*@}"
    name="${name%@*}"
    if [ "$line" != "$REGISTRY/$name@$digest" ] || ! [[ "$name" =~ ^[a-z0-9/._-]+$ && "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]; then
      die "$1: '$line' is not a reference in $REGISTRY by digest"
    fi
    for entry in ${EXPECTED[@]+"${EXPECTED[@]}"}; do
      [ "${entry% *}" != "$name" ] || die "$1 names $name twice"
    done
    EXPECTED+=("$name $digest")
  done <"$1"
  [ "${#EXPECTED[@]}" -gt 0 ] || die "$1 names no artifact"
}

# What was verified must be what was pushed, both ways. An artifact that already failed a check is
# not reported again here.
check_expected_refs() { # <every name this run checked>...
  local entry want name found
  : >"$ERR"
  for entry in ${SIGNED_IMAGES[@]+"${SIGNED_IMAGES[@]}"} ${VERIFIED_CHARTS[@]+"${VERIFIED_CHARTS[@]}"}; do
    found=""
    for want in "${EXPECTED[@]}"; do
      [ "${want% *}" != "${entry% *}" ] || found="${want#* }"
    done
    if [ -z "$found" ]; then
      note_fail "${entry% *}  is not in the list of pushed artifacts"
    elif [ "$found" != "${entry#* }" ]; then
      note_fail "${entry% *}  is not the artifact that was pushed  (pushed $found, the tag names ${entry#* })"
    fi
  done
  for want in "${EXPECTED[@]}"; do
    found=""
    for name in "$@"; do [ "$name" != "${want% *}" ] || found=1; done
    [ -n "$found" ] || note_fail "${want% *}  was pushed and not checked  (${want#* })"
  done
}

# Resolve the tag, hash the raw manifest bytes, then use that digest for BOTH evidence checks.
# The chart's config and archive have digests of their own inside the manifest.
verify_chart() { # <path> <tag> <identity-re>
  local path="$1" tag="$2" re="$3" repo="$REGISTRY/$1" version="${2#v}"
  local digest pinned signed fields config layer same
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
    note_fail "$path  signature $(reason "$REJECTION_RE")  ($pinned)"
    return
  fi
  if [ "$signed" != "$digest" ]; then
    note_fail "$path  signature digest mismatch  ($pinned)"
    return
  fi
  echo "  ok    $path  signature  $digest"
  if [ "$SKIP_PROV" -eq 0 ]; then
    if ! verify_prov "$repo" "$digest" "$tag"; then
      note_fail "$path  provenance $(reason "$PROV_REJECTION_RE")  ($pinned)"
      return
    fi
    echo "  ok    $path  provenance  $digest"
  fi
  # Helm downloads the config as well as the archive, and takes the chart's name from it.
  fetch_chart_blob "$path" config "$repo" "$config" "$work/config" || return 0
  if ! same="$(jq --arg name "${path##*/}" --arg version "$version" --arg tag "$tag" '
       .name == $name and .version == $version and .appVersion == $tag' <"$work/config" 2>"$ERR")"; then
    note_fail "$path  config is not readable  ($config)"
    return
  fi
  if [ "$same" != true ]; then
    note_fail "$path  config is not ${path##*/} $version  ($config)"
    return
  fi
  echo "  ok    $path  config  $config"
  fetch_chart_blob "$path" layer "$repo" "$layer" "$work/layer" || return 0
  echo "  ok    $path  layer  $layer"
  VERIFIED_CHARTS+=("$path $digest")
}

# Every tag is read once more after all the other checks, so that a pass does not describe a tag
# already known to name something else. Once: see WHAT A PASS CLAIMS above.
recheck_tag() { # <name> <digest> <tag>
  local now
  if ! oras_fetch manifest "$REGISTRY/$1:$3" >"$work/manifest" 2>"$ERR"; then
    note_fail "$1  tag re-check  ($REGISTRY/$1:$3)"
    return
  fi
  now="$(sha256_of "$work/manifest")"
  [ "$now" = "$2" ] || note_fail "$1  tag moved during verification  (verified $2, now $now)"
}
recheck_tags() { # <tag>
  local entry
  for entry in ${SIGNED_IMAGES[@]+"${SIGNED_IMAGES[@]}"}; do recheck_tag "${entry% *}" "${entry#* }" "$1"; done
  for entry in ${VERIFIED_CHARTS[@]+"${VERIFIED_CHARTS[@]}"}; do recheck_tag "${entry% *}" "${entry#* }" "${1#v}"; done
}

charts_wanted() { [ "$SKIP_CHART" -eq 0 ] && { [ "${#ONLY[@]}" -eq 0 ] || [ "$WITH_CHART" -eq 1 ]; }; }

release_images() { # [tag]
  local name
  for name in "${RELEASE_IMAGES[@]}"; do
    if [[ "$name" == fleet-provider && "${1:-}" =~ ^v[01]\. ]]; then continue; fi
    printf '%s\n' "$name"
  done
}

run_checks() { # <tag>
  local tag="$1" re="$IDENTITY_RE" name ref digest pinned entry chart charts=()
  [ -n "$re" ] || re="$(derive_identity_re "$tag")"
  echo "identity : $re"
  echo "issuer   : $ISSUER"
  echo "registry : $REGISTRY"
  if [ "$SKIP_PROV" -eq 0 ]; then echo "commit   : ${SOURCE_DIGEST:-not checked (pass --source-digest)}"; fi
  echo

  local images=()
  if [ "${#ONLY[@]}" -eq 0 ]; then
    mapfile -t images < <(release_images "$tag")
  else
    images=("${ONLY[@]}")
  fi

  for name in "${images[@]}"; do
    ref="$REGISTRY/$name:$tag"
    if digest="$(verify_sig "$ref" "$re")" && [ -n "$digest" ]; then
      echo "  ok    $name  signature  $digest"
      SIGNED_IMAGES+=("$name $digest")
    else
      note_fail "$name  signature  ($ref)"
      continue
    fi
    # Everything else is verified against the DIGEST that was just verified, so a tag
    # moved between the checks cannot make them describe different bytes.
    pinned="$REGISTRY/$name@$digest"
    if verify_sbom "$pinned" "$re"; then echo "  ok    $name  sbom attestation"; else note_fail "$name  sbom attestation"; fi
    if [ "$SKIP_PROV" -eq 0 ]; then
      if verify_prov "$REGISTRY/$name" "$digest" "$tag"; then echo "  ok    $name  provenance"; else note_fail "$name  provenance $(reason "$PROV_REJECTION_RE")"; fi
    fi
  done

  if charts_wanted; then
    for name in "${RELEASE_CHARTS[@]}"; do
      # Fleet first shipped as an OCI chart in v1.18, including its prereleases.
      if [[ "$name" == charts/devicechain-fleet && "$tag" =~ ^v(0\.[0-9]+|1\.([0-9]|1[0-7]))\. ]]; then
        echo "  skip  $name is not part of $tag"
        continue
      fi
      charts+=("$name")
    done
    # Check every chart from the push records as well as the charts required for this tag.
    for entry in ${EXPECTED[@]+"${EXPECTED[@]}"}; do
      name="${entry% *}"
      [[ "$name" == charts/* ]] || continue
      for chart in ${charts[@]+"${charts[@]}"}; do
        if [ "$chart" = "$name" ]; then continue 2; fi
      done
      charts+=("$name")
    done
    [ "${#charts[@]}" -gt 0 ] || die "no chart to verify for $tag"
    for name in "${charts[@]}"; do verify_chart "$name" "$tag" "$re"; done
  fi

  echo
  ref="${SIGNED_IMAGES[0]-}"
  negative_controls "$re" "${ref:+$REGISTRY/${ref% *}@${ref#* }}"
  [ -z "$EXPECT_REFS" ] || check_expected_refs "${images[@]}" ${charts[@]+"${charts[@]}"}
  if [ "$fail_count" -eq 0 ] && [ "${#VERIFIED_CHARTS[@]}" -ne "${#charts[@]}" ]; then
    echo "  FAIL  ${#VERIFIED_CHARTS[@]} of ${#charts[@]} charts verified, and no check said why"
    fail_count=1
  fi
  recheck_tags "$tag"

  echo
  if [ "$fail_count" -gt 0 ]; then
    echo "$SELF: $fail_count check(s) FAILED for $tag"
    return 1
  fi
  echo "$SELF: requested checks passed for $tag, including both negative controls."
  echo "This vouches for the digests below, not for the tags: a tag can move at any time."
  echo "Images verified: ${#SIGNED_IMAGES[@]}"
  for name in "${SIGNED_IMAGES[@]}"; do echo "  $REGISTRY/${name% *}@${name#* }"; done
  echo "Charts verified: ${#VERIFIED_CHARTS[@]}"
  for name in ${VERIFIED_CHARTS[@]+"${VERIFIED_CHARTS[@]}"}; do
    echo "  oci://$REGISTRY/${name% *}@${name#* }"
  done
}

# Run the full checks on local OCI fixtures. Only the registry and signing tools are stubbed.
# release-signing-dryrun.yml also exercises them against real throwaway signatures.
self_test_charts() (
  local unsigned="$1" tag=v1.18.0-rc.1 version=1.18.0-rc.1 name config layer image
  work="$(mktemp -d)" || exit 2
  trap 'rm -rf "$work"' EXIT
  ERR="$work/errors"
  # shellcheck disable=SC2030 # this subshell owns its own ONLY
  ONLY=(operator)
  WITH_CHART=1
  printf 'image' >"$work/image"
  image="$(sha256_of "$work/image")"
  for name in devicechain devicechain-fleet; do
    printf '{"name":"%s","version":"%s","appVersion":"%s"}' "$name" "$version" "$tag" >"$work/config-fixture"
    printf 'archive of %s' "$name" >"$work/layer-fixture"
    config="$(sha256_of "$work/config-fixture")"
    layer="$(sha256_of "$work/layer-fixture")"
    # Digest filenames omit the colon so the fixtures work under Git Bash too.
    mv "$work/config-fixture" "$work/${config#sha256:}"
    mv "$work/layer-fixture" "$work/${layer#sha256:}"
    jq -cn --arg name "$name" --arg version "$version" --arg config "$config" --arg layer "$layer" '{
      config: {mediaType: "application/vnd.cncf.helm.config.v1+json", digest: $config},
      layers: [{mediaType: "application/vnd.cncf.helm.chart.content.v1.tar+gzip", digest: $layer}],
      annotations: {"org.opencontainers.image.title": $name, "org.opencontainers.image.version": $version}
    }' >"$work/$name.manifest"
  done
  oras() {
    local ref="${!#}" path
    case "$1:$ref" in
      "manifest:$REGISTRY/operator:$tag") cat "$work/image" ;;
      manifest:*/charts/*":$version") path="${ref%:*}"; cat "$work/${path##*/}.manifest" ;;
      blob:*/charts/*@sha256:*) cat "$work/${ref##*:}" ;;
      *) return 1 ;;
    esac
  }
  cosign() {
    local ref="${!#}" path digest="$image"
    local identity="https://github.com/$REPO/.github/workflows/$WORKFLOW@refs/tags/$tag"
    if [ "$1" = verify-attestation ]; then return 0; fi
    if ! [[ "$identity" =~ $3 ]]; then echo 'certificate identity mismatch' >&2; return 1; fi
    case "$ref" in
      "$DEFAULT_FOREIGN") echo 'no signatures found' >&2; return 1 ;;
      "$REGISTRY/operator:$tag"|"$REGISTRY/operator@$image") ;;
      */charts/*@sha256:*)
        path="${ref%@*}"
        digest="$(sha256_of "$work/${path##*/}.manifest")"
        [ "$ref" = "$path@$digest" ] || return 1
        if [ "$unsigned" -eq 1 ] && [ "${path##*/}" = devicechain-fleet ]; then
          echo 'no signatures found' >&2; return 1
        fi ;;
      *) return 1 ;;
    esac
    printf '[{"critical":{"image":{"docker-manifest-digest":"%s"}}}]' "$digest"
  }
  gh() {
    local ref="${3#oci://}"
    jq -cn --arg name "${ref%@*}" --arg sha "${ref##*:}" \
      '[{verificationResult: {statement: {subject: [{name: $name, digest: {sha256: $sha}}]}}}]'
  }
  run_checks "$tag"
)

# --self-test needs no network or credentials.
self_test() {
  local bad=0 re good other out rc=0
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
  [ "${#RELEASE_CHARTS[@]}" -ge 2 ] || { echo "FAIL chart list suspiciously short"; bad=1; }
  for good in v1.18.0 v1.18.0-rc.1; do
    [[ "$good" =~ $RELEASE_TAG_RE ]] || { echo "FAIL tag rejected: $good"; bad=1; }
  done
  for other in 1.18.0 v1.18 v01.18.0 v1.18.0-rc.01 v1.18.0- v1.18.0+build; do
    if [[ "$other" =~ $RELEASE_TAG_RE ]]; then echo "FAIL tag accepted: $other"; bad=1; fi
  done
  if out="$(self_test_charts 0)" && grep -qF 'Charts verified: 2' <<<"$out" &&
     grep -qF 'control A: a signed image is REJECTED' <<<"$out" &&
     grep -qE 'control B: a foreign / unsigned image .* is REJECTED' <<<"$out"; then
    grep -F ' is REJECTED' <<<"$out"
  else
    printf 'FAIL signed chart fixtures or controls A/B\n%s\n' "$out"
    bad=1
  fi
  out="$(self_test_charts 1)" || rc=$?
  if [ "$rc" -eq 1 ] && grep -qF 'FAIL  charts/devicechain-fleet  signature rejected' <<<"$out" &&
     grep -qF '1 check(s) FAILED' <<<"$out"; then
    echo '  ok    control C: an unsigned fleet chart is REJECTED'
  else
    printf 'FAIL unsigned fleet chart control\n%s\n' "$out"
    bad=1
  fi
  if [ "$bad" -eq 0 ]; then echo "$SELF self-test: ok"; else echo "$SELF self-test: FAILED"; return 1; fi
}

tag=""
while [ $# -gt 0 ]; do
  # shellcheck disable=SC2031 # the self-test subshell never leaks ONLY
  case "$1" in
    --self-test) self_test; exit $? ;;
    --list-images)
      [ "$#" -le 2 ] && { [ "$#" -eq 1 ] || [[ "$2" =~ $RELEASE_TAG_RE ]]; } || die "usage: $SELF --list-images [tag]"
      release_images "${2:-}"
      exit 0
      ;;
    --registry) REGISTRY="${2:?}"; shift 2 ;;
    --repo) REPO="${2:?}"; shift 2 ;;
    --workflow) WORKFLOW="${2:?}"; shift 2 ;;
    --identity-regexp) IDENTITY_RE="${2:?}"; shift 2 ;;
    --source-ref) SOURCE_REF="${2:?}"; shift 2 ;;
    --source-digest) SOURCE_DIGEST="${2:?}"; shift 2 ;;
    --expect-refs) EXPECT_REFS="${2:?}"; shift 2 ;;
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
[ "$WITH_CHART$SKIP_CHART" != 11 ] || die "--with-chart and --skip-chart cannot be combined"
[ -z "$SOURCE_DIGEST" ] || [[ "$SOURCE_DIGEST" =~ ^[0-9a-f]{40}$ ]] || die "--source-digest '$SOURCE_DIGEST' is not a full commit id"
[ -z "$EXPECT_REFS" ] || load_expected_refs "$EXPECT_REFS"
for t in cosign jq oras sha256sum; do command -v "$t" >/dev/null || die "$t is required"; done
if [ "$SKIP_PROV" -eq 0 ]; then command -v gh >/dev/null || die "gh is required for provenance (or pass --skip-provenance)"; fi

work="$(mktemp -d)"
ERR="$work/errors"
trap 'rm -rf "$work"' EXIT
run_checks "$tag"
