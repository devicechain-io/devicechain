#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Deterministic Go batches, applied AFTER ci-select's unchanged module/leg selection.

  python3 -I hack/ci-go-batch.py regenerate /path/to/timings.jsonl > durations.new
  python3 -I hack/ci-go-batch.py bootstrap /path/to/timings.jsonl > bootstrap.new
  # Review complete full-race samples, then install bootstrap.new as hack/ci-bootstrap-ms.json.
  # The first table was seeded from eight green PR runs' D23 bootstrap legs (same plain + race
  # pass-Elapsed sum go-ci-race.sh records), because the nightly samples predated the provider
  # console tests' growth (TestProviderPublicationInterruptions: 133 s there, 480-580 s since),
  # and dealing by name had put four of those serial tests on one shard, past its 30m timeout.
  python3 -I hack/ci-go-batch.py discover  # DISCOVERED_MODULES + WORKSPACE_MODULES -> partition
  python3 -I hack/ci-go-batch.py select    # GO_BATCHES + DISCOVERED_MODULES + GITHUB_EVENT_NAME; selection JSON on stdin
  python3 -I hack/ci-go-batch.py estimate  # current full-run slot estimate
  python3 -I hack/ci-go-batch.py --self-test

Concatenate go-timings-*/go-timings.jsonl from successful nightly or dispatch runs of the current workspace,
one attempt per run. Review durations.new before replacing hack/ci-go-durations.json.
Main pushes measure only cache savers and never contribute to full-run weights.
Pack by p90 into <=600s bins, within existing cache groups. Unknown timings, envtest,
split modules and p90 >300s stay alone. New modules therefore keep their own job until measured.
The duration table and sorted longest-first packing fix batch membership across runs;
selection only removes members, never repacks them. Queue batches keep this layout and finish sooner
without race. Single-member cache groups stay alone.
"""
import collections
import copy
import datetime
import importlib.util
import json
import math
import os
from pathlib import Path
import shutil
import statistics
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
TABLE = ROOT / "hack/ci-go-durations.json"
# Import the hyphenated selection script without dirtying the checkout with __pycache__.
sys.dont_write_bytecode = True
ENVTEST = {"backend/cli", "backend/k8s"}
LIMIT = 600
# PR legs over 15 minutes in the December 18 capture. Keep the other legs and
# small-module batches on the same runner to avoid duplicating their setup.
PR_PARALLEL_RACE = {
    "backend/cli": {"bootstrap"},
    "backend/core": {"messaging"},
    "backend/services/device-management": {"model", "readers", "rest"},
    "backend/services/event-processing": {"rest"},
    "backend/services/event-sources": {"", "readers"},
    "backend/services/user-management": {"identity"},
}


def selector():
    spec = importlib.util.spec_from_file_location("ci_select", ROOT / "hack/ci-select.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def check_partition(modules, batches, independent=None):
    """Fail closed on discovery/packing loss, duplication, substitution or zero work."""
    if not isinstance(modules, list) or not modules or any(not isinstance(m, str) or not m for m in modules):
        raise ValueError("module discovery is empty or malformed")
    if len(set(modules)) != len(modules):
        raise ValueError("module discovery contains duplicates")
    if independent is not None and (not independent or collections.Counter(modules) != collections.Counter(independent)):
        raise ValueError("module discovery disagrees with independent go.work reader")
    if not isinstance(batches, list) or not batches or any(not isinstance(b, list) or not b for b in batches):
        raise ValueError("batch partition is empty or contains an empty batch")
    flat = [m for b in batches for m in b]
    if collections.Counter(flat) != collections.Counter(modules):
        missing = sorted(set(modules) - set(flat))
        extra = sorted(set(flat) - set(modules))
        duplicate = sorted(m for m, n in collections.Counter(flat).items() if n > 1)
        raise ValueError("batch union != modules: missing=%s extra=%s duplicates=%s" % (missing, extra, duplicate))


def isolated(module, durations, splits):
    row = durations.get(module)
    return module in ENVTEST or module in splits or row is None or row["p90_seconds"] > 300


def pack(modules, durations, splits, cache_group):
    groups, batches = {}, []
    for m in sorted(modules):
        if isolated(m, durations, splits):
            batches.append([m])
        else:
            groups.setdefault(cache_group(m)[0], []).append(m)
    for group, members in sorted(groups.items()):
        # Start with the minimum bin count implied by the budget, then balance the longest
        # jobs first. This avoids first-fit's tiny last batch. If indivisible modules need
        # another bin to respect the hard ceiling, add it deterministically.
        count = math.ceil(sum(durations[m]["p90_seconds"] for m in members) / LIMIT)
        bins = [([], 0) for _ in range(count)]
        for m in sorted(members, key=lambda m: (-durations[m]["p90_seconds"], m)):
            weight = durations[m]["p90_seconds"]
            fits = [i for i, (_, total) in enumerate(bins) if total + weight <= LIMIT]
            if fits:
                i = min(fits, key=lambda i: (bins[i][1], i))
                b, total = bins[i]
                bins[i] = (b + [m], total + weight)
            else:
                bins.append(([m], weight))
        batches.extend(sorted(sorted(b) for b, _ in bins if b))
    check_partition(modules, batches)
    return sorted(batches)


def validate_layout(modules, batches, durations, splits, cache_group):
    check_partition(modules, batches)
    for batch in batches:
        if len(batch) > 1:
            if any(isolated(m, durations, splits) for m in batch):
                raise ValueError("special/slow/unmeasured module must be isolated: %s" % batch)
            if len({cache_group(m)[0] for m in batch}) != 1:
                raise ValueError("a batch mixes cache groups: %s" % batch)
            if sum(durations[m]["p90_seconds"] for m in batch) > LIMIT:
                raise ValueError("batch exceeds duration budget: %s" % batch)


def batch_selection(legs, modules, batches):
    check_partition(modules, batches)
    by_module = collections.defaultdict(list)
    for leg in legs:
        if leg["module"] not in modules:
            raise ValueError("selected an unknown module: %s" % leg["module"])
        by_module[leg["module"]].append(leg)
    out = []
    for i, batch in enumerate(batches, 1):
        selected = [leg for m in batch for leg in by_module[m]]
        if not selected:
            continue  # no job for an empty selection, including docs-only and draft runs
        if len(batch) == 1:
            out.extend(selected)  # all shards/readers/rest keep their existing independent jobs
            continue
        if len({g["module"] for g in selected}) != len(selected) or any(g["shard"] or g["exclude"] or g.get("tests") or g.get("skip_tests") for g in selected):
            raise ValueError("a split leg reached a small-module batch")
        if len({g["cache_group"] for g in selected}) != 1:
            raise ValueError("selected batch mixes cache groups")
        # static=false prevents the standalone workflow steps from acting on the batch label.
        out.append(dict(module="batch-%02d" % i, leg="", static=False, batch=selected,
                        cache_group=selected[0]["cache_group"], cache_save=any(g["cache_save"] for g in selected),
                        race_scope="all", pkgs="", exclude="", shard="", race_pkgs=""))
    # Compare COMPLETE leg payloads, including static, race scope, packages and shard flags.
    canonical = lambda xs: collections.Counter(json.dumps(g, sort_keys=True) for g in xs)
    flattened = [g for job in out for g in job.get("batch", [job])]
    if canonical(flattened) != canonical(legs):
        raise ValueError("batching dropped, duplicated or modified a selected leg")
    return out


def parallel_race(legs, event):
    """Move only execution, preserving every field in the original D23 entry."""
    keys = [(leg["module"], leg["leg"]) for leg in legs]
    if len(keys) != len(set(keys)):
        raise ValueError("duplicate Go leg in selection")
    race = []
    for leg in legs:
        separate = (event == "pull_request" and "batch" not in leg
                    and leg["race_scope"] in ("all", "changed")
                    and leg["leg"].partition(" ")[0] in PR_PARALLEL_RACE.get(leg["module"], ()))
        if separate:
            race.append(dict(leg))
        leg["parallel_race"] = separate
    return race


def check_bootstrap_legs(legs, ci):
    cli = [g for g in legs if g["module"] == "backend/cli"]
    shards = [g for g in cli if g["pkgs"] == "./bootstrap/"]
    if not any(g["static"] or "./bootstrap/" in g["pkgs"].split() for g in cli):
        return  # A reader-only selection can legitimately have no bootstrap tests.
    count = ci.SPLITS["backend/cli"]["bootstrap"]
    alone = ci.ALONE.get("backend/cli", {}).get("bootstrap", {})
    skipped = " ".join(sorted(alone.values()))
    want = collections.Counter((f"bootstrap {i}/{count}", f"{i}/{count}", "", skipped) for i in range(1, count + 1))
    want.update((f"bootstrap {label}", "", test, "") for label, test in alone.items())
    actual = collections.Counter((g["leg"], g["shard"], g["tests"], g["skip_tests"]) for g in shards)
    if actual != want or any(g["exclude"] or g["static"] for g in shards):
        raise ValueError("bootstrap plan must select each shard exactly once")
    for g in cli:
        if g["static"] and "./bootstrap/" not in g["exclude"].split():
            raise ValueError("bootstrap must be excluded from the catch-all")
        if g not in shards and "./bootstrap/" in g["pkgs"].split():
            raise ValueError("bootstrap must run only in its shard legs")
    scopes = {g["race_scope"] for g in shards if "race_scope" in g}
    if len(scopes) > 1 or scopes - {"all", "none"} or any(g.get("race_pkgs") for g in shards):
        raise ValueError("D23 must select all bootstrap shards or none for race")


def check_event_coverage(selection, modules, ci, event):
    """A run that is not a pull request plans a known set of legs: every leg of every module, or on a
    push to main only each cache group's saver. Compare the selection with that set BEFORE batching,
    which only sees the (possibly already shortened) input and so cannot notice an omitted shard."""
    if event == "pull_request":
        return
    every = [g for m in modules for g in ci.legs_for(m)]
    if event == "push":
        every = [g for g in every if g["cache_save"]]
    elif event not in ("merge_group", "schedule", "workflow_dispatch"):
        raise ValueError("unknown event " + event)
    key = lambda g: (g["module"], g["leg"])
    if collections.Counter(map(key, selection)) != collections.Counter(map(key, every)):
        missing = sorted(set(map(key, every)) - set(map(key, selection)))
        raise ValueError("a %s plan must select its complete leg set; missing or extra: %s" % (event, missing or "duplicates/extra"))


def check_test_partition(names, shards):
    if not all(shards) or collections.Counter(t for shard in shards for t in shard) != collections.Counter(names):
        raise ValueError("invalid bootstrap partition: omitted or duplicate test")


def bootstrap_shards(names, count, weights):
    """Deal the current non-isolated inventory, never the historical test list."""
    if not isinstance(weights, dict) or not weights or any(type(ms) is not int or ms <= 0 for ms in weights.values()):
        raise ValueError("invalid bootstrap timing weights")
    if not 1 <= count <= len(names) or len(set(names)) != len(names):
        raise ValueError("invalid bootstrap inventory")
    fallback = statistics.median_high(weights.values())
    loads = [0] * count
    shards = [[] for _ in loads]
    for name in sorted(names, key=lambda t: (-weights.get(t, fallback), t)):
        i = min(range(count), key=loads.__getitem__)
        shards[i].append(name)
        loads[i] += weights.get(name, fallback)
    check_test_partition(names, shards)
    return shards


def regenerate(path, bootstrap=False):
    # The independent workspace reader also rules out both "batch-01" and
    # "go (batch-01)" as modules. Never infer a module or leg from a job label.
    ci = selector()
    bash = os.environ.get("BASH_EXE") or shutil.which("bash")
    workspace = subprocess.check_output([bash, "hack/list-workspace-modules.sh"], cwd=ROOT, text=True)
    expected = {}
    for module in workspace.splitlines():
        for g in ci.legs_for(module.removeprefix("./")):
            expected[g["module"], g["leg"]] = {"build", "vet", "test", "race"} if g["static"] else {"test", "race"}
    current_bootstrap = {key for key in expected if key[0] == "backend/cli" and key[1].startswith("bootstrap ")}
    # A complete pre-change full run is useful to seed the six-way partition.
    previous_bootstrap = {("backend/cli", f"bootstrap {i}/3") for i in range(1, 4)} if current_bootstrap else set()

    runs, metadata, slots, starts = {}, {}, collections.defaultdict(set), []
    observations = collections.defaultdict(dict)
    with Path(path).open(encoding="utf-8") as records:
        for number, line in enumerate(records, 1):
            r = json.loads(line)
            if not isinstance(r, dict) or "module" not in r:
                raise ValueError("line %d: expected a module phase record, not Actions jobs" % number)
            key = r["module"], r["leg"]
            required = expected.get(key)
            if bootstrap and key in previous_bootstrap:
                required = {"test", "race"}
            if required is None:
                raise ValueError("line %d: unknown workspace module or leg %r" % (number, key))
            if r["event"] in ("push", "pull_request", "merge_group"):
                continue
            if r["event"] not in ("schedule", "workflow_dispatch"):
                raise ValueError("line %d: unknown event" % number)
            run, phase, seconds = r["run_id"], r["phase"], r["seconds"]
            if phase == "setup":
                continue  # Setup and per-member shared setup are not part of execution weights.
            if (not all(isinstance(r[k], str) and r[k] for k in ("run_id", "attempt", "layout"))
                    or r["cache"] not in ("hit", "partial", "miss")):
                raise ValueError("line %d: invalid timing metadata" % number)
            if type(seconds) not in (int, float) or not math.isfinite(seconds) or seconds <= 0:
                raise ValueError("line %d: invalid seconds" % number)
            identity = r["event"], r["attempt"]
            if metadata.setdefault(run, identity) != identity:
                raise ValueError("mixed events or attempts for run " + run)
            phases = runs.setdefault(run, {}).setdefault(key, {})
            if phase not in required or phase in phases:
                raise ValueError("line %d: unexpected or duplicate phase" % number)
            phases[phase] = seconds
            if (bootstrap and phase == "race"
                    and key[0] == "backend/cli" and key[1].startswith("bootstrap ")):
                sample = r.get("bootstrap_ms")
                if not isinstance(sample, dict) or not sample or observations[run].keys() & sample.keys():
                    raise ValueError("missing or duplicate bootstrap timings")
                if any(type(ms) is not int or ms <= 0 for ms in sample.values()):
                    raise ValueError("invalid bootstrap timing")
                observations[run].update(sample)
            slots[run].add((r["layout"], r["leg"]))
            datetime.datetime.strptime(r["started"], "%Y-%m-%dT%H:%M:%SZ")
            starts.append(r["started"])

    if not runs:
        raise ValueError("no full-run Go phase records")
    times = collections.defaultdict(list)
    for run, legs in runs.items():
        wanted = expected
        if bootstrap and legs.keys() & previous_bootstrap:
            if legs.keys() & current_bootstrap:
                raise ValueError("run %s mixes bootstrap shard layouts" % run)
            wanted = {key: phases for key, phases in expected.items() if key not in current_bootstrap}
            wanted.update((key, {"test", "race"}) for key in previous_bootstrap)
        for key, required in wanted.items():
            phases = legs.get(key, {})
            if phases.keys() != required:
                raise ValueError("run %s missing %s for %s" % (run, sorted(required - phases.keys()), key))
            times[key].append(math.fsum(phases.values()))
    if bootstrap:
        if not observations:
            raise ValueError("no full-race bootstrap timings")
        by_test = collections.defaultdict(list)
        for sample in observations.values():
            for test, ms in sample.items():
                by_test[test].append(ms)
        return {test: math.ceil(statistics.median(by_test[test])) for test in sorted(by_test)}
    rows = {key: dict(samples=len(ts), median_seconds=math.ceil(statistics.median(ts)),
                      p90_seconds=math.ceil(sorted(ts)[int(.9 * len(ts))]))
            for key, ts in sorted(times.items())}
    # Preserve the historical push_* field names for consumers of the checked-in schema.
    return dict(source="ci full runs only, successful build + vet + test + race seconds (excluding setup)",
                regenerate="python3 -I hack/ci-go-batch.py regenerate /path/to/timings.jsonl > durations.new",
                first_started=min(starts), last_started=max(starts), push_runs=len(runs),
                observed_push_go_slots=sorted({len(s) for s in slots.values()}),
                modules={m: row for (m, leg), row in rows.items() if not leg},
                legs={"go (%s)" % (m + " / " + leg if leg else m): row for (m, leg), row in rows.items()})


def verify_race(directory):
    # --list owns the exemption policy. legs_for includes every shard and isolated test.
    bash = os.environ.get("BASH_EXE") or shutil.which("bash")
    listing = subprocess.check_output([bash, "hack/go-race.sh", "--list"], cwd=ROOT, text=True)
    ci = selector()
    expected = {}
    for line in listing.splitlines():
        fields = line.split()
        if fields and fields[0] in ("race", "exempt") and line.startswith("  "):
            kind, module = fields[:2]
            for leg in ci.legs_for(module):
                expected[module, leg["leg"]] = "COVERED" if kind == "race" else "EXEMPT"
    if "COVERED" not in expected.values():
        raise ValueError("no covered race legs in --list")

    # A failed-jobs rerun reuses successful jobs. Take the latest complete artifact per
    # matrix slot within THIS run, never fill holes within a slot from an older attempt.
    run = os.environ["GITHUB_RUN_ID"]
    latest = {}
    for path in Path(directory).glob(f"go-timings-{run}-*"):
        attempt, slot = map(int, path.name.rsplit("-", 2)[1:])
        if slot not in latest or attempt > latest[slot][0]:
            latest[slot] = attempt, path

    seen = set()
    for attempt, path in latest.values():
        for line in (path / "go-timings.jsonl").read_text().splitlines():
            row = json.loads(line)
            if row["phase"] != "race":
                continue
            key = row["module"], row["leg"]
            if (key not in expected or key in seen or row.get("race_verdict") != expected[key]
                    or row["event"] != os.environ["GITHUB_EVENT_NAME"] or row["run_id"] != run
                    or row["attempt"] != str(attempt)):
                raise ValueError(f"unexpected race evidence for {key}: {row}")
            seen.add(key)
    if missing := expected.keys() - seen:
        raise ValueError(f"missing race verdicts: {sorted(missing)}")
    print(f"Verified {len(seen)} race verdicts against go-race.sh --list")


def verify_pr_race(directory):
    plan = json.loads(os.environ["GO_RACE_LEGS"])
    if os.environ["GITHUB_EVENT_NAME"] != "pull_request" or not isinstance(plan, list) or not plan:
        raise ValueError("expected a nonempty PR race plan")
    scopes = {(leg["module"], leg["leg"]): leg["race_scope"] for leg in plan}
    if len(scopes) != len(plan) or set(scopes.values()) - {"all", "changed"}:
        raise ValueError("duplicate PR race leg or invalid scope")
    run = os.environ["GITHUB_RUN_ID"]
    prefix = f"go-timings-{run}-"
    latest = {}
    for path in Path(directory).glob(prefix + "*"):
        suffix = path.name.removeprefix(prefix)
        runner = "race" if suffix.endswith("-race") else "go"
        attempt, slot = map(int, suffix.removesuffix("-race").split("-"))
        if (runner, slot) not in latest or attempt > latest[runner, slot][0]:
            latest[runner, slot] = attempt, path

    expected = {(key, "go", phase) for key in scopes for phase in ("setup", "test")}
    expected.update((key, "race", phase) for key in scopes for phase in ("setup", "race"))
    seen = set()
    for (runner, _), (attempt, path) in latest.items():
        for line in (path / "go-timings.jsonl").read_text(encoding="utf-8").splitlines():
            row = json.loads(line)
            key, phase = (row["module"], row["leg"]), row["phase"]
            if runner == "go" and (key not in scopes or phase in ("build", "vet")):
                continue  # Normal Go jobs also publish timings.
            receipt = key, runner, phase
            seconds = row.get("seconds")
            if (receipt not in expected or receipt in seen or row["runner"] != runner
                    or row["event"] != "pull_request" or row["run_id"] != run
                    or row["attempt"] != str(attempt) or row["race_scope"] != scopes[key]
                    or row.get("cache") not in ("hit", "partial", "miss")
                    or type(seconds) not in (int, float) or not math.isfinite(seconds) or seconds <= 0):
                raise ValueError(f"unexpected or duplicate PR Go receipt: {receipt}")
            if phase == "race":
                effective, verdict = row["effective_race_scope"], row["race_verdict"]
                outcomes = {"all": "COVERED", "changed": "PARTIAL", "none": "SKIPPED"}
                if ((scopes[key] == "all" and effective != "all") or effective not in outcomes
                        or verdict not in (outcomes[effective], "EXEMPT")):
                    raise ValueError(f"invalid D23 race verdict for {key}: {effective}/{verdict}")
            seen.add(receipt)
    if missing := expected - seen:
        raise ValueError(f"missing PR Go receipts: {sorted(missing)}")
    print(f"Verified separate plain and D23 race results for {len(scopes)} Go legs")


def self_test():
    ci = selector()
    durations = json.loads(TABLE.read_text())["modules"]
    # Independent fixture enumeration, not pack's output used as its own expected list.
    modules = list(durations) + [m for m in ci.SPLITS if m not in durations] + ["backend/tools/new-module"]
    batches = pack(modules, durations, ci.SPLITS, ci.cache_group)
    check_partition(modules, batches, list(reversed(modules)))
    assert batches == pack(list(reversed(modules)), durations, ci.SPLITS, ci.cache_group)
    validate_layout(modules, batches, durations, ci.SPLITS, ci.cache_group)
    print("ok: union == modules, no duplicates; packing deterministic under reordered discovery")
    assert all(len(b) == 1 for b in batches if any(isolated(m, durations, ci.SPLITS) for m in b))
    print("ok: envtest, split, >5-minute and unmeasured modules isolated; cache groups preserved")
    legs = [g for m in modules for g in ci.legs_for(m)]
    for g in legs:
        g.update(race_scope="all", race_pkgs="")
    jobs = batch_selection(legs, modules, batches)
    assert sum(bool(g.get("cache_save")) for g in jobs) == sum(bool(g["cache_save"]) for g in legs)
    print("ok: full selection preserves every leg payload and each cache saver exactly once")
    batch = next(b for b in batches if len(b) > 1)
    leg = ci.legs_for(batch[0], ["test"])[0]
    leg.update(race_scope="changed", race_pkgs="./test/")
    narrowed = batch_selection([leg], modules, batches)
    assert len(narrowed) == 1 and narrowed[0]["batch"] == [leg]
    assert batch_selection([], modules, batches) == []
    print("ok: partial selection keeps only selected modules and reader/race flags; empty batches skipped")
    def refuses(label, mods, layout, independent=None):
        try:
            check_partition(mods, layout, independent)
        except ValueError as e:
            print("ok: %s rejected: %s" % (label, e))
        else:
            raise AssertionError("accepted " + label)
    broken = copy.deepcopy(batches)
    dropped = broken[0].pop()
    broken = [b for b in broken if b]
    refuses("NEGATIVE CONTROL planted module drop (%s)" % dropped, modules, broken)
    control = subprocess.run([sys.executable, "-I", str(Path(__file__)), "select"],
                             input='{"go":[]}', text=True, capture_output=True,
                             env=dict(os.environ, DISCOVERED_MODULES=json.dumps(modules), GO_BATCHES=json.dumps(broken)))
    assert control.returncode == 1 and "batch union != modules" in control.stderr, control.stderr
    print("ok: NEGATIVE CONTROL real select command exits 1 for the planted module drop")
    broken = copy.deepcopy(batches)
    broken[0].append(broken[-1][0])
    refuses("duplicate module", modules, broken)
    broken[0][-1] = "unknown/module"
    refuses("foreign module", modules, broken)
    refuses("empty discovery", [], [])
    refuses("truncated go-list discovery", modules[:-1], pack(modules[:-1], durations, ci.SPLITS, ci.cache_group), modules)
    # A same-count substitution passes the old count-only guard, but must fail the new guard.
    substituted = modules[:-1] + ["foreign/module"]
    refuses("same-count substitution", substituted, [[m] for m in substituted], modules)
    for label, reported in (("discovery omission", modules[:-1]), ("discovery duplicate", modules + modules[:1]),
                            ("discovery substitution", substituted)):
        result = subprocess.run([sys.executable, "-I", str(Path(__file__)), "discover"],
                                text=True, capture_output=True, env=dict(os.environ,
                                DISCOVERED_MODULES=json.dumps(reported), WORKSPACE_MODULES="\n".join(modules)))
        assert result.returncode == 1 and not result.stdout and "module discovery" in result.stderr, result.stderr
        print(f"ok: real discover command refused {label}")

    names = [f"Test{i:02d}" for i in range(18)]
    heaviest = names[::3]
    weights = dict.fromkeys(names, 5)
    weights.update(zip(heaviest, (100, 90, 80, 70, 60, 50)))
    shards = bootstrap_shards(names, 6, weights)
    assert shards == bootstrap_shards(names[::-1], 6, weights)
    assert [shard[0] for shard in shards] == heaviest
    assert max(sum(weights[t] for t in shard) for shard in shards) < max(
        sum(weights[t] for t in names[i::6]) for i in range(6))
    assert collections.Counter(t for shard in shards for t in shard) == collections.Counter(names)
    for label, bad in (("omitted test", [shards[0][1:], *shards[1:]]),
                       ("duplicated test", [shards[0] + shards[1][:1], *shards[1:]])):
        try:
            check_test_partition(names, bad)
        except ValueError:
            print(f"ok: bootstrap partition refused {label}")
        else:
            raise AssertionError(f"bootstrap partition accepted {label}")

    cli_legs = ci.legs_for("backend/cli")
    check_bootstrap_legs(cli_legs, ci)
    for label, bad in (("omitted shard", cli_legs[1:]), ("duplicated shard", cli_legs + cli_legs[:1]),
                       ("bootstrap in catch-all", cli_legs[:-1] + [dict(cli_legs[-1], exclude="")]),
                       ("bootstrap in reader catch-all", [dict(cli_legs[0], pkgs="./bootstrap/ ./cmd/")]),
                       ("race ignores shard filter", [dict(leg, race_scope="changed") for leg in cli_legs])):
        try:
            check_bootstrap_legs(bad, ci)
        except ValueError:
            print(f"ok: discovery refused {label}")
        else:
            raise AssertionError(f"discovery accepted {label}")
    # Event coverage: a full plan missing one shard, and a push that is not exactly the savers, are refused.
    ws_modules = [m for m in ("backend/core", "backend/cli")]
    full = [g for m in ws_modules for g in ci.legs_for(m)]
    check_event_coverage(full, ws_modules, ci, "merge_group")
    check_event_coverage([g for g in full if g["cache_save"]], ws_modules, ci, "push")
    check_event_coverage(full[1:], ws_modules, ci, "pull_request")  # a PR plan is a subset by design
    for label, bad, event in (("omitted shard on the queue", full[1:], "merge_group"),
                              ("duplicated leg on the nightly", full + full[:1], "schedule"),
                              ("push with a shard", full, "push"),
                              ("push with no saver", [], "push")):
        try:
            check_event_coverage(bad, ws_modules, ci, event)
        except ValueError:
            print(f"ok: event coverage refused {label}")
        else:
            raise AssertionError(f"event coverage accepted {label}")
    reader = dict(ci.legs_for("backend/services/device-management", ["repo"])[0], race_scope="changed", race_pkgs="./repo/")
    cli_legs = [dict(leg, race_scope="all", race_pkgs="") for leg in cli_legs]
    pr = cli_legs + [reader]
    for event in ("merge_group", "schedule", "workflow_dispatch", "push"):
        assert parallel_race(copy.deepcopy(pr), event) == []
    assert parallel_race([dict(leg, race_scope="none") for leg in pr], "pull_request") == []
    planned = copy.deepcopy(pr)
    assert parallel_race(planned, "pull_request") == cli_legs[:-1] + [reader]
    assert [{k: v for k, v in leg.items() if k != "parallel_race"} for leg in planned] == pr
    print("ok: PR bootstrap shards and narrowed reader go to a separate runner with original D23 flags")
    print("ci-go-batch self-test passed")


def main(argv):
    if argv == ["--self-test"]:
        self_test()
        return
    if len(argv) == 4 and argv[0] == "shard":
        i, n = map(int, argv[1:3])
        if not 1 <= i <= n:
            raise ValueError("invalid bootstrap shard")
        shards = bootstrap_shards(sys.stdin.read().splitlines(), n, json.loads(Path(argv[3]).read_text()))
        print("\n".join(sorted(shards[i - 1])))
        return
    if len(argv) == 2 and argv[0] == "verify-race":
        verify_race(argv[1])
        return
    if len(argv) == 2 and argv[0] == "verify-pr-race":
        verify_pr_race(argv[1])
        return
    if len(argv) == 2 and argv[0] in ("regenerate", "bootstrap"):
        print(json.dumps(regenerate(argv[1], argv[0] == "bootstrap"), indent=2) + "\n", end="")
        return
    ci = selector()
    table = json.loads(TABLE.read_text())
    durations = table["modules"]
    modules = json.loads(os.environ["DISCOVERED_MODULES"])
    if argv == ["discover"]:
        batches = pack(modules, durations, ci.SPLITS, ci.cache_group)
        independent = [m.removeprefix("./") for m in os.environ["WORKSPACE_MODULES"].splitlines() if m]
        check_partition(modules, batches, independent)
        validate_layout(modules, batches, durations, ci.SPLITS, ci.cache_group)
        if "backend/cli" in modules:
            check_bootstrap_legs(ci.legs_for("backend/cli"), ci)
        print(json.dumps(batches, separators=(",", ":")))
    elif argv == ["select"]:
        batches = json.loads(os.environ["GO_BATCHES"])
        validate_layout(modules, batches, durations, ci.SPLITS, ci.cache_group)
        selection = json.load(sys.stdin)
        before = len(selection["go"])
        event = os.environ["GITHUB_EVENT_NAME"]
        check_event_coverage(selection["go"], modules, ci, event)
        if event != "push":  # a push plans only each cache group's saver (its static leg, no shards)
            check_bootstrap_legs(selection["go"], ci)
        selection["go"] = batch_selection(selection["go"], modules, batches)
        selection["go_race"] = parallel_race(selection["go"], os.environ["GITHUB_EVENT_NAME"])
        print("Go batching: %d selected legs -> %d jobs" % (before, len(selection["go"])), file=sys.stderr)
        for job in selection["go"]:
            if "batch" in job:
                print("  %s: %s" % (job["module"], ", ".join(g["module"] for g in job["batch"])), file=sys.stderr)
        print(json.dumps(selection, separators=(",", ":")))
    elif argv == ["estimate"]:
        batches = pack(modules, durations, ci.SPLITS, ci.cache_group)
        legs = [g for m in modules for g in ci.legs_for(m)]
        jobs = batch_selection(legs, modules, batches)
        print("Historical runs: %d; observed Go slots/run: %s" % (table["push_runs"], table["observed_push_go_slots"]))
        print("Current full run: %d modules; %d -> %d Go job slots (%.1f%% fewer)" % (len(modules), len(legs), len(jobs), 100*(1-len(jobs)/len(legs))))
        for b in batches:
            if len(b) > 1:
                print("  batch p90 budget %ds: %s" % (sum(durations[m]["p90_seconds"] for m in b), ", ".join(b)))
    else:
        raise ValueError(__doc__)


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except (ValueError, KeyError) as error:
        print("ci-go-batch: " + str(error), file=sys.stderr)
        sys.exit(1)
