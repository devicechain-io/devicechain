#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The shared-helper catalog must match the code.
#
# Every shared helper package carries a `Pattern:` block in its package doc comment (format:
# backend/tools/patterns/block.go). backend/tools/patterns turns those blocks into
# backend/core/PATTERNS.md and the project skill .claude/skills/devicechain-shared-patterns/SKILL.md.
# This fails when
#   - either generated file is stale or missing;
#   - a block does not parse, names a symbol its package does not declare, or points at an
#     Example file that does not exist;
#   - a function reference in backend/PRACTICES.md does not match its catalog entry or Go declaration;
#   - a backend/core package that exports a helper function has neither a block nor a
#     `Pattern-exempt: <reason>` marker (the packages that predate the rule are listed in
#     hack/shared-patterns-baseline.txt, which only shrinks; a line that no longer applies fails too).
#
#   hack/check-shared-patterns.sh              check
#   hack/check-shared-patterns.sh --write      regenerate PATTERNS.md and the skill
#   hack/check-shared-patterns.sh --self-test  plant each defect in a temp tree, prove it goes red

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT/backend/tools/patterns"

case "${1:-}" in
  --write)
    go run . -root "$ROOT" write
    go run . -root "$ROOT" check
    ;;
  --self-test)
    # The negative controls are Go tests that build a throwaway tree, plant one defect each
    # (stale catalog, stale skill, an unlisted package, a bad symbol, a missing example, a
    # stale baseline line, stale practice reference, ...) and require the finding that names it.
    go test -count=1 -timeout 10m ./...
    ;;
  "")
    if ! go run . -root "$ROOT" check; then
      echo "hack/check-shared-patterns.sh: fix the findings above (regenerate with --write)" >&2
      exit 1
    fi
    ;;
  *)
    echo "usage: $0 [--write|--self-test]" >&2
    exit 2
    ;;
esac
