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
judge_clusters()     { judge_json clusters "$1"; }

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

# Teardown removes only what the rig created and never follows a link. Plant an
# unrelated file, an unrelated directory and links out of the directory, run the
# removal, and require every planted thing to survive and be named.
selftest_teardown() {
  local scratch rig out victim
  # shellcheck source=hack/lib/provider-console-teardown.sh
  source "$hack_dir/lib/provider-console-teardown.sh"
  scratch="$(mktemp -d)"
  rig="$scratch/provider-console-$UID"
  victim="$scratch/victim"
  mkdir "$victim"
  printf 'keep\n' >"$victim/precious"
  provider_claim_tmp "$rig"
  provider_claim_tmp "$rig" 2>/dev/null && { echo "selftest: the work directory was claimed twice" >&2; return 1; }
  printf 'x\n' >"$rig/cluster"; printf 'x\n' >"$rig/verdict.json"; mkdir "$rig/provider-pki"
  printf 'k\n' >"$rig/provider-pki/ca.key"
  # A link inside an owned directory, and one named like an owned entry, both pointing outside.
  ln -s "$victim" "$rig/db-clean"
  ln -s "$victim" "$rig/provider-pki/out"
  printf 'unrelated\n' >"$rig/notes.txt"
  mkdir "$rig/their-dir"; printf 'theirs\n' >"$rig/their-dir/file"
  if out="$(provider_remove_tmp "$rig" 2>&1)"; then
    echo "selftest: teardown succeeded over files the rig did not create" >&2; return 1
  fi
  [[ $out == *notes.txt* && $out == *their-dir* ]] || { echo "selftest: teardown did not name what it left" >&2; return 1; }
  [[ -f "$rig/notes.txt" && -f "$rig/their-dir/file" ]] || { echo "selftest: teardown deleted unrelated files" >&2; return 1; }
  [[ -f "$victim/precious" ]] || { echo "selftest: teardown followed a link" >&2; return 1; }
  [[ ! -e "$rig/cluster" && ! -e "$rig/verdict.json" && ! -e "$rig/provider-pki" && ! -L "$rig/db-clean" ]] ||
    { echo "selftest: teardown left what the rig created" >&2; return 1; }
  # Once the unrelated entries are gone the rest goes, the directory included.
  rm -rf -- "$rig/notes.txt" "$rig/their-dir"
  provider_remove_tmp "$rig"
  [[ ! -e $rig && -f "$victim/precious" ]] || { echo "selftest: clean teardown failed" >&2; return 1; }
  # A directory the rig did not claim (no marker) is never touched.
  mkdir -m 700 "$rig"; printf 'mine\n' >"$rig/file"
  if provider_remove_tmp "$rig" 2>/dev/null; then echo "selftest: removed an unclaimed directory" >&2; return 1; fi
  [[ -f "$rig/file" ]] || { echo "selftest: unclaimed directory was emptied" >&2; return 1; }
  # A kubeconfig link is replaced, not written through.
  rm -rf -- "$rig"; provider_claim_tmp "$rig"
  ln -s "$victim/precious" "$rig/kubeconfig"
  kind() { printf 'apiVersion: v1\n'; }
  provider_write_kubeconfig "$rig/kubeconfig" fake
  unset -f kind
  [[ ! -L "$rig/kubeconfig" && "$(<"$victim/precious")" == keep ]] ||
    { echo "selftest: the kubeconfig was written through a link" >&2; return 1; }
  provider_remove_tmp "$rig"
  rm -rf -- "$scratch"
  printf 'selftest: teardown removes only what the rig created\n'
}

selftest() (
  local recorded="$hack_dir/testdata/provider-console/good.json" scratch judge label patch
  scratch="$(mktemp -d)"
  trap 'rm -f -- "$scratch/observation.json"; rmdir -- "$scratch"' EXIT
  for judge in exposure certificates signin isolation revocation observer databases clusters; do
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
exposure|an early console answer alone|.before[0] |= (.status = 204 | .curlExit = 0 | .tlsVerified = true | .gatewayMiss = false)
exposure|an early issuer answer alone|.before[1] |= (.status = 200 | .curlExit = 0 | .tlsVerified = true | .gatewayMiss = false)
exposure|a route inventory entry alone|.inventory.routeBackends = ["early"]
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
databases|a pending check that could not determine emptiness|.control.pending.problems = ["fleet owner pending database emptiness not determined", "fleet runtime pending database emptiness not determined"]
databases|an undetermined refusal for one role|.control.pending.problems[1] = "fleet runtime pending database emptiness not determined"
databases|a missing relational database result|del(.clean.databases[1])
clusters|a registered cluster nobody reads|.added.checked = .added.checkedBefore
clusters|a reader under another database login|.renewed.observer = false
clusters|a renewal that kept its generation|.renewed.generation = .added.generation
clusters|an old account that survived the renewal|.renewed.accounts += .added.accounts
clusters|a missing instance|.renewed.instances = ["rig-managed"]
clusters|a removed cluster that is still written|.removed.checked = 5
clusters|a first removal that left the account to its repetition|.removed.atOnce.accounts = .renewed.accounts
clusters|a first removal that left the bundle to its repetition|.removed.atOnce.bundle = ["live"]
clusters|a registered cluster that is never listed|.added.lists = 0
clusters|a reader that goes on after an offline removal|.offline.stranded.lists = 2
clusters|an offline removal that deleted by itself|.offline.stranded.accounts = []
clusters|a credential left in the bundle|.removed.bundle = ["live"]
clusters|inventory lost with the removal|.removed.instances = []
clusters|a removal that called an unreachable cluster clean|.offline.refused = false
clusters|a role left by the printed command|.offline.left.accounts = [.offline.accounts[1]]
CONTROLS
  selftest_teardown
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
          exposure|certificates|signin|isolation|revocation|observer|databases|clusters)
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
