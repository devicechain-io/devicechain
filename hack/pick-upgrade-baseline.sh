#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Pick the baseline release for an upgrade drill that has no target tag (the build path:
# main). Reads stable vX.Y.Z tags on stdin, newest LAST (sort -V), and prints the newest
# one whose GitHub release is PUBLISHED.
#
# WHY. A tag exists the moment it is pushed, but its images are pushed by the release
# workflow and its GitHub release is created only after the drill, the signatures and the
# indexes pass (the `cli` job). A drill that baselines on the bare tag pulls images that do
# not exist yet and dies with ErrImagePull. So a tag whose release is not published is
# SKIPPED, loudly, and the next older one is used.
#
# NEVER A SILENT DEFAULT. If the publication state of a tag cannot be READ (a network or
# permission error, an unexpected answer), or no published baseline remains, this exits
# non-zero with a message: a guess would run the drill against the wrong hop and report
# green for it.
#
# The release path (DC_UPGRADE_TAG, a target tag is known) never calls this.
#
# Usage:  git tag -l 'v[0-9]*.[0-9]*.[0-9]*' | grep -v '[-]' | sort -V | hack/pick-upgrade-baseline.sh
#         hack/pick-upgrade-baseline.sh --self-test
# Environment: GITHUB_REPOSITORY (owner/name) and GH_TOKEN for the default state reader;
#              DC_RELEASE_STATE_CMD overrides the reader (a command: $1 = tag; prints
#              "published" or "unpublished", any other output or a non-zero exit = unreadable).
set -euo pipefail

