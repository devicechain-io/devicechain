#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Spike throughput comparison, run ON the drill VM (Linux): the same broker process (embedded
# nats-server + callout responder + MQTT 5 front end) in three shapes, driven by the same raw-socket
# QoS 1 loader:
#   gw-failopen    3.1.1 NATS gateway, its own $MQTT_msgs store (the default deployment)
#   gw-failclosed  3.1.1 NATS gateway, $MQTT_msgs declared the way mqttFailClosed declares it
#   front          MQTT 5 front end, PUBACK after the capture stream's ack
# Server pinned to cores $SRV_CPUS, loader to $LOAD_CPUS. Prints one JSON line per run.
set -uo pipefail
BIN=${BIN:-/opt/dc/spike-mqtt5-bin}
STORE=${STORE:-/opt/dc/spike-mqtt5-js}
SRV_CPUS=${SRV_CPUS:-0-5}
LOAD_CPUS=${LOAD_CPUS:-6-11}
DUR=${DUR:-30s}
CLIENTS=${CLIENTS:-200}
WINDOW=${WINDOW:-32}
RATES=${RATES:-"5000 10000 20000 40000 0"}

run_mode() {
  local mode=$1 flags=$2 addr=$3 proto=$4
  rm -rf "$STORE"; mkdir -p "$STORE"
  taskset -c "$SRV_CPUS" "$BIN" serve -dir "$STORE" $flags -mqtt 21883 -front 127.0.0.1:21884 -nats 14222 >"$STORE.log" 2>&1 &
  local spid=$!
  for _ in $(seq 1 50); do grep -q '^ready' "$STORE.log" 2>/dev/null && break; sleep 0.2; done
  for r in $RATES; do
    out=$(taskset -c "$LOAD_CPUS" "$BIN" load -addr "$addr" -proto "$proto" -clients "$CLIENTS" -window "$WINDOW" \
      -rate "$r" -duration "$DUR" -warmup 5s -serverpid "$spid" 2>/dev/null)
    echo "{\"mode\":\"$mode\",\"run\":$out}"
  done
  kill "$spid"; wait "$spid" 2>/dev/null
}

run_mode gw-failopen   ""            127.0.0.1:21883 4
run_mode gw-failclosed "-failclosed" 127.0.0.1:21883 4
run_mode front         ""            127.0.0.1:21884 5
rm -rf "$STORE" "$STORE.log"
