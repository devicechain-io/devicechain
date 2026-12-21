#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Make the TimescaleDB operand image the tree points at available to the LOCAL
# Docker daemon under <local-tag>, for CI jobs that run it directly (the
# migration-diff and integration legs), when their archive cache missed.
#
#   hack/operand-image-ci.sh <local-tag>
#   hack/operand-image-ci.sh --self-test
#
# WHY PULL BEFORE BUILDING. A rebuild depends on Timescale's apt repository,
# which is a third-party host the job cannot vouch for: when it disappeared the
# cache-miss path failed every PR that runs migrations, although the image the
# tree describes was sitting in our own registry. So, as
# hack/ensure-operand-image.sh does for the drills:
#
#   published   -> resolve the tag to its index digest ONCE, pull THAT digest
#                  (never the floating tag), tag it <local-tag>, and check its
#                  labels name the versions.conf pins. No build.
#   unpublished -> build from deploy/images/timescaledb with build.sh (an operand
#                  bump is published only after it merges, so its own PR builds).
#   unknown     -> FAIL. An inconclusive probe is not evidence either way, and a
#                  guess either runs an image this tree does not describe or
#                  rebuilds against a source we already know can vanish.
#
# A published tag's bits may predate a Dockerfile edit that changed nothing they
# contain. 17.11-ts2.28.3-r1 is the worked case: it was built before the edit that
# only added retry flags to the Dockerfile's downloads, from the same pins and so
# the same packages. A Dockerfile change that DOES change the bits must raise
# IMAGE_REVISION (versions.conf says so), which makes the tag unpublished and
# routes the job to a build.
#
# When GITHUB_OUTPUT is set, appends `source=pulled` or `source=built`.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$HERE/.." && pwd)"
OPERAND_DIR="$REPO_ROOT/deploy/images/timescaledb"

# shellcheck source=hack/lib/operand-probe.sh
. "$REPO_ROOT/hack/lib/operand-probe.sh"

# check_labels <want-version> <want-compat> <want-major> <got-version> <got-compat> <got-major>
# Pure, so --self-test can drive it. Prints the first mismatch and fails.
check_labels() {
  local names=(io.devicechain.timescaledb.version io.devicechain.timescaledb.compat_versions io.devicechain.postgresql.major)
  local i
  for i in 0 1 2; do
    local want="${*:i+1:1}" got="${*:i+4:1}"
    if [[ $want != "$got" ]]; then
      echo "label ${names[i]} is '${got}', versions.conf says '${want}'" >&2
      return 1
    fi
  done
}

# valid_digest <digest>: the shape `sha256:` + 64 lowercase hex, nothing else.
valid_digest() { [[ $1 =~ ^sha256:[0-9a-f]{64}$ ]]; }

self_test() {
  classify_probe_self_test || exit 1
  local bad=0
  ok() { "$@" 2>/dev/null || { echo "FAIL: expected success: $*" >&2; bad=1; }; }
  no() { ! "$@" 2>/dev/null || { echo "FAIL: expected failure: $*" >&2; bad=1; }; }
  ok check_labels 2.28.3 "" 17 2.28.3 "" 17
  no check_labels 2.28.3 "" 17 2.29.0 "" 17
  no check_labels 2.28.3 "2.27.0" 17 2.28.3 "" 17
  no check_labels 2.28.3 "" 17 2.28.3 "" 16
  no check_labels 2.28.3 "" 17 "" "" ""
  ok valid_digest "sha256:$(printf '%064d' 0)"
  no valid_digest ""
  no valid_digest "sha256:abc"
  no valid_digest "sha256:$(printf '%064d' 0)x"
  no valid_digest "sha512:$(printf '%064d' 0)"
  [[ $bad -eq 0 ]] || exit 1
  echo "operand-image-ci self-test: ok"
}

if [[ "${1:-}" == "--self-test" ]]; then
  self_test
  exit 0
fi

local_tag="${1:-}"
[[ -n $local_tag && $# -eq 1 ]] || { echo "usage: operand-image-ci.sh <local-tag> | --self-test" >&2; exit 2; }

emit() { [[ -z ${GITHUB_OUTPUT:-} ]] || echo "source=$1" >>"$GITHUB_OUTPUT"; }

ref="$("$OPERAND_DIR/operand-ref.sh")"
echo "operand image the tree points at: $ref"

state="$(probe_operand_ref "$ref")"
case "$state" in
  published) ;;
  unpublished)
    echo "OPERAND PATH: UNPUBLISHED -- $ref is not in the registry; building it from the tree"
    "$REPO_ROOT/hack/ci-retry.sh" "$OPERAND_DIR/build.sh" "$local_tag"
    emit built
    exit 0
    ;;
  *)
    echo "::error::could not tell whether $ref is published (the registry probe was inconclusive 3 times). Refusing to guess." >&2
    exit 1
    ;;
esac

# The index digest is the SHA-256 of the manifest bytes the registry serves for
# the tag, so hashing them needs no output-format parsing. Pulling by that digest
# makes Docker verify every byte against it; the tag is never pulled itself.
raw="$(mktemp)"
trap 'rm -f -- "$raw"' EXIT
"$REPO_ROOT/hack/ci-retry.sh" docker buildx imagetools inspect --raw "$ref" >"$raw"
sum="$(sha256sum "$raw")"
digest="sha256:${sum%% *}"
valid_digest "$digest" || { echo "::error::could not resolve $ref to a digest" >&2; exit 1; }
pinned="${ref%:*}@${digest}"
echo "OPERAND PATH: PUBLISHED -- pulling $pinned"
"$REPO_ROOT/hack/ci-retry.sh" docker pull --quiet "$pinned"
docker tag "$pinned" "$local_tag"

# The labels are written from versions.conf at build time. A tag that resolved
# to bits from other pins would otherwise run unnoticed.
# shellcheck source=/dev/null
(
  set -a
  . "$OPERAND_DIR/versions.conf"
  set +a
  label() { docker image inspect --format "{{index .Config.Labels \"$1\"}}" "$local_tag"; }
  check_labels "$TIMESCALEDB_VERSION" "$TIMESCALEDB_COMPAT_VERSIONS" "$PG_MAJOR" \
    "$(label io.devicechain.timescaledb.version)" \
    "$(label io.devicechain.timescaledb.compat_versions)" \
    "$(label io.devicechain.postgresql.major)"
) || { echo "::error::$pinned does not carry the versions.conf pins" >&2; exit 1; }

echo "OPERAND PATH: PUBLISHED -- $pinned tagged $local_tag; labels match versions.conf"
emit pulled
