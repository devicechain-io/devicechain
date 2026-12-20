#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Stamped provider-console rig. selftest needs Bash, jq, Python 3.11+ and OpenSSL.
# Fixture functions and the live collector contract are in hack/lib and
# hack/testdata/provider-console/README.md.
set +x
set -euo pipefail
umask 077

hack_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

judge_json() {
  local name="$1" evidence="$2"
  if [[ ! -f "$evidence" || ! -s "$evidence" ]]; then
    printf 'provider-console %s: missing evidence\n' "$name" >&2
    return 1
  fi
  # The filter name comes from the fixed functions below. Suppress jq error
  # details because field values from malformed evidence may appear in them.
  if ! jq -e -s -L "$hack_dir/lib" \
    'include "provider-console-evidence"; length == 1 and (.[0] | '"$name"')' \
    "$evidence" >/dev/null 2>&1; then
    printf 'provider-console %s: evidence did not satisfy the judge\n' "$name" >&2
    return 1
  fi
}

judge_exposure()     { judge_json exposure "$1"; }
judge_certificates() { judge_json certificates "$1"; }
judge_signin()       { judge_json signin "$1"; }
judge_isolation()    { judge_json isolation "$1"; }
judge_revocation()   { judge_json revocation "$1"; }
judge_observer()     { judge_json observer "$1"; }
judge_databases()    { judge_json databases "$1"; }

selftest_red() {
  local judge="$1" label="$2" file="$3" diagnostic="$4" got
  if got="$("judge_$judge" "$file" 2>&1)"; then
    printf 'selftest: %s accepted %s\n' "$judge" "$label" >&2
    return 1
  fi
  if [[ "$got" != "provider-console $judge: $diagnostic" ]]; then
    printf 'selftest: %s failed without the expected diagnostic for %s\n' "$judge" "$label" >&2
    return 1
  fi
  printf 'selftest: %s rejects %s\n' "$judge" "$label"
}

selftest() (
  local recorded="$hack_dir/testdata/provider-console/good.json" scratch judge label patch
  scratch="$(mktemp -d)"
  trap 'rm -f -- "$scratch/observation.json"; rmdir -- "$scratch"' EXIT
  for judge in exposure certificates signin isolation revocation observer databases; do
    jq -e --arg judge "$judge" '.[$judge]' "$recorded" >"$scratch/observation.json"
    "judge_$judge" "$scratch/observation.json"
    selftest_red "$judge" "an absent file" "$scratch/missing.json" "missing evidence"
    printf '{}\n' >"$scratch/observation.json"
    selftest_red "$judge" "an empty record" "$scratch/observation.json" "evidence did not satisfy the judge"
  done

  # Each control changes one observation from its green twin, or removes one
  # required row. Keep the other observations intact.
  while IFS='|' read -r judge label patch; do
    jq -e --arg judge "$judge" '.[$judge] | '"$patch" "$recorded" >"$scratch/observation.json"
    selftest_red "$judge" "$label" "$scratch/observation.json" "evidence did not satisfy the judge"
  done <<'CONTROLS'
exposure|an early console answer|.before[0] |= (.status = 204 | .curlExit = 0)
exposure|an early issuer answer|.before[1] |= (.status = 200 | .curlExit = 0)
exposure|a direct Service exposure|.inventory.directServices = ["node-port"]
exposure|a missing Gateway-address probe|del(.before[2])
exposure|a failed TLS verification disguised as closure|.before[0].curlExit = 60
exposure|published enrollment|.privateAfter[0].gatewayMiss = false
exposure|a known-route control that did not verify TLS|.controls[0].tlsVerified = false
certificates|one wrong leaf among healthy endpoints|.probes[1].leafSHA256 = .expected.frontendImage[7:]
certificates|a missing endpoint probe|del(.probes[1])
certificates|an endpoint replaced after probing|.after[1].uid = "pod-c"
signin|an external sign-in that never establishes a session|.flows[1].session.status = 204
signin|a missing login mode|del(.flows[0])
isolation|a cross-project disclosure|.requests[1].markers = ["inventory-b"]
isolation|a missing own-project control|del(.requests[0])
revocation|a revoked grant that still reads inventory|.after.status = 200
revocation|an absent post-revocation request|del(.after)
revocation|a revoked grant seen from a different browser session|.after.sameBrowserSession = false
revocation|another user whose project data changed|.otherUser.marker = "changed"
observer|an observer resource replaced during install|.after.objects["Deployment/observer"].uid = "replacement"
observer|an absent observer baseline|del(.before)
databases|a contaminated database accepted by the pending check|.control.pending = {exit: 0, problems: []}
databases|a clean database refused by the pending check|.clean.pending.exit = 1
databases|an unrelated refusal of the contaminated database|.control.pending.problems = ["fleet owner verified TLS connection or authentication failed"]
databases|a missing relational database result|del(.clean.databases[1])
CONTROLS
  local py=python3
  command -v python3 >/dev/null || py=python
  "$py" -B "$hack_dir/testdata/provider-console/collectors.py"
  printf 'provider-console selftest passed (offline judges, collectors and local TLS)\n'
)

main() {
  case "${1:-}" in
    selftest|judge)
      command -v jq >/dev/null 2>&1 || { echo "provider-console: jq required" >&2; return 1; }
      if [[ "$1" == selftest && "$#" == 1 ]]; then
        selftest
        return
      fi
      if [[ "$1" == judge && "$#" == 3 ]]; then
        case "$2" in
          exposure|certificates|signin|isolation|revocation|observer|databases)
            "judge_$2" "$3"
            return
            ;;
        esac
      fi
      ;;
    up|run|all|down)
      [[ $# == 1 ]] || return 2
      # shellcheck source=hack/lib/provider-console-live.sh
      source "$hack_dir/lib/provider-console-live.sh"
      provider_live "$1"
      return
      ;;
  esac
  echo "usage: bash hack/provider-console-rig.sh selftest | judge <name> <evidence.json> | up | run | all | down" >&2
  return 2
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
