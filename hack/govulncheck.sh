#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Runs govulncheck over one workspace module and fails on any REACHABLE
# vulnerability that is not covered by a reviewed, justified entry in
# hack/govulncheck-allow.txt.
#
# ---------------------------------------------------------------------------
# WHY THIS EXISTS AT ALL, RATHER THAN JUST CALLING govulncheck.
#
# Plain `govulncheck ./...` is the right gate everywhere except one place, and
# that place is real: backend/cli (dcctl) imports helm.sh/helm/v3/pkg/action,
# whose package-init chain reaches golang.org/x/crypto/openpgp — GO-2026-5932,
# "unmaintained, unsafe by design", **Fixed in: N/A**. helm v3.21.3 is the latest
# v3 there is, so there is no version to upgrade to; the only real fix is helm
# dropping the dependency or us dropping helm.
#
# That leaves three options and two of them are bad:
#
#   - Fail the build. backend/cli goes permanently red over something no one can
#     fix. A gate that can never be green gets ignored exactly as fast as one
#     that can never fail, and it takes the other 21 modules' signal down with it.
#   - `continue-on-error`. The gate-that-cannot-fail, which this repo has already
#     shipped three times. Absolutely not.
#   - An explicit, per-module, justified exception that EXPIRES LOUDLY. This.
#
# The third option is only better than the second if the exception cannot outlive
# its reason, which is why a stale allowlist entry — one naming a vulnerability
# that is no longer reachable — is itself a FAILURE here. An exception you can
# forget about is just `continue-on-error` with extra steps.
#
# ---------------------------------------------------------------------------
# 🔑 THE TRAP THIS SCRIPT IS SHAPED AROUND. With `-format json`, govulncheck
# exits **0 whether or not it found anything** — the findings are in the JSON,
# not the status. It exits 1 only when the scan itself failed. So "the JSON
# contained no findings" and "govulncheck never ran" are the same observation
# unless the exit code is checked separately, and a script that only parsed
# findings would report a confident, cheerful, meaningless success on a module
# that failed to load. Measured: findings -> 0, no findings -> 0, not-a-module
# -> 1. Both guards below exist because of that.
#
# Usage:
#   hack/govulncheck.sh backend/cli        # scan one module
#   hack/govulncheck.sh --ci backend/cli   # also scan standalone release modules with GOWORK=off
#   hack/govulncheck.sh --self-test        # prove the check can fail
set -euo pipefail

ALLOWLIST="${ALLOWLIST:-hack/govulncheck-allow.txt}"
GOVULNCHECK_VERSION="v1.6.0"

# Reachable = govulncheck resolved the vulnerability down to a specific FUNCTION
# in the call graph. The same OSV is also emitted at package level and at module
# level with no function; those are the "found in a module you require but do not
# call" rows, which are informational and must not fail a build on their own.
reachable_osvs() {
  jq -r 'select(.finding) | select(.finding.trace[0].function != null) | .finding.osv' "$1" | sort -u
}

