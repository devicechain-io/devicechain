#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# #4363. Manual, on a Linux/amd64 drill VM. Allow two hours, one private
# single-node kind cluster per bridge. Needs Docker, kind, kubectl, Helm,
# OpenTofu, jq, cosign, ORAS, authenticated gh, Git and Python 3.10+.
# Fetch v1.18.0 (and the approved patch if different) for apiprobe's SDL.
# Use the exact RC checkout and the release run's GITHUB_RUN_ID,
# GITHUB_RUN_ATTEMPT, GITHUB_REF_NAME and GITHUB_SHA. Inputs are the attested
# linux_amd64 archive, its attestation bundle, one pushed GHCR digest ref
# per line (all images and BOTH charts), and apiprobe built from this tree.
#
#   bash hack/claims-release-qualification-rig.sh selftest     # offline
#   bash hack/claims-release-qualification-rig.sh run \
#     --archive "$archive" --archive-digest "sha256:$sha" --bundle "$bundle" \
#     --refs "$refs" --apiprobe "$probe" --driver "$driver" \
#     --approved-bridge v1.18.0 --out "$DC_CLAIMS_QUALIFICATION_DIR"
#   bash hack/claims-release-qualification-rig.sh verify "$DC_CLAIMS_QUALIFICATION_DIR/$GITHUB_RUN_ID.$GITHUB_RUN_ATTEMPT"
#
# The directory is a trusted handoff shared with the stamped rig runner
# (repository variable DC_CLAIMS_QUALIFICATION_DIR). Start as soon as the RC
# handoff exists. The release job waits for the receipt written last. Keep
# private state, credentials and raw logs out of this directory. No skip mode.
# The driver contract is in claims_release_live.py. A build without a serving
# owner or writer admission cannot qualify. This does not run the PR8 drill.
set -euo pipefail
set +x
cd "$(dirname "${BASH_SOURCE[0]}")/.."
python_bin="${PYTHON:-python3}"
if [[ -z ${PYTHON:-} ]] && ! command -v python3 >/dev/null; then python_bin=python; fi
exec "$python_bin" -I hack/claims-release-qualification.py "$@"
