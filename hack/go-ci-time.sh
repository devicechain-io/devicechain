#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Time the ordinary build/vet commands here. The test and race helpers supply
# their own start time only after both the command and its verdict have passed.
# Batch members record their own setup and the shared runner setup separately.
set -euo pipefail
module=$1
phase=$2
case "$phase" in
  build|vet)
    started=$EPOCHREALTIME
    go "$phase" ./...
    ;;
  setup|test|race) started=$3 ;;
  *) exit 1 ;;
esac
jq -cn --arg module "$module" --arg phase "$phase" \
  --arg verdict "${race_verdict:-}" --argjson weights "${test_ms:-null}" \
  --argjson start "$started" --argjson finish "$EPOCHREALTIME" \
  --arg event "$GITHUB_EVENT_NAME" --arg run_id "$GITHUB_RUN_ID" --arg attempt "$GITHUB_RUN_ATTEMPT" \
  --arg layout "$GO_TIMING_LAYOUT" --arg leg "$GO_TIMING_LEG" --arg cache "$GO_TIMING_CACHE" \
  --arg runner "${GO_TIMING_RUNNER:-go}" --arg scope "${GO_TIMING_RACE_SCOPE:-all}" \
  --arg effective_scope "${DC_RACE_SCOPE:-}" \
  --argjson shared_start "${GO_TIMING_SETUP_START:-$started}" \
  --argjson shared_end "${GO_TIMING_BATCH_START:-${GO_TIMING_SETUP_START:-$started}}" \
  '{module: $module, phase: $phase, seconds: ($finish - $start), started: ($start | floor | todateiso8601),
    event: $event, run_id: $run_id, attempt: $attempt, layout: $layout, leg: $leg, cache: $cache,
    runner: $runner, race_scope: $scope}
    + (if $phase == "setup" then {shared_setup_seconds: ($shared_end - $shared_start)} else {} end)
    + (if $phase == "race" then {race_verdict: $verdict, effective_race_scope: $effective_scope} else {} end)
    + (if $weights == null then {} else {bootstrap_ms: $weights} end)' \
  >> "$RUNNER_TEMP/go-timings.jsonl"
