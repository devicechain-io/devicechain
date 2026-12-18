#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Exercise the real driver and SDL extractor in a planted, tagless release.
set -euo pipefail
hack=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp/bin" "$tmp/repo" "$tmp/scratch" "$tmp/hack"
cp "$hack/"{refresh-release-baselines,api-baseline,previous-release-sdl}.sh "$tmp/hack/"
cp -R "$hack/release-baselines" "$tmp/hack/"
hack=$tmp/hack
cat >"$hack/capture-fleet-release-state.sh" <<'SH'
#!/usr/bin/env bash
set -eu
[[ $1 == --from-commit && $2 == "$source_commit" && $3 == v1.1.0 ]]
mkdir "$4"
echo "$2" >"$4/manifest.json"
SH
export TMPDIR="$tmp/scratch"
export PATH="$tmp/bin:$PATH"
cd "$tmp/repo"
git init -q
git config user.email tests@example.invalid
git config user.name test
git config commit.gpgSign false
git config tag.gpgSign false
git config core.autocrlf false
cli=backend/cli/bootstrap
msg=backend/core/messaging
mig=backend/tools/migrationdiff
mkdir -p "$cli/testdata" "$msg/testdata" "$mig/golden" "$mig/testdata/prev-release/v1.0.0" \
  backend/services/a/graphql backend/services/b deploy
touch deploy/keep go.work backend/services/{a,b}/go.mod "$msg/keep"
echo 'type Query { release: Int }' >backend/services/a/graphql/schema.graphql
echo release >backend/services/a/writer.go
echo release >backend/cli/provenance
echo gold >"$mig/golden/a.sql"
git add .
git commit -qm source
source_commit=$(git rev-parse HEAD)
export source_commit

# The destination's code differs from the still-untagged release.
echo main >backend/services/a/writer.go
echo main >backend/cli/provenance
echo 'type Query { main: Int }' >backend/services/a/graphql/schema.graphql
echo 'const areaConfigSnapshotTag = "v1.0.0"' >"$cli/area_config_v130_compat_test.go"
echo 'const instanceConfigSnapshotTag = "v1.0.0"' >>"$cli/area_config_v130_compat_test.go"
echo instance_config_keys_v1.0.0.json >"$cli/instance_config_v130_compat_test.go"
echo streams_v1.0.0.json >"$msg/stream_shape_v130_compat_test.go"
echo 'const prevRelease = "v1.0.0"' >"$mig/prev_release_columns_test.go"
echo 'const prevReleaseTag = "v1.0.0"' >"$mig/fleet_test.go"
echo 'var areasNewSincePrevRelease = map[string]string{}' >"$mig/prev_release_coverage_test.go"
printf '// Source commit: %s\n// v1.0.0:backend/services/a/writer.go\n' "$source_commit" >"$mig/prev_release_a_test.go"
touch "$cli/testdata/"{instance,area}_config_keys_v1.0.0.json "$msg/testdata/streams_v1.0.0.json"
touch "$mig/testdata/prev-release/v1.0.0/a.sql"
git add .
git commit -qm destination
git config core.autocrlf true

cat >"$tmp/bin/go" <<'SH'
#!/usr/bin/env bash
set -eu
case "$1 $2" in
  'run ./releasebaselinegen')
    [[ $(cat provenance) == release ]] || { echo "wrong source workspace" >&2; exit 1; }
    echo '{"tree":{"fields":{"release":{}}}}' >"$3"
    case "$FAULT" in
      missing) echo '{"areas":{"a":{"tree":{"fields":{"x":{}}}}}}' >"$4" ;;
      *) echo '{"areas":{"a":{"tree":{"fields":{"x":{}}}},"b":{"tree":{"fields":{"x":{}}}}}}' >"$4" ;;
    esac
    if [[ $FAULT == failed ]]; then echo "planted generator failure" >&2; exit 1; fi ;;
  'test -timeout')
    [[ $FAULT == empty ]] || echo '{"release":{}}' >"messaging/$DC_STREAM_SNAPSHOT_OUT" ;;
  'run .') printf 'chain\ta\tone\n' ;;
  *) exit 1 ;;
esac
SH
chmod +x "$tmp/bin/go"

run() {
  local want=$1 message=$2
  shift 2
  local rc=0
  bash "$hack/refresh-release-baselines.sh" "$@" >"$tmp/log" 2>&1 || rc=$?
  if [[ $rc != "$want" ]] || ! grep -Fq -- "$message" "$tmp/log"; then
    cat "$tmp/log" >&2
    echo "expected exit $want and '$message', got $rc" >&2
    exit 1
  fi
  [[ -z $(ls -A "$TMPDIR") ]] || { echo "leaked temporary checkout" >&2; exit 1; }
  echo "exit $rc: $message"
}
export FAULT=missing
run 1 "config area inventory differs: ['b']" "$source_commit" v1.1.0
FAULT=empty
run 1 "generator produced no streams.json" "$source_commit" v1.1.0
FAULT=failed
run 1 "planted generator failure" "$source_commit" v1.1.0
FAULT=none
git tag v1.0.0 HEAD
run 1 "v1.0.0 points to" "$source_commit" v1.0.0
touch untracked
run 1 "dirty checkout" "$source_commit" v1.1.0
rm untracked
[[ -z $(git status --porcelain) ]]
run 0 "Fleet state still to do" "$source_commit" v1.1.0
sdl=backend/core/graphql/testdata/previous-release
grep -Fq 'release: Int' "$sdl/a/schema.graphql"
[[ $(cat "$sdl/RELEASE") == v1.1.0 ]]
grep -Fq 'release' "$cli/testdata/instance_config_keys_v1.1.0.json"
cmp "$mig/golden/a.sql" "$mig/testdata/prev-release/v1.1.0/a.sql"
[[ ! -e "$mig/testdata/prev-release/v1.0.0" ]]
git add .
git commit -qm refresh
run 0 "Fleet state still to do" "$source_commit" v1.1.0
[[ -z $(git status --porcelain) ]]
fleet=hack/fixtures/fleet-release-state/v1.1.0/manifest.json
[[ ! -e $fleet ]]
run 0 "served schema" "$source_commit" v1.1.0 --capture-fleet
[[ $(cat "$fleet") == "$source_commit" ]]
git add .
git commit -qm fleet
# A new release changes just the cited writer. Its old source SHA stays frozen.
echo release >backend/cli/provenance
git add .
git commit -qm next
run 3 "Review $mig/prev_release_a_test.go: backend/services/a/writer.go" HEAD v1.2.0
git diff --exit-code -- "$mig/prev_release_a_test.go"
