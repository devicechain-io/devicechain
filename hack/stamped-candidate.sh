#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

session() {
  [[ "${GITHUB_RUN_ID:?}" =~ ^[1-9][0-9]*$ && "${GITHUB_RUN_ATTEMPT:?}" =~ ^[1-9][0-9]*$ &&
     "${GITHUB_REF_NAME:?}" =~ ^v2\.0\.0-rc\.(0|[1-9][0-9]*)$ &&
     "${GITHUB_SHA:?}" =~ ^[a-f0-9]{40}$ && "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]] || exit 1
  printf '%s.%s %s %s\n' "$GITHUB_RUN_ID" "$GITHUB_RUN_ATTEMPT" "$GITHUB_REF_NAME" "$GITHUB_SHA"
}

record() {
  local phase="$1" current file
  [[ "$phase" =~ ^[a-z][a-z0-9-]*$ ]] || exit 2
  current="$(session)"
  mkdir -p "$RUNNER_TEMP/rc-receipts"
  file="$RUNNER_TEMP/rc-receipts/$phase.receipt"
  (set -o noclobber; printf '%s %s passed\n' "$current" "$phase" >"$file")
}

case "${1:-}" in
  session) session ;;
  preflight)
    current="$(session)"
    [[ "$current" == "${2:?missing artifact verification session}" ]] ||
      { echo "Artifact verification is from another candidate session" >&2; exit 1; }
    ;;
  record) record "${2:?phase required}" ;;
  # Wrap an existing upgrade phase. The ordinary drill uses the same commands.
  upgrade)
    phase="${2:?phase required}"
    shift 2
    bash hack/upgrade-rig.sh "$@"
    if [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 &&
          ( "${GITHUB_JOB:?}" == drill || "$phase" == claims || "$phase" == claims-complete ) ]]; then
      record "upgrade-$phase"
    fi
    ;;
  verdict)
    current="$(session)"
    cd backend/cli
    exec go run ./internal/candidateverdict "${2:?receipt directory required}" "$current"
    ;;
  *) exit 2 ;;
esac
