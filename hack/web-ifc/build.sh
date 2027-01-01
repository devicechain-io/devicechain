#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Builds the two web-ifc files the console vendors (web-ifc.wasm and web-ifc-api-iife.js) from the
# upstream source at a pinned commit, with DeviceChain's one change: three functions of
# src/cpp/web-ifc/geometry/operations/boolean-utils/math.h are replaced by the ones in
# three-functions.h (see apply.py). web-ifc is MPL 2.0; the changed file stays MPL 2.0.
#
#   hack/web-ifc/build.sh OUTDIR              build the files the console ships
#   hack/web-ifc/build.sh --unchanged OUTDIR  build upstream as it is, for comparison
#
# Needs docker, git, python3 and the network (CMake fetches its dependencies at pinned commits).
# It takes minutes, so no CI job runs it. The wasm holds two source paths, so the source sits in
# the container where upstream's release runner had it: with that, --unchanged reproduces the
# published web-ifc 0.0.79 files byte for byte. WEBIFC_BUILD_PATH moves it; MAKE_JOBS sets the
# parallelism.

set -euo pipefail

REPOSITORY=https://github.com/ThatOpen/engine_web-ifc
TAG=0.79
COMMIT=8e9bfebfbc6505960f01376c24f5a8e76ded6042
IMAGE=emscripten/emsdk:4.0.23
# The image's CMake (3.22) is older than web-ifc requires (3.28), so a pinned release is fetched.
CMAKE_VERSION=3.31.6
CMAKE_SHA256=5a1133ff103c71eb5120e2cc3de922733e7d8a26a98ae716397e8676adb367bf
MATH_H=src/cpp/web-ifc/geometry/operations/boolean-utils/math.h

unchanged=0
if [ "${1:-}" = --unchanged ]; then unchanged=1; shift; fi
[ $# = 1 ] || { echo "usage: $0 [--unchanged] OUTDIR" >&2; exit 2; }

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
mkdir -p "$1"
out="$(cd "$1" && pwd)"
src="$(mktemp -d)"
build_path="${WEBIFC_BUILD_PATH:-/home/runner/work/engine_web-ifc/engine_web-ifc}"
cleanup() {
  # the container writes as root, so it removes what it wrote
  docker run --rm -v "$src:/clean" "$IMAGE" find /clean -mindepth 1 -delete >/dev/null 2>&1 || true
  rmdir "$src" 2>/dev/null || true
}
trap cleanup EXIT

git clone --quiet --depth 1 --branch "$TAG" "$REPOSITORY" "$src"
head="$(git -C "$src" rev-parse HEAD)"
[ "$head" = "$COMMIT" ] || { echo "tag $TAG is $head, want $COMMIT" >&2; exit 1; }
[ "$unchanged" = 1 ] || python3 -I "$here/apply.py" "$src/$MATH_H" "$here/three-functions.h"

cmake_dir="cmake-$CMAKE_VERSION-linux-x86_64"
docker run --rm -v "$src:$build_path" -w "$build_path" -e MAKEFLAGS="-j${MAKE_JOBS:-$(nproc)}" "$IMAGE" bash -euc '
  git config --global --add safe.directory "*"
  curl -fsSL -o /tmp/cmake.tar.gz "https://github.com/Kitware/CMake/releases/download/v'"$CMAKE_VERSION/$cmake_dir"'.tar.gz"
  echo "'"$CMAKE_SHA256"'  /tmp/cmake.tar.gz" | sha256sum -c -
  tar -C /opt -xzf /tmp/cmake.tar.gz
  export PATH="/opt/'"$cmake_dir"'/bin:$PATH"
  npm ci --no-audit --no-fund
  npm run build-release
'

cp "$src/dist/web-ifc.wasm" "$src/dist/web-ifc-api-iife.js" "$out/"
(cd "$out" && sha256sum web-ifc.wasm web-ifc-api-iife.js)
