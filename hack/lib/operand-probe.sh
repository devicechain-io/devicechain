# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Sourced, not run. Asks the registry whether the operand image tag the tree
# points at is published. Shared by hack/ensure-operand-image.sh (kind drills)
# and hack/operand-image-ci.sh (CI jobs that run the operand under Docker), so
# the two cannot disagree about what counts as "published".

# classify_probe <exit-code> <combined output>
# Prints published | unpublished | unknown. Pure, so --self-test can drive it.
classify_probe() {
  local rc="$1" out="$2"
  if [[ $rc -eq 0 ]]; then
    echo published
    return
  fi
  # What registries say for a tag that does not exist. Anything else (denied,
  # timeout, 429, EOF) is unknown on purpose.
  case "$out" in
    *"manifest unknown"* | *"no such manifest"* | *"MANIFEST_UNKNOWN"*) echo unpublished ;;
    *) echo unknown ;;
  esac
}

# classify_probe_self_test: exits non-zero if classify_probe misreads a case.
classify_probe_self_test() {
  local bad=0
  expect() { # want rc out
    local got
    got="$(classify_probe "$2" "$3")"
    if [[ $got != "$1" ]]; then
      echo "FAIL: classify_probe $2 '$3' = $got, want $1" >&2
      bad=1
    fi
  }
  expect published 0 '{"schemaVersion":2}'
  expect unpublished 1 'manifest unknown'
  expect unpublished 1 'no such manifest: ghcr.io/x:y'
  expect unknown 1 'denied: requested access to the resource is denied'
  expect unknown 1 'Get "https://ghcr.io/v2/": dial tcp: i/o timeout'
  expect unknown 1 'toomanyrequests: rate limit'
  expect unknown 1 ''
  return "$bad"
}

# probe_operand_ref <ref>
# Prints published | unpublished | unknown after up to three attempts; only an
# inconclusive answer is retried.
probe_operand_ref() {
  local ref="$1" state=unknown rc out attempt
  for attempt in 1 2 3; do
    rc=0
    out="$(docker manifest inspect "$ref" 2>&1)" || rc=$?
    state="$(classify_probe "$rc" "$out")"
    [[ $state != unknown ]] && break
    echo "probe $attempt/3 was inconclusive: ${out:0:300}" >&2
    [[ $attempt -lt 3 ]] && sleep $((attempt * 5))
  done
  echo "$state"
}
