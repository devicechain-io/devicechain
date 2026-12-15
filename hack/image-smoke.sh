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
    sleep $((attempt * ${DC_SMOKE_SLEEP_UNIT:-15}))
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
  rc=0
  out="$(docker run --rm --entrypoint "$bin" "$img" break-glass mfa-reset --email x@example.com 2>&1)" || rc=$?
  echo "$out"
  [ "$rc" -eq 1 ] || { echo "::error::expected exit 1 (the subcommand's refusal), got $rc"; return 1; }
  grep -q "inside a user-management pod" <<<"$out" || { echo "::error::the refusal was not the break-glass subcommand's"; return 1; }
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
    sleep $((attempt * ${DC_SMOKE_SLEEP_UNIT:-15}))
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
  local failed=() m rc
  [ "$#" -gt 0 ] || { echo "::error::image-smoke: no module given" >&2; return 2; }
  for m in "$@"; do
    echo "::group::image-smoke $m"
    # A STANDALONE command, never an `if`/`||` condition: bash ignores errexit inside anything run as
    # a condition, subshell and `set -e` within it included, which would turn every failed check
    # into a PASS. This script does not run under set -e itself, so the status is read here.
    "$step" "$m"
    rc=$?
    if [ "$rc" -eq 0 ]; then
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

# Stubs for every external command smoke_module runs, in a scratch tree, so the REAL smoke_module
# and run_batch are what the self-test judges. STUB_FAIL names the one thing that must fail.
make_stubs() {
  local d="$1"
  mkdir -p "$d/hack" "$d/bin" "$d/backend/cli/bootstrap" "$d/good" "$d/bad"
  local m
  for m in backend/services/user-management backend/k8s backend/broker/dc-nats-server backend/services/plain; do
    mkdir -p "$d/$m"
  done
  echo 'userManagementBinary = "/dc-user-management"' > "$d/backend/cli/bootstrap/breakglass.go"
  printf '#!/usr/bin/env bash\nexit 0\n' > "$d/hack/go-mod-download.sh"
  printf '#!/usr/bin/env bash\n[ "${STUB_FAIL:-}" = "ko:$(basename "$PWD")" ] && exit 1\necho ko.local/image\n' > "$d/hack/ko-build.sh"
  printf '#!/usr/bin/env bash\n[ "${STUB_FAIL:-}" = base ] && exit 1\nexit 0\n' > "$d/hack/check-ko-base-used.sh"
  printf '#!/usr/bin/env bash\n[ "${STUB_FAIL:-}" = broker ] && exit 1\nexit 0\n' > "$d/hack/broker-image-smoke.sh"
  printf '#!/usr/bin/env bash\nexit 0\n' > "$d/hack/broker-image-reproducible.sh"
  printf '#!/usr/bin/env bash\nif [ "${STUB_FAIL:-}" = refusal ]; then echo "something else"; else echo "run it inside a user-management pod"; fi\nexit 1\n' > "$d/bin/docker"
  chmod +x "$d"/hack/*.sh "$d/bin/docker"
}

self_test() {
  local tmp out rc
  tmp="$(mktemp -d)"
  SELFTEST_TMP="$tmp"
  trap 'rm -rf "$SELFTEST_TMP"' EXIT
  make_stubs "$tmp"
  ROOT="$tmp"
  export PATH="$tmp/bin:$PATH" DC_SMOKE_SLEEP_UNIT=0
  unset GITHUB_STEP_SUMMARY
  expect() { # label, STUB_FAIL, expected rc, modules...
    local label="$1" fail="$2" want="$3"; shift 3
    out="$(STUB_FAIL="$fail" run_batch smoke_module "$@" 2>&1)"; rc=$?
    if [ "$rc" -ne "$want" ]; then echo "self-test: $label: rc=$rc, want $want"; echo "$out"; exit 1; fi
  }
  expect "a clean batch" "" 0 backend/services/plain backend/services/user-management backend/k8s backend/broker/dc-nats-server
  grep -q '^PASS backend/k8s$' <<<"$out" || { echo "self-test: no PASS line"; exit 1; }
  local u=backend/services/user-management
  expect "three failed ko builds" "ko:plain" 1 backend/services/plain
  grep -q '^FAIL backend/services/plain$' <<<"$out" || { echo "self-test: a failed ko build did not name its image"; echo "$out"; exit 1; }
  expect "a wrong break-glass refusal" refusal 1 $u
  expect "a failed pinned-base check" base 1 backend/k8s
  expect "a failed broker smoke" broker 1 backend/broker/dc-nats-server
  expect "a failed image before a good batchmate" "ko:plain" 1 backend/services/plain backend/k8s
  grep -q '^FAIL backend/services/plain$' <<<"$out" && grep -q '^PASS backend/k8s$' <<<"$out" \
    || { echo "self-test: a failed image must be named and must not stop its batchmate"; echo "$out"; exit 1; }
  expect "an empty batch" "" 2
  echo "ok: the real checks fail on a failed ko build, wrong break-glass refusal, failed base check and failed broker smoke; a failure is named and the batchmate still runs; clean and empty batches behave"
}

if [ "${1:-}" = --self-test ]; then
  self_test
else
  run_batch smoke_module "$@"
fi
