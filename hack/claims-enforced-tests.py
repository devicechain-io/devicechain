#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Once control.Enforced is on, the affected modules' plain tests run twice.

With the claims_dormant tag they run the switched-off build, whole. On the shipped build they
run again, and only the tests in claims-enforced-tests.txt may fail. A listed test that passes,
or no longer exists, fails the check too, so the list can only shrink. While the constant is
off the two builds are the same one, and tests run once as before.
"""
from collections import defaultdict, deque
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
LIST = ROOT / "hack" / "claims-enforced-tests.txt"
MODULES = ("backend/core", "backend/services/command-delivery", "backend/services/device-management",
           "backend/services/event-processing", "backend/services/lwm2m-ingest",
           "backend/services/event-sources", "backend/services/outbound-connectors",
           "backend/services/sparkplug-ingest", "backend/services/update-management",
           "backend/services/user-management")
# Nothing that builds what is released may name the tag.
RELEASE = (".ko.yaml", ".github/workflows/release.yml", "deploy", "backend/broker/dc-nats-server/Dockerfile",
           "backend/k8s/Dockerfile", "backend/k8s/Makefile", "backend/cli/Makefile")
TAG = "claims_dormant"


def enforced(root=ROOT):
    text = (root / "backend/core/control/enforced.go").read_text(encoding="utf-8")
    found = re.findall(r"^const Enforced = (true|false)$", text, re.M)
    if len(found) != 1:
        raise SystemExit("enforced.go must declare `const Enforced = true` or `false` once")
    return found[0] == "true"


def release_uses(root=ROOT):
    out = []
    for name in RELEASE:
        path = root / name
        for file in sorted(path.rglob("*")) if path.is_dir() else [path]:
            if file.is_file() and TAG.encode() in file.read_bytes():
                out.append(str(file.relative_to(root)))
    return out


def entries(text):
    """<module> <package dir> <TestName> <cause>  # reason; cause needs-pg:<Wrapper> names its runner."""
    out = {}
    for number, line in enumerate(text.splitlines(), 1):
        if not line.strip() or line.startswith("#"):
            continue
        entry, mark, reason = line.partition("#")
        fields = entry.split()
        if len(fields) != 4 or not mark or not reason.strip():
            raise SystemExit(f"list line {number} needs: module package TestName cause # reason")
        key = tuple(fields[:3])
        if key in out or fields[0] not in MODULES:
            raise SystemExit(f"list line {number}: duplicate entry or unaffected module")
        out[key] = fields[3]
    return out


def body(directory, name):
    """The source of one top-level function among a package's test files, or None."""
    for file in sorted(directory.glob("*_test.go")):
        found = re.search(r"^func " + re.escape(name) + r"\(.*?^}", file.read_text(encoding="utf-8"), re.S | re.M)
        if found:
            return found.group(0)
    return None


def list_problems(listed, root=ROOT):
    out = []
    for (module, package, test), cause in listed.items():
        directory = root / module / package
        if body(directory, test) is None:
            out.append(f"{module} {package} {test}: no such test")
        if cause.startswith("needs-pg:"):
            wrapper = body(directory, cause.removeprefix("needs-pg:"))
            if wrapper is None or not re.search(r"\b" + re.escape(test) + r"\b", wrapper):
                out.append(f"{module} {package} {test}: {cause} does not run it")
    return out


def judge(module, output, listed):
    """Problems with one `go test -json` run of the shipped build."""
    want = {(p, t) for m, p, t in listed if m == module}
    results, packages, problems = {}, {}, []
    tails = defaultdict(lambda: deque(maxlen=200))
    for line in output.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        action, test = event.get("Action"), event.get("Test")
        name = event.get("Package", "")
        if action == "output" and event.get("Output", "").startswith("panic:"):
            problems.append(f"{name}: panic; the tests after it did not run")
        # The list judges top-level tests. Include their subtests' assertions in the same budget.
        if action == "output" and test:
            tails[name, test.split("/", 1)[0]].extend(event["Output"].splitlines())
        if action not in ("pass", "fail", "skip"):
            continue
        if not test:
            packages[name] = action
        elif "/" not in test:
            results[(name, test)] = action
            if action != "fail":
                tails.pop((name, test), None)
    if not packages:
        return ["no package result: examined nothing"]

    def listed_as(package, test):
        root_package = package.rsplit("/", 1)[-1].startswith("dc-")
        return next((k for k in want if k[1] == test and (package.endswith("/" + k[0]) or k[0] == "." and root_package)), None)

    for (package, test), action in sorted(results.items()):
        entry = listed_as(package, test)
        if action == "fail" and not entry:
            summary = f"{package} {test}: fails on the shipped build and is not listed"
            problems.append("\n".join([summary, *tails[package, test]]))
        if action == "pass" and entry:
            problems.append(f"{package} {test}: listed but passes; remove it from the list")
    for package, action in sorted(packages.items()):
        if action == "fail" and not any(p == package and a == "fail" for (p, _), a in results.items()):
            problems.append(f"{package}: failed outside any test")
    return problems


def self_test():
    def run(*events):
        return "\n".join(json.dumps(dict(zip(("Package", "Test", "Action", "Output"), e))) for e in events)

    listed = entries("backend/core control TestA off-build # why\n")
    listed = {("backend/core", "control", "TestA"): "off-build"} if listed else {}
    ok = run(("x/control", "TestA", "fail"), ("x/control", "TestB", "pass"), ("x/control", None, "fail"))
    assert judge("backend/core", ok, listed) == []
    assert judge("backend/core", ok, {})
    assert judge("backend/core", run(("x/control", "TestA", "pass"), ("x/control", None, "pass")), listed)
    assert judge("backend/core", run(("x/control", None, "fail")), listed)
    assert judge("backend/core", "", listed)
    failed = run(("x/control", "TestB", "output", "discard\n"),
                 ("x/control", "TestB/child", "output", "detail\n" * 199),
                 ("x/control", "TestA", "output", "listed\n"),
                 ("y/control", "TestB", "output", "other package\n"),
                 ("x/control", "TestB/child", "fail"),
                 ("x/control", "TestB", "output", "--- FAIL: TestB\n"),
                 ("x/control", "TestB", "fail"), ("x/control", None, "fail"),
                 ("y/control", "TestB", "fail"), ("y/control", None, "fail"))
    first, second = judge("backend/core", failed, listed)
    assert first.splitlines()[1:] == ["detail"] * 199 + ["--- FAIL: TestB"]
    assert second.splitlines()[1:] == ["other package"]
    assert list_problems(listed, ROOT), "a test that does not exist must be refused"
    print("claims-enforced self-test passed")


def main(argv):
    if argv == ["--self-test"]:
        self_test()
        return 0
    if len(argv) == 2 and argv[0] == "--twice":
        print("true" if argv[1] in MODULES and enforced() else "false")
        return 0
    listed = entries(LIST.read_text(encoding="utf-8"))
    if argv == ["--check"]:
        problems = [f"{f}: names {TAG}" for f in release_uses()] + list_problems(listed)
    elif len(argv) == 3 and argv[0] == "--judge":
        problems = judge(argv[1], Path(argv[2]).read_text(encoding="utf-8"), listed)
    else:
        raise SystemExit("usage: --self-test | --check | --twice MODULE | --judge MODULE OUTPUT")
    for problem in problems:
        print("ERROR: " + problem, file=sys.stderr)
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
