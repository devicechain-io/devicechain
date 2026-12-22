#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Publish one packaged Helm chart under its version tag: create the tag, or find it already naming
# these same bytes. A tag that names anything else is never replaced.
#
# helm package records the time, so packaging the same chart again gives different bytes, which are
# refused here. A release therefore packages once, keeps the package, and pushes that same file again
# when it is re-run (CONTRIBUTING.md, "Re-running a release whose chart is already published").
#
#   hack/push-chart.sh <registry/path/chart> <version> <chart.tgz> [--plain-http]
#
# The expected digest comes from the PACKAGE. Helm derives a chart's manifest from the file's bytes
# and its modification time, so pushing it to a throwaway registry on this machine gives the digest
# the real push must give. An upload or a download changes that time, so what is pushed is a copy
# stamped with the time recorded inside the package: one package always gives one digest.
# Nothing the real registry or an error message says is trusted for it.
#
# Helm stores the manifest by digest and reads it back to tag it. A temporary ghcr read-back
# 404 can leave the push unfinished. The destination push can report either of these:
#   Error: failed to perform "Tag" on destination: sha256:...: not found
#   Error response from registry: sha256:...: not found  (ORAS CLI in the dry-run Helm wrapper)
# Recovery requires a single complete line naming the expected digest. It waits for the manifest
# to become readable, tags it by digest and checks the tag before the deadline.
#
# The tag is read and then written, which is not atomic. Two pushes of one version cannot overlap:
# release.yml runs once per tag (its concurrency group), and the dry run's tags are unique per run.
# Nothing but this repository's workflows has write access to the chart packages.
#
# Everything together is bounded by DC_CHART_PUSH_BUDGET seconds (default 300), each call by what is
# left of it; removing the throwaway registry afterwards gets 5 more. Prints "Digest: sha256:..." last on success.
# Needs: helm, logged in to the registry; oras, which reuses helm's login; docker, curl, timeout.
set -euo pipefail

STAGING_IMAGE="mirror.gcr.io/library/registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2"

