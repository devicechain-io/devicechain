#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Check every first-parent landing for append-only migration chains.

Use --base REF [--head REF] locally or --github-event in CI. The Go reader
compares actual checkouts, with independently read predecessor chains at the
registry cutover. Exit 0 means all landings passed, 1 means a chain changed
incompatibly, and 2 means the check could not be completed.
"""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


READER = "backend/tools/migrationdiff/chaincheck"
MARKER = "backend/core/rdb/migrationreg/chain.go"
SOURCES = ("main.go", "listing.go", "sources.go")
SOURCE_ROOT = Path(__file__).resolve().parent.parent


class Undecided(Exception):
    """The check could not be completed."""


def git(*args):
    out = subprocess.run(["git", *args], capture_output=True, check=True)
    return out.stdout


def commit(ref):
    return git("rev-parse", "--verify", "--end-of-options", ref + "^{commit}").decode().strip()


def event_sha(value, field):
    if not isinstance(value, str) or not re.fullmatch(r"[a-f0-9]{40}", value) or value == "0" * 40:
        raise Undecided(f"missing or invalid {field}")
    return value


def github_range():
    event = os.environ["GITHUB_EVENT_NAME"]
    head = event_sha(os.environ.get("GITHUB_SHA"), "GITHUB_SHA")
    if commit("HEAD") != head:
        raise Undecided("the checkout does not match GITHUB_SHA")
    if event in ("schedule", "workflow_dispatch"):
        return commit(head + "^1"), head, None

    with open(os.environ["GITHUB_EVENT_PATH"], encoding="utf-8") as f:
        payload = json.load(f)
    if event == "pull_request":
        pr = payload.get("pull_request", {})
        base = event_sha(pr.get("base", {}).get("sha"), "pull_request.base.sha")
        pr_head = event_sha(pr.get("head", {}).get("sha"), "pull_request.head.sha")
        return base, head, pr_head
    if event == "merge_group":
        group = payload.get("merge_group", {})
        base = event_sha(group.get("base_sha"), "merge_group.base_sha")
        expected = event_sha(group.get("head_sha"), "merge_group.head_sha")
    elif event == "push":
        base = event_sha(payload.get("before"), "push.before")
        expected = event_sha(payload.get("after"), "push.after")
    else:
        raise Undecided(f"no landing range policy for event {event!r}")
    if expected != head:
        raise Undecided(f"{event} event head does not match GITHUB_SHA")
    return base, head, None


def reader_sources(base, dst):
    # The first landing installs the reader. Every subsequent run takes its
    # reader from the actual base. Later landings can change the source they
    # are inspected with only after the new reader itself has landed.
    paths = git("ls-tree", "--full-tree", "-r", "--name-only", "-z", base, "--", READER)
    if not paths:
        if git("rev-parse", "--is-shallow-repository").strip() != b"false":
            raise Undecided("shallow repository: cannot establish that the base predates registration")
        # A missing marker at base is insufficient: it could have been
        # removed in a previous landing. Inspect its full reachable history.
        if git("log", "-1", "--full-history", "--format=%H", base, "--", MARKER).strip():
            raise Undecided(f"the base commit has registry history but is missing its reader at {READER}")
        return [SOURCE_ROOT / READER / name for name in SOURCES]
    present = set(paths.decode().split("\0"))
    source = []
    for name in SOURCES:
        path = f"{READER}/{name}"
        if path not in present:
            raise Undecided(f"the base commit's reader is missing {path}")
        file = dst / name
        file.write_bytes(git("show", f"{base}:{path}"))
        source.append(file)
    return source


def parse_listing(text, where):
    """Read the checked head listing returned by the protected reader."""
    areas = {}
    for line in text.splitlines():
        fields = line.split("\t")
        if len(fields) != 3 or fields[0] not in ("chain", "legacy") or not fields[1]:
            raise Undecided(f"{where}: malformed migration listing row {line!r}")
        kind, area, migration_id = fields
        rows = areas.setdefault(area, {"chain": [], "legacy": None})
        if kind == "chain" and migration_id:
            rows["chain"].append(migration_id)
        elif kind == "legacy" and rows["legacy"] is None:
            rows["legacy"] = [migration_id] if migration_id else []
        elif kind == "legacy" and rows["legacy"] and migration_id:
            rows["legacy"].append(migration_id)
        else:
            raise Undecided(f"{where}: invalid migration listing row {line!r}")
    if not areas:
        raise Undecided(f"{where}: empty migration listing")
    for area, rows in areas.items():
        chain, legacy = rows["chain"], rows["legacy"]
        if not chain or legacy is None or chain[:len(legacy)] != legacy:
            raise Undecided(f"{where}: incomplete or incoherent migration listing for {area}")
    return areas


def run_reader(base, head, pr_head):
    with tempfile.TemporaryDirectory(prefix="dc-chain-reader-") as tmp:
        dst = Path(tmp)
        sources = reader_sources(base, dst)
        reader = dst / ("chaincheck.exe" if os.name == "nt" else "chaincheck")
        # Build the stdlib-only binary outside the candidate workspace. Its
        # probes use each checkout's own workspace and dependencies.
        env = dict(os.environ, GOWORK="off")
        subprocess.run(["go", "build", "-o", str(reader), *map(str, sources)], env=env, cwd=dst, check=True)
        args = [str(reader), "--base", base, "--head", head]
        if pr_head:
            args += ["--pr-head", pr_head]
        result = subprocess.run(args, stdout=subprocess.PIPE, encoding="utf-8")
        if result.returncode == 0:
            areas = parse_listing(result.stdout, head)
            count = sum(len(rows["chain"]) for rows in areas.values())
            print(f"migration chains only append ({len(areas)} areas, {count} IDs at head)")
        elif result.returncode in (1, 2):
            print(result.stdout, end="")
        else:
            raise Undecided(f"the chain reader exited unexpectedly with status {result.returncode}")
        return result.returncode


def main(argv):
    if argv == ["--self-test"]:
        return subprocess.run([sys.executable, str(SOURCE_ROOT / "hack/test-check-migration-chains.py")]).returncode
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--github-event", action="store_true")
    parser.add_argument("--base")
    parser.add_argument("--head")
    args = parser.parse_args(argv)
    if args.github_event and (args.base or args.head):
        parser.error("--github-event selects both endpoints")
    if not args.github_event and not args.base:
        parser.error("--base is required outside --github-event")
    try:
        endpoints = github_range() if args.github_event else (commit(args.base), commit(args.head or "HEAD"), None)
        return run_reader(*endpoints)
    except subprocess.CalledProcessError as err:
        details = (err.stderr or b"").decode("utf-8", "replace").strip()
        print(f"UNDECIDED: {err}{': ' + details if details else ''}", file=sys.stderr)
    except (Undecided, OSError, KeyError, ValueError, AttributeError) as err:
        print(f"UNDECIDED: {err}", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
