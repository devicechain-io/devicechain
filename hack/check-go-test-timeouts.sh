#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# A hung test anywhere in CI must FAIL FAST with a goroutine dump, not sit silently until the
# job is killed. This fails when, across .github/workflows/*.yml and hack/**:
#   1. a `go test` that runs tests (not -c / -list) has no explicit -timeout (go's own
#      default is 10m per package, and 0 means none);
#   2. a job that runs tests (a `go test` step, or a hack script that does, transitively) has
#      no timeout-minutes (GitHub's default is 360);
#   3. a -timeout is not at least 5 minutes below the limit of a job that can reach it, so a
#      healthy run still has room for setup and a hung one for the dump.
#
# The incident that set this: event-processing's `rest` shard went silent for about an hour
# with no dump, because the go -timeout was longer than the job's own limit and a shared
# JetStream shutdown ran after go had already disarmed its timeout (dctest.BoundedTeardown
# covers that half).
#
# A deliberate exception is a trailing `# timeout-ok: <reason>` on the go test line.
#
# Usage:
#   hack/check-go-test-timeouts.sh              # check the repository
#   hack/check-go-test-timeouts.sh --self-test  # plant each violation and require it red
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ "${1:-}" = "--self-test" ]; then
  exec python3 "$here/go_test_timeouts.py" --self-test
fi
exec python3 "$here/go_test_timeouts.py" "$(cd "$here/.." && pwd)"
