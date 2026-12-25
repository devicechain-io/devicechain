#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The served GraphQL schemas of the PREVIOUS release, checked in for the test that holds every
# frontend operation to them (backend/core/graphql/client_documents_previous_release_test.go).
#
#   hack/previous-release-sdl.sh [<tag>]          refresh the snapshot from <tag>; with no tag,
#                                                 from HEAD's API baseline (hack/api-baseline.sh)
#   hack/previous-release-sdl.sh --check          the snapshot is byte-for-byte the schemas of the
#                                                 release it records; WARNS when that release is
#                                                 not HEAD's baseline any more
#   hack/previous-release-sdl.sh --check --strict the same, and a stale release FAILS (the release
#                                                 workflow's guard: a release is held to its own
#                                                 baseline, never to an older one)
#   hack/previous-release-sdl.sh --self-test      every refusal above, against a planted repository
#   hack/previous-release-sdl.sh --extract <commit> <version> <new-dir>   stage a pre-tag refresh
#
# WHY A SNAPSHOT OF THE LAST RELEASE. An upgrade is in place and rolling: old and new pods run side
# by side, and the frontend Deployment rolls on its own schedule. A console of this release can
# therefore send its operations to a service pod of the last one, and an operation selecting a
# field, an argument or an input field this release added is refused there until the rollout
# finishes. The test validates every frontend operation against these schemas, with the server's
# own validator, and fails unless the operation is on its allow-list with the code that probes
# for the new shape and falls back.
#
# THE SNAPSHOT IS DERIVED, NEVER EDITED. It is exactly `git show <tag>:<path>` for every served
# schema under backend/services/*/graphql at <tag>, and --check (CI's api-compat job) re-derives it
# and fails on any difference, a file added or a file missing included. The release it records is
# in RELEASE.
#
# WHEN TO REFRESH: once a release is tagged, the next release's baseline moves to it. Refresh with
# no argument on the branch that will ship next (main after a minor, the release branch before a
# patch) and commit the result. Pull-request CI only warns while the snapshot is stale; the
# release workflow's guard runs --check --strict and refuses a release held to an older one.
#
# 🔴 NO TAG IS A FAILURE, NEVER A SKIP: a snapshot that cannot be re-derived proves nothing.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=hack/api-baseline.sh
. "$ROOT/hack/api-baseline.sh"

# The snapshot's place inside a repository. The self-test points REPO at a planted one.
SNAPSHOT_REL="backend/core/graphql/testdata/previous-release"
REPO="${PREVIOUS_RELEASE_SDL_REPO:-$ROOT}"

die() { echo "previous-release-sdl: $*" >&2; exit 1; }

# extract <tag> <dir>: every served schema of backend/services at <tag> into <dir>/<area>/<file>,
# and RELEASE. A release spelled a schema under another extension is written as .graphql, the way
# schemaplane classifies it, so the test reads one spelling.
extract() {
  local tag="$1" dir="$2" paths p area base n=0
  git -C "$REPO" rev-parse --verify --quiet "${tag}^{commit}" >/dev/null ||
    die "'$tag' is not a tag or commit here (fetch the tags: a clone without them has no baseline)"
  paths="$(git -C "$REPO" ls-tree -r --name-only "$tag" -- backend/services | tr -d '\r' |
    sed -nE '\@^backend/services/[^/]+/graphql/[^/]+\.(graphql|gql|graphqls|gqls|sdl)$@p')" || die "cannot list served schemas at $tag"
  [ -n "$paths" ] || die "$tag has no served schema under backend/services/*/graphql; refusing an empty snapshot"
  mkdir -p "$dir"
  while IFS= read -r p; do
    area="${p#backend/services/}"
    area="${area%%/*}"
    base="$(basename "$p")"
    base="${base%.*}.graphql"
    mkdir -p "$dir/$area"
    [ ! -e "$dir/$area/$base" ] || die "$tag serves two schemas named $area/$base"
    git -C "$REPO" show "$tag:$p" >"$dir/$area/$base" || die "cannot extract $tag:$p"
    [ -s "$dir/$area/$base" ] || die "empty served schema $tag:$p"
    n=$((n + 1))
  done <<<"$paths"
  printf '%s\n' "${3:-$tag}" >"$dir/RELEASE"
  echo "previous-release-sdl: $n served schema(s) of $tag" >&2
}

