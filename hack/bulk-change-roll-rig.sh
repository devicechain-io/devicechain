#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
case "${1:-}" in
  selftest|--self-test)
    (cd "$root/backend/tools/drdrill" && go test -p 2 -count=1 -timeout 10m -run 'TestSnapshot(Roll|Recorded|Incomplete|Qualification)' ./cmd/bulkroll)
    python3 -B "$root/hack/lib/bulk-change-roll.py" selftest
    ;;
  all)
    : "${DC_UPGRADE_WORK:?absolute path to a fresh private run directory}"
    : "${DC_BULK_ROLL_RELEASES:?verified release manifest}"
    : "${DC_UPGRADE_TAG:?published candidate tag}"
    export DC_BASELINE_TAG="${DC_BASELINE_TAG:-v1.18.0}" DC_UPGRADE_IMAGES=pull DC_UPGRADE_CANDIDATE=1
    export DC_UPGRADE_SNAPSHOT_ROLL=1 DC_UPGRADE_RIG_BULKROLL=0
    exec bash "$root/hack/upgrade-rig.sh" snapshot-roll
    ;;
  verdict)
    : "${DC_UPGRADE_WORK:?path to the run directory}"
    exec python3 -B "$root/hack/lib/bulk-change-roll.py" verdict "$DC_UPGRADE_WORK/snapshot-roll"
    ;;
  down)
    : "${DC_UPGRADE_WORK:?path to the run directory}"
    identity="$DC_UPGRADE_WORK/snapshot-roll/expected.json"
    [[ -s "$identity" ]] || exit 2
    actual_uid="$(kubectl --context kind-devicechain-upgrade get namespace kube-system -o jsonpath='{.metadata.uid}')"
    expected_uid="$(jq -er '.ClusterUID | select(length>0)' "$identity")"
    [[ "$actual_uid" == "$expected_uid" ]] ||
      { echo "snapshot roll: cleanup found a different cluster" >&2; exit 2; }
    export DC_BASELINE_TAG="${DC_BASELINE_TAG:-v1.18.0}" DC_UPGRADE_IMAGES=pull DC_UPGRADE_CANDIDATE=1
    DC_INSTANCE="$(jq -er '.Instance | select(length>0)' "$identity")"
    DC_UPGRADE_TAG="$(jq -er '.Candidate.Tag | select(length>0)' "$identity")"
    export DC_INSTANCE DC_UPGRADE_TAG
    exec bash "$root/hack/upgrade-rig.sh" down
    ;;
  *) echo "usage: bash hack/bulk-change-roll-rig.sh selftest|all|verdict|down" >&2; exit 2 ;;
esac
