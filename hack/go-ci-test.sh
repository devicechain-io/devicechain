#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Shared by standalone Go legs and small-module batches; keep one test/skip-gate command.
set -euo pipefail
module="$1"
args_file="$2"
output_dir="$3"
mkdir -p "$output_dir"
cd "$GITHUB_WORKSPACE/$module"
export DC_REQUIRE_TAGS=1
mapfile -t args < "$args_file" || exit 1
output="$output_dir/go-test.json"
started=$EPOCHREALTIME
set +e
go test -json -count=1 -timeout "${GO_TEST_TIMEOUT:-20m}" "${args[@]}" | tee "$output" | jq -rj 'select(.Action == "output") | .Output // empty'
statuses=("${PIPESTATUS[@]}")
set -e
gate_status=0
evidence=()
if [[ ${args[0]} == -run ]]; then evidence=(--expected "$args_file.expected"); fi
bash "$GITHUB_WORKSPACE/hack/check-no-silent-skips.sh" "$output" "${evidence[@]}" || gate_status=$?
for status in "${statuses[@]}"; do
  if [ "$status" -ne 0 ]; then exit "$status"; fi
done
if [ "$gate_status" -ne 0 ]; then exit "$gate_status"; fi
bash "$GITHUB_WORKSPACE/hack/go-ci-time.sh" "$module" test "$started"