refresh() {
  local tag="${1:-}" tmp
  if [ -z "$tag" ]; then
    tag="$(default_baseline "$REPO")" || die "no baseline for HEAD"
  fi
  tmp="$(mktemp -d)"
  extract "$tag" "$tmp/snap" || { rm -rf "$tmp"; exit 1; }
  rm -rf "${REPO:?}/$SNAPSHOT_REL"
  mkdir -p "$(dirname "$REPO/$SNAPSHOT_REL")"
  mv "$tmp/snap" "$REPO/$SNAPSHOT_REL"
  rm -rf "$tmp"
  echo "previous-release-sdl: $SNAPSHOT_REL now holds $tag; commit it" >&2
}

check() {
  local strict="$1" dir="$REPO/$SNAPSHOT_REL" tag tmp base rc=0
  [ -f "$dir/RELEASE" ] || die "$SNAPSHOT_REL/RELEASE is missing; run hack/previous-release-sdl.sh"
  tag="$(tr -d '\r\n' <"$dir/RELEASE")"
  [ -n "$tag" ] || die "$SNAPSHOT_REL/RELEASE is empty"
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" RETURN
  extract "$tag" "$tmp/snap" 2>/dev/null || die "cannot re-derive the snapshot from $tag"
  if ! diff -r "$tmp/snap" "$dir" >"$tmp/diff" 2>&1; then
    cat "$tmp/diff" >&2
    echo "::error::$SNAPSHOT_REL is not the served schemas of $tag. It is derived, never edited: run hack/previous-release-sdl.sh $tag" >&2
    return 1
  fi
  base="$(default_baseline "$REPO")" || die "no baseline for HEAD"
  if [ "$base" != "$tag" ]; then
    if [ "$strict" = 1 ]; then
      echo "::error::$SNAPSHOT_REL holds $tag, but this release's baseline is $base: its frontend operations were never checked against the release it upgrades from. Run hack/previous-release-sdl.sh, commit, and tag again." >&2
      rc=1
    else
      echo "::warning::$SNAPSHOT_REL holds $tag, but HEAD's baseline is now $base. Refresh it: hack/previous-release-sdl.sh (the release guard refuses a stale snapshot)." >&2
    fi
  else
    echo "previous-release-sdl: the snapshot is exactly $tag's served schemas, and $tag is HEAD's baseline" >&2
  fi
  return "$rc"
}

