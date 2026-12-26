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
the S9 outcome for that same release tag. It may also carry baseline_sites, the
mint sites dumped from the baseline's own source: K0 and K1 run every caller on
the baseline image, so those legs require the baseline's pairs, not HEAD's. A
pair HEAD added is still required on every leg whose callers run HEAD.
skew.k2_share_links == "refused" says K2's baseline identity has no share issuer:
K2 must then show the issue refused and no row written (its two workflows), and
mint no {share-link:read}, which is not required there.

Each leg also carries pod_inventory: the independent lifecycle watch and the
expected terminal scrape time for each surviving workload process.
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
# K2 with a baseline identity that has no share issuer: issuing is refused, writes no row, and
# never reaches the {share-link:read} mint.
SHARE_READ = ("dashboard-management", "share-link:read")
REFUSED_SHARE_WORKFLOWS = ("dash-share-link-identity-refused", "dash-share-link-no-row")
# Skew legs whose callers all run the baseline image.
BASELINE_CALLER_LEGS = {"K0", "K1-observe", "K1-enforce"}
SKEW_MODES = {
    "K0": "observe", "K1-observe": "observe", "K1-enforce": "enforce", "K2": "observe",
    "K3": "observe", "K4-fresh": "observe", "K4-refresh": "observe", "K4-enforce": "enforce",
}


# Clients a pod builds under a second name, whose series exist at zero from its start: the fleet OTA
# peer mints through the area-bound endpoint and only for a firmware rollout, which no leg here runs, and
# the readiness reader never mints. A mint under either name still fails.
SEEDED_CALLERS = {
    ("device-management", "fleet-ota"),
    ("user-management", "user-management-control-readiness"),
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


def process(sample):
    return sample["uid"], sample["started"], sample["restarts"], sample.get("container_id")


def pod_deltas(leg, gaps):
    """Yield the sample, interval start, family and counter changes per lifetime."""
    pods = {}
    born = {process(pod) for pod in leg.get("pod_inventory", {}).get("pods", []) if pod.get("born")}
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
                                 for caller, grant, result, count in sample["mints"]}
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
            changed = counters if (process(sample) in born or started >= leg["start"]) and restarts == 0 else {}
            pods[uid] = sample, {name: (at, values) for name, values in counters.items()}
            for name, values in changed.items():
                yield sample, started, name, values
            continue

        previous_sample, families = previous
        before, old_restarts = previous_sample["at"], previous_sample["restarts"]
        if at <= before or restarts < old_restarts:
            raise ValueError(f"duplicate sample or decreasing restart count on pod {uid}")
        reset = process(sample) != process(previous_sample) or any(
            values.get(key, 0) < count
            for name, values in counters.items() if name in families
            for key, count in families[name][1].items()
        )
        if reset:
            gaps.append(f"{leg['name']}: missing terminal sample before restart or counter reset on {uid}")
            families = {}
        for name, values in counters.items():
            if name in families or reset:
                since, baseline = families.get(name, (before, {}))
                yield sample, since, name, {key: count - baseline.get(key, 0) for key, count in values.items()}
            families[name] = at, values
        pods[uid] = sample, families


def inventory_gaps(leg, required):
    name = leg["name"]
    inventory = leg.get("pod_inventory", {})
    gaps = []
    if inventory.get("complete") is not True:
        gaps.append(f"{name}: incomplete pod lifecycle watch")
    samples = {(process(sample), sample["at"]): sample for sample in leg["samples"] if sample["area"] != "automation"}
    observed = {key for key, _ in samples}
    expected = set()
    for pod in inventory.get("pods", []):
        if pod["area"] == "automation":
            continue
        uid = pod["uid"]
        key = process(pod)
        expected.add(key)
        if key not in observed:
            gaps.append(f"{name}: unobserved pod lifetime {uid}")
        elif pod["retired"] or (key, pod.get("at")) not in samples:
            gaps.append(f"{name}: missing terminal sample for pod {uid}")
    for key in sorted(observed - expected, key=str):
        gaps.append(f"{name}: pod {key[0]} missing from lifecycle inventory")
    terminal = {}
    for (key, at), sample in sorted(samples.items(), key=lambda item: item[0][1]):
        terminal[key] = sample
    for sample in terminal.values():
        area, uid = sample["area"], sample["uid"]
        if area == "user-management" and "checks" not in sample:
            gaps.append(f"{name}: missing checks on terminal sample for pod {uid}")
        if area in required and set(sample.get("mint_totals", {})) != {"ok", "error"}:
            gaps.append(f"{name}: missing aggregate mint counters on terminal sample for pod {uid}")
    return gaps


