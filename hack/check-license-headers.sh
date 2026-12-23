#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The SPDX header check: every source file under backend, sdks, demos and examples starts with
# hack/license-header.txt. This is the ONE place that names the pinned addlicense version, the
# roots and the ignore list; the CI `license` job and hack/pre-pr.sh both call it.
#
#   hack/check-license-headers.sh              check this tree (needs addlicense on PATH)
#   hack/check-license-headers.sh --version    print the pinned addlicense version
#   hack/check-license-headers.sh --self-test  plant a headerless file, prove the check goes red
#
# Go + hand-authored GraphQL/proto sources + the C# SDK + the demos are checked. YAML and the
# operator Dockerfile are excluded: those manifests are controller-gen-generated, so a header
# would drift away on every `make manifests` regeneration. .NET project/build files are excluded
# (addlicense has no header style for them); the .cs sources are checked. In the Unity demo
# projects the C# and Python sources are checked, and everything the Editor writes (meta files,
# serialized assets, scenes, project settings, the package lock) is excluded: Unity rewrites
# those files whole, so a header would not survive the next save.

set -euo pipefail

ADDLICENSE_VERSION=v1.2.0
ROOTS=(backend sdks demos examples)
IGNORES=(
  '**/*.yaml' '**/Dockerfile'
  '**/*.csproj' '**/*.sln' '**/*.props'
  '**/bin/**' '**/obj/**'
  '**/migrationdiff/golden/*.sql'
  '**/migrationdiff/testdata/prev-release/**/*.sql'
  'demos/**/*.meta' 'demos/**/*.asset' 'demos/**/*.unity'
  'demos/**/*.prefab' 'demos/**/*.mat' 'demos/**/*.inputactions'
  'demos/**/ProjectSettings/**' 'demos/**/Packages/packages-lock.json'
)

SELF="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")"
HEADER="$(dirname "$SELF")/license-header.txt"

# check_tree DIR: run the check with DIR as the repository root.
check_tree() {
  local args=() i roots=()
  for i in "${IGNORES[@]}"; do args+=(-ignore "$i"); done
  for i in "${ROOTS[@]}"; do [ -e "$1/$i" ] && roots+=("$i"); done
  (cd "$1" && addlicense -check "${args[@]}" -f "$HEADER" "${roots[@]}")
}

self_test() {
  local tmp rc=0
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064 # expand now: the path is fixed
  trap "rm -rf '$tmp'" EXIT
  mkdir -p "$tmp/backend/x"
  { cat "$HEADER"; printf '\npackage x\n'; } >"$tmp/backend/x/ok.go"
  check_tree "$tmp" >/dev/null 2>&1 || { echo "self-test FAILED: a headered file was refused" >&2; return 1; }
  printf 'package x\n' >"$tmp/backend/x/bare.go"
  if check_tree "$tmp" >/dev/null 2>&1; then echo "self-test FAILED: a file with no header passed" >&2; return 1; fi
  printf 'name: x\n' >"$tmp/backend/x/ignored.yaml"
  rm "$tmp/backend/x/bare.go"
  check_tree "$tmp" >/dev/null 2>&1 || rc=1
  [ "$rc" = 0 ] || { echo "self-test FAILED: an ignored yaml file was refused" >&2; return 1; }
  echo "self-test ok"
}

case "${1:-}" in
  --version) echo "$ADDLICENSE_VERSION" ;;
  --self-test) command -v addlicense >/dev/null 2>&1 || { echo "check-license-headers: addlicense is not on PATH" >&2; exit 2; }; self_test ;;
  "")
    command -v addlicense >/dev/null 2>&1 || { echo "check-license-headers: addlicense is not on PATH (go install github.com/google/addlicense@$ADDLICENSE_VERSION)" >&2; exit 2; }
    check_tree "$(cd "$(dirname "$SELF")/.." && pwd)" ;;
  *) echo "usage: $0 [--version|--self-test]" >&2; exit 2 ;;
esac
