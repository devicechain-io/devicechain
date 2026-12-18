#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -eu
case "${1:-}" in
  init) exec bash "${GITHUB_WORKSPACE:?}/hack/ci-retry.sh" "${DC_CI_TOFU:?}" "$@" ;;
  # apply is NEVER retried for a failure of its own. The one exception is a Helm chart that could not be
  # DOWNLOADED (the provider reads the chart before it touches the release): every error in the output must be
  # that download failing on the network, so a real upgrade failure beside it, or a checksum problem, stays final.
  # The provider cannot be handed a pre-fetched chart (it always re-reads the repository), so the retry is here.
  apply) CI_RETRY_STREAM=1 CI_RETRY_ONLY_ERRORS='^Error: Get "https?://[^"]+\.tgz": ' exec bash "${GITHUB_WORKSPACE:?}/hack/ci-retry.sh" "${DC_CI_TOFU:?}" "$@" ;;
  *) exec "${DC_CI_TOFU:?}" "$@" ;;
esac
