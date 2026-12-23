#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Compare package-qualified test inventories from the actual Go test binaries."""

import json
import os
import re
import runpy
import subprocess
import sys
from collections import Counter
from pathlib import Path


# The binary comparison below cannot see a package with no job at all.
# Reject new combinations until a job inventories and runs that package.
def routes(files):
    targets = {
        "backend/core/payloaddecode": "perf",
        "backend/core/messaging": "perf",
        "backend/services/device-management/model": "integration && perf",
        "backend/tools/migrationdiff": "integration && perf",
    }
    if not files:
        raise ValueError("empty perf inventory")
    for name in files:
        if name == "hack/cache_bypass_perf_test.go":
            continue
        path = Path(name)
        tag = targets.get(path.parent.as_posix())
        if not tag or f"//go:build {tag}" not in path.read_text(encoding="utf8").splitlines():
            raise ValueError(f"no perf job for {name}")


def check_routes():
    files = subprocess.check_output(
        ["git", "grep", "-lE", r"^//[[:space:]]*(go:build|[+]build)[[:space:]].*\bperf\b",
         "--", "*_test.go", ":(exclude)_legacy/"], text=True)
    routes(files.splitlines())


def inventory(tags, packages):
    if not packages:
        raise ValueError("empty package list")
    # check_output checks the producer even when it printed a plausible partial list.
    data = subprocess.check_output(
        ["go", "test", "-count=1", "-json", "-list", "^Test", "-tags", tags, *packages],
        text=True)
    tests, passed = set(), set()
    for line in data.splitlines():
        event = json.loads(line)
        pkg, action = event["Package"], event["Action"]
        if action == "fail" or not pkg:
            raise ValueError(f"invalid inventory event: {event}")
        if action == "pass" and not event.get("Test"):
            passed.add(pkg)
        if action == "output":
            name = event["Output"].strip()
            if re.fullmatch(r"Test\w*", name):
                tests.add((pkg, name))
    if not tests or passed != set(packages):
        raise ValueError(f"empty or incomplete {tags!r} inventory for {packages}: passed {passed}")
    return tests


def integration(packages, selected):
    if not selected:
        raise ValueError("empty integration selection")
    tagged = inventory("integration", packages)
    if selected - tagged:
        raise ValueError(f"missing from integration inventory: {sorted(selected - tagged)}")
    # Only query packages with omitted tests. Some packages exist only under the tag.
    omitted = tagged - selected
    if omitted:
        unit = inventory("", sorted({p for p, _ in omitted}))
        if omitted - unit:
            raise ValueError(f"neither selected nor in unit binaries: {sorted(omitted - unit)}")
    return tagged


DM_MODULE = "github.com/devicechain-io/dc-device-management"
DM_MODEL = DM_MODULE + "/model"
DM_PROCESSOR = DM_MODULE + "/processor"
# The two slowest measured tests from model-3. Use the slower of the archived
# PG16 and PG17 samples when choosing destinations (see dm-integration-timings.txt).
DM_MODEL_MOVES = {
    "TestFleetDriverPostgresThreeReplicasExactlyOnce2000": "processor",
    "TestSuppressionPostgresStampTransactionAndTimestampPrecision": "model-1",
}


def integration_matches(tagged, required):
    # The old -run expression matched top-level names across all selected packages.
    names = {name for _, name in required}
    return {(pkg, name) for pkg, name in tagged if name in names}


def check_partition(expected, shards):
    counts = Counter(pair for shard in shards.values() for pair in shard)
    missing = sorted(expected - counts.keys())
    extra = sorted(counts.keys() - expected)
    duplicates = sorted(pair for pair, count in counts.items() if count > 1)
    empty = sorted(name for name, pairs in shards.items() if not pairs)
    if missing or extra or duplicates or empty:
        raise ValueError(f"integration shard coverage: unassigned={missing}, extra={extra}, "
                         f"duplicate={duplicates}, empty={empty}")


