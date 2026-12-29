#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Disposable GoReleaser output and two tiny archives. No network or tokens.
set -euo pipefail
helper="$(cd "$(dirname "$0")" && pwd)/release-cli-candidate.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
export RUNNER_TEMP="$tmp" GITHUB_ENV="$tmp/env" GITHUB_OUTPUT="$tmp/out"
export GITHUB_REPOSITORY=fixture/repo GITHUB_REF_NAME=v2.0.0-rc.3
export GITHUB_RUN_ATTEMPT=1
export GITHUB_SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export BRIDGE=v1.18.10 BRIDGE_COMMIT=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
export DC_APPROVED_BRIDGE_RELEASE="$BRIDGE:YWJj"
export DC_RELEASE_MANIFEST_DIGEST
DC_RELEASE_MANIFEST_DIGEST="sha256:$(printf manifest | sha256sum | cut -d' ' -f1)"
export DC_BROKER_IMAGE_DIGEST="$DC_RELEASE_MANIFEST_DIGEST" DC_AUTOMATION_IMAGE_DIGEST="$DC_RELEASE_MANIFEST_DIGEST"
export PACKAGE_ID=17 BUNDLE_ID=18 PAIR_ID=19
# The check step holds a token for the release and attestation lookups; neither CLI may see it.
export GH_TOKEN=fixture-token
export base=dcctl_1.18.10_linux_amd64.tar.gz target=dcctl_2.0.0-rc.3_linux_amd64.tar.gz
dist=backend/cli/dist
mkdir -p "$dist" backend/core/config bundle published hack
echo "$DC_APPROVED_BRIDGE_RELEASE" > hack/approved-bridge-release.txt
echo schema > backend/core/config/instance-config.schema.json
echo 'the release body' > release-notes.md
echo provenance > bundle/provenance
for os in linux darwin windows; do
  ext=tar.gz
  if [[ "$os" == windows ]]; then ext=zip; fi
  for arch in amd64 arm64; do
    echo "$os $arch" > "$dist/dcctl_2.0.0-rc.3_${os}_$arch.$ext"
  done
done
cat > dcctl <<'EOF'
#!/usr/bin/env bash
set -eu
echo "${0##*/} $*" >> "$RUNNER_TEMP/executed"
[[ -z "${GH_TOKEN:-}" ]] || exit 1
if [[ "$*" == 'instances rewrite-storage --help' ]]; then
  [[ ${DEFECT:-} != command ]] || exit 1
  echo 'dcctl instances rewrite-storage'
elif [[ "$0" == */bridge ]]; then
  echo 'dcctl 1.18.10'
  echo 'images: v1.18.10'
  echo 'commit: bbbbbbbbbbbb'
  echo "manifest: sha256:$(printf abc | sha256sum | cut -d' ' -f1)"
else
  echo 'dcctl 2.0.0-rc.3'
  echo 'images: v2.0.0-rc.3'
  echo 'commit: aaaaaaaaaaaa'
  if [[ ${DEFECT:-} != stamp ]]; then echo "manifest: $DC_RELEASE_MANIFEST_DIGEST"; fi
fi
EOF
tar czf "published/$base" dcctl
echo '# candidate' >> dcctl
tar czf "$dist/$target" dcctl
(cd published && sha256sum dcctl_* > checksums.txt)
(cd "$dist" && sha256sum dcctl_* > checksums.txt)

