#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set +x
set -euo pipefail

phase="${1:?candidate phase required}"
export DC_RIG_STAMPED_TAG="${GITHUB_REF_NAME:?}" DC_RIG_STAMPED_CLI="${DC_TARGET_CLI:?}"
[[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 && -x "$DC_RIG_STAMPED_CLI" && -x "${DC_BASELINE_CLI:?}" ]]
clusters="$(kind get clusters)"
[[ -z "$clusters" ]] || { echo "Candidate rig requires a clean kind runner" >&2; exit 1; }

harborpulse() {
  DC_HPRIG_VERSION="$DC_RIG_STAMPED_TAG" DC_HPRIG_PART="$1" DC_HPRIG_CONTROLS=all DC_HPRIG_BATCH=4 bash hack/harborpulse-rig.sh all
}

case "$phase" in
  v117-refusal)
    DC_UPGRADE_IMAGES=pull DC_UPGRADE_TAG="$DC_RIG_STAMPED_TAG" \
      DC_UPGRADE_WORK="$RUNNER_TEMP/refusal" bash hack/upgrade-rig.sh v117-refusal
    ;;
  claims-qualification)
    work="$RUNNER_TEMP/claims" bundles=("$RUNNER_TEMP"/bundle/*)
    [[ ${#bundles[@]} == 1 && -s "${bundles[0]}" ]] || { echo "Expected one candidate provenance bundle" >&2; exit 1; }
    mkdir "$work"
    cat "$RUNNER_TEMP"/pushed-refs/ref-*/ref.txt >"$work/refs"
    (cd backend/tools/apiprobe && go build -o "$work/apiprobe" .)
    bash hack/claims-release-qualification-rig.sh run --archive-digest "sha256:${PROVIDER_ARCHIVE_SHA:?}" \
      --archive "$RUNNER_TEMP/pair/dcctl_${DC_RIG_STAMPED_TAG#v}_linux_amd64.tar.gz" \
      --bundle "${bundles[0]}" --refs "$work/refs" --apiprobe "$work/apiprobe" --out "$work/out"
    pair="$work/out/${GITHUB_RUN_ID:?}.${GITHUB_RUN_ATTEMPT:?}/claims-qualification"
    jq -e --arg manifest "${PROVIDER_MANIFEST:?}" '.artifacts.manifest == $manifest' "$pair.json" >/dev/null ||
      { echo "The claims evidence names another CLI manifest" >&2; exit 1; }
    mkdir -p "$RUNNER_TEMP/rc-receipts"
    cp "$pair.json" "$pair.receipt" "$RUNNER_TEMP/rc-receipts/"
    exit 0 # The run wrote its own receipt, which names the evidence.
    ;;
  snapshot-roll)
    bash hack/stamped-snapshot-roll.sh
    ;;
  interrupted-upgrade)
    export DC_UPGRADE_IMAGES=pull DC_UPGRADE_TAG="$DC_RIG_STAMPED_TAG" DC_UPGRADE_RIG_BULKROLL=0
    export DC_UPGRADE_WORK="$RUNNER_TEMP/interrupted-upgrade"
    bash hack/upgrade-rig.sh up
    bash hack/upgrade-rig.sh upgrade v20-interrupt
    bash hack/upgrade-rig.sh v20-report interrupt
    ;;
  held-replay)
    export DC_UPGRADE_IMAGES=pull DC_UPGRADE_TAG="$DC_RIG_STAMPED_TAG" DC_UPGRADE_RIG_BULKROLL=0
    export DC_UPGRADE_WORK="$RUNNER_TEMP/continuity"
    bash hack/upgrade-rig.sh up
    bash hack/upgrade-rig.sh upgrade v20-continuity
    bash hack/upgrade-rig.sh v20-report continuity
    bash hack/stamped-candidate.sh record signed-carry
    bash hack/stamped-candidate.sh record automation-carry
    ;;
  instance-storage-rewrite)
    bash hack/instance-storage-rewrite-rig.sh all "$RUNNER_TEMP/storage-rewrite" "$DC_RIG_STAMPED_CLI"
    ;;
  intent) DC_INTENT_RIG_REQUIRE_ALL=1 bash hack/intent-rig.sh stamped-lifecycle ;;
  dr) DC_VERSION="$DC_RIG_STAMPED_TAG" bash hack/dr-rig.sh all ;;
  dr-automation) DC_VERSION="$DC_RIG_STAMPED_TAG" DC_DRRIG_AREAS=automation bash hack/dr-rig.sh all ;;
  # Twelve batches on one runner come close to the six hours GitHub allows a job.
  harborpulse) harborpulse 1/2 ;;
  harborpulse-2) harborpulse 2/2 ;;
  provider-console)
    exec bash hack/stamped-candidate.sh provider-console
    ;;
  ota) DC_OTA_RIG_CASES='' bash hack/ota-rig.sh all ;;
  x509) DC_X509_RIG_RELEASE="$DC_RIG_STAMPED_TAG" DC_X509_RIG_OCSP=1 bash hack/x509-rig.sh all ;;
  decoder) DC_DEC_RIG_F1_CONTROL=1 bash hack/decoder-rig.sh all ;;
  ha) DC_VERSION="$DC_RIG_STAMPED_TAG" bash hack/ha-rig.sh all ;;
  sharelink)
    DC_SHARELINK_RIG_BASELINE="${DC_BASELINE_TAG:?}" DC_SHARELINK_RIG_RELEASE="$DC_RIG_STAMPED_TAG" \
      DC_SHARELINK_RIG_STAGES='' bash hack/sharelink-rig.sh all
    ;;
  tokceil) bash hack/tokceil-rig.sh all ;;
  *) echo "Unknown candidate rig $phase" >&2; exit 2 ;;
esac
bash hack/stamped-candidate.sh record "$phase"
