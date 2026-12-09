#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Every hack/check-*.sh|py guard CI invokes must be run by hack/pre-pr.sh, or be listed
in pre-pr.sh's EXCLUDED_GUARDS block with a reason.

hack/pre-pr.sh is the local gate a lane runs before pushing. A guard CI runs that it does
not is a failure that surfaces only AFTER the push (check-credential-compare.sh was one).
This reads .github/workflows/*.yml and hack/pre-pr.sh and fails when:

  - CI invokes a guard that pre-pr.sh neither runs nor excludes;
  - an exclusion has no reason, names a guard CI no longer invokes, or names a guard
    pre-pr.sh also runs (the exclusion is then stale and hides nothing).

  hack/check-pre-pr-coverage.py              check this tree
  hack/check-pre-pr-coverage.py --self-test  plant each defect in memory, prove it goes red
"""
import glob
import os
import re
import sys

GUARD = re.compile(r"hack/(check-[A-Za-z0-9_.-]*?\.(?:sh|py))(?![A-Za-z0-9_.-])")
BLOCK = re.compile(r"^EXCLUDED_GUARDS=\$\(\s*cat <<'EOF'\n(.*?)^EOF\n\)", re.S | re.M)


def code_lines(text):
    """Lines that are not whole-line comments (a guard named in prose is not an invocation)."""
    return [l for l in text.splitlines() if not l.lstrip().startswith("#")]


def ci_guards(workflows):
    found = set()
    for text in workflows:
        for line in code_lines(text):
            found.update(GUARD.findall(line))
    return found


def parse_prepr(text):
    """-> (guards pre-pr.sh runs, {excluded guard: reason}, errors)"""
    errors = []
    m = BLOCK.search(text)
    if not m:
        return set(), {}, ["hack/pre-pr.sh has no EXCLUDED_GUARDS=$(cat <<'EOF' ... EOF) block"]
    excluded = {}
    for line in m.group(1).splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        name, _, reason = line.partition("|")
        name, reason = name.strip(), reason.strip()
        if not GUARD.fullmatch("hack/" + name):
            errors.append("EXCLUDED_GUARDS: %r is not a check-*.sh|py name" % name)
        elif not reason:
            errors.append("EXCLUDED_GUARDS: %s has no reason" % name)
        else:
            excluded[name] = reason
    runs = set()
    for line in code_lines(text[: m.start()] + text[m.end():]):
        runs.update(GUARD.findall(line))
    return runs, excluded, errors


def judge(ci, prepr_text):
    runs, excluded, errors = parse_prepr(prepr_text)
    for g in sorted(ci - runs - set(excluded)):
        errors.append("CI invokes hack/%s but pre-pr.sh neither runs it nor lists it in EXCLUDED_GUARDS" % g)
    for g in sorted(set(excluded) - ci):
        errors.append("EXCLUDED_GUARDS lists %s but no workflow invokes it (stale)" % g)
    for g in sorted(set(excluded) & runs):
        errors.append("EXCLUDED_GUARDS lists %s but pre-pr.sh also runs it (stale)" % g)
    return errors


def read(path):
    with open(path, encoding="utf-8", newline="") as f:
        return f.read()


def self_test(ci, prepr_text):
    bad = 0

    def expect(label, errors, needle):
        nonlocal bad
        if any(needle in e for e in errors):
            print("self-test: ok   red on: " + label)
        else:
            print("self-test: BAD  stayed green on: " + label)
            bad = 1

    if judge(ci, prepr_text):
        print("self-test: BAD  the clean tree is not green:")
        for e in judge(ci, prepr_text):
            print("  " + e)
        return 1
    print("self-test: ok   clean tree is green")
    expect("a CI guard pre-pr.sh knows nothing of", judge(ci | {"check-planted-guard.sh"}, prepr_text),
           "check-planted-guard.sh but pre-pr.sh neither")
    runs, excluded, _ = parse_prepr(prepr_text)
    if excluded:
        g = sorted(excluded)[0]
        expect("an exclusion with its reason removed",
               judge(ci, re.sub(r"^" + re.escape(g) + r"\|.*$", g + "|", prepr_text, flags=re.M)), "has no reason")
        expect("an exclusion CI no longer invokes", judge(ci - {g}, prepr_text), "(stale)")
    if runs:
        g = sorted(runs)[0]
        m = BLOCK.search(prepr_text)
        planted = prepr_text[: m.start(1)] + g + "|planted" + chr(10) + prepr_text[m.start(1):]
        expect("a guard that is both run and excluded", judge(ci, planted), "also runs it")
    return bad


def main(argv):
    root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    ci = ci_guards(read(p) for p in sorted(glob.glob(os.path.join(root, ".github", "workflows", "*.y*ml"))))
    prepr = read(os.path.join(root, "hack", "pre-pr.sh"))
    if argv[1:] == ["--self-test"]:
        return self_test(ci, prepr)
    if argv[1:]:
        print(__doc__)
        return 2
    errors = judge(ci, prepr)
    for e in errors:
        print("FAIL: " + e)
    if errors:
        print("\nRun the guard in hack/pre-pr.sh (a table row + a run_<name> function), or, if it cannot run"
              " locally, add `check-x.sh|reason` to EXCLUDED_GUARDS.")
        return 1
    runs, excluded, _ = parse_prepr(prepr)
    print("ok: %d CI guard(s): %d run by pre-pr.sh, %d excluded with a reason"
          % (len(ci), len(ci & runs), len(excluded)))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
