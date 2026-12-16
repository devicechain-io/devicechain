#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Same independent reader and exact membership check as CI discovery.
validate_modules() {
  DISCOVERED_MODULES="$1" WORKSPACE_MODULES="$2" python3 -I hack/ci-go-batch.py discover >/dev/null
}

scan_all() {
  local scanner="$1" expected="$2" m failed="" scanned=0
  # Finish the sweep even on a finding, preserving each failure.
  while IFS= read -r m; do
    [[ -n "$m" ]] || continue
    echo "::group::$m"
    "$scanner" --ci "$m" || failed+=" $m"
    scanned=$((scanned + 1))
    echo "::endgroup::"
  done
  echo "Scanned $scanned of $expected workspace modules"
  if (( scanned == 0 || scanned != expected )); then
    echo "::error::incomplete nightly scan"
    return 1
  fi
  if [[ -n "$failed" ]]; then
    echo "::error::govulncheck failed on main for:$failed"
    return 1
  fi
}

if [[ "${1:-}" == --self-test ]]; then
  fixture='["backend/core","deploy"]'
  validate_modules "$fixture" $'./deploy\n./backend/core'
  if validate_modules "$fixture" $'./backend/core\n./backend/cli' 2>/dev/null; then
    echo "FAIL: accepted an equal-size substitution"; exit 1
  fi
  calls=()
  # shellcheck disable=SC2329  # passed to scan_all as its scanner
  fake_scan() { calls+=("$*"); [[ "$*" != *backend/core ]]; }
  if scan_all fake_scan 0 </dev/null >/dev/null || scan_all fake_scan 2 <<<deploy >/dev/null; then
    echo "FAIL: accepted zero or truncated scans"; exit 1
  fi
  calls=()
  if scan_all fake_scan 2 >/dev/null <<< $'backend/core\ndeploy'; then
    echo "FAIL: masked scanner failure"; exit 1
  fi
  [[ "${calls[*]}" == "--ci backend/core --ci deploy" ]] || { echo "FAIL: lost --ci or stopped early"; exit 1; }
  scan_all fake_scan 1 <<<deploy >/dev/null
  echo "Nightly coverage self-test passed"
  exit 0
fi

modules="$(go list -m -f '{{.Dir}}' | sed "s|^${PWD}/||" | jq -R . | jq -sc .)"
workspace="$(hack/list-workspace-modules.sh)"
validate_modules "$modules" "$workspace"
DISCOVERED_MODULES="$modules" python3 -I hack/check-govulncheck-coverage.py
paths="$(jq -er '.[]' <<<"$modules")"
count="$(jq -er 'length' <<<"$modules")"
scan_all hack/govulncheck.sh "$count" <<<"$paths"
