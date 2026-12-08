#!/bin/sh
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run the Eclipse Paho MQTT 5 interoperability suite (paho.mqtt.testing,
# interoperability/client_test5.py) ONE TEST AT A TIME against a broker on localhost:$PORT, each
# under its own timeout, so a test that waits forever is reported as a hang and does not take the
# rest of the suite with it. Runs INSIDE a python:3.12 container whose network namespace is the
# broker's; $SUITE is the suite checkout. Prints "name RESULT" lines and a summary.
set -u
PORT="${PORT:-1884}"
cd "${SUITE:-/t}/interoperability" || exit 2
tests=$(grep -oE "def test_[a-z_0-9]+" client_test5.py | sed 's/def //')
pass=0; fail=0; hang=0
for t in $tests; do
  out=$(timeout 60 python3 -u client_test5.py -p "$PORT" "Test.$t" 2>&1)
  rc=$?
  if [ $rc -eq 124 ]; then r=HANG; hang=$((hang+1))
  elif printf '%s\n' "$out" | grep -c "^OK" >/dev/null; then r=PASS; pass=$((pass+1))
  else r=FAIL; fail=$((fail+1)); fi
  echo "$t $r"
  printf '%s\n' "$out" | grep -E "AssertionError|Error:|assert" | sed -n '1,2s/^/    /p'
done
echo "SUMMARY pass=$pass fail=$fail hang=$hang"
