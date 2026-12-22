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
  # A verification FAILURE, not the words: a module named go-digest or a "signature" in a log line is not one.
  local fatal='checksum (mismatch|error|failed|verification|did not match|does not match|is wrong)|(invalid|bad|wrong|unexpected|incorrect|untrusted) (checksum|signature|digest|commit digest|hash)'
  fatal+='|(digest|signature|hash|checksum|sha256|sha512)[^[:space:]]* (mismatch|verification|validation|failed|invalid|does(n.t| not) match|did not match)'
  fatal+='|does(n.t| not) match|mismatch|verification failed|failed verification|security error|hash sum|hash check|EINTEGRITY|BADSIG|not signed|expected.*(sha256|sha512)'
  fatal+='|certificate.*(untrusted|invalid|unknown)|NU(1403|30[0-9][0-9])'
  local network='(429|500|502|503|504) (too many requests|internal server error|bad gateway|service unavailable|gateway time.?out)'
  network+='|(HTTP |status code: )(408|429|50[0234])|connection (reset|refused|timed out)|failed to connect|connection closed by foreign host'
  network+='|i/o timeout|TLS handshake timeout|context deadline exceeded|unexpected EOF|: EOF$|timed out awaiting headers|net/http:.*timeout'
  network+='|too many requests|temporary failure (in name resolution|resolving)|dial tcp: lookup .*: (i/o timeout|server misbehaving|no such host)'
  # Registry rate limits (cgr.dev answers UNAVAILABLE: Rate exceeded) and HTTP/2 stream resets (a sum.golang.org or
  # proxy stream: INTERNAL_ERROR / REFUSED_STREAM), both of which the old image-smoke retry loop absorbed.
  network+='|rate exceeded|rate limit|stream error:.*(INTERNAL_ERROR|REFUSED_STREAM)|could not resolve host|curl: \((28|35|52|55|56)\)'
  # A pinned reference is not a verdict. Docker prints `name@sha256:<hex>": failed to do request: ... i/o timeout`,
  # which would read as a failed digest, so the digest of a reference or a manifest URL is dropped first.
  local text
  text="$(sed -E 's#[@/]sha256:[0-9a-f]{64}##g' "$@")"
  if grep -Eiq "$fatal" <<<"$text"; then return 1; fi
  grep -Eiq "${CI_RETRY_TRANSIENT:-$network}" "$@"
}

# CI_RETRY_STREAM=1 streams stdout live instead of holding it until an attempt succeeds.
# CI_RETRY_TRANSIENT replaces the transport regex while retaining the verification veto above.
# CI_RETRY_NEVER is a regex that makes a failure final whenever the output matches it.
# CI_RETRY_ONLY_ERRORS narrows the verdict further for a command that does more than download
# (tofu apply): retry only when the output has at least one line starting "Error:" and EVERY such line
# matches this regex. Any other error means the command failed for a reason a repeat could hide.
only_errors() {
  local errs
  errs="$(grep -hE '^Error:' "$@" || true)"
  [ -n "$errs" ] && ! grep -Eqv "$CI_RETRY_ONLY_ERRORS" <<<"$errs"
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
  # stderr streams live (a long ko build must show its progress) while a copy is kept for the verdict.
  # stdout is held until the attempt succeeds, so a caller reading the image ref never sees a failed
  # attempt's output.
  if [ -n "${CI_RETRY_STREAM:-}" ]; then
    # Long commands (tofu apply) stream stdout live too, as their caller reads it while they run; a copy is
    # kept for the verdict only. Named pipes, so every tee has finished before the verdict is read.
    rm -f "$tmp/out.p" "$tmp/err.p"
    mkfifo "$tmp/out.p" "$tmp/err.p"
    tee "$tmp/out" <"$tmp/out.p" &
    tee "$tmp/err" <"$tmp/err.p" >&2 &
    rc=0
    "$@" >"$tmp/out.p" 2>"$tmp/err.p" || rc=$?
    wait
    if [ "$rc" -eq 0 ]; then exit 0; fi
  else
    { "$@" 2>&1 1>&3 3>&- | tee "$tmp/err" >&2; echo "${PIPESTATUS[0]}" >"$tmp/rc"; } 3>"$tmp/out"
    rc="$(cat "$tmp/rc")"
    if [ "$rc" -eq 0 ]; then
      cat "$tmp/out"
      exit 0
    fi
    cat "$tmp/out" >&2
  fi
  if ! transient "$tmp/out" "$tmp/err"; then exit "$rc"; fi
  if [ -n "${CI_RETRY_NEVER:-}" ] && grep -Eiq "$CI_RETRY_NEVER" "$tmp/out" "$tmp/err"; then exit "$rc"; fi
  if [ -n "${CI_RETRY_ONLY_ERRORS:-}" ] && ! only_errors "$tmp/out" "$tmp/err"; then exit "$rc"; fi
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