def dm_shards(expected, weights):
    timed_shards = runpy.run_path(str(Path(__file__).with_name("ci-go-batch.py")))["bootstrap_shards"]
    models = [name for pkg, name in expected if pkg == DM_MODEL]
    model_shards = timed_shards(models, 3, weights)
    shards = {
        "rest": sorted(pair for pair in expected if pair[0] not in {DM_MODEL, DM_PROCESSOR}),
        "processor": sorted(pair for pair in expected if pair[0] == DM_PROCESSOR),
        **{f"model-{index}": [] for index in range(1, len(model_shards) + 1)},
    }
    # Apply the moves after dealing the model tests so they do not reshuffle the remainder.
    for index, names in enumerate(model_shards, 1):
        for name in sorted(names):
            shards[DM_MODEL_MOVES.get(name, f"model-{index}")].append((DM_MODEL, name))
    check_partition(expected, shards)
    return shards


def dm_shard(shard, packages, required):
    tagged = integration(packages, required)
    expected = integration_matches(tagged, required)
    timings = Path(__file__).with_name("dm-integration-timings.txt")
    weights = {name: int(ms) for name, ms in
               (line.split() for line in timings.read_text(encoding="utf-8").splitlines()
                if line and not line.startswith("#"))}
    shards = dm_shards(expected, weights)
    for pkg, name in shards[shard]:
        print(pkg, name)


ARTIFACT = re.compile(r"integration-receipt-(?P<run>[0-9]+)-(?P<job>integration(?:-pg17)?)-(?P<index>[0-9]+)-(?P<attempt>[0-9]+)")
DM_DIR = "backend/services/device-management"


def plan_integration_pg17(full, pg16, *, event, ref, base):
    """Validate the selected plan against independent workspace discovery and event scope."""
    if not isinstance(full, list) or not isinstance(pg16, list):
        raise ValueError("integration plans must be arrays")
    full_device = [leg for leg in full if leg["modules"] == DM_DIR]
    if not full_device:
        raise ValueError("workspace integration plan has no device-management legs")
    device = [leg for leg in pg16 if leg["modules"] == DM_DIR]
    # Selection adds cache_group. The device shards and their other fields must remain intact.
    ungrouped = [{k: v for k, v in leg.items() if k != "cache_group"} for leg in pg16]
    if device and [leg for leg in ungrouped if leg["modules"] == DM_DIR] != full_device:
        raise ValueError("PostgreSQL 16 integration plan omits or changes device-management shards")
    policy = runpy.run_path(str(Path(__file__).with_name("ci-postgres-scope.py")))
    scope = policy["postgres_scope"](event, ref, base)
    if scope == "cache-warm":
        if pg16:
            raise ValueError("main cache warm-up must plan no integration legs")
        return []
    if scope == "full" and ungrouped != full:
        raise ValueError(f"{event} requires the full PostgreSQL 16 integration plan")
    return [] if scope == "main-pr" else device


def verify_integration(root, full, pg16, pg17, **scope):
    """Require evidence for each planned assignment, even if the matrix reports success."""
    if pg17 != plan_integration_pg17(full, pg16, **scope):
        raise ValueError("PostgreSQL 17 integration plan differs from the required plan")
    expected = [(job, leg["name"], leg["modules"], leg.get("shard", ""))
                for job, plan in (("integration", pg16), ("integration-pg17", pg17)) for leg in plan]
    if len(expected) != len(set(expected)):
        raise ValueError("duplicate integration assignments")
    # download-artifact puts each artifact in its own directory named after it, EXCEPT when the
    # pattern matches exactly one artifact: that one is extracted straight into the path
    # (actions/download-artifact `artifacts.length === 1`). A PR that selects a single
    # integration leg therefore gets a flat file, so read both layouts.
    paths = sorted(root.rglob("integration-receipt.json"))
    nested = [p for p in paths if p.parent != root]
    if len(paths) != len(nested) and (nested or len(paths) > 1):
        raise ValueError("a flat integration receipt beside other receipts")
    run = os.environ.get("GITHUB_RUN_ID", "")
    found, seen = set(), set()
    for path in paths:
        data = json.loads(path.read_text(encoding="utf-8"))
        key = tuple(data[field] for field in ("job", "name", "modules", "shard"))
        attempt = 0  # a flat receipt names no attempt; it is the only one
        if path.parent != root:
            named = ARTIFACT.fullmatch(path.parent.name)
            if not named or (run and named["run"] != run):
                raise ValueError(f"integration receipt from another run or an unknown artifact: {path.parent.name}")
            if named["job"] != key[0]:
                raise ValueError(f"integration receipt job does not match its artifact: {key}")
            attempt = int(named["attempt"])
        if type(data["tests"]) is not int or data["tests"] < 1:
            raise ValueError(f"integration receipt ran no tests: {key}")
        # A successful earlier attempt can supply the receipt for a job not re-run, so the same
        # key may appear once per attempt; twice in one attempt is a defect.
        if (key, attempt) in seen:
            raise ValueError(f"duplicate integration receipt: {key}")
        seen.add((key, attempt))
        found.add(key)
    missing = sorted(set(expected) - found)
    extra = sorted(found - set(expected))
    if missing or extra:
        raise ValueError(f"integration receipts: missing={missing}, unexpected={extra}")
    if expected:
        print(f"ok: all {len(expected)} planned integration legs ran tests and passed")
    else:
        print("ok: this run planned no integration tests")


