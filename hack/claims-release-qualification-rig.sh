#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The release-candidate gate for claims enforcement (#4363). Manual, on a
# Linux/amd64 drill VM. One fresh install of the exact candidate on a private
# single-node kind cluster, and two tenants on it. One tenant uses the SHADOW
# paths that readiness asks for and is activated. The same held command batch is
# then refused there and accepted in the other tenant, succeeds after the hold
# is released, and the tenant returns to SHADOW. Needs Docker, kind, kubectl,
# Helm, OpenTofu, cosign, ORAS, authenticated gh, Git and Python 3.10+.
# Use the exact RC checkout and the release run's GITHUB_RUN_ID,
# GITHUB_RUN_ATTEMPT, GITHUB_REF_NAME and GITHUB_SHA. Inputs are the attested
# linux_amd64 archive, its attestation bundle, one pushed GHCR digest ref
# per line (all images and BOTH charts), and apiprobe built from this tree.
#
#   bash hack/claims-release-qualification-rig.sh selftest     # offline
#   bash hack/claims-release-qualification-rig.sh run \
#     --archive "$archive" --archive-digest "sha256:$sha" --bundle "$bundle" \
#     --refs "$refs" --apiprobe "$probe" --out "$DC_CLAIMS_QUALIFICATION_DIR"
#   bash hack/claims-release-qualification-rig.sh verify "$DC_CLAIMS_QUALIFICATION_DIR/$GITHUB_RUN_ID.$GITHUB_RUN_ATTEMPT"
#   bash hack/claims-release-qualification-rig.sh rehearse \
#     --context "$kube_context" --instance "$instance" --apiprobe "$probe"
#
# "rehearse" takes the same steps on an instance that is already installed (and
# has no claims-east or claims-west tenant from an earlier attempt) and
# passes only when this build refuses the activation request as compiled off.
# It never writes a receipt. While enforcement is compiled off a "run" fails, so
# no receipt exists and the gate stays blocked, never passing.
#
# The directory is a trusted handoff shared with the stamped rig runner
# (repository variable DC_CLAIMS_QUALIFICATION_DIR). Start as soon as the RC
# handoff exists. The release job waits for the receipt written last. Keep
# private state, credentials and raw logs out of this directory. No skip mode.
set -euo pipefail
set +x
cd "$(dirname "${BASH_SOURCE[0]}")/.."
python_bin="${PYTHON:-python3}"
if [[ -z ${PYTHON:-} ]] && ! command -v python3 >/dev/null; then python_bin=python; fi
exec "$python_bin" -I hack/claims-release-qualification.py "$@"
