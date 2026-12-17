#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Time the ordinary build/vet commands here. The test and race helpers supply
# their own start time only after both the command and its verdict have passed.
set -euo pipefail
module=$1
phase=$2
case "$phase" in
  build|vet)
    started=$EPOCHREALTIME
    go "$phase" ./...
    ;;
  test|race) started=$3 ;;
  *) exit 1 ;;
esac
jq -cn --arg module "$module" --arg phase "$phase" \
  --arg verdict "${race_verdict:-}" --argjson weights "${test_ms:-null}" \
  --argjson start "$started" --argjson finish "$EPOCHREALTIME" \
  --arg event "$GITHUB_EVENT_NAME" --arg run_id "$GITHUB_RUN_ID" --arg attempt "$GITHUB_RUN_ATTEMPT" \
  --arg layout "$GO_TIMING_LAYOUT" --arg leg "$GO_TIMING_LEG" --arg cache "$GO_TIMING_CACHE" \
  '{module: $module, phase: $phase, seconds: ($finish - $start), started: ($start | floor | todateiso8601),
    event: $event, run_id: $run_id, attempt: $attempt, layout: $layout, leg: $leg, cache: $cache}
    + (if $phase == "race" then {race_verdict: $verdict} else {} end)
    + (if $weights == null then {} else {bootstrap_ms: $weights} end)' \
  >> "$RUNNER_TEMP/go-timings.jsonl"