def judge_exercise(leg, required, skew):
    """Validate leg-specific evidence and select which caller metrics to judge."""
    name, strategy = leg["name"], leg["strategy"]
    fails, gaps = [], []
    legacy_callers = name in BASELINE_CALLER_LEGS and not skew["baseline_has_grants"]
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
    pairs = [] if strategy == "overlap" else [
        pair for pair in required if not legacy_callers or pair[0] == "user-management"]
    return fails, gaps, pairs, legacy_identity


def judge_leg(leg, required, skew, attribution, fresh, activity):
    name, mode = leg["name"], leg["mode"]
    if mode not in {"observe", "enforce"}:
        raise ValueError(f"{name}: invalid expected mode {mode!r}")
    fails, gaps = [], []
    strategy = leg.get("strategy")
    pair_requirements, legacy_identity = required, False
    if strategy:
        fails, gaps, pair_requirements, legacy_identity = judge_exercise(leg, required, skew)
    share_refused = name == "K2" and skew.get("k2_share_links") == "refused"
    if share_refused:
        pair_requirements = [pair for pair in pair_requirements if pair != SHARE_READ]
        for workflow in REFUSED_SHARE_WORKFLOWS:
            if workflow not in leg["workflows"]:
                fails.append(f"{name}: no {workflow} outcome while the identity has no share issuer")
    gaps.extend(inventory_gaps(leg, {caller for caller, _ in required} if strategy != "probes" else set()))
    refreshing = name in {"refresh", "K4-refresh"}
    refresh_coverage = set()
    if refreshing:
        areas = {caller for caller, _ in required} | {"user-management"}
        for sample in leg["samples"]:
            if sample["area"] in areas and process(sample) not in fresh["processes"]:
                gaps.append(f"{name}: process {sample['uid']} was not present at the end of the fresh leg")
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
    for sample in leg["samples"]:
        if sample["area"] != "automation":
            for caller in sorted({row[0] for row in sample.get("mints", []) if row[0] != sample["area"] and
                                  (row[-1] > 0 or (sample["area"], row[0]) not in SEEDED_CALLERS)}):
                fails.append(f"{name}: mint subject {caller} on {sample['area']} pod {sample['uid']}")

    plants = sorted(leg.get("plants", []), key=lambda plant: plant["start"])
    end = leg["start"]
    for plant in plants:
        if (plant["start"] < end or plant["end"] <= plant["start"] or plant["verdict"] == WITHIN
                or type(plant["count"]) is not int or plant["count"] <= 0):
            raise ValueError(f"{name}: invalid or overlapping plant slot: {plant}")
        end = plant["end"]
    remaining = [plant["count"] for plant in plants]

    mints, totals, checks, unexpected = Counter(), Counter(), Counter(), Counter()
    forbidden = Counter()
    by_image = {"mints": Counter(), "checks": Counter()}
    grant_by_process, total_by_process = Counter(), Counter()
    for sample, before, family, delta in pod_deltas(leg, gaps):
        at = sample["at"]
        if family == "mints":
            mints.update(delta)
            for (caller, grant, result), count in delta.items():
                key = process(sample)
                grant_by_process[key, result] += count
                if result == "ok" and count > 0:
                    activity.add((key, caller, grant))
                    if (key, caller, grant) in fresh["mints"] and key in fresh["processes"]:
                        refresh_coverage.add((caller, grant))
        elif family == "totals":
            totals.update(delta)
            for (_, result), count in delta.items():
                total_by_process[process(sample), result] += count
        elif family == "forbidden":
            forbidden[sample["area"]] += delta[()]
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

    if strategy:
        attribution[name] = {bucket: [[*key, count] for key, count in sorted(counts.items())]
                             for bucket, counts in by_image.items()}
    if strategy == "overlap":
        old, new = leg["baseline_images"], leg["head_images"]
        for sample in leg["samples"]:
            area, image = sample["area"], sample.get("image")
            if area not in old:
                continue
            if image not in {old[area], new[area]} or old[area] == new[area]:
                fails.append(f"{name}: unexpected rollout image {image!r} for {area}")
        cross_version = []
        for caller in sorted(old.keys() - {"user-management"}):
            issued_total = sum(by_image["mints"][version[caller], caller, "ok"] for version in (old, new))
            checked_total = sum(by_image["checks"][version["user-management"], caller, WITHIN] for version in (old, new))
            if issued_total != checked_total:
                continue
            for source, other in ((old, new), (new, old)):
                issued = by_image["mints"][source[caller], caller, "ok"]
                checked_here = by_image["checks"][source["user-management"], caller, WITHIN]
                # Even if every same-version check served this caller image, the excess
                # must have reached the other issuer. Per-caller conservation is checked below.
                if issued > checked_here:
                    cross_version.append([caller, source[caller], other["user-management"], issued - checked_here])
        attribution[name]["cross_version"] = cross_version
        if not cross_version:
            gaps.append(f"{name}: no cross-version mint proven by caller and issuer image counts")

    if strategy == "probes" and any(remaining):
        gaps.append(f"{name}: missing expected {plants[0]['verdict']} check in probe slot")

    for (caller, verdict), count in sorted(unexpected.items()):
        if count > 0:
            fails.append(f"{name}: {verdict} for {caller}: {count} unplanted check(s)")
    for (caller, grant, result), count in sorted(mints.items()):
        if result != "ok" and count > 0:
            fails.append(f"{name}: {describe((caller, grant))} mint error: {count} ({result})")
    for (caller, result), count in sorted(totals.items()):
        if result != "ok" and count > 0:
            fails.append(f"{name}: {caller} aggregate mint error: {count} ({result})")
    grant_processes = {process(s) for s in leg["samples"] if "mints" in s and s["area"] != "automation"}
    results = sorted({result for _, result in grant_by_process.keys() | total_by_process.keys()})
    for key in sorted(grant_processes, key=str):
        for result in results:
            if grant_by_process[key, result] != total_by_process[key, result]:
                gaps.append(f"{name}: aggregate and per-grant {result} mints differ on {key[0]}")
    if share_refused and mints[(*SHARE_READ, "ok")] > 0:
        fails.append(f"{name}: {describe(SHARE_READ)} minted {mints[(*SHARE_READ, 'ok')]} while the identity "
                     "has no share issuer: issuing must be refused before it")
    for caller, grant in pair_requirements:
        if mints[caller, grant, "ok"] == 0:
            gaps.append(f"{name}: {describe((caller, grant))} has no successful mint")
        elif refreshing and (caller, grant) not in refresh_coverage:
            gaps.append(f"{name}: {describe((caller, grant))} has no fresh mint from the same process")
    caller_requirements = [] if strategy in {"probes", "overlap"} else required
    for caller in sorted({caller for caller, _ in caller_requirements}):
        if checks[caller, WITHIN] == 0:
            gaps.append(f"{name}: {caller} has no within_ceiling check")

    issued = Counter({caller: count for (caller, result), count in totals.items() if result == "ok"})
    issued.update({caller: sum(plant["count"] for plant in plants if plant["caller"] == caller)
                   for caller in {plant["caller"] for plant in plants}})
    if mode == "enforce":
        issued.update(forbidden)
    mint_count = issued.total()
    check_count = sum(checks.values())
    if mint_count != check_count:
        gaps.append(f"{name}: conservation mismatch: mints={mint_count}, checks={check_count}")
    for caller in sorted(issued.keys() | {caller for caller, _ in checks}):
        checked = sum(count for (area, _), count in checks.items() if area == caller)
        if issued[caller] != checked:
            gaps.append(f"{name}: {caller} conservation mismatch: mints={issued[caller]}, checks={checked}")
    return fails, gaps


