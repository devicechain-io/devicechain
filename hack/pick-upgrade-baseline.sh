#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Pick the newest published stable release among the Git tags on stdin.
# A pushed tag can precede its images and GitHub release; only a complete release
# inventory can establish that a tag is absent. The data drill checks the chosen
# tag's CRD separately, after resolving the drill mode.
#
# Usage: git tag -l | hack/pick-upgrade-baseline.sh
#        hack/pick-upgrade-baseline.sh --check-crd TAG
#        hack/pick-upgrade-baseline.sh --self-test
# Environment: GITHUB_REPOSITORY (owner/name), GH_TOKEN, PYTHON (default python3).
set -euo pipefail

check_crd() {
  local tag="$1" manifest reason
  # This is the file embedded by backend/k8s/config/metadata.go at the baseline tag.
  # Match the static CRD requirements in bootstrap/instance_storage_preflight.go.
  if ! manifest="$(git show "refs/tags/$tag:backend/k8s/config/crd/bases/core.devicechain.io_instances.yaml")"; then
    echo "::error::no eligible baseline: cannot read the embedded Instance CRD at $tag." >&2
    return 1
  fi
  if ! reason="$("${PYTHON:-python3}" -c '
import sys
import yaml

crd = yaml.safe_load(sys.stdin)
spec = crd["spec"]
versions = spec["versions"]
conversion = spec.get("conversion")
names = {"v1", "v1beta1"}
if (crd["kind"], crd["metadata"]["name"]) != ("CustomResourceDefinition", "instances.core.devicechain.io"):
    print("the embedded manifest is not the Instance CRD")
elif len(versions) != 2 or {v["name"] for v in versions if v["served"] is True} != names:
    print("its embedded Instance CRD must serve both v1 and v1beta1 and declare only those versions")
elif sum(v["storage"] is True for v in versions) != 1:
    print("its embedded Instance CRD must have exactly one storage version")
elif conversion is not None and conversion["strategy"] != "None":
    print("its embedded Instance CRD must use None conversion")
' <<<"$manifest")"; then
    reason="could not parse the embedded Instance CRD (requires Python and PyYAML)"
  fi
  if [ -n "$reason" ]; then
    echo "::error::no eligible baseline: $tag: $reason." >&2
    return 1
  fi
  echo "::notice::eligible baseline $tag: its embedded Instance CRD serves both v1 and v1beta1." >&2
}

case "${1:-}" in
  --self-test)
    "${PYTHON:-python3}" -B "$(dirname "${BASH_SOURCE[0]}")/test_pick_upgrade_baseline.py"
    check_crd v1.18.0
    check_crd v1.10.0
    if check_crd v1.5.0; then
      echo "--- FAIL: beta-only CRD accepted" >&2
      exit 1
    fi
    ;;
  --check-crd) check_crd "${2:?baseline tag required}" ;;
  *) exec "${PYTHON:-python3}" "$(dirname "${BASH_SOURCE[0]}")/pick_upgrade_baseline.py" ;;
esac
