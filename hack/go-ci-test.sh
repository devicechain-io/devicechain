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
# Once claims are enforced, this run is the switched-off build and a second one judges the shipped
# build against the checked-in list (claims-enforced-tests.py).
twice="$(python3 -I "$GITHUB_WORKSPACE/hack/claims-enforced-tests.py" --twice "$module")"
dormant=()
if [[ "$twice" == true ]]; then dormant=(-tags claims_dormant); fi
started=$EPOCHREALTIME
set +e
go test -json -count=1 -timeout "${GO_TEST_TIMEOUT:-20m}" "${dormant[@]}" "${args[@]}" | tee "$output" | jq -rj 'select(.Action == "output") | .Output // empty'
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
if [[ "$twice" == true ]]; then
  # go test's status is not the verdict here: the listed tests fail. The judge reads the events.
  go test -json -count=1 -timeout "${GO_TEST_TIMEOUT:-20m}" "${args[@]}" > "$output_dir/go-test-enforced.json" || true
  python3 -I "$GITHUB_WORKSPACE/hack/claims-enforced-tests.py" --judge "$module" "$output_dir/go-test-enforced.json"
fi
bash "$GITHUB_WORKSPACE/hack/go-ci-time.sh" "$module" test "$started"
