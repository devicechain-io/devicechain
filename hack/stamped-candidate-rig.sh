#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

phase="${1:?candidate phase required}"
export DC_RIG_STAMPED_TAG="${GITHUB_REF_NAME:?}" DC_RIG_STAMPED_CLI="${DC_TARGET_CLI:?}"
[[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 && -x "$DC_RIG_STAMPED_CLI" && -x "${DC_BASELINE_CLI:?}" ]]
clusters="$(kind get clusters)"
[[ -z "$clusters" ]] || { echo "Candidate rig requires a clean kind runner" >&2; exit 1; }

# These pull-mode rigs still publish their test clients or planted images to
# the kind mirror. The release images themselves come from the CLI's stamp.
if [[ "$phase" == decoder || "$phase" == tokceil ]]; then
  docker network inspect kind >/dev/null 2>&1 || docker network create kind
  registry="$(bash hack/docker-pull.sh registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2)"
  docker run -d --network kind --name kind-registry -p 127.0.0.1:5000:5000 "$registry"
fi

case "$phase" in
  v117-refusal)
    DC_UPGRADE_IMAGES=pull DC_UPGRADE_TAG="$DC_RIG_STAMPED_TAG" \
      DC_UPGRADE_WORK="$RUNNER_TEMP/refusal" bash hack/upgrade-rig.sh v117-refusal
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
  intent) DC_INTENT_RIG_REQUIRE_ALL=1 bash hack/intent-rig.sh all ;;
  dr) DC_VERSION="$DC_RIG_STAMPED_TAG" bash hack/dr-rig.sh all ;;
  dr-automation) DC_VERSION="$DC_RIG_STAMPED_TAG" DC_DRRIG_AREAS=automation bash hack/dr-rig.sh all ;;
  harborpulse)
    DC_HPRIG_VERSION="$DC_RIG_STAMPED_TAG" DC_HPRIG_CONTROLS=all DC_HPRIG_BATCH=4 bash hack/harborpulse-rig.sh all
    ;;
  provider-console)
    # dcctl fleet-manager install deploys the observer only. The published
    # console instructions require a separate Helm configuration and rollout.
    echo "provider-console: dcctl fleet-manager install cannot configure or deploy the provider console; customer-path sign-in, enrollment and project isolation cannot be qualified" >&2
    exit 1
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
