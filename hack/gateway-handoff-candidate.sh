#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Build a stamped v2.0 candidate dcctl + images + manifest from a source checkout, into a local registry.
# usage: candidate.sh <src-dir> <tag> <out-dir> [registry]
set -euo pipefail
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin
src=$1 tag=$2 out=$3 reg=${4:-localhost:5000}
mkdir -p "$out/refs" "$out/bin"
cd "$src"
git diff --quiet || { echo "src dirty"; exit 1; }
commit=$(git rev-parse HEAD)
# 1. stamp the embedded chart exactly as the release workflow does
ver=${tag#v}
hack/stamp-chart-prerelease.sh deploy/helm/devicechain/Chart.yaml "$ver"
sed -i -E "s/^version:.*/version: $ver/; s/^appVersion:.*/appVersion: \"$tag\"/" deploy/helm/devicechain/Chart.yaml
grep -E '^(version|appVersion):' deploy/helm/devicechain/Chart.yaml
# 2. images
REGISTRY=$reg TAG=$tag DOCKER_BUILD_NET=${DOCKER_BUILD_NET:-host} deploy/local/build-images.sh > "$out/images.log" 2>&1
# 3. chart push
rm -rf "$out/chart"; mkdir -p "$out/chart"
helm package deploy/helm/devicechain --version "$ver" --app-version "$tag" --destination "$out/chart" >/dev/null
helm push "$out/chart/"*.tgz "oci://$reg/charts" --plain-http 2>&1 | tee "$out/chart-push.log"
# 4. digests
acc='application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json'
digest() { curl -sfI -H "Accept: $acc" "http://$reg/v2/$1/manifests/$2" | tr -d '\r' | awk -F': ' 'tolower($1)=="docker-content-digest"{print $2}'; }
sign='['
first=1
add() { # name path kind
  local d; d=$(digest "$2" "$3")
  [[ "$d" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "no digest for $2:$3"; exit 1; }
  mkdir -p "$out/refs/ref-$1"; echo "$reg/$2@$d" > "$out/refs/ref-$1/ref.txt"
  [[ $first == 1 ]] || sign+=','; first=0
  sign+="{\"artifact\":\"$1\",\"path\":\"$2\",\"kind\":\"$4\"}"
}
for d in backend/services/*/; do [ -f "${d}main.go" ] || continue; a=$(basename "$d"); add "$a" "$a" "$tag" image; done
add operator operator "$tag" image
add dc-broker-admin dc-broker-admin "$tag" image
add dc-nats-server dc-nats-server "$tag" image
add frontend frontend "$tag" image
add chart charts/devicechain "$ver" chart
sign+=']'
echo "$sign" > "$out/sign.json"
# 5. manifest + stamped dcctl
cd backend/cli
go build -o "$out/bin/releasemanifest" ./releasemanifest/cmd/releasemanifest
"$out/bin/releasemanifest" generate --release "$tag" --registry "$reg" --sign "$sign" --refs "$out/refs" > "$out/manifest.env"
manifest=$(sed -n 's/^DC_RELEASE_MANIFEST=//p' "$out/manifest.env")
mdigest=$(sed -n 's/^DC_RELEASE_MANIFEST_DIGEST=//p' "$out/manifest.env")
bridge="v1.18.0:$(cat ~/gh/v118/bridge.stamp)"
"$out/bin/releasemanifest" check-bridge "$bridge"
P=github.com/devicechain-io/dcctl
CGO_ENABLED=0 go build -ldflags "-s -w -X $P/cmd.Version=$ver -X $P/cmd.gitCommit=$commit -X $P/cmd.buildDate=$(date -u +%FT%TZ) -X $P/cmd.gitTreeState=clean -X $P/bootstrap.DefaultImageVersion=$tag -X $P/bootstrap.DefaultReleaseManifest=$manifest -X $P/bootstrap.ApprovedBridgeRelease=$bridge" -o "$out/bin/dcctl-v2" .
"$out/bin/dcctl-v2" version | tee "$out/version.txt"
echo "wanted manifest digest: $mdigest"
