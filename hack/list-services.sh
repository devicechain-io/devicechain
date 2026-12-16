#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Lists deployable microservices (single source of truth for CI matrices).
set -euo pipefail
cd "$(dirname "$0")/.."
# Independent of the entry file name: every service module must be in the
# matrix, even if someone renamed main.go and both filename readers missed it.
services() {
  local d
  local modules=(backend/services/*/go.mod)
  [ -f "${modules[0]}" ] || { echo "empty service inventory" >&2; return 1; }
  for d in backend/services/*/; do
    if [ -f "${d}main.go" ] || [ -f "${d}go.mod" ]; then
      [ -f "${d}main.go" ] && [ -f "${d}go.mod" ] || { echo "expected main.go and go.mod in $d" >&2; return 1; }
      basename "$d" || return 1
    fi
  done
}

if [ "${1:-}" = --self-test ]; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cd "$tmp"
  if services 2>/dev/null; then echo "accepted empty inventory" >&2; exit 1; fi
  mkdir -p backend/services/{a,b}
  touch backend/services/{a,b}/{go.mod,main.go}
  [ "$(services)" = $'a\nb' ]
  mv backend/services/b/{main,server}.go
  if services >/dev/null 2>&1; then echo "dropped renamed entry point" >&2; exit 1; fi
  echo "service inventory self-test passed"
  exit 0
fi
services | jq -R . | jq -s -c .
