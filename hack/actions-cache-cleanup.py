# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Inventory repository Actions caches and optionally prune aged closed-PR entries."""

import argparse
from collections import Counter
from datetime import datetime, timedelta, timezone
import json
import os
import re
import subprocess
import sys
import time


PR_REF = re.compile(r"refs/pull/([1-9][0-9]*)/merge")
MIN_CLOSED_AGE = timedelta(hours=24)
FAMILY_PREFIXES = (
    "go-build-db", "go-build", "setup-go", "fleet-runner-go", "pg17-operand",
    "node-cache", "playwright", "envtest", "tofu-plugins", "tofu-archive",
    "fleet-runner-tofu", "kind", "buildkit",
)


class ApiError(Exception):
    """An API request failed or returned an unreadable response."""


def github_api(repo):
    deadline = time.monotonic() + 7 * 60

    def request(endpoint, method="GET", *, paginate=False):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("cache cleanup exceeded its API time budget")
        cmd = ["gh", "api", "--method", method, f"repos/{repo}/{endpoint}"]
        if paginate:
            cmd.extend(["--paginate", "--slurp"])
        try:
            result = subprocess.run(cmd, check=True, capture_output=True, encoding="utf-8",
                                    timeout=min(remaining, 90 if paginate else 15))
            return json.loads(result.stdout) if method == "GET" else None
        except subprocess.CalledProcessError as exc:
            raise ApiError(f"{method} {endpoint}: {exc.stderr.strip()!r}") from exc
        except (subprocess.TimeoutExpired, ValueError) as exc:
            raise ApiError(f"{method} {endpoint}: {exc}") from exc

    return request


def inventory(api):
    # List every page before deleting. Deleting while paging can shift later pages.
    pages = api("actions/caches?per_page=100&sort=created_at&direction=asc", paginate=True)
    if not isinstance(pages, list) or not pages:
        raise ValueError("missing cache inventory pages")
    caches = {}
    for page in pages:
        rows = page["actions_caches"]
        if not isinstance(rows, list):
            raise ValueError("invalid cache inventory page")
        for row in rows:
            cache_id, ref, key, size = (row[k] for k in ("id", "ref", "key", "size_in_bytes"))
            if (type(cache_id) is not int or cache_id < 1 or not isinstance(ref, str)
                    or not isinstance(key, str) or type(size) is not int or size < 0):
                raise ValueError("invalid cache inventory row")
            entry = (ref, key, size)
            if caches.setdefault(cache_id, entry) != entry:
                raise ValueError(f"conflicting inventory rows for cache ID {cache_id}")
    return caches


def pr_status(api, number, cutoff):
    try:
        pr = api(f"pulls/{number}")
        if type(pr["number"]) is not int or pr["number"] != number:
            return "indeterminate"
        if pr["state"] == "open":
            return "open"
        if pr["state"] != "closed":
            return "indeterminate"
        closed = datetime.fromisoformat(pr["closed_at"])
        merged = pr.get("merged_at")
        if merged is not None:
            closed = max(closed, datetime.fromisoformat(merged))
        return "eligible" if closed <= cutoff else "closed less than 24h ago"
    except (ApiError, KeyError, TypeError, ValueError):
        return "indeterminate"


def family(key):
    return next((prefix for prefix in FAMILY_PREFIXES if key == prefix or key.startswith(prefix + "-")), "other")


def cleanup(api, now, *, prune=False, emit=print):
    cutoff = now - MIN_CLOSED_AGE
    emit("Mode: prune" if prune else "Mode: report only")
    caches = inventory(api)
    decisions = {}
    eligible = []
    totals = Counter()
    candidate_bytes = Counter()
    for cache_id, (ref, key, size) in caches.items():
        label = family(key)
        groups = [(label, "all refs"), (label, ref)]
        for group in groups:
            totals[group] += size
        match = PR_REF.fullmatch(ref)
        if not match:
            continue
        number = int(match[1])
        if number not in decisions:
            decisions[number] = pr_status(api, number, cutoff)
        if decisions[number] != "eligible":
            continue
        eligible.append((cache_id, number, size))
        for group in groups:
            candidate_bytes[group] += size
        emit(f"Would delete ID {cache_id}: {size} bytes, {ref}, key {key!r}")

    for number, status in sorted(decisions.items()):
        if status != "eligible":
            emit(f"Skip PR #{number}: {status}")
    emit(f"Inventory: {len(caches)} entries, {sum(size for _, _, size in caches.values())} bytes")
    emit(f"Eligible: {len(eligible)} entries, {sum(size for _, _, size in eligible)} bytes")
    emit("Family / ref: total bytes / eligible bytes")
    for (label, ref), size in sorted(totals.items()):
        emit(f"{label} / {ref!r}: {size} / {candidate_bytes[label, ref]}")

    if prune:
        for cache_id, number, size in eligible:
            # A PR may reopen after the inventory or after another cache was deleted.
            status = pr_status(api, number, cutoff)
            if status != "eligible":
                emit(f"Skip ID {cache_id}: PR #{number} recheck is {status}")
                continue
            api(f"actions/caches/{cache_id}", method="DELETE")
            emit(f"Deleted ID {cache_id}: {size} bytes")


