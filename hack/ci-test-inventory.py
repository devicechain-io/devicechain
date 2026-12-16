#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Compare package-qualified test inventories from the actual Go test binaries."""

import json
import re
import subprocess
import sys
from pathlib import Path


# The binary comparison below cannot see a package with no job at all.
# Reject new combinations until a job inventories and runs that package.
def routes(files):
    targets = {
        "backend/core/payloaddecode": "perf",
        "backend/core/messaging": "perf",
        "backend/services/device-management/model": "integration && perf",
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
    elif sys.argv[1] == "perf":
        perf(sys.argv[2], sys.argv[3], sys.argv[4:])
    else:
        sys.exit("expected integration or perf")