# Only the expected release lookups and exact verification arguments are valid.
git() {
  case "$*" in
    "rev-parse --verify refs/tags/$BRIDGE^{commit}") echo "$BRIDGE_COMMIT" ;;
    "rev-parse --verify refs/tags/$GITHUB_REF_NAME^{commit}") echo "$GITHUB_SHA" ;;
    *) return 1 ;;
  esac
}
gh() {
  case "$1 $2" in
    'api --paginate')
      if [[ "$*" == "api --paginate repos/fixture/repo/releases?per_page=100 --jq .[] | select(.tag_name == \"$GITHUB_REF_NAME\") | .id" ]]; then
        echo lookup >> release-lookups
        case "${DEFECT:-}" in
          existing-release) echo 23 ;;
          release-api) return 1 ;;
        esac
        return 0
      fi
      [[ "$*" == *'.draft == false and .prerelease == false and .published_at != null'* ]] || return 1
      printf '%s\n' v1.18.9 v1.18.10 v1.18.11-rc.1 v1.19.0 v1.18.2
      # A stable patch published after the approval was staged.
      if [[ ${DEFECT:-} == newer ]]; then echo v1.18.11; fi
      ;;
    'release download')
      [[ "$3" == v1.18.10 ]] || return 1
      cp published/* pair/
      ;;
    'attestation verify')
      local ref=$BRIDGE commit=$BRIDGE_COMMIT suffix='' signer=fixture/repo/.github/workflows/release.yml
      if [[ "$3" == */"$target" ]]; then
        ref=$GITHUB_REF_NAME commit=$GITHUB_SHA suffix=" --bundle $RUNNER_TEMP/bundle/provenance"
      elif [[ "$3" != */"$base" ]]; then return 1; fi
      case "${DEFECT:-}" in
        signer) signer=another ;;
        ref) ref=v2.0.0 ;;
        commit) if [[ "$ref" == "$BRIDGE" ]]; then commit=wrong; fi ;;
      esac
      [[ "$*" == "attestation verify $3 --repo fixture/repo --signer-workflow $signer --source-ref refs/tags/$ref --source-digest $commit$suffix" ]] || return 1
      echo "$ref" >> attestations
      ;;
    'release create')
      echo invoked >> publisher
      [[ "$*" == "release create $GITHUB_REF_NAME --repo fixture/repo --verify-tag --prerelease --title $GITHUB_REF_NAME --notes-file $RUNNER_TEMP/candidate/meta/CHANGELOG.md "* && $# == 19 ]] || return 1
      cmp release-notes.md "${11}" || return 1
      shift 11
      for f in "$@"; do
        case "$f" in
          */instance-config.schema.json) cmp "$f" backend/core/config/instance-config.schema.json || return 1 ;;
          *) cmp "$f" "$dist/${f##*/}" || return 1 ;;
        esac
      done
      ;;
    *) return 1 ;;
  esac
}
export -f git gh
export dist
candidate() { bash "$helper" "$@"; }
reject() {
  if candidate "$@" > failure 2>&1; then echo "unexpected success: $*" >&2; exit 1; fi
  [[ ! -f publisher ]] || exit 1
}
candidate stage
candidate record
INVENTORY="$(sed -n 's/^inventory=//p' out)"
export INVENTORY
candidate inventory
PACKAGE_ID=99 reject publish
assets=candidate/assets
echo extra > "$assets/dcctl_extra.zip"
reject publish
rm "$assets/dcctl_extra.zip"
cp "$assets/checksums.txt" sums
cat sums >> "$assets/checksums.txt"
reject record
tail -n +2 sums > "$assets/checksums.txt"
reject record
cp sums "$assets/checksums.txt"
echo modified >> "$assets/$target"
reject check
reject publish
cp "$dist/$target" "$assets/"
echo modified >> candidate/meta/CHANGELOG.md
reject publish
cp release-notes.md candidate/meta/CHANGELOG.md
# An approval that changed after staging is refused by the consistency check...
echo v1.18.9:YWJj > hack/approved-bridge-release.txt
reject check
grep -q 'approval changed' failure
echo "$DC_APPROVED_BRIDGE_RELEASE" > hack/approved-bridge-release.txt
# ...and a consistent approval of a bridge that is no longer the latest published v1.18
# patch is refused by the latest-bridge comparison, which this case alone reaches.
DEFECT=newer reject check
grep -q 'latest published bridge v1.18.11 is not approved' failure
cp published/checksums.txt saved
cat saved >> published/checksums.txt
reject check
cp saved published/checksums.txt
for bad in signer ref commit command stamp; do
  rm -rf pair verified
  if [[ "$bad" == command ]]; then [[ ! -f executed ]] || exit 1; fi
  DEFECT="$bad" reject check
done
rm -rf pair verified executed attestations
candidate check
[[ "$(< attestations)" == "$GITHUB_REF_NAME"$'\n'"$BRIDGE" ]]
[[ "$(< executed)" == $'bridge version\nbridge instances rewrite-storage --help\ncandidate version' ]]
BRIDGE_SHA="$(sed -n 's/^bridge_sha=//p' out)"
CANDIDATE_SHA="$(sed -n 's/^candidate_sha=//p' out)"
export BRIDGE_SHA CANDIDATE_SHA
mv verified checked
BRIDGE_SHA='' reject handoff
CANDIDATE_SHA="$BRIDGE_SHA" reject handoff
candidate handoff
cmp verified/bridge checked/bridge
cmp verified/candidate checked/candidate
# The published archive of a later v2 minor's candidate: verify-stamp accepts it, nothing else does.
(
  export GITHUB_REF_NAME=v2.1.0-rc.1 CANDIDATE_MANIFEST="$DC_RELEASE_MANIFEST_DIGEST" DC_RIG_STAMPED_CLI="$tmp/minor/dcctl"
  mkdir minor
  sed 's/2\.0\.0-rc\.3/2.1.0-rc.1/' dcctl > minor/dcctl
  chmod +x minor/dcctl
  mkdir -p pair
  tar czf pair/dcctl_2.1.0-rc.1_linux_amd64.tar.gz -C minor dcctl
  CANDIDATE_SHA="$(sha256sum pair/dcctl_2.1.0-rc.1_linux_amd64.tar.gz | cut -d' ' -f1)"
  export CANDIDATE_SHA
  unset GH_TOKEN
  candidate verify-stamp
  GITHUB_SHA="$BRIDGE_COMMIT" reject verify-stamp
  CANDIDATE_SHA="$BRIDGE_SHA" reject verify-stamp
  DEFECT=stamp reject verify-stamp
  for tag in v2.1.0 v2.1.1-rc.1 v3.0.0-rc.1; do GITHUB_REF_NAME="$tag" reject verify-stamp; done
  for command in stage record inventory check handoff publish; do
    reject "$command"
    grep -q 'not a v2 RC' failure
  done
)
GITHUB_RUN_ATTEMPT=2 DEFECT=existing-release reject check-unpublished
grep -q 'release maintainer review the existing release' failure
GITHUB_RUN_ATTEMPT=2 DEFECT=existing-release reject publish
grep -q 'use a new RC tag' failure
GITHUB_RUN_ATTEMPT=2 DEFECT=release-api reject publish
grep -q 'could not check GitHub Releases' failure
[[ "$(wc -l < release-lookups)" -eq 3 ]]
candidate publish
[[ "$(< publisher)" == invoked ]]
[[ "$(wc -l < release-lookups)" -eq 3 ]]
GITHUB_RUN_ATTEMPT=2 candidate publish
[[ "$(< publisher)" == $'invoked\ninvoked' && "$(wc -l < release-lookups)" -eq 4 ]]
echo "candidate packaging, provenance, handoff and exact-byte publication passed (offline)"
