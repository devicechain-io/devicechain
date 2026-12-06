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
# `go mod download` rewrites go.mod/go.sum/go.work.sum. The audit READS those files (it
# verifies the workspace sums are complete), so a prefetch that left its additions behind
# would hide exactly the drift the test exists to see: they are restored afterwards.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"
restore() { git checkout -- go.work.sum backend/cli/go.mod backend/cli/go.sum; }
trap restore EXIT
( cd backend/cli && go mod download )                  # workspace build list
( cd backend/cli && GOWORK=off GOFLAGS='' go mod download )  # standalone build list
