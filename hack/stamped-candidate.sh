#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

session() {
  local tag="${GITHUB_REF_NAME:?}"
  [[ "${GITHUB_RUN_ID:?}" =~ ^[1-9][0-9]*$ && "${GITHUB_RUN_ATTEMPT:?}" =~ ^[1-9][0-9]*$ &&
     "${GITHUB_SHA:?}" =~ ^[a-f0-9]{40}$ && "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]] || exit 1
  if [[ "${1:-}" == final ]]; then
    [[ "$tag" == v2.0.0 ]] || exit 1
    # No attempt: the guard does not run again under "Re-run failed jobs", and a full
    # rerun of the final cannot replace the charts it already published.
    printf '%s %s %s\n' "$GITHUB_RUN_ID" "$tag" "$GITHUB_SHA"
    return
  else
    [[ "$tag" =~ ^v2\.0\.0-rc\.(0|[1-9][0-9]*)$ ]] || exit 1
  fi
  printf '%s.%s %s %s\n' "$GITHUB_RUN_ID" "$GITHUB_RUN_ATTEMPT" "$tag" "$GITHUB_SHA"
}

record() {
  local phase="$1" status="${2:-passed}" detail="${3:-}" current file
  [[ "$phase" =~ ^[a-z][a-z0-9-]*$ ]] || exit 2
  [[ "$status" == passed || "$status" == skipped ]] || exit 2
  current="$(session)"
  mkdir -p "$RUNNER_TEMP/rc-receipts"
  file="$RUNNER_TEMP/rc-receipts/$phase.receipt"
  (set -o noclobber; printf '%s %s %s%s\n' "$current" "$phase" "$status" "${detail:+ $detail}" >"$file")
}

case "${1:-}" in
  session) session ;;
  final-session) session final ;;
  publication)
    if [[ "${GITHUB_REF_NAME:?}" == v2.0.0 ]]; then
      current="$(session final)"
    else
      current="$(session)"
    fi
    [[ "$current" == "${2:-}" ]] ||
      { echo "Publication verdict is missing or from another release session" >&2; exit 1; }
    ;;
  preflight)
    current="$(session)"
    [[ "$current" == "${2:?missing artifact verification session}" ]] ||
      { echo "Artifact verification is from another candidate session" >&2; exit 1; }
    ;;
  # A fixture may mirror or retag the writer. Its expected runtime ID
  # must be the verified release index or a Linux child of that index.
  writer)
    ref="${2:?missing verified writer}" runtime="${3:?missing runtime digest}"
    [[ "$ref" =~ ^ghcr\.io/devicechain-io/device-management@sha256:[0-9a-f]{64}$ &&
       "$runtime" =~ ^sha256:[0-9a-f]{64}$ ]] || exit 1
    if [[ "$runtime" != "${ref##*@}" ]]; then
      docker buildx imagetools inspect --raw "$ref" |
        jq -e --arg runtime "$runtime" 'any(.manifests[];
          .platform.os == "linux" and (.platform.architecture == "amd64" or .platform.architecture == "arm64")
          and .digest == $runtime)' >/dev/null
    fi
    ;;
  provider-console)
    set +x
    [[ ${DC_UPGRADE_CANDIDATE:-0} == 1 && ${DC_RIG_STAMPED_CLI:?} == "${DC_TARGET_CLI:?}" ]]
    current="$(session)"
    [[ "$current" == "${PROVIDER_SESSION:?}" && ! -e "${RUNNER_TEMP:?}/provider-console.json" ]]
    bash hack/provider-console-rig.sh all
    jq -es -L hack/lib --arg session "$current" -f hack/lib/provider-console-receipt.jq \
      "$RUNNER_TEMP/provider-console.json" >/dev/null
    # The receipt names the companion by digest, so a later check can refuse a receipt whose
    # companion is missing or changed.
    companion="$(sha256sum "$RUNNER_TEMP/provider-console.json")"
    record provider-console passed "sha256:${companion%% *}"
    ;;
  record) [[ ${2:?phase required} != provider-console && $2 != claims-qualification ]] && record "$2" ;;
  # Wrap an existing upgrade phase. The ordinary drill uses the same commands.
  upgrade)
    phase="${2:?phase required}"
    shift 2
    if [[ "${DC_UPGRADE_CANDIDATE:-0}" != 1 ]]; then
      exec bash hack/upgrade-rig.sh "$@"
    fi
    case "${GITHUB_JOB:?}:$phase" in
      claims:claims|claims:claims-complete) ;;
      claims:*) exec bash hack/upgrade-rig.sh "$@" ;; # common phases belong to drill
      drill:claims|drill:claims-complete) exit 1 ;;
      drill:*) ;;
      *) echo "Unknown release runner $GITHUB_JOB" >&2; exit 1 ;;
    esac
    DC_UPGRADE_PHASE_STATUS="$(mktemp "$RUNNER_TEMP/upgrade-phase.XXXXXXXX")"
    export DC_UPGRADE_PHASE_STATUS
    trap 'rm -f -- "$DC_UPGRADE_PHASE_STATUS"' EXIT
    bash hack/upgrade-rig.sh "$@"
    status="" detail=""
    read -r status detail <"$DC_UPGRADE_PHASE_STATUS" || true # Empty when the phase ran.
    record "upgrade-$phase" "$status" "$detail"
    ;;
  accept)
    jq -e -f hack/lib/candidate-jobs.jq <<<"${PHASE_JOBS:?missing job results}" >/dev/null
    bash "$0" verdict "${2:?receipt directory required}"
    current="$(session)"
    echo "session=$current" >> "${GITHUB_OUTPUT:?}"
    ;;
  verdict)
    current="$(session)"
    bash hack/claims-release-qualification-rig.sh verify "${2:?receipt directory required}"
    cd backend/cli
    exec go run ./internal/candidateverdict "${2:?receipt directory required}" "$current"
    ;;
  *) exit 2 ;;
esac