self_test() {
  local tmp self="${BASH_SOURCE[0]}" out
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064
  trap "rm -rf '$tmp'" EXIT
  g() { git -C "$tmp/r" -c user.name=t -c user.email=t@t -c commit.gpgsign=false -c tag.gpgsign=false "$@" >/dev/null; }
  run() { PREVIOUS_RELEASE_SDL_REPO="$tmp/r" "$self" "$@"; }
  must_fail() { # <what> <stderr pattern> <args...>
    local what="$1" pat="$2"
    shift 2
    if out="$(run "$@" 2>&1)"; then
      echo "self-test: $what PASSED; it must fail" >&2
      exit 1
    fi
    grep -q -- "$pat" <<<"$out" || { echo "self-test: $what failed without saying '$pat':" >&2; echo "$out" >&2; exit 1; }
  }
  must_pass() { # <what> <args...>
    local what="$1"
    shift
    out="$(run "$@" 2>&1)" || { echo "self-test: $what failed:" >&2; echo "$out" >&2; exit 1; }
  }

  git init -q -b main "$tmp/r"
  mkdir -p "$tmp/r/backend/services/a/graphql" "$tmp/r/backend/services/b/graphql"
  echo 'type Query { a: Int }' >"$tmp/r/backend/services/a/graphql/schema.graphql"
  echo 'type Query { x: Int }' >"$tmp/r/backend/services/a/graphql/admin_schema.gql"
  echo 'type Query { b: Int }' >"$tmp/r/backend/services/b/graphql/schema.graphql"
  echo 'not a schema' >"$tmp/r/backend/services/b/graphql/README.md"
  g add -A; g commit -q -m one; g tag v1.0.0
  echo 'type Query { a: Int a2: Int }' >"$tmp/r/backend/services/a/graphql/schema.graphql"
  g add -A; g commit -q -m two

  # No snapshot at all.
  must_fail "a missing snapshot" "RELEASE is missing" --check
  # A refresh from HEAD's baseline, and its check.
  must_pass "a refresh"
  [ "$(cat "$tmp/r/$SNAPSHOT_REL/RELEASE")" = v1.0.0 ] || { echo "self-test: refreshed from $(cat "$tmp/r/$SNAPSHOT_REL/RELEASE"), want v1.0.0" >&2; exit 1; }
  if ! grep -q 'a: Int }' "$tmp/r/$SNAPSHOT_REL/a/schema.graphql" || grep -q a2 "$tmp/r/$SNAPSHOT_REL/a/schema.graphql"; then
    echo "self-test: the snapshot is not the tagged schema" >&2
    exit 1
  fi
  [ -f "$tmp/r/$SNAPSHOT_REL/a/admin_schema.graphql" ] || { echo "self-test: another extension was not normalized to .graphql" >&2; exit 1; }
  [ ! -e "$tmp/r/$SNAPSHOT_REL/b/README.md" ] || { echo "self-test: a non-schema file was snapshotted" >&2; exit 1; }
  must_pass "a fresh snapshot" --check --strict
  # An edited file, a file added, a file removed: each is a difference from the tag.
  cp "$tmp/r/$SNAPSHOT_REL/a/schema.graphql" "$tmp/a.bak"
  echo 'type Query { a: Int a2: Int }' >"$tmp/r/$SNAPSHOT_REL/a/schema.graphql"
  must_fail "an edited snapshot" "is not the served schemas of v1.0.0" --check
  cp "$tmp/a.bak" "$tmp/r/$SNAPSHOT_REL/a/schema.graphql"
  echo 'type Query { c: Int }' >"$tmp/r/$SNAPSHOT_REL/b/extra.graphql"
  must_fail "a file added to the snapshot" "is not the served schemas of v1.0.0" --check
  rm "$tmp/r/$SNAPSHOT_REL/b/extra.graphql"
  rm "$tmp/r/$SNAPSHOT_REL/b/schema.graphql"
  must_fail "a file missing from the snapshot" "is not the served schemas of v1.0.0" --check
  must_pass "the refresh back" v1.0.0
  # A later release: the snapshot is stale. A warning on a pull request, a failure for a release.
  g tag v1.1.0
  g commit -q --allow-empty -m three
  out="$(run --check 2>&1)" || { echo "self-test: a stale snapshot failed the non-strict check: $out" >&2; exit 1; }
  grep -q '::warning::.*baseline is now v1.1.0' <<<"$out" || { echo "self-test: a stale snapshot did not warn: $out" >&2; exit 1; }
  must_fail "a stale snapshot under --strict" "this release's baseline is v1.1.0" --check --strict
  # A tag that is not there, and a tag with no schema.
  must_fail "an unknown tag" "is not a tag or commit" v9.9.9
  g commit -q --allow-empty -m empty
  git -C "$tmp/r" rm -q -r backend
  g commit -q -m gone; g tag v0.0.1
  must_fail "a release with no schema" "refusing an empty snapshot" v0.0.1
  echo "previous-release-sdl self-test passed"
}

case "${1:-}" in
--extract)
  [[ $# == 4 && $3 =~ $API_STABLE_TAG_RE && ! -e $4 ]] || die 'expected --extract <commit> <version> <new-dir>'
  extract "$2" "$4" "$3"
  ;;
--self-test) self_test ;;
--check)
  case "${2:-}" in
  "") check 0 ;;
  --strict) check 1 ;;
  *) die "unknown flag '$2'" ;;
  esac
  ;;
-*) die "unknown flag '$1'" ;;
*) refresh "${1:-}" ;;
esac
