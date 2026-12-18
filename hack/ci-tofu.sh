#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -eu
case "${1:-}" in
  init) exec bash "${GITHUB_WORKSPACE:?}/hack/ci-retry.sh" "${DC_CI_TOFU:?}" "$@" ;;
  *) exec "${DC_CI_TOFU:?}" "$@" ;;
esac