def perf(package, base, expected):
    # Compare the same package with and without perf. No unrelated package or
    # same-named unit test can stand in for a perf-only test.
    tagged = inventory((base + " perf").strip(), [package])
    plain = inventory(base, [package])
    actual = {name for _, name in tagged - plain}
    if not actual or actual != set(expected):
        raise ValueError(f"{package}: compiled perf tests {sorted(actual)}, expected {expected}")


def passes(expected):
    """Read a single-package perf run once, including the measured corpus."""
    if not expected:
        raise ValueError("empty perf manifest")
    passed, completed = set(), []
    measured = False
    native = "TestNativeCostsMatchMeasuredTime"
    for line in sys.stdin:
        event = json.loads(line)
        action, package, test = event["Action"], event["Package"], event.get("Test")
        if action in {"fail", "skip"} or not package:
            raise ValueError(f"unexpected {action} for {package} {test}")
        if action == "pass":
            if test:
                passed.add((package, test))
            else:
                completed.append(package)
        if test == native and action == "output" and re.search(
                r"declared +[0-9]+ +measured +[0-9]+ ns +=", event["Output"]):
            measured = package
    if len(completed) != 1:
        raise ValueError(f"expected one passing package, got {completed}")
    missing = [name for name in expected if (completed[0], name) not in passed]
    if missing:
        raise ValueError(f"expected perf tests did not pass: {missing}")
    if native in expected and measured != completed[0]:
        raise ValueError("no native measurement rows")
    print(f"ok: all {len(expected)} expected perf tests executed and passed")


if __name__ == "__main__":
    if sys.argv[1] == "passes":
        passes(sys.argv[2:])
    elif sys.argv[1] == "routes":
        check_routes()
    elif sys.argv[1] == "integration":
        integration(sys.argv[2:], {tuple(line.split()) for line in sys.stdin})
    elif sys.argv[1] == "dm-shard":
        dm_shard(sys.argv[2], sys.argv[3:], {tuple(line.split()) for line in sys.stdin})
    elif sys.argv[1] in {"plan-integration-pg17", "verify-integration"}:
        try:
            full = json.loads(os.environ["INTEGRATION_ALL"])
            pg16 = json.loads(os.environ["INTEGRATION_PLAN"])
            scope = dict(event=os.environ["GITHUB_EVENT_NAME"], ref=os.environ["GITHUB_REF"],
                         base=os.environ.get("GITHUB_BASE_REF", ""))
            if sys.argv[1] == "plan-integration-pg17":
                print(json.dumps(plan_integration_pg17(full, pg16, **scope), separators=(",", ":")))
            else:
                verify_integration(Path(sys.argv[2]), full, pg16,
                                   json.loads(os.environ["INTEGRATION_PG17_PLAN"]), **scope)
        except (KeyError, TypeError, ValueError, OSError) as error:
            sys.exit(f"::error::{error}")
    elif sys.argv[1] == "perf":
        perf(sys.argv[2], sys.argv[3], sys.argv[4:])
    else:
        sys.exit("expected integration, dm-shard, plan-integration-pg17, verify-integration, perf, passes or routes")
