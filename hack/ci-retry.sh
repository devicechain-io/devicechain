#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run a command with bounded retries and backoff: ci-retry.sh <command> [args...]
#
# For CI steps whose only failure mode worth retrying is a download from a host that
# is having an outage (a GitHub release-asset 504 behind `tofu init` or setup-envtest).
# Tries CI_RETRY_ATTEMPTS times (default 4), sleeping 5s, 15s, 45s, capped at 60s.
# The final failure is the command's own exit status, so a real error still fails the step.
set -eu
# A diagnostic can describe several downloads. Verification failures take precedence
# over transport errors anywhere in the same attempt, including on another line.
transient() {
  local fatal='checksum|signature|digest|does(n.t| not) match|mismatch|verification failed|failed verification|security error|hash sum|hash check|EINTEGRITY|BADSIG|not signed|expected.*(sha256|sha512)|certificate.*(untrusted|invalid|unknown)|NU(1403|30[0-9][0-9])'
  local network='(429|500|502|503|504) (too many requests|internal server error|bad gateway|service unavailable|gateway time.?out)'
  network+='|(HTTP |status code: )(408|429|50[0234])|connection (reset|refused|timed out)|failed to connect|connection closed by foreign host'
  network+='|i/o timeout|TLS handshake timeout|context deadline exceeded|unexpected EOF|: EOF$|timed out awaiting headers|net/http:.*timeout'
  network+='|too many requests|temporary failure (in name resolution|resolving)|dial tcp: lookup .*: (i/o timeout|server misbehaving|no such host)'
  if grep -Eiq "$fatal" "$@"; then return 1; fi
  grep -Eiq "$network" "$@"
}

# The digest-pinned Docker puller uses the same verdict before switching registries.
if [ "${1:-}" = --transient ]; then shift; transient "$@"; exit; fi

attempts="${CI_RETRY_ATTEMPTS:-4}"
[[ "$attempts" =~ ^[1-9][0-9]?$ && $# -gt 0 ]] || exit 2
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
delay=5
n=1
while :; do
  if "$@" >"$tmp/out" 2>"$tmp/err"; then
    cat "$tmp/err" >&2
    cat "$tmp/out"
    exit 0
  else
    rc=$?
  fi
  cat "$tmp/out" "$tmp/err" >&2
  if ! transient "$tmp/out" "$tmp/err"; then exit "$rc"; fi
  if [ "$n" -ge "$attempts" ]; then
    echo "::error::'$*' failed after $n attempts (last status $rc)" >&2
    exit "$rc"
  fi
  echo "::warning::attempt $n/$attempts of '$*' failed (status $rc); retrying in ${delay}s" >&2
  sleep "$delay"
  n=$((n + 1))
  delay=$((delay * 3))
  [ "$delay" -gt 60 ] && delay=60
done