# release_state TAG -> prints published | unpublished, or fails.
release_state() {
  local tag="$1" out rc=0
  if [ -n "${DC_RELEASE_STATE_CMD:-}" ]; then
    "$DC_RELEASE_STATE_CMD" "$tag"
    return
  fi
  : "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set, so release publication cannot be read}"
  out="$(gh api -i "repos/$GITHUB_REPOSITORY/releases/tags/$tag" 2>&1)" || rc=$?
  case "$out" in
    HTTP/*" 404"*) echo unpublished; return 0 ;;
  esac
  [ "$rc" -eq 0 ] || { echo "gh api failed for $tag: $(printf '%s\n' "$out" | sed -n '1,3p')" >&2; return 1; }
  case "$out" in
    HTTP/*" 200"*) ;;
    *) echo "unexpected answer for $tag: $(printf '%s\n' "$out" | sed -n '1p')" >&2; return 1 ;;
  esac
  if grep -Eq '"draft"[[:space:]]*:[[:space:]]*false' <<<"$out"; then
    echo published
  elif grep -Eq '"draft"[[:space:]]*:[[:space:]]*true' <<<"$out"; then
    echo unpublished
  else
    echo "release $tag has no readable draft flag" >&2
    return 1
  fi
}

pick() {
  local tags state tag chosen="" skipped=""
  tags="$(cat)"
  [ -n "$tags" ] || { echo "::error::no stable tags were given, so there is no baseline to pick." >&2; return 1; }
  while read -r tag; do
    [ -n "$tag" ] || continue
    state="$(release_state "$tag")" || {
      echo "::error::could not read whether $tag is published; refusing to guess a baseline." >&2
      return 1
    }
    case "$state" in
      published) chosen="$tag"; break ;;
      unpublished)
        echo "::notice::skipping baseline $tag: its tag exists but its release is not published yet, so its images may not exist." >&2
        skipped="$skipped $tag" ;;
      *)
        echo "::error::unreadable publication state '$state' for $tag; refusing to guess a baseline." >&2
        return 1 ;;
    esac
  done < <(printf '%s\n' "$tags" | sort -rV)
  [ -n "$chosen" ] || {
    echo "::error::no published stable release remains to be the baseline (skipped:${skipped:- none})." >&2
    return 1
  }
  printf '%s\n' "$chosen"
}

# shellcheck disable=SC2016 # sed programs are literal on purpose
self_test() (
  local here work out rc
  here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  fail() { echo "self-test: FAIL ($1)" >&2; exit 1; }
  # Reader fixture: state per tag from $STATES ("v1.17.0=unpublished ..."); "boom" = unreadable; else garbage.
  cat >"$work/reader" <<'R'
#!/usr/bin/env bash
for kv in $STATES; do
  [ "${kv%%=*}" = "$1" ] || continue
  v="${kv#*=}"
  [ "$v" = boom ] && { echo "network down" >&2; exit 1; }
  echo "$v"; exit 0
done
exit 1
R
  chmod +x "$work/reader"
  run() { # script states tags...
    local script="$1" states="$2"; shift 2
    printf '%s\n' "$@" | STATES="$states" DC_RELEASE_STATE_CMD="$work/reader" bash "$script" 2>"$work/err"
  }
  check() { # script label
    local s="$1"
    out="$(run "$s" 'v1.16.0=published v1.17.0=published' v1.16.0 v1.17.0)" || fail "$2: all published"
    [ "$out" = v1.17.0 ] || fail "$2: newest published not chosen: $out"
    out="$(run "$s" 'v1.16.0=published v1.17.0=unpublished' v1.16.0 v1.17.0)" || fail "$2: skip unpublished"
    [ "$out" = v1.16.0 ] || fail "$2: unpublished tag chosen: $out"
    grep -q 'skipping baseline v1.17.0' "$work/err" || fail "$2: skip not announced"
    if run "$s" 'v1.16.0=published v1.17.0=boom' v1.16.0 v1.17.0 >/dev/null; then fail "$2: unreadable state tolerated"; fi
    if run "$s" 'v1.16.0=published v1.17.0=maybe' v1.16.0 v1.17.0 >/dev/null; then fail "$2: garbage state tolerated"; fi
    if run "$s" 'v1.16.0=unpublished v1.17.0=unpublished' v1.16.0 v1.17.0 >/dev/null; then fail "$2: no published baseline tolerated"; fi
    grep -q 'no published stable release remains' "$work/err" || fail "$2: empty result not explained"
    if run "$s" '' >/dev/null; then fail "$2: empty tag list tolerated"; fi
    # An older tag must be reached when the newest is unpublished and the reader is only asked as far as needed.
    out="$(run "$s" 'v1.15.0=published v1.16.0=unpublished v1.17.0=unpublished' v1.15.0 v1.16.0 v1.17.0)" || fail "$2: two skipped"
    [ "$out" = v1.15.0 ] || fail "$2: wrong fallback: $out"
  }
  # The default reader, against a fake gh: 404 = unpublished, 200 + draft false = published,
  # a draft, a server error, a missing flag and a failing gh are not.
  mkdir "$work/bin"
  cat >"$work/bin/gh" <<'G'
#!/usr/bin/env bash
case "$GH_CASE" in
  404) printf 'HTTP/2.0 404 Not Found\n\n{"message":"Not Found"}\n'; exit 1 ;;
  pub) printf 'HTTP/2.0 200 OK\n\n{"draft": false,"tag_name":"v1"}\n' ;;
  draft) printf 'HTTP/2.0 200 OK\n\n{"draft": true}\n' ;;
  500) printf 'HTTP/2.0 500 Server Error\n\n{}\n'; exit 1 ;;
  noflag) printf 'HTTP/2.0 200 OK\n\n{}\n' ;;
  down) echo "dial tcp: lookup api.github.com" ; exit 1 ;;
esac
G
  chmod +x "$work/bin/gh"
  gh_state() { GH_CASE="$1" PATH="$work/bin:$PATH" GITHUB_REPOSITORY=o/r bash -c 'source "$1"; release_state v1.0.0' _ "$here/pick-upgrade-baseline.sh" 2>/dev/null; }
  [ "$(gh_state 404)" = unpublished ] || fail "gh: 404 is not unpublished"
  [ "$(gh_state pub)" = published ] || fail "gh: a published release is not published"
  [ "$(gh_state draft)" = unpublished ] || fail "gh: a draft is not unpublished"
  for c in 500 noflag down; do
    if gh_state $c >/dev/null; then fail "gh: case $c tolerated"; fi
  done
  check "$here/pick-upgrade-baseline.sh" real
  # Planted defects: each broken copy must be caught by the same checks.
  plant() { # label sed-expression
    sed "$2" "$here/pick-upgrade-baseline.sh" >"$work/planted.sh"
    cmp -s "$here/pick-upgrade-baseline.sh" "$work/planted.sh" && fail "planting '$1' changed nothing"
    if ( check "$work/planted.sh" "$1" ) 2>/dev/null; then fail "planted defect '$1' went unnoticed"; fi
  }
  plant "skip-nothing" 's/unpublished)$/NEVER)/'
  plant "unreadable-ignored" 's/state="$(release_state "$tag")" || {/state="$(release_state "$tag" || echo unpublished)" || {/'
  plant "oldest-first" 's/sort -rV/sort -V/'
  plant "garbage-as-published" 's/\*)$/*) chosen="$tag"; break ;;\n      NEVER)/'
  plant "empty-ok" 's/\[ -n "\$chosen" \] || {/[ -n "${chosen:-x}" ] || {/'
  echo "self-test: OK"
)

if [ "${BASH_SOURCE[0]}" != "$0" ]; then
  :  # sourced by the self-test to reach release_state
elif [ "${1:-}" = --self-test ]; then
  self_test
else
  pick
fi
