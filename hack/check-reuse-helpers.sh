#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# New code must not re-invent a helper that backend/core already has. Three hand-rolled shapes,
# each reported with the helper (or the precedent) to use instead:
#
#   duration-arithmetic  time.Duration(<field>) * time.<Unit>: wraps negative or to zero for a large
#                        configured value, and nothing rejects the result.
#   test-sleep           time.Sleep as synchronisation in a test (not in a poll loop, not simulating
#                        work in a stub or goroutine): wait on the event instead. A deliberate
#                        negative wait takes a `// sleep-ok: <reason>` comment.
#   unbounded-in-list    an IN list built from a slice the function generated (a Pluck, an append in a
#                        loop, a collected map) and sent whole: it fails past 65,535 bound parameters.
#                        Read it in sorted chunks of rdb.MaxLookupKeys.
#
# It parses (go/ast) rather than greps, so a split line, a parenthesised operand and a reversed
# product are caught, and prose that mentions the shapes is not. It gates NEW code: the sites that
# exist are listed per function, with an exact count, in hack/reuse-lint-allowlist.txt, for later
# migration. A count above the listed one fails; one below prints a note to trim the list.
#
#   hack/check-reuse-helpers.sh              check
#   hack/check-reuse-helpers.sh --self-test  plant each shape, prove it goes red (and that the
#                                            legitimate neighbours and the allowlist behave)

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT/backend/tools/patterns"

case "${1:-}" in
  --self-test)
    go test -count=1 -timeout 10m -run 'Lint|Planted|Legitimate|Allowlist|Migrated|Malformed|Sleep|InList|Duration' ./...
    ;;
  "")
    go run . -root "$ROOT" lint
    ;;
  *)
    echo "usage: $0 [--self-test]" >&2
    exit 2
    ;;
esac
