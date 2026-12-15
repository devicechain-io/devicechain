#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Build and check the images of ONE image-smoke batch (hack/ci-image-batch.py), one after another,
# on one runner that has already installed ko.
#
#   hack/image-smoke.sh <module> [<module>...]
#   hack/image-smoke.sh --self-test
#
# Every module keeps its own log group, its own steps and its own PASS/FAIL line (printed, and
# appended to $GITHUB_STEP_SUMMARY), so a failure names the image. A failing image does NOT stop the
# next one in the batch: every image is still built and checked exactly once, and the script exits 1
# if any of them failed. The per-image steps are the ones the matrix job ran one image at a time
# before batching; the conditional ones stay conditional on the module.
set -uo pipefail

ROOT="${GITHUB_WORKSPACE:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"

ko_build_retry() {
  local attempt
  for attempt in 1 2 3; do
    if "$ROOT/hack/ko-build.sh" --local --base-import-paths ./; then
      return 0
    fi
    echo "::warning::ko build attempt ${attempt}/3 failed (likely a transient base-image registry blip); retrying..." >&2
    sleep $((attempt * 15))
  done
  echo "::error::ko build failed after 3 attempts" >&2
  return 1
}

# The break-glass path, in the REAL image: see the history of this check in ci.yml's old step. The
# binary is named after the last element of the main package's import path, which only a built
# image can say.
check_break_glass() {
  local bin img out rc
  bin="$(sed -n 's/^[[:space:]]*userManagementBinary[[:space:]]*=[[:space:]]*"\(.*\)"$/\1/p' "$ROOT/backend/cli/bootstrap/breakglass.go")"
  [ -n "$bin" ] || { echo "::error::userManagementBinary not found in backend/cli/bootstrap/breakglass.go"; return 1; }
  img="$("$ROOT/hack/ko-build.sh" --local --base-import-paths ./ | tail -n 1)" || return 1
  echo "image: $img  binary: $bin"
  out="$(docker run --rm --entrypoint "$bin" "$img" break-glass mfa-reset --email x@example.com 2>&1)"
  rc=$?
  echo "$out"
  [ "$rc" -eq 1 ] || { echo "::error::expected exit 1 (the subcommand's refusal), got $rc"; return 1; }
  echo "$out" | grep -q "inside a user-management pod" || { echo "::error::the refusal was not the break-glass subcommand's"; return 1; }
}

# The broker is RUN, not only built (hack/broker-image-smoke.sh), built bare for that, and must be
# reproducible across commits. It builds reproducibly: from its own go.mod (GOWORK=off) and with no
# VCS stamp, which every path that builds it sets (build_paths_test.go checks).
check_broker() {
  local ref="" attempt
  for attempt in 1 2 3; do
    if ref="$(KO_DOCKER_REPO=ko.local/dc-nats-server "$ROOT/hack/ko-build.sh" --bare --local --platform=linux/amd64 ./ | tail -n1)" && [ -n "$ref" ]; then
      break
    fi
    echo "::warning::ko build attempt ${attempt}/3 failed; retrying..." >&2
    ref=""
    sleep $((attempt * 15))
  done
  [ -n "$ref" ] || { echo "::error::could not build the broker image" >&2; return 1; }
  echo "built $ref"
  "$ROOT/hack/broker-image-smoke.sh" "$ref" || return 1
  # Its negative control builds WITHOUT -buildvcs=false, so it must not inherit this module's flags.
  env -u GOWORK -u GOFLAGS -u KO_DOCKER_REPO "$ROOT/hack/broker-image-reproducible.sh"
}

# smoke_module <module>: the checks for one image, run from the repository root. Stops at its own
# first failure (set -e inside the subshell), never at another image's.
smoke_module() {
  local module="$1"
  (
    set -euo pipefail
    cd "$ROOT"
    "$ROOT/hack/go-mod-download.sh" "$module"
    cd "$ROOT/$module"
    export KO_DOCKER_REPO=ghcr.io/devicechain-io
    if [ "$module" = backend/broker/dc-nats-server ]; then
      export GOWORK=off GOFLAGS=-buildvcs=false
    fi
    ko_build_retry
    case "$module" in
      backend/services/user-management)
        echo "::group::break-glass subcommand exists at the path dcctl execs"
        check_break_glass
        echo "::endgroup::"
        ;;
      backend/k8s)
        echo "::group::ko build uses the pinned base"
        ( cd "$ROOT" && KO_CHECK_MODULE=backend/k8s hack/check-ko-base-used.sh )
        echo "::endgroup::"
        ;;
      backend/broker/dc-nats-server)
        echo "::group::broker image smoke, then reproducible across commits"
        check_broker
        echo "::endgroup::"
        ;;
    esac
  )
}

run_batch() {
  local step="$1"; shift
  local failed=() m
  [ "$#" -gt 0 ] || { echo "::error::image-smoke: no module given" >&2; return 2; }
  for m in "$@"; do
    echo "::group::image-smoke $m"
    if "$step" "$m"; then
      echo "::endgroup::"
      echo "PASS $m"
      [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "- PASS \`$m\`" >> "$GITHUB_STEP_SUMMARY"
    else
      echo "::endgroup::"
      echo "::error title=image-smoke::image $m FAILED"
      echo "FAIL $m"
      [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "- FAIL \`$m\`" >> "$GITHUB_STEP_SUMMARY"
      failed+=("$m")
    fi
  done
  if [ "${#failed[@]}" -gt 0 ]; then
    echo "::error::image-smoke failed for: ${failed[*]}"
    return 1
  fi
}

self_test() {
  local out rc ran
  fake_ok() { echo "ran $1"; }
  fake_bad() { echo "ran $1"; [ "$1" != b ]; }
  out="$(run_batch fake_bad a b c 2>&1)"; rc=$?
  [ "$rc" -eq 1 ] || { echo "self-test: a failing image must fail the batch (rc=$rc)"; exit 1; }
  ran="$(grep -c '^ran ' <<<"$out")"
  [ "$ran" -eq 3 ] || { echo "self-test: a failing image stopped the batch ($ran of 3 ran)"; exit 1; }
  if ! { grep -q '^FAIL b$' <<<"$out" && grep -q '^PASS a$' <<<"$out" && grep -q '^PASS c$' <<<"$out"; }; then
    echo "self-test: the verdict lines do not name each image"; echo "$out"; exit 1
  fi
  out="$(run_batch fake_ok a b 2>&1)"; rc=$?
  [ "$rc" -eq 0 ] || { echo "self-test: an all-green batch failed"; exit 1; }
  run_batch fake_ok >/dev/null 2>&1 && { echo "self-test: an empty batch passed"; exit 1; }
  echo "ok: a failing image is named, does not stop its batchmate, and fails the batch; an empty batch is refused"
}

if [ "${1:-}" = --self-test ]; then
  self_test
else
  run_batch smoke_module "$@"
fi
