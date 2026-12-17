#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# A workflow step that runs a repository script DIRECTLY (`hack/foo.sh`, not `bash hack/foo.sh`)
# needs that script committed with the executable bit. Git records the mode, a checkout on the
# runner honours it, and a script committed as 100644 dies with "Permission denied" (exit 126)
# only when the step runs: a drill that had already built its images, in one case. This reads
# every workflow and composite action, finds hack/ scripts in COMMAND position (first word of a
# command: after a line start, `run:`, `&&`, `;`, `|`, `(`, `$(` or `then`), and fails if any is
# not mode 100755 in the index. An interpreter in front (`bash`, `python3`, `source`) is not
# command position, so those pass.
#
# Usage: hack/check-workflow-script-modes.sh [--self-test]
set -euo pipefail

root="$(git rev-parse --show-toplevel)"

check() { # <git-root>
  (cd "$1" && python3 -I - <<'PY'
import glob, re, subprocess, sys
files = glob.glob(".github/workflows/*.yml") + glob.glob(".github/actions/*/action.yml")
if not files:
    sys.exit("no workflows found")
cmd = re.compile(r'(?:^|run:\s*[|>]?\s*|[;&|(]\s*|\$\(\s*|\bthen\s+|\bdo\s+|-\s+)\s*(?:"?\$\{?GITHUB_WORKSPACE\}?/|\./)?(hack/[A-Za-z0-9_./-]+\.(?:sh|py))\b', re.M)
modes = {}
for line in subprocess.check_output(["git", "ls-files", "-s", "hack"], text=True).splitlines():
    mode, _, _, path = line.replace("\t", " ").split(" ", 3)
    modes[path] = mode
bad = []
for f in files:
    for n, line in enumerate(open(f, encoding="utf-8"), 1):
        if line.lstrip().startswith("#"):
            continue
        for m in cmd.finditer(line):
            p = m.group(1)
            if p in modes and modes[p] != "100755":
                bad.append(f"{f}:{n}: {p} is run directly but committed as mode {modes[p]}")
if bad:
    print("\n".join(sorted(set(bad))))
    print("::error::fix with: git update-index --chmod=+x <script>")
    sys.exit(1)
print("OK: every hack/ script a workflow runs directly is executable")
PY
  )
}

self_test() {
  local tmp; tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' RETURN
  git -C "$tmp" init -q
  mkdir -p "$tmp/hack" "$tmp/.github/workflows"
  printf '#!/bin/sh\n' >"$tmp/hack/direct.sh"; printf '#!/bin/sh\n' >"$tmp/hack/viabash.sh"
  chmod +x "$tmp/hack/direct.sh"
  cat >"$tmp/.github/workflows/w.yml" <<'Y'
jobs:
  a:
    steps:
      - run: hack/direct.sh
      - run: bash hack/viabash.sh
      - run: |
          set -e
          x=$(hack/direct.sh)
Y
  git -C "$tmp" add -A >/dev/null 2>&1
  git -C "$tmp" update-index --chmod=+x hack/direct.sh
  check "$tmp" >/dev/null || { echo "self-test: FAIL (clean fixture refused)" >&2; return 1; }
  # Planted: the directly-run script loses its bit.
  git -C "$tmp" update-index --chmod=-x hack/direct.sh
  if check "$tmp" >/dev/null 2>&1; then echo "self-test: FAIL (non-executable direct script accepted)" >&2; return 1; fi
  # Planted: a script run directly from a subshell/pipeline position.
  git -C "$tmp" update-index --chmod=+x hack/direct.sh
  printf '      - run: echo hi | hack/viabash.sh\n' >>"$tmp/.github/workflows/w.yml"
  if check "$tmp" >/dev/null 2>&1; then echo "self-test: FAIL (script after a pipe accepted)" >&2; return 1; fi
  echo "self-test: OK"
}

if [ "${1:-}" = --self-test ]; then self_test; else check "$root"; fi
