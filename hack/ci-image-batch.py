#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Deterministic image-smoke batches, applied AFTER ci-select's unchanged image selection.

  SMOKE_ALL='[...]' SMOKE='[...]' python3 hack/ci-image-batch.py select   # matrix JSON on stdout
  python3 hack/ci-image-batch.py estimate                                 # job count + critical path
  python3 hack/ci-image-batch.py --self-test

Every image is still built and checked exactly once per run, now two to a runner (hack/image-smoke.sh
gives each its own log group and verdict line). The pairing is fixed from the FULL image list and the
measured durations in hack/ci-image-durations.json: longest with shortest, so no pair is much longer
than the longest image alone. Selection only REMOVES members, never repacks, so a pull request that
touches one image still runs one job. An image without a measurement stays alone, so a new image gets
its own job until measured. Partitions are proven: the batches cover the full list exactly once, and
the selected matrix covers the selected images exactly once. Anything else raises, so discover fails
and ci-complete fails with it.
"""
import collections
import json
import os
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parent.parent
TABLE = ROOT / "hack/ci-image-durations.json"
PER_RUNNER = 2


def check_list(name, xs):
    if not isinstance(xs, list) or any(not isinstance(m, str) or not m for m in xs):
        raise ValueError("%s is malformed" % name)
    if len(set(xs)) != len(xs):
        raise ValueError("%s contains duplicates" % name)


def check_partition(images, batches):
    """The batches are exactly the images: nothing omitted, nothing built twice, nothing invented."""
    check_list("image list", images)
    if not images:
        raise ValueError("image list is empty")
    if not isinstance(batches, list) or any(not isinstance(b, list) or not b for b in batches):
        raise ValueError("batch plan is malformed or has an empty batch")
    flat = [m for b in batches for m in b]
    if collections.Counter(flat) != collections.Counter(images):
        c = collections.Counter(flat)
        raise ValueError("batch union != images: missing=%s extra=%s duplicates=%s" % (
            sorted(set(images) - set(flat)), sorted(set(flat) - set(images)), sorted(m for m, n in c.items() if n > 1)))


def pack(images, durations):
    known = sorted((m for m in images if m in durations), key=lambda m: (-durations[m]["max_seconds"], m))
    batches = [[m] for m in sorted(m for m in images if m not in durations)]
    lo, hi = 0, len(known) - 1
    while lo <= hi:
        batches.append(sorted([known[lo], known[hi]]) if lo < hi else [known[lo]])
        lo, hi = lo + 1, hi - 1
    batches = sorted(batches)
    check_partition(images, batches)
    return batches


def select(images, batches, selected):
    """Matrix entries for the selected images only: every batch minus its unselected members."""
    check_partition(images, batches)
    check_list("selected images", selected)
    if set(selected) - set(images):
        raise ValueError("selected an unknown image: %s" % sorted(set(selected) - set(images)))
    out = []
    for b in batches:
        mine = [m for m in b if m in selected]
        if mine:
            out.append(dict(name="+".join(m.split("/")[-1] for m in mine), modules=" ".join(mine)))
    flat = [m for e in out for m in e["modules"].split()]
    if collections.Counter(flat) != collections.Counter(selected):
        raise ValueError("batching dropped or duplicated a selected image")
    return out


def table():
    return json.loads(TABLE.read_text())["modules"]


def estimate(images, durations):
    batches = pack(images, durations)
    single = max(durations.get(m, {"max_seconds": 0})["max_seconds"] for m in images)
    return len(images), len(batches), single


def self_test():
    durations = table()
    images = sorted(durations) + ["backend/services/brand-new"]
    batches = pack(images, durations)
    assert batches == pack(list(reversed(images)), durations)
    assert [["backend/services/brand-new"]] == [b for b in batches if "backend/services/brand-new" in b]
    assert all(len(b) <= PER_RUNNER for b in batches)
    print("ok: partition proven, deterministic under reordering; an unmeasured image stays alone")
    full = select(images, batches, images)
    assert sorted(m for e in full for m in e["modules"].split()) == sorted(images)
    assert len(full) == len(batches)
    one = select(images, batches, [images[3]])
    assert len(one) == 1 and one[0]["modules"] == images[3]
    assert select(images, batches, []) == []
    print("ok: a full run builds every image once; one selected image is one job; none is none")

    def refuses(label, fn):
        try:
            fn()
        except ValueError as e:
            print("ok: %s rejected: %s" % (label, e))
        else:
            raise AssertionError("accepted " + label)

    refuses("a plan that omits an image", lambda: check_partition(images, [b for b in batches[1:]]))
    refuses("a plan that omits one member of a pair", lambda: check_partition(images, [b[:1] if len(b) > 1 else b for b in batches]))
    refuses("a plan that builds an image twice", lambda: check_partition(images, batches + [batches[0][:1]]))
    refuses("a plan with an invented image", lambda: check_partition(images, batches + [["backend/services/ghost"]]))
    refuses("an empty batch", lambda: check_partition(images, batches + [[]]))
    refuses("a duplicated image list", lambda: check_partition(images + images[:1], batches))
    refuses("an empty image list", lambda: check_partition([], []))
    refuses("a selection naming an unknown image", lambda: select(images, batches, ["backend/services/ghost"]))
    refuses("a selection with a duplicate", lambda: select(images, batches, images[:1] * 2))
    refuses("a stale plan that drops an image from selection", lambda: select(images, batches[1:], images))
    n, jobs, single = estimate(sorted(durations), durations)
    assert jobs == (n + 1) // 2
    print("ok: %d images -> %d jobs; longest single image %ds" % (n, jobs, single))


def main(argv):
    if argv[1:] == ["--self-test"]:
        return self_test()
    if argv[1:] == ["estimate"]:
        durations = table()
        n, jobs, single = estimate(sorted(durations), durations)
        print("images %d, jobs %d, longest single image %ds" % (n, jobs, single))
        for b in pack(sorted(durations), durations):
            print("  %4ds  %s" % (sum(durations[m]["max_seconds"] for m in b), " + ".join(b)))
        return
    if argv[1:] == ["select"]:
        images = json.loads(os.environ["SMOKE_ALL"])
        selected = json.loads(os.environ["SMOKE"])
        print(json.dumps(select(images, pack(images, table()), selected), separators=(",", ":")))
        return
    sys.exit(__doc__)


if __name__ == "__main__":
    try:
        main(sys.argv)
    except (ValueError, KeyError, json.JSONDecodeError) as e:
        sys.exit("ci-image-batch: %s" % e)
