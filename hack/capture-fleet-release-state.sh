#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

if [[ "$#" -gt 1 && ! ( "$#" == 4 && "$1" == --from-commit ) ]]; then
  echo "Usage: $0 [new-output-directory | --from-commit <commit> <version> <new-output-directory>]" >&2
  exit 2
fi
exec bash "$(dirname "${BASH_SOURCE[0]}")/check-fleet-release-plans.sh" --capture "$@"
