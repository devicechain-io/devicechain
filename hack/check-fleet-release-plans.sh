#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo"
fixtures="$repo/hack/fixtures/fleet-release-state"
# shellcheck source=hack/api-baseline.sh
source "$repo/hack/api-baseline.sh"

mode=check
case "$#" in
  0) ;;
  1) [[ "$1" == --capture ]] || exit 2; mode=capture ;;
  2) [[ "$1" == --capture ]] || exit 2; mode=capture ;;
  5) [[ "$1" == --capture && "$2" == --from-commit && "$4" =~ $API_STABLE_TAG_RE ]] || exit 2; mode=capture ;;
  *) exit 2 ;;
esac
if [[ "$(uname -s)" != Linux ]]; then
  echo "FAIL: fleet release plans require a loopback-only Linux network namespace" >&2
  exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
work="$(cd "$work" && pwd)"
if [[ $# == 5 ]]; then
  commit="$(git rev-parse --verify --end-of-options "$3^{commit}")"
  tag="$4"
  set -- --capture "$5"
  git archive "$commit" hack/tofu-roots.sh deploy/fleet | tar -x -C "$work"
  roots_list="$(bash "$work/hack/tofu-roots.sh" --all)"
else
  tag="$(resolve_baseline)"
  commit="$(git rev-parse --verify "refs/tags/$tag^{commit}")"
  roots_list="$(bash hack/tofu-roots.sh --all)"
fi
roots=()
while IFS= read -r path; do
  if [[ "$path" =~ ^deploy/fleet/([a-z0-9-]+)$ ]]; then
    roots+=("${BASH_REMATCH[1]}")
  elif [[ "$path" == deploy/fleet/* ]]; then
    echo "FAIL: cannot record fleet root $path" >&2
    exit 1
  fi
done <<<"$roots_list"
[[ "${#roots[@]}" -gt 0 ]] || { echo "FAIL: no fleet roots discovered" >&2; exit 1; }

# Verify the recorded toolchain against the tag, even when current pins have advanced.
tofu_version="$(git show "$commit:.github/workflows/ci.yml" |
  sed -n '/^  opentofu:/,/^  [^ ]/s/^          tofu_version: //p')"
version_re='^[0-9]+\.[0-9]+\.[0-9]+$'
[[ "$tofu_version" =~ $version_re ]] || { echo "FAIL: missing OpenTofu pin at $tag" >&2; exit 1; }
google=""
for name in "${roots[@]}"; do
  pin="$(git show "$commit:deploy/fleet/$name/.terraform.lock.hcl" |
    sed -n 's/^  version *= "\([0-9.]*\)"$/\1/p')"
  if [[ ! "$pin" =~ $version_re || ( -n "$google" && "$pin" != "$google" ) ]]; then
    echo "FAIL: inconsistent Google provider pin for $name at $tag" >&2
    exit 1
  fi
  google="$pin"
done

judge="$work/judge"
(cd deploy && GOWORK=off go build -o "$judge" ./internal/fleetrelease)
baseline="$fixtures/$tag"
if [[ "$mode" == capture ]]; then
  destination="${2:-$baseline}"
  [[ ! -e "$destination" ]] || { echo "FAIL: destination already exists: $destination" >&2; exit 1; }
  baseline="$work/$tag"
else
  "$judge" fixtures "$baseline" "$tag" "$commit" "$tofu_version" "$google" "${roots[@]}"
fi

python3 -B "$fixtures/replay.py" "$mode" "$repo" "$work" "$baseline" "$judge" \
  "$tag" "$commit" "$tofu_version" "$google" "${roots[@]}"
# The replay's own loops are not evidence that they ran: every root's clean replay and the
# planted-drift run must have left the marker the worker writes after its judge accepts.
verified="$work/verified"
for name in "${roots[@]}"; do
  [[ -f "$verified/$mode-$name" ]] || { echo "FAIL: no verified $mode replay recorded for $name" >&2; exit 1; }
done
if [[ "$mode" == check ]]; then
  [[ -f "$verified/negative-gke-gcs" ]] || { echo "FAIL: the planted-drift run was not recorded" >&2; exit 1; }
fi
if [[ "$mode" == capture ]]; then
  "$judge" fixtures "$baseline" "$tag" "$commit" "$tofu_version" "$google" "${roots[@]}"
  mv -T -- "$baseline" "$destination"
  echo "Captured $tag ($commit) into $destination"
fi