# Entries are: <module-dir> <OSV-ID> # <justification>
# The justification is mandatory — an exception whose reason was never written
# down cannot be reviewed later, and will not be removed later either.
allowed_osvs() {
  local module="$1" file="$2"
  [ -f "$file" ] || return 0
  awk -v m="$module" '
    /^[[:space:]]*(#|$)/ { next }
    {
      if ($1 != m) next
      if ($0 !~ /#/) {
        printf("::error::%s: allowlist entry for %s has no justification comment\n", m, $2) > "/dev/stderr"
        exit 1
      }
      print $2
    }' "$file" | sort -u
}

evaluate() {
  local module="$1" json="$2" allowfile="$3" rc=0
  local found allowed

  found="$(reachable_osvs "$json")" || return 1
  allowed="$(allowed_osvs "$module" "$allowfile")" || return 1

  # 1. Anything reachable and not allowlisted fails.
  local unexpected
  unexpected="$(comm -23 <(echo "$found") <(echo "$allowed") | grep -v '^$' || true)"
  if [ -n "$unexpected" ]; then
    echo "::error::$module: reachable vulnerability with no reviewed exception:"
    while IFS= read -r id; do printf '    %s\n' "$id"; done <<<"$unexpected"
    echo "    Fix the dependency if a fixed version exists. If it genuinely cannot"
    echo "    be fixed, add a justified line to $allowfile:"
    echo "        $module <OSV-ID> # why this cannot be fixed, and what would fix it"
    rc=1
  fi

  # 2. THE COUNTERWEIGHT, and the reason an allowlist is acceptable here at all.
  #    An entry naming something no longer reachable is a standing permission
  #    nobody is watching — the dependency may have been fixed, dropped, or the
  #    module rewritten. Fail so it gets deleted while the reason is still known.
  local stale
  stale="$(comm -13 <(echo "$found") <(echo "$allowed") | grep -v '^$' || true)"
  if [ -n "$stale" ]; then
    echo "::error::$module: STALE allowlist entry — no longer reachable, so the"
    echo "exception is now silently permitting nothing and hiding nothing:"
    while IFS= read -r id; do printf '    %s\n' "$id"; done <<<"$stale"
    echo "    Delete the matching line(s) from $allowfile."
    rc=1
  fi

  if [ "$rc" -eq 0 ]; then
    local n
    n="$(echo "$allowed" | grep -c . || true)"
    echo "OK: $module — no unreviewed reachable vulnerabilities ($n reviewed exception(s))."
  fi
  return "$rc"
}

# CI installs once before any scans, including batches. Local and evidence
# runs use the same pinned installer. Never retry a scan or its verdict.
install_govulncheck() {
  GOWORK=off bash "$(dirname "$0")/go-mod-download.sh" --retry -- \
    go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}"
}

if [ "${1:-}" = "--install" ]; then
  dest="$RUNNER_TEMP/govulncheck-$GOVULNCHECK_VERSION"
  GOBIN="$dest" install_govulncheck
  test -x "$dest/govulncheck"
  echo "GOVULNCHECK_BIN=$dest/govulncheck" >> "$GITHUB_ENV"
  exit 0
fi

scan() (
  local module="$1" repo_root="$2" bin="$3" json
  json="$(mktemp)" || return 1
  trap 'rm -f "$json"' EXIT

  # GUARD 1: the scan must actually have run. In JSON mode a non-zero status is
  # the ONLY signal that it did not — the findings list would be empty either way.
  if ! ( cd "$repo_root/$module" && "$bin" -format json ./... ) > "$json"; then
    echo "::error::govulncheck failed to run in $module. This is NOT 'no"
    echo "vulnerabilities found' — nothing was scanned. Refusing to pass."
    sed -n '1,20s/^/    /p' "$json"
    return 1
  fi

  # GUARD 2: a zero-length or record-less report means the same thing, and would
  # otherwise sail through as "no findings".
  if ! jq -e -s 'any(.[]; .config)' "$json" >/dev/null 2>&1; then
    echo "::error::govulncheck produced no report for $module — the output has no"
    echo "config record, so it did not complete. Refusing to pass."
    return 1
  fi

  keep_report "$module" "$json" || return 1
  evaluate "$module" "$json" "$repo_root/$ALLOWLIST"
)