die() { echo "error: $*" >&2; exit 1; }
[ $# -ge 3 ] || { echo "usage: $0 <registry/path/chart> <version> <chart.tgz> [--plain-http]" >&2; exit 2; }
repo="$1" version="$2" tgz="$3"
shift 3
for t in helm oras docker curl timeout; do command -v "$t" >/dev/null || die "$t is required"; done

deadline=$((SECONDS + ${DC_CHART_PUSH_BUDGET:-300}))
bounded() { # <command>...: run it for at most the time left
  local left=$((deadline - SECONDS)) rc=0
  if [ "$left" -gt 0 ]; then timeout -k 2 "$left" "$@" || rc=$?; else rc=124; fi
  [ "$rc" -ne 124 ] || echo "out of time: $1 $2" >&2
  return "$rc"
}
pause() { # one interval, or the time left if that is shorter; the next bounded call then fails
  local left=$((deadline - SECONDS)) nap="${DC_CHART_TAG_INTERVAL:-3}"
  [ "$left" -gt 0 ] || return 0
  [ "$nap" -le "$left" ] || nap="$left"
  sleep "$nap"
}

work="$(mktemp -d)"
staging=""
cleanup() {
  [ -z "$staging" ] || timeout -k 2 5 docker rm -f "$staging" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

# The package must be the chart and version it is about to be published as.
bounded helm show chart "$tgz" >"$work/chart" || die "cannot read $tgz"
field() { sed -nE "s/^$1: *[\"']?([^\"']*)[\"']?\$/\\1/p" "$work/chart"; }
[ "$(field name)" = "${repo##*/}" ] || die "$tgz is chart '$(field name)', not '${repo##*/}'"
[ "$(field version)" = "$version" ] || die "$tgz is version '$(field version)', not '$version'"

stamp="$(TZ=UTC tar --full-time -tvzf - <"$tgz" | awk 'NR == 1 { print $4, $5 }')" || die "cannot read the time recorded in $tgz"
[[ "$stamp" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}\ [0-9:]{8} ]] || die "$tgz records no time"
mkdir "$work/package"
cp "$tgz" "$work/package/"
tgz="$work/package/${tgz##*/}"
touch -d "$stamp UTC" "$tgz"

digest_in() { sed -nE 's/^Digest: *(sha256:[0-9a-f]{64})[[:space:]]*$/\1/p' "$1"; }
staging="$(bounded docker run -d -p 127.0.0.1::5000 "$STAGING_IMAGE")" || die "cannot start the staging registry"
port="$(bounded docker port "$staging" 5000/tcp | sed -nE '1s/.*:([0-9]+)$/\1/p')"
[ -n "$port" ] || die "the staging registry has no port"
until bounded curl -fsS -o /dev/null "http://127.0.0.1:$port/v2/" 2>"$work/staging"; do
  [ "$((deadline - SECONDS))" -gt 1 ] || { cat "$work/staging" >&2; die "the staging registry did not start"; }
  sleep 1
done
bounded helm push "$tgz" "oci://127.0.0.1:$port/staging" --plain-http >"$work/staging" 2>&1 ||
  { cat "$work/staging" >&2; die "cannot work out the digest of $tgz"; }
expected="$(digest_in "$work/staging")"
[[ "$expected" =~ ^sha256:[0-9a-f]{64}$ ]] || { cat "$work/staging" >&2; die "cannot work out the digest of $tgz"; }
echo "expected : $repo:$version@$expected"

config="$(bounded helm env HELM_REGISTRY_CONFIG)" || die "cannot find helm's registry login"

# is_only <line> <file>: the output is this one complete error and nothing else. A line that merely
# contains it, or one beside another error, is a different failure.
is_only() {
  local output=""
  # Read through EOF, keeping line endings. A NUL terminator means the output is not this line.
  IFS= read -r -d '' output <"$2" && return 1
  [[ "$output" == "$1" || "$output" == "$1"$'\n' || "$output" == "$1"$'\r\n' ]]
}

# Sets $now to the digest the tag names, or to nothing when there is no such tag, and refuses a tag
# that names anything but the expected digest.
read_tag() {
  local rc=0
  now="$(bounded oras resolve --registry-config "$config" "$@" "$repo:$version" 2>"$work/read")" || rc=$?
  if [ "$rc" -ne 0 ]; then
    { [ -z "$now" ] && is_only "Error response from registry: failed to resolve digest: $repo:$version: not found" "$work/read"; } ||
      { cat "$work/read" >&2; die "cannot read what $repo:$version names"; }
    now=""
  elif [ "$now" != "$expected" ]; then
    die "$repo:$version already names $now; refusing to replace it with $expected. See CONTRIBUTING.md, \"Re-running a release whose chart is already published\""
  fi
}

read_tag "$@"
if [ -n "$now" ]; then
  echo "$repo:$version already names these bytes"
  echo "Digest: $expected"
  exit 0
fi

rc=0
bounded helm push "$tgz" "oci://${repo%/*}" "$@" >"$work/push" 2>&1 || rc=$?
cat "$work/push"
if [ "$rc" -eq 0 ]; then
  [ "$(digest_in "$work/push")" = "$expected" ] || die "helm pushed something other than $expected"
elif is_only "Error: failed to perform \"Tag\" on destination: $expected: not found" "$work/push" ||
     is_only "Error response from registry: $expected: not found" "$work/push"; then
  echo "waiting for $repo@$expected to resolve before tagging"
else
  exit "$rc"
fi

# Done when the tag reads back as the expected digest.
while :; do
  [ "$SECONDS" -lt "$deadline" ] || die "out of time waiting for $repo:$version to resolve to $expected"
  read_tag "$@"
  [ -z "$now" ] || break
  # ORAS fetches the source manifest by digest before writing the tag.
  if ! bounded oras tag --registry-config "$config" "$@" "$repo@$expected" "$version" >"$work/tag" 2>&1; then
    is_only "Error response from registry: $repo@$expected: not found" "$work/tag" ||
      { cat "$work/tag" >&2; die "cannot tag $repo@$expected"; }
  fi
  pause
done
echo "Published: $repo:$version"
echo "Digest: $expected"
