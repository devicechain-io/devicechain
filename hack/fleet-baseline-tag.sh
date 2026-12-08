#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# Print the upgrade baseline using the selector shared by the Go gates.
# Automatic selection needs full Git history. DC_BASELINE_TAG overrides it.
set -euo pipefail

repo="$(git rev-parse --show-toplevel)"
tool_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
export GOWORK=off
exec go -C "$tool_root/backend/core" run ./cmd/release-baseline-tag "$repo"
