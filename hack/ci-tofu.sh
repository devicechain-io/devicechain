#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -eu
case "${1:-}" in
  init) exec bash "${GITHUB_WORKSPACE:?}/hack/ci-retry.sh" "${DC_CI_TOFU:?}" "$@" ;;
  # apply is NEVER retried for a failure of its own. The one exception is a Helm chart that could not be
  # DOWNLOADED (the provider reads the chart before it touches the release): every error in the output must be
  # that download failing on the network, so a real upgrade failure beside it, or a checksum problem, stays final.
  # dcctl applies the same rule (backend/cli/bootstrap/chartdownload.go); hack/testdata/chart-download-errors.json pins both.
  # The provider cannot be handed a pre-fetched chart (it always re-reads the repository), so the retry is here.
  # A saved plan is the one thing apply must never repeat: a failed attempt may have applied part of it, and the
  # repeat then fails with "Saved plan is stale", which hides the real error. `tofu apply [options] PLAN` takes the plan
  # as its last argument, so a last argument that is neither an option nor a name=value is a plan, and that apply runs
  # once. dcctl applies the same rule (usesSavedPlan in backend/cli/bootstrap/tofuexec.go). Anything this cannot tell
  # apart is not retried either: refusing a retry is always safe.
  apply) if [ "$#" -gt 1 ]; then
           last="${!#}"
           case "$last" in -*|*=*) ;; *) exec "${DC_CI_TOFU:?}" "$@" ;; esac
         fi
         CI_RETRY_STREAM=1 CI_RETRY_NEVER='more diagnostics omitted' CI_RETRY_ONLY_ERRORS='^Error: (could not download chart: )?(looks like "[^"]*" is not a valid chart repository or cannot be reached: )?Get "https?://[^"[:space:]]+(\.tgz|/index\.yaml)": ' exec bash "${GITHUB_WORKSPACE:?}/hack/ci-retry.sh" "${DC_CI_TOFU:?}" "$@" ;;
  *) exec "${DC_CI_TOFU:?}" "$@" ;;
esac
