#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Run from the clean checkout that will receive the new baselines.
set -euo pipefail

hack=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=hack/api-baseline.sh
source "$hack/api-baseline.sh"
die() { echo "refresh-release-baselines: $*" >&2; exit 1; }
[[ $# == 2 || ( $# == 3 && $3 == --capture-fleet ) ]] ||
  die "usage: $0 <commit> <version> [--capture-fleet]"
version=$2
[[ $version =~ $API_STABLE_TAG_RE ]] || die "expected a final vMAJOR.MINOR.PATCH version"
root=$(git rev-parse --show-toplevel)
cd "$root"
dirty=$(git status --porcelain --untracked-files=all)
[[ -z $dirty ]] || die "dirty checkout; commit or stash changes first"
commit=$(git rev-parse --verify --end-of-options "$1^{commit}") || die "unknown commit $1"
if git show-ref --verify --quiet "refs/tags/$version"; then
  tagged=$(git rev-parse "refs/tags/$version^{commit}")
  [[ $tagged == "$commit" ]] || die "$version points to $tagged, not $commit"
fi

tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
tmp=$(cd "$tmp" && pwd)
src=$tmp/source
mkdir "$src"
extract_baseline "$commit" "$src"
cli=backend/cli
msg=backend/core/messaging
mig=backend/tools/migrationdiff
tools=$hack/release-baselines
# Keep both the Go workspace and all outputs inside the selected release.
(
  cd "$src"
  export GOWORK=auto
  mkdir "$cli/releasebaselinegen"
  cp "$tools/config.go" "$cli/releasebaselinegen/main.go"
  (cd "$cli" && go run ./releasebaselinegen ../../../instance.json ../../../areas.json) || die "config generator failed"
  cp "$tools/streams_test.go" "$msg/zz_release_snapshot_test.go"
  (cd backend/core && DC_STREAM_SNAPSHOT_OUT=../../../../streams.json go test -timeout 5m -count=1 -run '^TestZZGenerateStreamSnapshot$' ./messaging) || die "stream generator failed"
  (cd "$mig" && go run . -mode ids) >"$tmp/chains" || die "migration chain listing failed"
)
PREVIOUS_RELEASE_SDL_REPO="$root" bash "$hack/previous-release-sdl.sh" --extract "$commit" "$version" "$tmp/sdl"
if [[ $# == 3 ]]; then
  bash "$hack/capture-fleet-release-state.sh" --from-commit "$commit" "$version" "$tmp/fleet" || die "fleet capture failed"
  [[ -s $tmp/fleet/manifest.json ]] || die "fleet capture produced no manifest"
else
  echo "Fleet state still to do: run with --capture-fleet on Linux."
fi

python=python3
command -v python3 >/dev/null || python=python
"$python" "$tools/refresh.py" "$tmp" "$commit" "$version"
