#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Fetch every module the install TUI's dependency audit reads, BEFORE the tests run.
#
# TestResolvedLicensesAndNotices (backend/cli/internal/installtui) hashes the license file of
# every module in the standalone AND the workspace build list, including test-only and
# other-platform requirements that no build downloads. On a fresh module cache (the
# tui-windows runner) the test therefore fetched them itself, mid-test, from the proxy, and a
# single dropped connection failed it with "audited dependency sources unavailable" -- and
# buried that line under the intentional panic output of its neighbours.
#
# The fetch belongs in a step that can say what it is and be wrapped by the shared proxy
# fallback (hack/go-mod-download.sh --retry -- hack/tui-audit-prefetch.sh), not in a test whose
# job is to compare hashes. Checksum verification stays on.
#
# The set is DERIVED, not listed: each audit's own build list (`go list -m all`, with the same
# GOWORK/GOFLAGS the test uses) names every selected module, and every one the cache lacks is
# downloaded at exactly the selected version. The two graphs differ (the workspace selects a
# newer golang.org/x/exp than the standalone module does), so a pass over one build list does
# not cover the other.
#
# Listing and downloading rewrite go.mod/go.sum/go.work.sum. The audit READS those files (it
# verifies the workspace sums are complete), so a prefetch that left its additions behind would
# hide exactly the drift the test exists to see. They are put back to the bytes they had when
# the script started -- the WORKING TREE, not the Git index, so a developer's unstaged edits to
# them survive a failed (or successful) run -- on every exit path.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
wroot="$(pwd -W 2>/dev/null || pwd)"   # a native path: Go requires GOWORK absolute
files=(go.work.sum backend/cli/go.mod backend/cli/go.sum)
snap="$(mktemp -d)"
restore() {
  local rc=$? f
  for f in "${files[@]}"; do cp -p -- "$snap/${f//\//_}" "$f" || rc=1; done
  rm -rf -- "$snap"
  return "$rc"
}
for f in "${files[@]}"; do cp -p -- "$f" "$snap/${f//\//_}"; done
trap restore EXIT
trap 'exit 130' INT TERM

# fetch BUILD_LIST_GOWORK GOFLAGS_FOR_LIST -- download every selected module the cache lacks.
fetch() {
  local gowork="$1" listflags="$2" missing m
  missing="$(cd backend/cli && GOWORK="$gowork" GOFLAGS="$listflags"     go list -e -m -f '{{if not .Dir}}{{.Path}}@{{.Version}}{{end}}' all)"
  while IFS= read -r m; do
    [ -n "$m" ] || continue
    ( cd backend/cli && GOWORK=off GOFLAGS='' go mod download "$m" )
  done <<<"$missing"
}

( cd backend/cli && go mod download )                         # workspace build, as before
( cd backend/cli && GOWORK=off GOFLAGS='' go mod download )   # standalone build, as before
fetch "$wroot/go.work" -mod=readonly  # workspace audit's list
fetch off -mod=mod                                            # standalone audit's list
