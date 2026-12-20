#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

version="${1:?release tag required}"
# Strict semver with an optional prerelease segment: vMAJOR.MINOR.PATCH[-pre]. The same
# expression as RELEASE_TAG_RE in hack/verify-release-signatures.sh, so no tag can be
# published that the verifier reads differently (v1.17.01, v1.18.0-rc..1).
release_tag_re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?$'
if ! [[ "$version" =~ $release_tag_re ]]; then
  echo "::error::Tag '$version' is not a valid semver release tag (expected vX.Y.Z or vX.Y.Z-rc.N)."
  exit 1
fi
# This workflow publishes the fleet chart, which first ships in v1.18, and the verifier
# exempts older tags from it. An older line is released from its own branch, whose
# workflow publishes the instance chart only.
if [[ "$version" =~ ^v(0|1\.([0-9]|1[0-7]))\. ]]; then
  echo "::error::Tag '$version' is older than v1.18, and this workflow publishes the fleet chart, which that release does not have. Tag its release branch instead."
  exit 1
fi
# At most 64 characters: the executor's approved-release and operation fields hold a
# release name of at most that, and dcctl's release manifest refuses a longer one, so
# a longer tag would fail only after its images and chart were pushed.
if [ "${#version}" -gt 64 ]; then
  echo "::error::Tag '$version' is longer than 64 characters."
  exit 1
fi
# Every v2.0.0 prerelease must qualify through the stamped candidate drill.
candidate=false
if [[ "$version" == v2.0.0-* ]]; then
  if ! [[ "$version" =~ ^v2\.0\.0-rc\.(0|[1-9][0-9]*)$ ]]; then
    echo "::error::Tag '$version' must be v2.0.0-rc.N with no leading zeros."
    exit 1
  fi
  candidate=true
fi
# A '-' in the tag marks a prerelease (e.g. v1.2.3-rc.1).
if [[ "$version" == *-* ]]; then
  is_prerelease=true
else
  is_prerelease=false
fi
echo "version=$version" >> "$GITHUB_OUTPUT"
echo "is_prerelease=$is_prerelease" >> "$GITHUB_OUTPUT"
echo "Releasing $version (prerelease=$is_prerelease)"
echo "candidate=$candidate" >> "$GITHUB_OUTPUT"
