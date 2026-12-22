#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Small-module executor. ci-go-batch.py passes ci-select's ORIGINAL leg payloads unchanged.
# Shared go-ci-test/race helpers are also used by standalone legs in ci.yml.
set -euo pipefail
export GO_TIMING_BATCH_START=$EPOCHREALTIME
cd "$GITHUB_WORKSPACE"
root="$PWD"
entries="${BATCH_ENTRIES:?BATCH_ENTRIES is required}"
jq -e 'type == "array" and all(.[]; (.module | type == "string") and
  (.static | type == "boolean") and .shard == "" and .exclude == "" and
  (.tests // "") == "" and (.skip_tests // "") == "" and
  (.race_scope == "all" or .race_scope == "changed" or .race_scope == "none"))' <<<"$entries" >/dev/null
expected="$(jq -es 'if length == 1 then .[0] | length else error("expected one batch") end' <<<"$entries")"
if [ "$expected" -eq 0 ]; then
  echo "::error::empty batch dispatched; discovery should have emitted no job" >&2
  exit 1
fi

# Keep the producer's status and independently check the number consumed.
jq -c '.[]' <<<"$entries" > "$RUNNER_TEMP/go-batch.jsonl"
rc=0
index=0
while IFS= read -r entry; do
  setup_started=$EPOCHREALTIME
  index=$((index + 1))
  module="$(jq -r .module <<<"$entry")"
  static="$(jq -r .static <<<"$entry")"
  dir="$RUNNER_TEMP/go-batch-$index"
  mkdir -p "$dir"
  failed=()
  echo "::group::$module"
  # Every check is attributed, and one member's failure never prevents later members from
  # running. Tidy still runs after failures, as !cancelled() does in the standalone job.
  check() {
    local label="$1" status=0
    shift
    echo "==> $module: $label"
    "$@" || status=$?
    if [ "$status" -ne 0 ]; then
      echo "::error::$module: $label failed (exit $status)"
      failed+=("$label")
      rc=1
    fi
  }
  export LEG_PKGS LEG_EXCLUDE LEG_SHARD DC_GOMOD_TIDY DC_GOMOD_EXTRA_GOOS GO_TIMING_LEG GO_TIMING_RACE_SCOPE
  LEG_PKGS="$(jq -r .pkgs <<<"$entry")"
  LEG_EXCLUDE=""
  LEG_SHARD=""
  GO_TIMING_LEG="$(jq -r '.leg // ""' <<<"$entry")"
  GO_TIMING_RACE_SCOPE="$(jq -r .race_scope <<<"$entry")"
  DC_GOMOD_EXTRA_GOOS=""
  # The modules of ci.yml's `go vet (windows)` step.
  case "$module" in
    backend/cli | backend/services/device-management | backend/services/command-delivery) DC_GOMOD_EXTRA_GOOS=windows ;;
  esac
  DC_GOMOD_TIDY=""
  if [ "$static" = true ]; then DC_GOMOD_TIDY=1; fi
  check "go mod download" bash "$root/hack/go-mod-download.sh" "$module"
  check "resolve packages" bash "$root/hack/go-leg.sh" "$module" "$dir/leg-args"
  check "record setup time" bash "$root/hack/go-ci-time.sh" "$module" setup "$setup_started"
  cd "$root/$module"
  if [ "$static" = true ]; then
    check gofmt bash -euo pipefail -c 'out="$(gofmt -l .)"; if [ -n "$out" ]; then echo "These files are not gofmt-clean:"; echo "$out"; exit 1; fi'
    check "go build" bash "$root/hack/go-ci-time.sh" "$module" build
    check "go vet" bash "$root/hack/go-ci-time.sh" "$module" vet
    check "workspace sum" bash "$root/hack/check-go-work-sum.sh" --module "$module"
    check "go vet (build-tagged suites)" go vet -tags "integration interop claimsfixture" ./...
    if [ -n "$DC_GOMOD_EXTRA_GOOS" ]; then
      check "go vet (windows)" env GOOS="$DC_GOMOD_EXTRA_GOOS" go vet -tags "integration interop claimsfixture" ./...
    fi
    check govulncheck bash "$root/hack/govulncheck.sh" --ci "$module"
  fi
  if [ -s "$dir/leg-args" ]; then
    check "go test / silent-skip gate" bash "$root/hack/go-ci-test.sh" "$module" "$dir/leg-args" "$dir"
    export DC_RACE_SCOPE RACE_PKGS CLAIMS_FIXTURE
    DC_RACE_SCOPE="$GO_TIMING_RACE_SCOPE"
    RACE_PKGS="$(jq -r .race_pkgs <<<"$entry")"
    CLAIMS_FIXTURE="$(jq -r '.claims_fixture | tostring' <<<"$entry")"
    check "race detector" bash "$root/hack/go-ci-race.sh" "$module" "$dir/leg-args" "$dir"
  else
    echo "::error::$module: no resolved test arguments; refusing to pass untested"
    failed+=("test arguments")
    rc=1
  fi
  if [ "$static" = true ]; then
    check tidy bash "$root/hack/check-go-mod-tidy.sh" --module "$module"
  fi
  result=PASS
  if [ "${#failed[@]}" -gt 0 ]; then result="FAIL: ${failed[*]}"; fi
  echo "batch: $module: $result"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    printf -- '- **%s**: %s\n' "$module" "$result" >> "$GITHUB_STEP_SUMMARY"
  fi
  echo "::endgroup::"
  cd "$root"
done < "$RUNNER_TEMP/go-batch.jsonl"
if [ "$index" -ne "$expected" ]; then
  echo "::error::batch processed $index of $expected entries" >&2
  exit 1
fi
exit "$rc"
