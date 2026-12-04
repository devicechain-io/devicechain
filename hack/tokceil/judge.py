#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Judge normalized service-token telemetry. No cluster or filesystem access in judge().

A record has legs with name, mode, start, workflow outcomes, and pod samples. Times
are numeric timestamps on the same clock. A sample identifies its pod by uid and
area and carries at, started, restarts, and optionally image. Its mints are
[caller, grant, result, value] rows. User-management samples carry a mode and
[caller, verdict, value] checks as well. Missing counter families are omitted.
An optional cumulative forbidden counter records caller responses known to be
HTTP 403. The svcclient grant metric alone cannot identify their HTTP status.

Direct mint probes are declared at leg level in plants with start, end, caller,
verdict, and count. Take boundary scrapes so a check delta can be attributed to
the slot. required_legs defaults to fresh and refresh. A fresh-only enforce run
or a soak can name its own required legs.
"""

import argparse
import json
from collections import Counter
from pathlib import Path


WITHIN = "within_ceiling"


def describe(pair):
    caller, grant = pair
    return f"{caller} {{{grant}}}"


def requirements(sites, exemptions):
    kinds = {}
    for site in sites:
        kinds.setdefault((site["caller"], site["grant"]), set()).add(site["kind"])
    if not kinds:
        raise ValueError("mint site dump is empty")
    accepted = {}
    for entry in exemptions:
        pair = entry["caller"], entry["grant"]
        label = f"mint exemption for {describe(pair)}"
        if pair not in kinds:
            raise ValueError(f"{label}: no mint site")
        if kinds[pair] != {"area"}:
            raise ValueError(f"{label}: drivable via a non-dead-letter site")
        if pair in accepted:
            raise ValueError(f"{label}: duplicate exemption")
        if entry["class"] not in {"static-unreachable", "failure-only"} or not entry["reason"].strip():
            raise ValueError(f"{label}: invalid class or empty reason")
        accepted[pair] = dict(entry)
    return sorted(kinds.keys() - accepted.keys()), [accepted[pair] for pair in sorted(accepted)]


def pod_deltas(leg):
    """Yield (interval start, interval end, changed counters) per pod sample."""
    pods = {}
    for sample in sorted(leg["samples"], key=lambda item: (item["at"], item["uid"])):
        at, uid = sample["at"], sample["uid"]
        started, restarts = sample["started"], sample["restarts"]
        if at < leg["start"] or started > at or restarts < 0:
            raise ValueError(f"invalid sample timing or restart count on pod {uid}")
        if sample["area"] == "automation":
            continue  # The area-bound endpoint does not participate in shared-secret checks.
        counters = {}
        if "mints" in sample:
            counters["mints"] = {(caller, grant, result): count
                                 for caller, grant, result, count in sample["mints"]
                                 if caller != "automation"}
        if sample["area"] == "user-management" and "checks" in sample:
            counters["checks"] = {(caller, verdict): count for caller, verdict, count in sample["checks"]}
        if "forbidden" in sample:
            counters["forbidden"] = {(): sample["forbidden"]}
        if any(type(count) is not int or count < 0 for family in counters.values() for count in family.values()):
            raise ValueError(f"invalid counter value on pod {uid}")

        previous = pods.get(uid)
        if previous is None:
            changed = counters if started >= leg["start"] and restarts == 0 else {}
            pods[uid] = at, restarts, {name: (at, values) for name, values in counters.items()}
            for name, values in changed.items():
                yield started, at, name, values
            continue

        before, old_restarts, families = previous
        if at <= before or restarts < old_restarts:
            raise ValueError(f"duplicate sample or decreasing restart count on pod {uid}")
        reset = restarts != old_restarts or any(
            count < families[name][1].get(key, 0)
            for name, values in counters.items() if name in families
            for key, count in values.items()
        )
        if reset:
            families = {}
        for name, values in counters.items():
            if name in families or reset:
                since, baseline = families.get(name, (before, {}))
                yield since, at, name, {key: count - baseline.get(key, 0) for key, count in values.items()}
            families[name] = at, values
        pods[uid] = at, restarts, families


def judge_leg(leg, required):
    name, mode = leg["name"], leg["mode"]
    if mode not in {"observe", "enforce"}:
        raise ValueError(f"{name}: invalid expected mode {mode!r}")
    fails, gaps = [], []
    for workflow, passed in sorted(leg["workflows"].items()):
        if passed is not True:
            fails.append(f"{name}: workflow failed: {workflow}")
    um_samples = [sample for sample in leg["samples"] if sample["area"] == "user-management"]
    for sample in um_samples:
        actual = sample.get("mode")
        if actual != mode:
            fails.append(f"{name}: mode on pod {sample['uid']} at {sample['at']} is {actual!r}, expected {mode!r}")
    if not um_samples:
        gaps.append(f"{name}: no user-management samples")

    plants = sorted(leg.get("plants", []), key=lambda plant: plant["start"])
    end = leg["start"]
    for plant in plants:
        if (plant["start"] < end or plant["end"] <= plant["start"] or plant["verdict"] == WITHIN
                or type(plant["count"]) is not int or plant["count"] <= 0):
            raise ValueError(f"{name}: invalid or overlapping plant slot: {plant}")
        end = plant["end"]
    remaining = [plant["count"] for plant in plants]

    mints, checks, unexpected = Counter(), Counter(), Counter()
    forbidden = 0
    for before, at, family, delta in pod_deltas(leg):
        if family == "mints":
            mints.update(delta)
        elif family == "forbidden":
            forbidden += delta[()]
        else:
            checks.update(delta)
            for (caller, verdict), count in delta.items():
                if verdict != WITHIN and count > 0:
                    for index, plant in enumerate(plants):
                        if (plant["caller"] == caller and plant["verdict"] == verdict
                                and plant["start"] <= before and at <= plant["end"]):
                            tagged = min(count, remaining[index])
                            count -= tagged
                            remaining[index] -= tagged
                    unexpected[caller, verdict] += count

    for (caller, verdict), count in sorted(unexpected.items()):
        if count > 0:
            fails.append(f"{name}: {verdict} for {caller}: {count} unplanted check(s)")
    for (caller, grant, result), count in sorted(mints.items()):
        if result != "ok" and count > 0:
            fails.append(f"{name}: {describe((caller, grant))} mint error: {count} ({result})")
    for caller, grant in required:
        if mints[caller, grant, "ok"] == 0:
            gaps.append(f"{name}: {describe((caller, grant))} has no successful mint")
    for caller in sorted({caller for caller, _ in required}):
        if checks[caller, WITHIN] == 0:
            gaps.append(f"{name}: {caller} has no within_ceiling check")

    mint_count = sum(count for (_, _, result), count in mints.items() if result == "ok")
    mint_count += sum(plant["count"] for plant in plants)
    if mode == "enforce":
        mint_count += forbidden
    check_count = sum(checks.values())
    if mint_count != check_count:
        gaps.append(f"{name}: conservation mismatch: mints={mint_count}, checks={check_count}")
    return fails, gaps


def judge(samples, mint_sites, exemptions):
    """Return a verdict, reasons, and the accepted exemptions without mutating inputs."""
    accepted = []
    try:
        required, accepted = requirements(mint_sites, exemptions)
        expected = samples.get("required_legs", ["fresh", "refresh"])
        if not expected:
            raise ValueError("required_legs is empty")
        fails, gaps = [], []
        seen = set()
        for leg in samples["legs"]:
            name = leg["name"]
            if name in seen:
                raise ValueError(f"duplicate leg {name}")
            seen.add(name)
            leg_fails, leg_gaps = judge_leg(leg, required)
            fails.extend(leg_fails)
            gaps.extend(leg_gaps)
        gaps.extend(f"missing required leg {name}" for name in sorted(set(expected) - seen))
    except (KeyError, TypeError, ValueError) as exc:
        return {"verdict": "FAIL", "reasons": [f"invalid record: {exc}"], "exemptions": accepted}
    return {"verdict": "FAIL" if fails else "GAP" if gaps else "PASS",
            "reasons": fails + gaps, "exemptions": accepted}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("samples", type=Path)
    parser.add_argument("mint_sites", type=Path)
    parser.add_argument("exemptions", type=Path, nargs="?", default=Path(__file__).with_name("exempt.json"))
    args = parser.parse_args()
    try:
        result = judge(*(json.loads(path.read_text(encoding="utf-8"))
                         for path in (args.samples, args.mint_sites, args.exemptions)))
    except (OSError, ValueError) as exc:
        result = {"verdict": "FAIL", "reasons": [str(exc)], "exemptions": []}
    print(json.dumps(result, indent=2))
    return {"PASS": 0, "FAIL": 1, "GAP": 2}[result["verdict"]]


if __name__ == "__main__":
    raise SystemExit(main())
