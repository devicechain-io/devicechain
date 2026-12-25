# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Skip redundant Go cache population only for a queue-tested main landing."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def tested_commit(sha, runs):
    # A main push alone (or an older landing with an identical tree) is not
    # queue evidence for the plain tests. Require this workflow to have passed on
    # this exact SHA. Before tagging, the release guard checks full race separately.
    return any(
        run["event"] == "merge_group"
        and run["status"] == "completed"
        and run["conclusion"] == "success"
        and run["head_branch"].startswith("gh-readonly-queue/main/")
        and run["head_sha"] == sha
        for run in runs
    )


def prove_landing():
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
    sha = os.environ["GITHUB_SHA"]
    if (event["after"] != sha or event["forced"] is not False
            or event["created"] is not False or event["deleted"] is not False):
        return
    runs = subprocess.check_output([
        "gh", "api", "repos/{owner}/{repo}/actions/workflows/ci.yml/runs?event=merge_group&head_sha=" + sha,
    ], timeout=15)
    if tested_commit(sha, json.loads(runs)["workflow_runs"]):
        print("tested_sha=" + sha)


def skip_population(env, entry):
    # cache-hit is the restore action's exact-match verdict. In particular,
    # "false" (prefix restore) is a nonempty string, not evidence of a hit.
    return (
        env.get("GITHUB_EVENT_NAME") == "push"
        and env.get("GITHUB_REF") == "refs/heads/main"
        and re.fullmatch("[0-9a-f]{40}", env.get("GITHUB_SHA", "")) is not None
        and env.get("TESTED_SHA") == env["GITHUB_SHA"]
        and entry.get("cache_save") is True
        and entry.get("static") is True
        and entry.get("race_scope") == "all"
        and "batch" not in entry
        and env.get("RESTORE_OUTCOME") == "success"
        and env.get("CACHE_HIT") == "true"
    )


def self_test():
    import yaml

    sha, other = "a" * 40, "b" * 40
    run = dict(event="merge_group", status="completed", conclusion="success",
               head_branch="gh-readonly-queue/main/pr-1-abc", head_sha=sha)
    assert tested_commit(sha, [run])
    for change in (dict(event="push"), dict(conclusion="failure"), dict(status="queued"),
                   dict(head_branch="gh-readonly-queue/other/pr-1-abc"), dict(head_sha=other)):
        assert not tested_commit(sha, [dict(run, **change)]), change
    env = dict(GITHUB_EVENT_NAME="push", GITHUB_REF="refs/heads/main", GITHUB_SHA=sha,
               TESTED_SHA=sha, RESTORE_OUTCOME="success", CACHE_HIT="true")
    saver = dict(cache_save=True, static=True, race_scope="all")
    assert skip_population(env, saver), "exact hit must skip"
    print("ok: queue-tested main saver skips population on exact hit")
    for label, change in [
        ("prefix", dict(CACHE_HIT="false")), ("miss or empty output", dict(CACHE_HIT="")),
        ("lookup error", dict(RESTORE_OUTCOME="failure")), ("ambiguous hit", dict(CACHE_HIT="TRUE")),
        ("unproven landing", dict(TESTED_SHA="")), ("other commit", dict(TESTED_SHA=other)),
        ("other branch", dict(GITHUB_REF="refs/heads/other")),
        *((event, dict(GITHUB_EVENT_NAME=event)) for event in
          ("schedule", "workflow_dispatch", "merge_group", "pull_request")),
    ]:
        assert not skip_population(dict(env, **change), saver), label
        print("ok: full population on", label)
    for change in (dict(cache_save=False), dict(static=False), dict(race_scope="none"), dict(race_scope="changed"), dict(batch=[saver])):
        assert not skip_population(env, dict(saver, **change)), change

    workflow = Path(__file__).resolve().parents[1] / ".github/workflows/ci.yml"
    jobs = yaml.safe_load(workflow.read_text(encoding="utf-8"))["jobs"]
    chains = jobs["migration-chains"]
    assert "if" not in chains and "needs" not in chains and "continue-on-error" not in chains
    assert any(step.get("run") == "python3 hack/check-migration-chains.py --github-event"
               and "if" not in step and "continue-on-error" not in step for step in chains["steps"])
    assert "migration-chains" in jobs["ci-complete"]["needs"]
    print("ok: independent migration-chain event check required on hits and misses")

    steps = {s.get("name"): s for s in jobs["go"]["steps"]}
    restore = steps["Restore the Go build cache"]
    assert restore["with"]["key"] == (
        "go-build-${{ runner.os }}-${{ runner.arch }}-${{ steps.setup-go.outputs.go-version }}-"
        "[${{ matrix.entry.cache_group }}]-${{ hashFiles('go.work', 'go.work.sum', '**/go.mod', '**/go.sum') }}"
    ), "changed key inputs must miss"
    decision = steps["Decide Go cache population"]
    assert decision["env"]["CACHE_HIT"] == "${{ steps.go-cache.outputs.cache-hit }}"
    assert decision["env"]["RESTORE_OUTCOME"] == "${{ steps.go-cache.outcome }}"
    assert decision["env"]["TESTED_SHA"] == "${{ needs.discover.outputs.tested_sha }}"
    assert decision["if"] == "needs.discover.outputs.cache_warm == 'true'"
    assert "steps.go-cache.outputs.cache-hit != 'true'" in steps["Save the Go build cache"]["if"]
    for name in ("Resolve this leg's packages", "go build", "go test", "race detector"):
        assert "steps.warm.outputs.skip != 'true'" in steps[name]["if"], name
    for name in ("govulncheck (reachable vulnerabilities)", "Restore the envtest assets", "Save the envtest assets", "envtest binaries"):
        assert "steps.warm" not in steps[name]["if"], name
    # The envtest assets are restored on every leg that needs them, and only saved by main.
    assert steps["Restore the envtest assets"]["uses"].startswith("actions/cache/restore@")
    save = steps["Save the envtest assets"]
    assert save["uses"].startswith("actions/cache/save@")
    assert "github.ref == 'refs/heads/main'" in save["if"] and "cache-hit != 'true'" in save["if"]
    print("ok: immutable key, population, live advisory and envtest wiring")


if __name__ == "__main__":
    if sys.argv[1:] == ["--self-test"]:
        self_test()
    elif sys.argv[1:] == ["--prove"]:
        prove_landing()
    elif sys.argv[1:] == ["--decide"]:
        if skip_population(os.environ, json.loads(os.environ["ENTRY"])):
            print("skip=true")
    else:
        sys.exit("expected --prove, --decide or --self-test")
