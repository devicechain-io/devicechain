#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
umask 077

bridge="${DC_BASELINE_TAG:?}"
target="${DC_RIG_STAMPED_TAG:?}"
tmp="$(mktemp -d "$RUNNER_TEMP/snapshot-artifacts.XXXXXXXX")"
export DC_UPGRADE_WORK="$RUNNER_TEMP/snapshot-roll" DC_UPGRADE_TAG="$target"
export DC_BASELINE_ARCHIVE="$RUNNER_TEMP/pair/dcctl_${bridge#v}_linux_amd64.tar.gz"
export DC_TARGET_ARCHIVE="$RUNNER_TEMP/pair/dcctl_${target#v}_linux_amd64.tar.gz"
export DC_BASELINE_CHART="$tmp/bridge.tgz" DC_TARGET_CHART="$tmp/candidate.tgz"
export DC_BULK_ROLL_RELEASES="$tmp/releases.json" DC_BULK_ROLL_REQUIRE_ALL=1
[[ "$(uname -m)" == x86_64 ]]
[[ "${BRIDGE_WRITER_REF:?}" != "${CANDIDATE_WRITER_REF:?}" ]]

sha() { sha256sum <"$1" | cut -d' ' -f1; }

# Fetch the chart layer by digest from the independently verified manifest.
# Match the exact original package bytes against the signed descriptor.
fetch_chart() {
  local ref="$1" file="$2" layer
  [[ "$ref" =~ ^ghcr\.io/devicechain-io/charts/devicechain@sha256:[0-9a-f]{64}$ ]] || return 1
  layer="$(oras manifest fetch "$ref" | jq -er '
    [.layers[] | select(.mediaType == "application/vnd.cncf.helm.chart.content.v1.tar+gzip")]
    | select(length == 1) | .[0].digest | select(test("^sha256:[0-9a-f]{64}$"))')"
  oras blob fetch "${ref%@*}@$layer" --output "$file"
  [[ "sha256:$(sha "$file")" == "$layer" ]]
}

release() {
  local tag="$1" commit="$2" archive="$3" binary="$4" chart="$5" ref="$6" child
  [[ "$ref" =~ ^ghcr\.io/devicechain-io/device-management@sha256:[0-9a-f]{64}$ ]] || return 1
  child="$(docker buildx imagetools inspect --raw "$ref" | jq -er '
    [.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64")]
    | select(length == 1) | .[0].digest | select(test("^sha256:[0-9a-f]{64}$"))')"
  jq -n --arg tag "$tag" --arg commit "$commit" --arg archive "$(sha "$archive")" \
    --arg binary "$(sha "$binary")" --arg chart "$(sha "$chart")" \
    --arg image "${ref%@*}:$tag" --arg child "$child" --arg index "${ref##*@}" \
    '{Tag:$tag, Commit:$commit, CLIArchive:$archive, CLIBinary:$binary,
      Chart:$chart, Image:$image, ImageDigest:$child, ImageIndex:$index}'
}

fetch_chart "${BRIDGE_CHART_REF:?}" "$DC_BASELINE_CHART"
fetch_chart "${CANDIDATE_CHART_REF:?}" "$DC_TARGET_CHART"
release "$bridge" "${BRIDGE_COMMIT:?}" "$DC_BASELINE_ARCHIVE" "$DC_BASELINE_CLI" \
  "$DC_BASELINE_CHART" "${BRIDGE_WRITER_REF:?}" >"$tmp/bridge.json"
release "$target" "${GITHUB_SHA:?}" "$DC_TARGET_ARCHIVE" "$DC_TARGET_CLI" \
  "$DC_TARGET_CHART" "${CANDIDATE_WRITER_REF:?}" >"$tmp/candidate.json"
jq -n --slurpfile base "$tmp/bridge.json" --slurpfile target "$tmp/candidate.json" \
  '{Baseline:$base[0], Candidate:$target[0], PGMajor:17}' >"$DC_BULK_ROLL_RELEASES"

# Use the same PG16 image and PG17 operand as migration-diff.
pg16="$(bash hack/docker-pull.sh timescale/timescaledb:latest-pg16@sha256:61f891691050da6032023c01ea885730eeeba06b7c17b403e7d0b9c49c37dfe9)"
pg17="snapshot-roll-operand:${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"
db16="snapshot-roll-pg16-${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"
db17="snapshot-roll-pg17-${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"
pg16_id='' pg17_port=''
trap 'if [[ -n "$pg16_id" ]]; then docker rm -f "$pg16_id" >/dev/null; fi
      docker rm -f "$db17" >/dev/null 2>&1 || true' EXIT
bash deploy/images/timescaledb/build.sh "$pg17"
# shellcheck source=deploy/images/timescaledb/standalone.sh
source deploy/images/timescaledb/standalone.sh
pg17_port="$(dc_operand_start "$pg17" "$db17" 127.0.0.1::5432)"
pgpass="$(openssl rand -hex 24)"
pg16_id="$(docker run -d --name "$db16" -e POSTGRES_PASSWORD="$pgpass" -p 127.0.0.1::5432 "$pg16")"
for _ in {1..60}; do
  if docker exec "$pg16_id" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$pg16_id" pg_isready -h 127.0.0.1 -U postgres
pg16_port="$(docker port "$pg16_id" 5432/tcp)"
export DC_BULK_ROLL_PG16_DSN="postgres://postgres:$pgpass@127.0.0.1:${pg16_port##*:}/postgres?sslmode=disable"
export DC_BULK_ROLL_PG17_DSN="postgres://postgres@127.0.0.1:$pg17_port/postgres?sslmode=disable"
DC_BULK_ROLL_PG16_IMAGE_ID="$(docker inspect --format '{{.Image}}' "$pg16_id")"
DC_BULK_ROLL_PG17_IMAGE_ID="$(docker inspect --format '{{.Image}}' "$db17")"
export DC_BULK_ROLL_PG16_IMAGE_ID DC_BULK_ROLL_PG17_IMAGE_ID

bash hack/bulk-change-roll-rig.sh all
jq -e '.Passed == true and .EngineeringOnly == false' "$DC_UPGRADE_WORK/snapshot-roll/verdict.json" >/dev/null
