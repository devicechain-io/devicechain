#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run from the repository root. No command in the build, signer or verifier
# creates a Release. Only publish, in the gated writer, takes that final step.
set -euo pipefail
shopt -s inherit_errexit
export LC_ALL=C
die() { echo "candidate: $*" >&2; exit 1; }
sha() { sha256sum "$1" | cut -d' ' -f1; }
linux_archive() { echo "dcctl_${1#v}_linux_amd64.tar.gz"; }
peel() { git rev-parse --verify "refs/tags/$1^{commit}"; }

# Accept exactly the named regular files, including when an extra file is hidden.
exact_files() (
  cd "$1"
  shift
  shopt -s nullglob dotglob
  local files=(*)
  [[ ${#files[@]} == "$#" ]] || die "unexpected inventory in $PWD"
  for f in "$@"; do
    [[ -s "$f" && -f "$f" && ! -L "$f" ]] || die "missing or invalid $f"
  done
)

# Reconstruct the checksum list from the actual bytes, never let checksums.txt
# select paths. This also refuses duplicate entries and missing platforms.
inventory() {
  exact_files "$assets" "dcctl_${tag#v}"_{darwin,linux}_{amd64,arm64}.tar.gz \
    "dcctl_${tag#v}"_windows_{amd64,arm64}.zip checksums.txt instance-config.schema.json
  exact_files "$stage/meta" CHANGELOG.md stamps
  cmp "$schema" "$assets/instance-config.schema.json"
  (
    cd "$assets"
    sha256sum dcctl_* | sort > "$RUNNER_TEMP/expected-checksums"
    sort checksums.txt | cmp - "$RUNNER_TEMP/expected-checksums"
  ) || die "checksums do not match the six archives"
  (
    cd "$stage"
    printf '%s\n' "$PACKAGE_ID" "$tag" "$GITHUB_SHA"
    sha256sum assets/* meta/*
  ) | sha256sum | cut -d' ' -f1
}

check_inventory() {
  [[ "$PACKAGE_ID" =~ ^[1-9][0-9]*$ && "$INVENTORY" =~ ^[a-f0-9]{64}$ ]] || die "missing package identity"
  local got
  got="$(inventory)"
  [[ "$got" == "$INVENTORY" ]] || die "package identity or inventory changed"
}

check_unpublished() {
  local existing
  # The writer's token can see drafts too, including an interrupted upload.
  existing="$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" \
    --jq ".[] | select(.tag_name == \"$tag\") | .id")" ||
    die "could not check GitHub Releases for $tag; restore API access before retrying"
  [[ -z "$existing" ]] ||
    die "a GitHub Release already exists for $tag. Stop rerunning this tag. Have the release maintainer review the existing release. If a rebuild is required, use a new RC tag."
}

stage_files() {
  local dist=backend/cli/dist
  mkdir -p "$assets" "$stage/meta"
  cp "$dist"/dcctl_*.tar.gz "$dist"/dcctl_*.zip "$dist/checksums.txt" "$schema" "$assets/"
  # The whole release body. GoReleaser writes no dist/CHANGELOG.md when given --release-notes.
  cp "$RUNNER_TEMP/release-notes.md" "$stage/meta/CHANGELOG.md"
  printf '%s\n' "${DC_BROKER_IMAGE_DIGEST:?}" "${DC_AUTOMATION_IMAGE_DIGEST:?}" \
    "${DC_RELEASE_MANIFEST_DIGEST:?}" "${DC_APPROVED_BRIDGE_RELEASE:?}" > "$stage/meta/stamps"
}

verify_archive() {
  local archive=$1 ref=$2 commit=$3
  shift 3
  gh attestation verify "$archive" --repo "$GITHUB_REPOSITORY" \
    --signer-workflow "$GITHUB_REPOSITORY/.github/workflows/release.yml" \
    --source-ref "refs/tags/$ref" --source-digest "$commit" "$@"
}

extract_pair() {
  local bin="$RUNNER_TEMP/verified"
  mkdir "$bin"
  tar -xOzf "$pair/$(linux_archive "$bridge")" dcctl > "$bin/bridge"
  tar -xOzf "$pair/$(linux_archive "$tag")" dcctl > "$bin/candidate"
  [[ -s "$bin/bridge" && -s "$bin/candidate" ]] || die "empty CLI"
  chmod 700 "$bin/bridge" "$bin/candidate"
}

check_version() {
  local info=$1 version=$2 commit=$3 digest=$4
  [[ "$(awk '$1=="dcctl" {print $2}' <<< "$info")" == "${version#v}" &&
     "$(awk '$1=="commit:" {print $2, NF}' <<< "$info")" == "${commit:0:12} 2" &&
     "$(awk '$1=="images:" {print $2}' <<< "$info")" == "$version" &&
     "$(awk '$1=="manifest:" {print $2}' <<< "$info")" == "$digest" ]] ||
    die "wrong version, commit, images or manifest for $version"
}

check_pair() {
  check_inventory
  local approved stamps bundles base target commit want stamp digest info
  approved="$(cat hack/approved-bridge-release.txt)"
  mapfile -t stamps < "$stage/meta/stamps"
  [[ ${#stamps[@]} == 4 && "${stamps[3]}" == "$approved" ]] || die "approval changed"
  for digest in "${stamps[@]:0:3}"; do
    [[ "$digest" =~ ^sha256:[a-f0-9]{64}$ ]] || die "missing build digest"
  done

  # --paginate includes every published patch, even after 100 later releases.
  bridge="$(gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" \
    --jq '.[] | select(.draft == false and .prerelease == false and .published_at != null) | .tag_name' |
    grep -E '^v1\.18\.(0|[1-9][0-9]*)$' | sort -V | tail -1)" || die "no published v1.18 bridge"
  [[ -n "$bridge" && "$approved" == "$bridge:"?* ]] || die "latest published bridge $bridge is not approved"
  # check-bridge already validated the canonical unpadded base64url at build time.
  stamp=${approved#*:}
  while (( ${#stamp} % 4 )); do stamp+="="; done
  digest="$(printf '%s' "$stamp" | tr '_-' '/+' | base64 -d | sha256sum | cut -d' ' -f1)"
  commit="$(peel "$bridge")"
  [[ "$commit" =~ ^[0-9a-f]{40}$ && "$(peel "$tag")" == "$GITHUB_SHA" ]] || die "tag commit mismatch"

  base="$(linux_archive "$bridge")"
  target="$(linux_archive "$tag")"
  mkdir "$pair"
  gh release download "$bridge" --repo "$GITHUB_REPOSITORY" --dir "$pair" --pattern "$base" --pattern checksums.txt
  want="$(awk -v name="$base" '$2==name || $2=="*"name {print $1}' "$pair/checksums.txt")"
  [[ "$want" =~ ^[0-9a-f]{64}$ && "$(sha "$pair/$base")" == "$want" ]] || die "bridge checksum mismatch"
  rm "$pair/checksums.txt"
  cp "$assets/$target" "$pair/"
  bundles=("$RUNNER_TEMP"/bundle/*)
  [[ "$BUNDLE_ID" =~ ^[1-9][0-9]*$ && ${#bundles[@]} == 1 && -s "${bundles[0]}" ]] || die "missing candidate bundle"
  verify_archive "$pair/$target" "$tag" "$GITHUB_SHA" --bundle "${bundles[0]}"
  verify_archive "$pair/$base" "$bridge" "$commit"

  # No invocation of either CLI above this line, and neither runs holding the token.
  unset GH_TOKEN
  extract_pair
  info="$("$RUNNER_TEMP/verified/bridge" version)"
  check_version "$info" "$bridge" "$commit" "sha256:$digest"
  "$RUNNER_TEMP/verified/bridge" instances rewrite-storage --help | grep -w 'rewrite-storage' >/dev/null
  info="$("$RUNNER_TEMP/verified/candidate" version)"
  check_version "$info" "$tag" "$GITHUB_SHA" "${stamps[2]}"
  {
    echo "DC_VERIFIED_CLI=$RUNNER_TEMP/verified/candidate"
    echo "DC_BROKER_IMAGE_DIGEST=${stamps[0]}"
    echo "DC_AUTOMATION_IMAGE_DIGEST=${stamps[1]}"
    echo "DC_RELEASE_MANIFEST_DIGEST=${stamps[2]}"
  } >> "$GITHUB_ENV"
  local candidate_sha
  candidate_sha="$(sha "$pair/$target")"
  {
    echo "bridge=$bridge"
    echo "bridge_commit=$commit"
    echo "bridge_sha=$want"
    echo "candidate_sha=$candidate_sha"
    echo "candidate_manifest=${stamps[2]}"
  } >> "$GITHUB_OUTPUT"
}

handoff() {
  bridge=${BRIDGE:?}
  [[ "$PAIR_ID" =~ ^[1-9][0-9]*$ && "$bridge" =~ ^v1\.18\.(0|[1-9][0-9]*)$ &&
     "$BRIDGE_COMMIT" =~ ^[0-9a-f]{40}$ && "$(peel "$bridge")" == "$BRIDGE_COMMIT" &&
     "$(peel "$tag")" == "$GITHUB_SHA" ]] || die "invalid drill identity"
  local base target
  base="$(linux_archive "$bridge")"
  target="$(linux_archive "$tag")"
  exact_files "$pair" "$base" "$target"
  [[ "$BRIDGE_SHA" =~ ^[a-f0-9]{64}$ && "${CANDIDATE_SHA:-}" =~ ^[a-f0-9]{64}$ &&
     "$(sha "$pair/$base")" == "$BRIDGE_SHA" && "$(sha "$pair/$target")" == "$CANDIDATE_SHA" ]] ||
    die "drill archive mismatch"
  extract_pair
  {
    echo "DC_UPGRADE_CANDIDATE=1"
    echo "DC_BASELINE_TAG=$bridge"
    echo "DC_BASELINE_CLI=$RUNNER_TEMP/verified/bridge"
    echo "DC_TARGET_CLI=$RUNNER_TEMP/verified/candidate"
  } >> "$GITHUB_ENV"
}

v117_control_cli() {
  local ref=v1.17.0 dir="$RUNNER_TEMP/v117" archive commit want info
  archive="$(linux_archive "$ref")"
  commit="$(peel "$ref")"
  mkdir "$dir"
  gh release download "$ref" --repo "$GITHUB_REPOSITORY" --dir "$dir" --pattern "$archive" --pattern checksums.txt
  want="$(awk -v name="$archive" '$2==name || $2=="*"name {print $1}' "$dir/checksums.txt")"
  [[ "$want" =~ ^[0-9a-f]{64}$ && "$(sha "$dir/$archive")" == "$want" ]] || die "v1.17 checksum mismatch"
  verify_archive "$dir/$archive" "$ref" "$commit"
  unset GH_TOKEN
  tar -xOzf "$dir/$archive" dcctl > "$dir/dcctl"
  chmod 700 "$dir/dcctl"
  info="$("$dir/dcctl" version)"
  [[ "$(awk '$1=="dcctl" {print $2}' <<<"$info")" == "${ref#v}" &&
     "$(awk '$1=="commit:" {print $2}' <<<"$info")" == "${commit:0:12}" &&
     "$(awk '$1=="images:" {print $2}' <<<"$info")" == "$ref" ]] || die "v1.17 CLI stamp mismatch"
  echo "DC_V117_REFUSAL_CLI=$dir/dcctl" >> "$GITHUB_ENV"
}

if [[ ${1:-} == --self-test ]]; then
  exec bash "$(dirname "$0")/release-cli-candidate-test.sh"
fi
tag=${GITHUB_REF_NAME:?}
# Only v2.0.0 was packaged as a candidate pair. Later v2 candidates are ordinary releases, so
# verify-stamp alone also takes them: the provider console rig calls it on the published archive.
release='^v2\.0\.0-rc\.(0|[1-9][0-9]*)$'
if [[ "$1" == verify-stamp ]]; then release='^v2\.(0|[1-9][0-9]*)\.0-rc\.(0|[1-9][0-9]*)$'; fi
[[ "$tag" =~ $release && "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ ]] || die "not a v2 RC"
stage="$RUNNER_TEMP/candidate"
assets="$stage/assets"
pair="$RUNNER_TEMP/pair"
schema=backend/core/config/instance-config.schema.json
case "$1" in
  stage) stage_files ;;
  record)
    digest="$(inventory)"
    echo "inventory=$digest" >> "$GITHUB_OUTPUT"
    ;;
  inventory) check_inventory ;;
  check) check_pair ;;
  handoff) handoff ;;
  verify-stamp)
    # Recheck the handoff at point of use, before running the CLI.
    archive="$pair/$(linux_archive "$tag")"
    [[ ${CANDIDATE_SHA:?} =~ ^[a-f0-9]{64}$ && "$(sha "$archive")" == "$CANDIDATE_SHA" &&
       ${CANDIDATE_MANIFEST:?} =~ ^sha256:[a-f0-9]{64}$ ]] || die "invalid candidate stamp"
    tar -xOzf "$archive" dcctl | cmp - "${DC_RIG_STAMPED_CLI:?}"
    info="$("$DC_RIG_STAMPED_CLI" version)"
    check_version "$info" "$tag" "$GITHUB_SHA" "$CANDIDATE_MANIFEST"
    ;;
  v117-control) v117_control_cli ;;
  check-unpublished) check_unpublished ;;
  publish)
    check_inventory
    [[ "$(peel "$tag")" == "$GITHUB_SHA" ]] || die "candidate tag moved"
    if [[ "${GITHUB_RUN_ATTEMPT:?}" != 1 ]]; then check_unpublished; fi
    gh release create "$tag" --repo "$GITHUB_REPOSITORY" --verify-tag --prerelease \
      --title "$tag" --notes-file "$stage/meta/CHANGELOG.md" "$assets"/*
    ;;
  *) die "unknown command $1" ;;
esac
