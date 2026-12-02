#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Spike helper: run a Go command for this module inside the linux golang image (Go is never run
# natively on the maintainer's Windows box). Usage: dgo.sh <go args...>, e.g. dgo.sh test ./...
# Private build cache, shared module cache; the worktree is mounted at /src.
set -euo pipefail
here="$(cd "$(dirname "$0")/.." && pwd -W 2>/dev/null || pwd)"
root="$(cd "$(dirname "$0")/../../../.." && pwd -W 2>/dev/null || pwd)"
MSYS_NO_PATHCONV=1 exec docker run --rm --name "spike-mqtt5-go-$$" \
  -v "${root}:/src" \
  -v spike-mqtt5-gocache:/root/.cache/go-build \
  -v dc-gate-gomod:/go/pkg/mod \
  -e GOFLAGS=-buildvcs=false -e GOTOOLCHAIN=local \
  -w /src/backend/spike/mqtt5front \
  golang:1.27.4 go "$@"
