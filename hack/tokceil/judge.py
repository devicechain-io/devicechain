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

The exercise adds pinned, overlap and probe records. Image references are taken
from the pod specs. Skew metadata states the baseline's metric capabilities and
the S9 outcome for that same release tag.
"""

import argparse
import json
from collections import Counter
from pathlib import Path


WITHIN = "within_ceiling"
REFUSAL_CODE = "SERVICE_TOKEN_CEILING_VIOLATION"
PROBES = {
    "N1": ("event-sources", "over_ceiling"),
    "N2": ("device-state", "wildcard"),
    "N3": ("other", "unknown_caller"),
}
SKEW_MODES = {
    "K0": "observe", "K1-observe": "observe", "K1-enforce": "enforce", "K2": "observe",
    "K3": "observe", "K4-fresh": "observe", "K4-refresh": "observe", "K4-enforce": "enforce",
}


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
    """Yield the sample, interval start, family and counter changes per lifetime."""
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
        if "mint_totals" in sample:
            counters["totals"] = {(sample["area"], result): count
                                  for result, count in sample["mint_totals"].items()}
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
                yield sample, started, name, values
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
                yield sample, since, name, {key: count - baseline.get(key, 0) for key, count in values.items()}
            families[name] = at, values
        pods[uid] = at, restarts, families


def judge_exercise(leg, required, skew):
    """Validate leg-specific evidence and select which caller metrics to judge."""
    name, strategy = leg["name"], leg["strategy"]
    fails, gaps = [], []
    legacy_callers = name in {"K0", "K1-observe", "K1-enforce"} and not skew["baseline_has_grants"]
    legacy_identity = name in {"K0", "K2"} and not skew["baseline_has_mode"]
    if strategy == "probes":
        probe = "N1" if name == "N7" else name
        if probe not in PROBES or leg["mode"] != ("observe" if name == "N7" else "enforce"):
            raise ValueError(f"{name}: invalid enforce probe leg")
        plants = leg["plants"]
        if len(plants) != 1 or (plants[0]["caller"], plants[0]["verdict"]) != PROBES[probe] or plants[0]["count"] != 1:
            raise ValueError(f"{name}: incorrect probe slot")
        if leg.get("response") != {"status": 403, "code": REFUSAL_CODE, "token_present": False}:
            fails.append(f"{name}: expected HTTP 403 {REFUSAL_CODE} without a token")
        return fails, gaps, [], False

    callers = {caller for caller, _ in required}
    samples = leg["samples"]
    if strategy == "pinned":
        if not leg["workflows"]:
            gaps.append(f"{name}: no workflow evidence")
        images = leg["caller_images"] | {"user-management": leg["identity_image"]}
        for area in callers | {"user-management"}:
            if not any(sample["area"] == area for sample in samples):
                gaps.append(f"{name}: no pod samples for {area}")
        for sample in samples:
            area = sample["area"]
            if area in images and sample.get("image") != images[area]:
                fails.append(f"{name}: {area} image {sample.get('image')!r}, expected {images[area]}")
        if name == "K4-refresh":
            restarts = {}
            for sample in samples:
                uid = sample["uid"]
                if sample["area"] in images and (
                    sample["started"] >= leg["start"] or restarts.setdefault(uid, sample["restarts"]) != sample["restarts"]
                ):
                    fails.append(f"{name}: pod replaced or restarted: {uid}")
        if name == "K2":
            config = leg.get("identity_config", {})
            if not config.get("head") or config["head"] != config.get("baseline"):
                fails.append(f"{name}: no Ready baseline identity on the HEAD configuration")
        if name in {"K1-observe", "K1-enforce", "K2"} and len({
                sample["uid"] for sample in samples if sample["area"] == "user-management"}) != 1:
            gaps.append(f"{name}: expected one serving user-management pod")
    elif strategy == "overlap":
        if name != "K3" or leg["mode"] != "observe":
            raise ValueError(f"{name}: invalid overlap leg")
    else:
        raise ValueError(f"{name}: unknown exercise strategy {strategy!r}")

    for sample in samples:
        if sample["area"] in callers and set(sample.get("mint_totals", {})) != {"ok", "error"}:
            gaps.append(f"{name}: missing aggregate mint counters on {sample['uid']}")
    return fails, gaps, [] if legacy_callers or strategy == "overlap" else required, legacy_identity


def judge_leg(leg, required, skew, attribution):
    name, mode = leg["name"], leg["mode"]
    if mode not in {"observe", "enforce"}:
        raise ValueError(f"{name}: invalid expected mode {mode!r}")
    fails, gaps = [], []
    strategy = leg.get("strategy")
    pair_requirements, legacy_identity = required, False
    if strategy:
        fails, gaps, pair_requirements, legacy_identity = judge_exercise(leg, required, skew)
    for workflow, passed in sorted(leg["workflows"].items()):
        if passed is not True:
            fails.append(f"{name}: workflow failed: {workflow}")
    um_samples = [sample for sample in leg["samples"] if sample["area"] == "user-management"]
    for sample in um_samples:
        actual = sample.get("mode")
        old_overlap = (strategy == "overlap" and sample.get("image") == leg["baseline_images"]["user-management"]
                       and not skew["baseline_has_mode"])
        expected_mode = None if legacy_identity or old_overlap else mode
        if actual != expected_mode:
            fails.append(f"{name}: mode on pod {sample['uid']} at {sample['at']} is {actual!r}, expected {expected_mode!r}")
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

    mints, totals, checks, unexpected = Counter(), Counter(), Counter(), Counter()
    forbidden = 0
    by_image = {"mints": Counter(), "checks": Counter()}
    overlap_activity = set()
    for sample, before, family, delta in pod_deltas(leg):
        at = sample["at"]
        if family == "mints":
            mints.update(delta)
        elif family == "totals":
            totals.update(delta)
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
        if strategy and family in {"checks", "totals"}:
            for (caller, result), count in delta.items():
                if count:
                    bucket = "mints" if family == "totals" else "checks"
                    by_image[bucket][sample.get("image", ""), caller, result] += count
                    if family == "checks":
                        overlap_activity.add(at)

    if strategy:
        attribution[name] = {bucket: [[*key, count] for key, count in sorted(counts.items())]
                             for bucket, counts in by_image.items()}
    if strategy == "overlap":
        old, new = leg["baseline_images"], leg["head_images"]
        versions_by_time = {}
        for sample in leg["samples"]:
            area, image = sample["area"], sample.get("image")
            if area not in old:
                continue
            if image not in {old[area], new[area]} or old[area] == new[area]:
                fails.append(f"{name}: unexpected rollout image {image!r} for {area}")
            else:
                versions_by_time.setdefault(sample["at"], set()).add("old" if image == old[area] else "new")
        if not any(versions_by_time.get(at) == {"old", "new"} for at in overlap_activity):
            gaps.append(f"{name}: no mint check sampled during mixed-version rollout")

    if strategy == "probes" and any(remaining):
        gaps.append(f"{name}: missing expected {plants[0]['verdict']} check in probe slot")

    for (caller, verdict), count in sorted(unexpected.items()):
        if count > 0:
            fails.append(f"{name}: {verdict} for {caller}: {count} unplanted check(s)")
    for (caller, grant, result), count in sorted(mints.items()):
        if result != "ok" and count > 0:
            fails.append(f"{name}: {describe((caller, grant))} mint error: {count} ({result})")
    if strategy:
        for (caller, result), count in sorted(totals.items()):
            if result != "ok" and count > 0:
                fails.append(f"{name}: {caller} aggregate mint error: {count} ({result})")
    for caller, grant in pair_requirements:
        if mints[caller, grant, "ok"] == 0:
            gaps.append(f"{name}: {describe((caller, grant))} has no successful mint")
    caller_requirements = [] if strategy in {"probes", "overlap"} else required
    for caller in sorted({caller for caller, _ in caller_requirements}):
        if checks[caller, WITHIN] == 0:
            gaps.append(f"{name}: {caller} has no within_ceiling check")

    mint_count = (sum(count for (_, result), count in totals.items() if result == "ok") if strategy
                  else sum(count for (_, _, result), count in mints.items() if result == "ok"))
    mint_count += sum(plant["count"] for plant in plants)
    if mode == "enforce":
        mint_count += forbidden
    check_count = sum(checks.values())
    if mint_count != check_count:
        gaps.append(f"{name}: conservation mismatch: mints={mint_count}, checks={check_count}")
    if strategy and strategy != "probes":
        for caller in sorted({caller for caller, _ in totals} | {caller for caller, _ in checks}):
            checked = sum(count for (area, _), count in checks.items() if area == caller)
            issued = totals[caller, "ok"]
            if issued != checked:
                gaps.append(f"{name}: {caller} conservation mismatch: mints={issued}, checks={checked}")
    return fails, gaps


def judge(samples, mint_sites, exemptions):
    """Return a verdict, reasons, and the accepted exemptions without mutating inputs."""
    accepted = []
    notes, attribution = [], {}
    try:
        required, accepted = requirements(mint_sites, exemptions)
        expected = samples.get("required_legs", ["fresh", "refresh"])
        if not expected:
            raise ValueError("required_legs is empty")
        fails, gaps = [], []
        skew = samples.get("skew", {})
        seen = set()
        for leg in samples["legs"]:
            name = leg["name"]
            if name in seen:
                raise ValueError(f"duplicate leg {name}")
            seen.add(name)
            if name in SKEW_MODES:
                strategy = "overlap" if name == "K3" else "pinned"
                if leg.get("strategy") != strategy or leg["mode"] != SKEW_MODES[name]:
                    raise ValueError(f"{name}: wrong strategy or mode for skew leg")
            if name in {"K1-observe", "K1-enforce"}:
                baseline = skew["baseline"]
                if skew.get("s9") != {"baseline": baseline, "verdict": "PASS"}:
                    gaps.append(f"{name}: requires S9 PASS for {baseline}")
                if not skew["baseline_has_grants"] and not notes:
                    notes.append(f"K1 per-grant coverage for {baseline} callers is delegated to S9. "
                                 "Live checks use caller totals and user-management verdicts.")
            leg_fails, leg_gaps = judge_leg(leg, required, skew, attribution)
            fails.extend(leg_fails)
            gaps.extend(leg_gaps)
        gaps.extend(f"missing required leg {name}" for name in sorted(set(expected) - seen))
    except (KeyError, TypeError, ValueError) as exc:
        return {"verdict": "FAIL", "reasons": [f"invalid record: {exc}"], "exemptions": accepted}
    return {"verdict": "FAIL" if fails else "GAP" if gaps else "PASS",
            "reasons": fails + gaps, "exemptions": accepted, "notes": notes, "attribution": attribution}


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