scan_module() {
  local module="$1" ci="$2" repo_root gopath bin status=0 standalone=0
  repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)" || return 1
  if [ "$ci" -eq 1 ]; then
    local list="$repo_root/hack/govulncheck-standalone.txt" match
    # grep's no-match exit is expected for workspace-only modules. A missing or unreadable
    # list is a scan error, never permission to silently skip the standalone graph.
    match=0
    grep -Fxq -- "$module" "$list" || match=$?
    case "$match" in
      0) standalone=1 ;;
      1) ;;
      *) echo "::error::could not read $list"; return 1 ;;
    esac
    unset GOWORK
  fi

  command -v jq >/dev/null || { echo "::error::jq is required"; return 1; }
  if [ "$ci" -eq 1 ] && [ -n "${GOVULNCHECK_BIN:-}" ]; then
    bin="$GOVULNCHECK_BIN"
  else
    install_govulncheck || return 1
    gopath="$(go env GOPATH)" || return 1
    bin="$gopath/bin/govulncheck"
  fi

  scan "$module" "$repo_root" "$bin" || status=1
  if [ "$standalone" -eq 1 ]; then
    echo "==> $module: govulncheck with GOWORK=off"
    (
      export GOWORK=off
      # The standalone scan keeps its reports in a "standalone" subdirectory so they never
      # overwrite the workspace scan's. The override is scoped to this one call (the subshell
      # exists only so GOWORK=off does not leak) and is empty when no report dir is kept.
      GOVULNCHECK_JSON_DIR="${GOVULNCHECK_JSON_DIR:+$GOVULNCHECK_JSON_DIR/standalone}"         scan "$module" "$repo_root" "$bin"
    ) || status=1
  fi
  return "$status"
}

# keep_report: when GOVULNCHECK_JSON_DIR is set, keep the raw report as <dir>/<module with / as _>.json
# so hack/vex-from-govulncheck.sh can turn the same scan into OpenVEX statements. It is called only
# AFTER the scan's two guards, so a kept report is always one that completed. A directory that cannot
# be written is a failure, not a shrug: the evidence pack would otherwise be built from a partial set.
keep_report() {
  local module="$1" json="$2" dir="${GOVULNCHECK_JSON_DIR:-}"
  [ -n "$dir" ] || return 0
  mkdir -p "$dir" && cp "$json" "$dir/${module//\//_}.json" || {
    echo "::error::could not keep the govulncheck report for $module in $dir"
    return 1
  }
}