def self_test():
    now = datetime(2026, 12, 21, 12, tzinfo=timezone.utc)
    old = "2026-12-20T12:00:00Z"
    recent = "2026-12-20T12:00:01Z"
    refs = ["refs/pull/1/merge", "refs/pull/1/merge", "refs/pull/2/merge", "refs/pull/3/merge",
            "refs/pull/4/merge", "refs/pull/5/merge", "refs/pull/6/merge", "refs/pull/7/merge",
            "refs/heads/main", "refs/pull/8/head", "refs/pull/9/merge/extra", "refs/pull/01/merge",
            "refs/heads/gh-readonly-queue/main/pr-1-test"]
    entries = [dict(id=i, ref=ref, key="node-cache-Linux-x64-npm-test", size_in_bytes=i)
               for i, ref in enumerate(refs, 1)]
    pulls = {
        1: dict(number=1, state="closed", closed_at=old),
        2: dict(number=2, state="closed", closed_at=old, merged_at=old),
        3: dict(number=3, state="open", closed_at=None),
        4: dict(number=4, state="closed", closed_at=recent),
        5: dict(number=5, state="closed", closed_at="2026-12-20T08:00:00"),
        7: dict(number=7, state="closed", closed_at=old, merged_at=recent),
    }
    calls = []
    reads = Counter()

    def fixture(endpoint, method="GET", *, paginate=False):
        calls.append((method, endpoint))
        if endpoint.startswith("actions/caches?"):
            assert paginate and method == "GET"
            return [{"actions_caches": entries[:5]}, {"actions_caches": entries[4:]}]
        if method == "DELETE":
            return None
        number = int(endpoint.removeprefix("pulls/"))
        reads[number] += 1
        if number == 6 or (number == 2 and reads[number] == 2):
            raise ApiError("fixture lookup failure")
        if number == 1 and reads[number] == 3:
            return dict(number=1, state="open", closed_at=None)
        return pulls[number]

    lines = []
    cleanup(fixture, now, emit=lines.append)
    assert all(method == "GET" for method, _ in calls)
    assert reads == Counter(dict.fromkeys(range(1, 8), 1)), reads
    assert [line.split(":")[0] for line in lines if line.startswith("Would delete")] == [
        "Would delete ID 1", "Would delete ID 2", "Would delete ID 3"]
    assert "Inventory: 13 entries, 91 bytes" in lines
    assert "Eligible: 3 entries, 6 bytes" in lines
    assert "node-cache / 'refs/pull/1/merge': 3 / 3" in lines
    assert "node-cache / 'refs/heads/main': 9 / 0" in lines

    calls.clear()
    reads.clear()
    cleanup(fixture, now, prune=True, emit=lines.append)
    assert calls[-4:] == [("GET", "pulls/1"), ("DELETE", "actions/caches/1"),
                         ("GET", "pulls/1"), ("GET", "pulls/2")], calls
    assert [endpoint for method, endpoint in calls if method == "DELETE"] == ["actions/caches/1"]
    print("Actions cache cleanup self-test passed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--prune", action="store_true", help="delete older closed-PR caches by ID")
    mode.add_argument("--self-test", action="store_true", help="run offline fixtures")
    args = parser.parse_args()
    if args.self_test:
        self_test()
        return 0
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    if not re.fullmatch(r"[\w.-]+/[\w.-]+", repo, re.ASCII):
        parser.error("GITHUB_REPOSITORY must be owner/repo")
    try:
        cleanup(github_api(repo), datetime.now(timezone.utc), prune=args.prune)
    except (ApiError, KeyError, OSError, TypeError, ValueError) as exc:
        print(f"Cache cleanup failed: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
