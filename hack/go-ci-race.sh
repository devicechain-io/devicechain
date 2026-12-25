#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Shared by standalone Go legs and small-module batches; keep one race/verdict command.
set -euo pipefail
MODULE="$1"
args_file="$2"
output_dir="$3"
mkdir -p "$output_dir"
cd "$GITHUB_WORKSPACE"
# Validate the requested scope before a PR package-resolution fallback can change it.
case "$GITHUB_EVENT_NAME/$DC_RACE_SCOPE" in
  merge_group/none|pull_request/changed|pull_request/none|pull_request/all) ;;
  merge_group/*) echo "::error::merge queue must skip race for $MODULE"; exit 1 ;;
  */all) ;;
  *) echo "::error::$GITHUB_EVENT_NAME refuses $DC_RACE_SCOPE race scope for $MODULE"; exit 1 ;;
esac
case "$DC_RACE_SCOPE" in
  all) mapfile -t args < "$args_file" ;;
  changed)
    # The plan reads packages from the source, tags and all, so a package whose every
    # file a build constraint excludes on this runner (an integration-only or
    # frontend-only directory) can be named, and `go test` refuses one outright. Those
    # are dropped. Any OTHER failure to resolve a package is doubt, and doubt races the
    # whole leg.
    read -r -a want <<<"$RACE_PKGS"
    if js="$(cd "$MODULE" && go list -e -json "${want[@]}")" \
       && [ "$(jq -s '[.[] | select(.Error and (.Error.Err | test("build constraints exclude all Go files") | not))] | length' <<<"$js")" = 0 ]; then
      mapfile -t args < <(jq -rs '.[] | select(.Error | not) | .ImportPath' <<<"$js")
      [ "${#args[@]}" -gt 0 ] || DC_RACE_SCOPE=none
    else
      echo "::warning::could not resolve the race packages ($RACE_PKGS); racing the whole leg"
      DC_RACE_SCOPE=all
      mapfile -t args < "$args_file"
    fi
    export DC_RACE_SCOPE
    ;;
  none) args=() ;;
  *) echo "::error::race_scope is '$DC_RACE_SCOPE', not all, changed or none"; exit 1 ;;
esac
# ci-select marks the leg that also runs the unit tests only the claimsfixture tag compiles. They
# run whatever the race scope is: no other step of this job sees them. The queue runs them in its
# migrations jobs. A leg without the mark is refused: a lost one would drop those tests in silence.
case "$GITHUB_EVENT_NAME/${CLAIMS_FIXTURE:-}" in
  merge_group/true | */false) fixture=false ;;
  */true) fixture=true ;;
  *) echo "::error::CLAIMS_FIXTURE is '${CLAIMS_FIXTURE:-}', not true or false"; exit 1 ;;
esac
# A named partition needs the same exact-name check on both runners.
named=false
if [[ "${args[0]:-}" == -run && ( "${GO_TIMING_RUNNER:-go}" == race ||
      ( "$MODULE" == backend/cli && "${args[2]}" == ./bootstrap/ ) ) ]]; then
  named=true
  package=${args[2]}
  args=(-json "${args[@]}")
fi
# Once claims are enforced, the race pass runs the switched-off build (claims-enforced-tests.py).
if [[ "$(python3 -I hack/claims-enforced-tests.py --twice "$MODULE")" == true ]]; then
  export GOFLAGS="${GOFLAGS:-} -tags=claims_dormant"
fi
started=$EPOCHREALTIME
hack/go-race.sh "$MODULE" "${args[@]}" 2>&1 | tee "$output_dir/go-race.log"
# Capture exactly one verdict from the successful command, including its module.
race_verdict="$(awk -v module="$MODULE" '
  $1 == "race:" && $3 == module && $4 == "--" {print $2}
  $1 == "race:" && $2 == "NOT" && $3 == "COVERED" && $4 == module && $5 == "--" {print "EXEMPT"}
' "$output_dir/go-race.log")"
case "$GITHUB_EVENT_NAME/$race_verdict" in
  */EXEMPT|merge_group/SKIPPED|pull_request/PARTIAL|pull_request/SKIPPED) ;;
  merge_group/*) echo "::error::expected SKIPPED for $MODULE, got $race_verdict"; exit 1 ;;
  */COVERED) ;;
  *) echo "::error::unexpected race verdict '$race_verdict' for $MODULE on $GITHUB_EVENT_NAME"; exit 1 ;;
esac
if [[ "$named" == true && "$race_verdict" == COVERED ]]; then
  # The wrapper prints its verdict alongside the JSON stream.
  sed -n '/^{/p' "$output_dir/go-race.log" > "$output_dir/go-race.json"
  bash hack/check-no-silent-skips.sh "$output_dir/go-race.json" --expected "$args_file.expected"
  if [[ ( "$GITHUB_EVENT_NAME" == schedule || "$GITHUB_EVENT_NAME" == workflow_dispatch ) &&
        "$MODULE" == backend/cli && "$package" == ./bootstrap/ ]]; then
    # Both streams have passed exact-name checks. Omit reviewed skips.
    test_ms="$(jq -c 'select(.Action == "pass" and .Test != null and (.Test | contains("/") | not)) |
        [.Test, .Elapsed]' "$output_dir/go-test.json" "$output_dir/go-race.json" |
      jq -sc 'group_by(.[0]) | map(select(length == 2) |
        {(.[0][0]): ([1, ((map(.[1]) | add) * 1000 | ceil)] | max)}) | add')"
    export test_ms
  fi
fi
if [[ "$fixture" == true ]]; then bash hack/go-race.sh --claims-fixture "$MODULE"; fi
export race_verdict
bash "$GITHUB_WORKSPACE/hack/go-ci-time.sh" "$MODULE" race "$started"
