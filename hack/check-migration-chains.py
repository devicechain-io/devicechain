#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Refuses a change whose migration chains do anything but APPEND to the chains it replaces.

gormigrate runs an area's chain in slice order and records only WHICH IDs ran, never in what
order. So an existing database runs, in chain order, exactly the IDs it has not recorded, and a
fresh install runs the whole chain. The two agree only while every landing appends: a migration
inserted before one that already shipped runs FIRST on a fresh install and LAST on every database
that already had the other, and nothing compares the two.

Each area's chain is a frozen legacy prefix plus migrations that register themselves and run in
ID order (backend/core/rdb/migrationreg). Registration retired the shared hand-written list every
new migration used to append to, and with it the merge conflicts; it also means a migration whose
ID sorts below one already landed is silently placed in FRONT of it. Two pull requests written in
parallel can each pass on their own and still do that once both land. This is the check that sees
it, because it compares landings rather than trees.

What it checks, for every first-parent step from --base to --head (so each commit a merge-queue
batch lands is a step of its own, not only the batch's final tree):

  1. every area the earlier commit had is still there;
  2. the later chain STARTS WITH the earlier chain, entry for entry — nothing removed, reordered
     or inserted, only appended;
  3. the frozen legacy prefix is unchanged (a migration appended to the legacy list instead of
     registered is an append, so (2) alone would pass it, and it is the shared line this retires).

A chain is read by building backend/tools/migrationdiff at that commit and running `-mode ids`.
A commit that predates registration has no such mode; its chains are exactly the legacy prefixes
of the first commit that has it (each area's TestMigrationChainStartsWithItsFrozenPrefix pins
them byte-for-byte to the list they replaced), so those stand in for it. A step that changes no
Go file and no go.mod/go.sum/go.work cannot change a chain and is not rebuilt.

Usage:
  hack/check-migration-chains.py --base REF [--head REF]   # head defaults to HEAD
  hack/check-migration-chains.py --self-test

Exit 0: every step only appends. Exit 1: a step does something else (each one is named).
Exit 2: it could not decide — no base, a base that is not an ancestor of head, a chain that would
not build, an empty listing. It never reports a pass for a comparison it did not make.
"""

import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
REGISTRY_MARKER = "backend/core/rdb/migrationreg/chain.go"
TOOL = "backend/tools/migrationdiff"


class Undecided(Exception):
    """The check could not be made. Never read as a pass."""


def git(*args, cwd=ROOT, binary=False):
    out = subprocess.run(["git", *args], cwd=cwd, capture_output=True)
    if out.returncode != 0:
        raise Undecided("git %s failed: %s" % (" ".join(args), out.stderr.decode("utf-8", "replace").strip()))
    return out.stdout if binary else out.stdout.decode("utf-8")


# ---------------------------------------------------------------------------------------------
# Listings: {area: {"chain": [ids], "legacy": [ids]}}
# ---------------------------------------------------------------------------------------------
def parse_listing(text, where):
    areas = {}
    for n, line in enumerate(text.splitlines(), 1):
        if not line.strip():
            continue
        f = line.split("\t")
        if len(f) != 3 or f[0] not in ("chain", "legacy") or not f[1] or not f[2]:
            raise Undecided("%s: line %d of the chain listing is not `chain|legacy<TAB>area<TAB>id`: %r" % (where, n, line))
        areas.setdefault(f[1], {"chain": [], "legacy": []})[f[0]].append(f[2])
    if not areas:
        raise Undecided("%s: the chain listing is empty, so there is nothing to compare" % where)
    for area, rows in areas.items():
        if not rows["chain"] or not rows["legacy"]:
            raise Undecided("%s: area %s lists no %s rows" % (where, area, "chain" if not rows["chain"] else "legacy"))
    return areas


def legacy_as_chains(listing):
    """The chains of a commit that predates registration: each area's frozen legacy prefix."""
    return {a: {"chain": list(r["legacy"]), "legacy": None} for a, r in listing.items()}


def compare(before, after, step):
    """Problems with going from `before` to `after` (both listings); [] when it only appends."""
    problems = []
    for area in sorted(before):
        if area not in after:
            problems.append("%s: area %s has no chain any more" % (step, area))
            continue
        old, new = before[area]["chain"], after[area]["chain"]
        for i, oid in enumerate(old):
            if i >= len(new):
                problems.append("%s: %s: the chain lost %s and the %d after it (it now ends at entry %d)"
                                % (step, area, oid, len(old) - i - 1, len(new)))
                break
            if new[i] != oid:
                why = "removed or moved" if oid not in new else "moved to entry %d" % (new.index(oid) + 1)
                problems.append("%s: %s: entry %d was %s and is now %s; %s is %s. A migration only ever "
                                "APPENDS: give a new one an ID after %s"
                                % (step, area, i + 1, oid, new[i], oid, why, max(old)))
                break
        if before[area]["legacy"] is not None and after[area]["legacy"] != before[area]["legacy"]:
            problems.append("%s: %s: the frozen legacy prefix changed; it is never edited — register the "
                            "migration instead (var _ = MigrationChain.Register(...))" % (step, area))
    return problems


# ---------------------------------------------------------------------------------------------
# Reading a commit's chains
# ---------------------------------------------------------------------------------------------
def workspace_modules(go_work):
    mods, inuse = [], False
    for raw in go_work.splitlines():
        line = raw.split("//", 1)[0].strip()
        if not line:
            continue
        if inuse:
            if line.startswith(")"):
                inuse = False
            else:
                mods.append(line.split()[0])
            continue
        m = re.match(r"^use\s*\(\s*$", line)
        if m:
            inuse = True
            continue
        m = re.match(r"^use\s+(\S+)", line)
        if m:
            mods.append(m.group(1))
    return [m[2:] if m.startswith("./") else m for m in mods]


def has_registry(sha):
    return subprocess.run(["git", "cat-file", "-e", "%s:%s" % (sha, REGISTRY_MARKER)], cwd=ROOT,
                          capture_output=True).returncode == 0


def build_listing(sha):
    """Builds migrationdiff at sha, from a git archive of its workspace, and runs -mode ids."""
    tmp = tempfile.mkdtemp(prefix="dc-migration-chains-")
    try:
        mods = workspace_modules(git("show", "%s:go.work" % sha))
        if TOOL not in mods:
            raise Undecided("%s: go.work does not list %s" % (sha[:12], TOOL))
        paths = ["go.work"] + mods
        if subprocess.run(["git", "cat-file", "-e", "%s:go.work.sum" % sha], cwd=ROOT, capture_output=True).returncode == 0:
            paths.append("go.work.sum")
        archive = os.path.join(tmp, "tree.tar")
        with open(archive, "wb") as f:
            f.write(git("archive", "--format=tar", sha, "--", *paths, binary=True))
        tree = os.path.join(tmp, "tree")
        with tarfile.open(archive) as t:
            try:
                t.extractall(tree, filter="data")
            except TypeError:  # a Python without extraction filters; the archive is git's own
                t.extractall(tree)
        env = dict(os.environ, GOFLAGS=(os.environ.get("GOFLAGS", "") + " -buildvcs=false").strip())
        out = subprocess.run(["go", "run", ".", "-mode", "ids"], cwd=os.path.join(tree, TOOL), env=env,
                             capture_output=True)
        if out.returncode != 0:
            raise Undecided("%s: `go run . -mode ids` in %s failed:\n%s"
                            % (sha[:12], TOOL, out.stderr.decode("utf-8", "replace").strip()))
        return parse_listing(out.stdout.decode("utf-8"), sha[:12])
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def chain_inputs_changed(a, b):
    names = git("diff", "--name-only", "--no-renames", a, b).splitlines()
    return any(n.endswith(".go") or os.path.basename(n) in ("go.mod", "go.sum", "go.work", "go.work.sum") for n in names)


def run(base, head):
    base = git("rev-parse", "--verify", base + "^{commit}").strip()
    head = git("rev-parse", "--verify", head + "^{commit}").strip()
    if base == head:
        raise Undecided("base and head are the same commit (%s): there is no landing to check" % base[:12])
    if subprocess.run(["git", "merge-base", "--is-ancestor", base, head], cwd=ROOT).returncode != 0:
        raise Undecided("base %s is not an ancestor of head %s (a shallow clone? fetch the history between them)"
                        % (base[:12], head[:12]))
    steps = git("rev-list", "--first-parent", "--reverse", "%s..%s" % (base, head)).split()
    commits = [base] + steps
    listings, problems, checked = {}, [], 0
    prev = base
    for sha in commits[1:]:
        step = "%s..%s" % (prev[:12], sha[:12])
        if not has_registry(sha):
            print("%s: no migration registry at %s yet; nothing to compare" % (step, sha[:12]))
            prev = sha
            continue
        if sha not in listings:
            if prev in listings and not chain_inputs_changed(prev, sha):
                listings[sha] = listings[prev]
            else:
                listings[sha] = build_listing(sha)
        if prev not in listings:
            if has_registry(prev):
                listings[prev] = build_listing(prev)
                before = listings[prev]
            else:
                print("%s: %s predates the registry; comparing against %s's frozen legacy prefixes"
                      % (step, prev[:12], sha[:12]))
                before = legacy_as_chains(listings[sha])
        else:
            before = listings[prev]
        found = compare(before, listings[sha], step)
        problems += found
        checked += 1
        appended = {a: listings[sha][a]["chain"][len(before[a]["chain"]):] for a in before if a in listings[sha]}
        appended = {a: ids for a, ids in appended.items() if ids}
        new_areas = sorted(set(listings[sha]) - set(before))
        print("%s: %d areas, %d IDs compared%s%s%s" % (
            step, len(before), sum(len(r["chain"]) for r in before.values()),
            "; appended " + ", ".join("%s: %s" % (a, " ".join(ids)) for a, ids in sorted(appended.items())) if appended else "",
            "; new areas " + ", ".join(new_areas) if new_areas else "",
            "; %d PROBLEM(S)" % len(found) if found else ""))
        prev = sha
    if checked == 0:
        raise Undecided("no commit from %s to %s has a migration registry, so no chain was compared"
                        % (base[:12], head[:12]))
    return problems


# ---------------------------------------------------------------------------------------------
# Self-test: every refusal fires, and an honest append passes.
# ---------------------------------------------------------------------------------------------
def self_test():
    failures = []

    def expect(cond, what):
        if not cond:
            failures.append(what)

    def listing(**areas):
        return {a: {"chain": list(c), "legacy": list(c[:2])} for a, c in areas.items()}

    base = listing(dm=["10", "30", "20", "40"], em=["1", "2"])

    # The control: appending (in one area, and a new area) passes.
    after = listing(dm=["10", "30", "20", "40", "50", "60"], em=["1", "2"], fleet=["5"])
    expect(compare(base, after, "s") == [], "an append was refused: %r" % compare(base, after, "s"))
    expect(compare(base, base, "s") == [], "an unchanged chain was refused")

    cases = {
        "a removed tail entry": (listing(dm=["10", "30", "20"], em=["1", "2"]), "lost 40"),
        "a removed middle entry": (listing(dm=["10", "30", "40"], em=["1", "2"]), "entry 3 was 20 and is now 40"),
        "a reorder": (listing(dm=["10", "30", "40", "20"], em=["1", "2"]), "entry 3 was 20 and is now 40"),
        "an insertion before a landed migration": (listing(dm=["10", "30", "20", "35", "40"], em=["1", "2"]), "entry 4 was 40 and is now 35"),
        "a removed area": (listing(dm=["10", "30", "20", "40"]), "area em has no chain any more"),
    }
    for name, (after, want) in cases.items():
        got = compare(base, after, "s")
        expect(len(got) == 1 and want in got[0], "%s: expected one problem containing %r, got %r" % (name, want, got))

    # A legacy-prefix edit is an append to the CHAIN, so only check (3) sees it.
    grown = listing(dm=["10", "30", "20", "40", "50"], em=["1", "2"])
    grown["dm"]["legacy"] = ["10", "30", "50"]
    got = compare(base, grown, "s")
    expect(len(got) == 1 and "frozen legacy prefix changed" in got[0], "a legacy edit was not refused: %r" % got)

    # A pre-registry commit stands in as its successor's legacy prefixes.
    pre = legacy_as_chains(listing(dm=["10", "30", "20"], em=["1", "2"]))
    expect(pre["dm"]["chain"] == ["10", "30"] and pre["dm"]["legacy"] is None, "legacy_as_chains: %r" % pre)
    expect(compare(pre, listing(dm=["10", "30", "20"], em=["1", "2"]), "s") == [], "a registry cutover that keeps the prefix was refused")
    expect(compare(pre, listing(dm=["30", "10", "20"], em=["1", "2"]), "s") != [], "a registry cutover that reorders was passed")

    # Listings that cannot be read are undecided, never a pass.
    for text, want in [("", "empty"), ("chain\tdm\n", "is not"), ("chains\tdm\t1\n", "is not"),
                       ("chain\tdm\t1\n", "lists no legacy rows"), ("legacy\tdm\t1\n", "lists no chain rows")]:
        try:
            parse_listing(text, "t")
            failures.append("listing %r was accepted" % text)
        except Undecided as e:
            expect(want in str(e), "listing %r: %s" % (text, e))
    got = parse_listing("chain\tdm\t1\nchain\tdm\t2\nlegacy\tdm\t1\n", "t")
    expect(got == {"dm": {"chain": ["1", "2"], "legacy": ["1"]}}, "parse_listing: %r" % got)

    # go.work, both `use` forms, with comments.
    mods = workspace_modules("go 1.27.0\n// use ./nope\nuse (\n\t./backend/core // the core\n\t./backend/tools/migrationdiff\n)\nuse ./deploy\n")
    expect(mods == ["backend/core", "backend/tools/migrationdiff", "deploy"], "workspace_modules: %r" % mods)

    if failures:
        for f in failures:
            print("SELF-TEST FAILED: " + f)
        return 1
    print("self-test: %d refusals fired, every append passed, unreadable listings undecided" % (len(cases) + 2))
    return 0


def main(argv):
    if argv == ["--self-test"]:
        return self_test()
    base, head = None, "HEAD"
    it = iter(argv)
    for a in it:
        if a == "--base":
            base = next(it, None)
        elif a == "--head":
            head = next(it, None)
        else:
            print(__doc__)
            return 2
    if not base or not head:
        print("--base is required: the chains are compared against the commit this change lands on")
        return 2
    try:
        problems = run(base, head)
    except Undecided as e:
        print("UNDECIDED: %s" % e)
        return 2
    for p in problems:
        print("::error::" + p)
    if problems:
        print("%d migration chain problem(s): a change may only APPEND to every area's chain" % len(problems))
        return 1
    print("migration chains only append")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