if [ "${1:-}" = "--self-test" ]; then
  echo "==> Self-test: the evaluator must fail on an unreviewed finding, on a stale"
  echo "    exception, and must NOT fail on a reviewed one"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT

  # A reachable finding (trace[0].function set) and an unreachable one for the
  # same OSV — the informational rows govulncheck also emits.
  cat > "$tmp/reachable.json" <<'EOF'
{"config":{"scanner_name":"govulncheck"}}
{"finding":{"osv":"GO-2026-5932","trace":[{"module":"golang.org/x/crypto","package":"golang.org/x/crypto/openpgp","function":"init"}]}}
{"finding":{"osv":"GO-2026-5932","trace":[{"module":"golang.org/x/crypto"}]}}
EOF
  # Only the module-level row: a require-but-do-not-call vulnerability.
  cat > "$tmp/unreachable.json" <<'EOF'
{"config":{"scanner_name":"govulncheck"}}
{"finding":{"osv":"GO-2026-9999","trace":[{"module":"golang.org/x/crypto"}]}}
EOF

  : > "$tmp/empty-allow.txt"
  printf 'backend/cli GO-2026-5932 # helm v3 init chain; no fixed version exists\n' > "$tmp/allow.txt"

  # 1. Reachable, not allowlisted -> must fail.
  if evaluate backend/cli "$tmp/reachable.json" "$tmp/empty-allow.txt" >/dev/null 2>&1; then
    echo "  FAIL: an unreviewed reachable vulnerability was accepted" >&2; exit 1
  fi
  echo "  ok: an unreviewed reachable vulnerability fails"

  # 2. Reachable, allowlisted -> must pass. (Counterweight for case 1.)
  if ! evaluate backend/cli "$tmp/reachable.json" "$tmp/allow.txt" >/dev/null 2>&1; then
    echo "  FAIL: a reviewed exception was rejected — the gate cries wolf" >&2; exit 1
  fi
  echo "  ok: a reviewed exception passes"

  # 3. The allowlist must be scoped BY MODULE. The same entry must not silence
  #    the same vulnerability in a different module.
  if evaluate backend/core "$tmp/reachable.json" "$tmp/allow.txt" >/dev/null 2>&1; then
    echo "  FAIL: an exception written for backend/cli also silenced backend/core" >&2; exit 1
  fi
  echo "  ok: an exception is scoped to its own module"

  # 4. Allowlisted but no longer reachable -> STALE, must fail.
  if evaluate backend/cli "$tmp/unreachable.json" "$tmp/allow.txt" >/dev/null 2>&1; then
    echo "  FAIL: a stale exception was accepted — exceptions would outlive their reason" >&2; exit 1
  fi
  echo "  ok: a stale exception fails"

  # 5. An unreachable-only finding with no exceptions at all -> must PASS. This
  #    is the everyday case (core requires x/crypto but does not call openpgp);
  #    if it failed, every module in the tree would be red.
  if ! evaluate backend/core "$tmp/unreachable.json" "$tmp/empty-allow.txt" >/dev/null 2>&1; then
    echo "  FAIL: a require-but-do-not-call vulnerability failed the gate" >&2; exit 1
  fi
  echo "  ok: an unreachable vulnerability does not fail the gate"

  # 6. An allowlist entry with no justification is rejected.
  printf 'backend/cli GO-2026-5932\n' > "$tmp/nojust.txt"
  if evaluate backend/cli "$tmp/reachable.json" "$tmp/nojust.txt" >/dev/null 2>&1; then
    echo "  FAIL: an exception with no written justification was accepted" >&2; exit 1
  fi
  echo "  ok: an exception with no justification is rejected"

  # 6b. GOVULNCHECK_JSON_DIR keeps the report under a path-safe name, and keeps nothing when unset.
  GOVULNCHECK_JSON_DIR="$tmp/kept" keep_report backend/cli "$tmp/reachable.json"
  [ -s "$tmp/kept/backend_cli.json" ] || { echo "  FAIL: the report was not kept" >&2; exit 1; }
  # Unset: it must not even try to write (mkdir/cp are shadowed so any attempt is recorded).
  : > "$tmp/touched"
  ( unset GOVULNCHECK_JSON_DIR; mkdir() { echo mkdir >> "$tmp/touched"; }; cp() { echo cp >> "$tmp/touched"; }; keep_report backend/core "$tmp/reachable.json" )
  [ ! -s "$tmp/touched" ] || { echo "  FAIL: a report was kept with no directory configured" >&2; exit 1; }
  if GOVULNCHECK_JSON_DIR="$tmp/empty-allow.txt/x" keep_report backend/cli "$tmp/reachable.json" >/dev/null 2>&1; then
    echo "  FAIL: an unwritable report directory was ignored" >&2; exit 1
  fi
  echo "  ok: reports are kept on request, and an unwritable directory fails"

  echo "==> Self-test: the install retry must retry, must give up, and must stop"
  echo "    retrying once it succeeds"
  cat > "$tmp/go" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = env ]; then echo direct; exit 0; fi
echo x >> "$attempts_log"
if [ "$(wc -l < "$attempts_log")" -lt "$succeed_on" ]; then
  echo "stream error: INTERNAL_ERROR" >&2
  exit 1
fi
EOF
  chmod +x "$tmp/go"
  export PATH="$tmp:$PATH" DC_GOMOD_BACKOFF=0 attempts_log="$tmp/attempts"
  for success in 4 3 1; do
    : > "$attempts_log"
    rc=0
    succeed_on="$success" install_govulncheck || rc=$?
    expected=0
    calls="$success"
    if [ "$success" = 4 ]; then expected=1; calls=3; fi
    if [ "$rc" -ne "$expected" ] || [ "$(wc -l < "$attempts_log")" -ne "$calls" ]; then
      echo "FAIL: expected status $expected after $calls install attempts" >&2
      exit 1
    fi
  done

  echo "==> Self-test passed"
  exit 0
fi

ci=0
if [ "${1:-}" = "--ci" ]; then
  ci=1
  shift
fi
[ $# -eq 1 ] || { echo "usage: $0 [--ci] <module-dir> | --self-test" >&2; exit 2; }
scan_module "$1" "$ci"
