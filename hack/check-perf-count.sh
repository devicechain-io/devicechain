#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Reads `go test -json` output (built with -tags perf) on stdin and requires that EVERY test named
# on the command line (a top-level test or a subtest such as TestX/scalar) EXECUTED AND PASSED,
# and that nothing failed or was skipped.
#
# WHY. The perf lane's tests sit behind the build tag `perf`. A mistyped tag, a renamed test or a
# package that stopped matching compiles nothing and prints `ok ... [no tests to run]`: a green
# run over a lane that measured nothing. Exit status alone cannot tell that from success, so the
# expected tests are named and each is required to have passed. Same shape as check-fleetpg-count.sh.
#
# Usage:
#   go test -tags perf -count=1 -json ./pkg | hack/check-perf-count.sh TestPerfGate TestFoo/sub
#   hack/check-perf-count.sh --self-test
set -euo pipefail

check() {
	local input name n=0 failed skipped
	[ "$#" -gt 0 ] || { echo "FAIL: no expected tests named: an empty manifest proves nothing" >&2; return 1; }
	input="$(cat)"
	if ! printf '%s\n' "$input" | jq -e -s 'length > 0' >/dev/null 2>&1; then
		echo "FAIL: no parsable go test -json output on stdin" >&2
		return 1
	fi
	failed="$(printf '%s\n' "$input" | jq -s '[.[] | select(.Action == "fail")] | length')"
	if [ "$failed" -ne 0 ]; then
		echo "FAIL: $failed failing test or package event(s) in the go test output" >&2
		return 1
	fi
	skipped="$(printf '%s\n' "$input" | jq -s '[.[] | select(.Action == "skip" and has("Test"))] | length')"
	if [ "$skipped" -ne 0 ]; then
		echo "FAIL: $skipped test(s) SKIPPED; a perf test that skips measured nothing" >&2
		return 1
	fi
	for name in "$@"; do
		if [ "$(printf '%s\n' "$input" | jq -s --arg t "$name" '[.[] | select(.Action == "pass" and .Test == $t)] | length')" -lt 1 ]; then
			echo "FAIL: expected perf test $name did not run and pass (a mistyped build tag, or a renamed test?)" >&2
			return 1
		fi
		n=$((n + 1))
	done
	echo "ok: all $n expected perf test(s) executed and passed"
}

self_test() {
	local rc=0 good
	good='{"Action":"pass","Test":"TestA"}
{"Action":"pass","Test":"TestA/sub"}
{"Action":"pass","Package":"x"}'
	printf '%s\n' "$good" | check TestA TestA/sub >/dev/null || { echo "SELF-TEST FAIL: a good run was refused" >&2; rc=1; }
	# NEGATIVE CONTROL: a mistyped tag compiles nothing: only the package-level pass is reported.
	if printf '%s\n' '{"Action":"output","Output":"ok  \tx\t0.01s [no tests to run]\n"}
{"Action":"pass","Package":"x"}' | check TestA >/dev/null 2>&1; then echo "SELF-TEST FAIL: zero executed tests was accepted" >&2; rc=1; fi
	if printf '%s\n' "$good" | check TestA TestB >/dev/null 2>&1; then echo "SELF-TEST FAIL: a missing expected test was accepted" >&2; rc=1; fi
	if printf '%s\n' "$good" | check TestA TestA/other >/dev/null 2>&1; then echo "SELF-TEST FAIL: a missing subtest was accepted" >&2; rc=1; fi
	if printf '%s\n%s\n' "$good" '{"Action":"skip","Test":"TestA"}' | check TestA >/dev/null 2>&1; then echo "SELF-TEST FAIL: a skip was accepted" >&2; rc=1; fi
	if printf '%s\n%s\n' "$good" '{"Action":"fail","Package":"x"}' | check TestA >/dev/null 2>&1; then echo "SELF-TEST FAIL: a package failure was accepted" >&2; rc=1; fi
	if printf '' | check TestA >/dev/null 2>&1; then echo "SELF-TEST FAIL: empty input was accepted" >&2; rc=1; fi
	if printf 'build failed\n' | check TestA >/dev/null 2>&1; then echo "SELF-TEST FAIL: non-JSON input was accepted" >&2; rc=1; fi
	if printf '%s\n' "$good" | check >/dev/null 2>&1; then echo "SELF-TEST FAIL: an empty manifest was accepted" >&2; rc=1; fi
	[ "$rc" -eq 0 ] && echo "SELF-TEST PASS: the perf count check refuses zero, missing, skipped, failed, empty-manifest and non-JSON runs"
	return "$rc"
}

case "${1:-}" in
--self-test) self_test ;;
*) check "$@" ;;
esac