def leg_requirements(name, required, baseline_required):
    if baseline_required is None:
        return required
    callers = baseline_required if name in BASELINE_CALLER_LEGS else required
    identity = baseline_required if name in {"K0", "K2"} else required
    return ([pair for pair in callers if pair[0] != "user-management"]
            + [pair for pair in identity if pair[0] == "user-management"])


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
        baseline_required = None
        if "baseline_sites" in skew:
            baseline_pairs = {(site["caller"], site["grant"]) for site in skew["baseline_sites"]}
            baseline_required, _ = requirements(skew["baseline_sites"], [
                entry for entry in skew.get("baseline_exemptions", exemptions)
                if (entry["caller"], entry["grant"]) in baseline_pairs])
        seen = set()
        activity = {}
        empty_fresh = {"mints": set(), "processes": set()}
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
            fresh_name = {"refresh": "fresh", "K4-refresh": "K4-fresh"}.get(name)
            fresh = activity.get(fresh_name, empty_fresh)
            mints = set()
            leg_required = leg_requirements(name, required, baseline_required)
            leg_fails, leg_gaps = judge_leg(leg, leg_required, skew, attribution, fresh, mints)
            activity[name] = {"mints": mints, "processes": {
                process(pod) for pod in leg.get("pod_inventory", {}).get("pods", []) if not pod["retired"]
            }}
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
