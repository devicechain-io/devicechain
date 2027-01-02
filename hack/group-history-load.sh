#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run on a dedicated Preview tenant with a stable 1,000-device group reporting
# NAME once per minute for > 135 minutes, and DENSE twice per minute (same unit).
# LARGE is a group of 1,001 devices. Keep ingest running with a same-tenant
# witness device reporting measurements at least 10 times a second in real time.
# Export DC_HISTORY_BEARER from a tenant-wide viewer session (device:read,
# event:read). Use the event-management GraphQL endpoint, including its path.
# Usage: bash hack/group-history-load.sh URL GROUP NAME UNIT DENSE LARGE WITNESS [ROUNDS]
#        bash hack/group-history-load.sh --self-test
set -eu
python_bin=$(command -v python3 || command -v python)
exec "$python_bin" - "$@" <<'PY'
import concurrent.futures
import datetime as dt
import http.client
import json
import os
import random
import statistics
import sys
import threading
import time
import urllib.parse

SERIES = """query Board($group:String!, $name:String!, $unit:String!, $start:String!,
    $end:String!, $age:Int!, $step:Int!) {
  fleetMeasurementSeries(groupToken:$group, name:$name, unit:$unit, from:$start,
      to:$end, intervalSeconds:$step, maxAgeSeconds:$age) {
    calculatedAt points { at expected count stale missing partial statistics { sum average min max } }
  }
}"""
INGEST = """query Witness($device:String!) {
  events(criteria:{deviceToken:$device, eventTypes:[2], pageSize:1, pageNumber:1, includeTotal:false}) {
    results { processedTime }
  }
}"""


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def stamp(seconds):
    return dt.datetime.fromtimestamp(seconds, dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def post(query, variables):
    # Never follow a redirect with the viewer's session.
    conn = http.client.HTTPSConnection(url.hostname, url.port, timeout=6)
    try:
        body = json.dumps(dict(query=query, variables=variables))
        conn.request("POST", url.path, body, {"Content-Type": "application/json",
                                            "Authorization": "Bearer " + bearer})
        response = conn.getresponse()
        check(response.status == 200, f"HTTP {response.status}")
        return json.load(response)
    finally:
        conn.close()


def witness():
    reply = post(INGEST, {"device": device})
    check(not reply.get("errors"), "ingest probe refused")
    value = reply["data"]["events"]["results"][0]["processedTime"]
    processed = dt.datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp()
    check(abs(time.time()-processed) <= 5, "stale ingest probe or unsynchronized clock")
    return processed


def judge(reply, elapsed, end, refusal=None):
    check(0 < elapsed <= 5, f"read took {elapsed:.3f}s")
    errors = reply.get("errors") or []
    series = reply["data"]["fleetMeasurementSeries"]
    if errors:
        check(len(errors) == 1 and series is None, "multiple errors or leaked partial series")
        code = errors[0].get("extensions", {}).get("code")
        if refusal:
            check(errors[0]["message"] == refusal, "wrong refusal: " + errors[0]["message"])
            return
        check(code == "FLEET_BUSY", "unexpected refusal: " + str(code))
        return "busy"
    check(not refusal, "accepted over-limit request")
    points = series["points"]
    check(len(points) == 120, "truncated series")
    check(series["calculatedAt"], "missing calculation time")
    for i, point in enumerate(points):
        check(point["at"] == stamp(end - (119-i)*60), "wrong endpoint")
        check(point["expected"] == point["count"] == 1000 and not point["partial"]
              and point["stale"] == point["missing"] == 0 and point["statistics"],
              f"incomplete fixture at point {i+1}")
    return "ok"


def board(number, start, request, end):
    start.wait(timeout=10)
    began = time.perf_counter()
    for attempt, delay in enumerate([0, .3, .6, 1.2, 1.4, 1.5]):
        if delay:
            time.sleep(delay * random.uniform(.75, 1.25))
        sent = time.perf_counter()
        reply = post(SERIES, request)
        elapsed = time.perf_counter() - sent
        outcome = judge(reply, elapsed, end)
        print(f"board={number} attempt={attempt+1} result={outcome} seconds={elapsed:.3f}", flush=True)
        if outcome == "ok":
            return elapsed, attempt, time.perf_counter() - began
    raise ValueError("FLEET_BUSY exhausted Console retries")


def check_pair(pair, before, after):
    check(len(pair) == 2 and any(retries == 0 for _, retries, _ in pair),
          "neither board admitted on first attempt")
    check(after > before, "no ingest progress during board reads")
    check(max(total for _, _, total in pair) < 60, "missed next refresh")


def over_limits(end, dense, large):
    # The range must divide into whole steps, or its alignment is refused before its age.
    closed = end//900*900
    return [
        (dict(start=stamp(end-121*60)), "limit exceeded for points: 121 requested, at most 120 allowed"),
        (dict(age=901), "maximum age must be positive and at most 15 minutes"),
        (dict(group=large), "group exceeds 1000 devices"),
        (dict(name=dense), "limit exceeded for candidate readings: 250001 requested, at most 250000 allowed"),
        (dict(start=stamp(closed-86400), end=stamp(closed), step=900),
         "fleet history requires closed endpoints and retained readings"),
    ]


def limits(request, end):
    # Probe each bound separately so an unrelated error cannot satisfy the gate.
    for change, reason in over_limits(end, dense, large):
        sent = time.perf_counter()
        reply = post(SERIES, {**request, **change})
        judge(reply, time.perf_counter()-sent, end, reason)
        print("refused:", reason)


def run(rounds):
    samples = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
        for i in range(rounds):
            if i:
                time.sleep(60)
            before = witness()
            end = int(time.time()//60)*60
            request = dict(group=group, name=name, unit=unit, start=stamp(end-7200),
                           end=stamp(end), step=60, age=900)
            start = threading.Barrier(2)
            jobs = [pool.submit(board, n, start, request, end) for n in (1, 2)]
            pair = [job.result() for job in jobs]
            after = witness()
            print(f"round={i+1} ingest_advance_s={after-before:.3f} slowest_board_s={max(p[2] for p in pair):.3f}")
            check_pair(pair, before, after)
            samples.extend(pair)
    busy = sum(n for _, n, _ in samples)
    mean = statistics.mean(s for s, _, _ in samples)
    print(f"reads={len(samples)} members=1000 points=120 member_points=120000 "
          f"busy={busy} mean_s={mean:.3f} worst_s={max(s for s, _, _ in samples):.3f}")
    print("100 serialized groups/minute estimate (<600 ms):", "within" if mean < .6 else "above")
    check(busy > 0, "no FLEET_BUSY observed; contention unverified")
    limits(request, end)


def self_test():
    end = 7200
    points = [dict(at=stamp(i*60), expected=1000, count=1000, partial=False,
                   stale=0, missing=0, statistics={"sum": 1000}) for i in range(1, 121)]
    good = {"data": {"fleetMeasurementSeries": {"points": points, "calculatedAt": stamp(end)}}}
    busy = {"data": {"fleetMeasurementSeries": None}, "errors": [{"extensions": {"code": "FLEET_BUSY"}}]}
    pair = [(.3, 0, .3), (.4, 1, .7)]
    check(judge(good, .3, end) == "ok" and judge(busy, .1, end) == "busy", "valid fixture")
    check_pair(pair, 1, 2)
    judge(dict(busy, errors=[{"message": "over"}]), .3, end, "over")
    for bad in [
        lambda: judge(good, 5.01, end),
        lambda: judge(good, .3, end, "over"),
        lambda: judge(dict(good, errors=busy["errors"]), .3, end),
        lambda: judge(dict(busy, errors=[{"message": "unavailable"}]), .3, end),
        lambda: check_pair(pair, 1, 1),
        lambda: check_pair(pair[1:]*2, 1, 2),
        lambda: judge(good, .3, end+60),
    ]:
        try:
            bad()
        except ValueError:
            continue
        raise ValueError("accepted bad evidence")
    for minute in range(2*86400, 2*86400+900, 60):
        old = over_limits(minute, "dense", "large")[-1][0]
        check(all(int(dt.datetime.fromisoformat(old[k].replace("Z", "+00:00")).timestamp()) % old["step"] == 0
                  for k in ("start", "end")), "the retention probe would be refused for its alignment")
    points[0]["expected"] = 999
    try:
        judge(good, .3, end)
    except ValueError:
        print("PASS self-test")
        return
    raise ValueError("accepted undersized group")


try:
    if sys.argv[1:] == ["--self-test"]:
        self_test()
    else:
        check(len(sys.argv) in (8, 9), "usage: URL GROUP NAME UNIT DENSE LARGE WITNESS [ROUNDS]")
        endpoint, group, name, unit, dense, large, device = sys.argv[1:8]
        url = urllib.parse.urlsplit(endpoint)
        check(url.scheme == "https" and url.hostname and not url.username, "use HTTPS GraphQL endpoint")
        bearer = os.environ.get("DC_HISTORY_BEARER", "").strip()
        check(bearer, "set DC_HISTORY_BEARER")
        count = int(sys.argv[8]) if len(sys.argv) == 9 else 3
        check(count >= 1, "need at least one pair")
        run(count)
        print("PASS")
except ValueError as err:
    sys.exit(f"FAIL: {err}")
except Exception as err:
    sys.exit("FAIL: request or response error: " + type(err).__name__)
PY
