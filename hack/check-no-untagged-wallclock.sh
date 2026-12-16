#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Wall-clock / rate assertions belong behind the `perf` build tag. See check-no-untagged-wallclock.py.
exec python3 "$(dirname "$0")/check-no-untagged-wallclock.py" "$@"
