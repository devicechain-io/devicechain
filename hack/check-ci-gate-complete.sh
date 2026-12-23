#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Asserts that ci.yml's `ci-complete` gate lists EVERY other job in its `needs`.
#
# 🔴 Why this exists. `ci-complete` is the single check branch protection
# requires, and it is only as complete as a hand-written list — GitHub Actions
# has no "needs: every job". So a new job added to ci.yml is unguarded by
# default: it runs, it can fail, and the gate goes green anyway. Nothing about
# that failure looks different from a passing run, because the gate reports on
# the jobs it was told about rather than on the workflow.
#
# This repo has already been bitten by exactly that shape once, on a different
# aggregate job whose `needs` omitted the frontend.
#
# Exercise the workflow's actual Bash verdict with synthetic needs. A steps
# list containing only "true" has the right structure but guards nothing.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
case "$#:${1:-}" in
  0:|1:--self-test) ;;
  *) echo "usage: $0 [--self-test]" >&2; exit 2 ;;
esac

"${PYTHON:-python3}" -I - "$ROOT/.github/workflows/ci.yml" "$BASH" "${1:-}" <<'PY'
import copy
import json
import os
import re
import subprocess
import sys
from collections import Counter

try:
    import yaml
except ImportError:
    sys.exit("ERROR: PyYAML is unavailable, so the workflow could not be checked.")

path, bash, mode = sys.argv[1:]
with open(path, encoding="utf-8") as fh:
    workflow = yaml.safe_load(fh)
jobs = workflow["jobs"]


def fleet_tests():
    """Every top-level Test function in the two packages the legs cover, read from the sources."""
    root = os.path.dirname(os.path.dirname(os.path.dirname(path)))
    found = []
    for pkg in ("tofurun", "tofurun/slotfence"):
        directory = os.path.join(root, "backend", "fleet", pkg)
        for name in sorted(os.listdir(directory)):
            if name.endswith("_test.go"):
                with open(os.path.join(directory, name), encoding="utf-8") as fh:
                    found += [(pkg, m) for m in re.findall(r"^func (Test\w+)\(t \*testing\.T\)", fh.read(), re.M)]
    return found


def inspect_fleet_runner(jobs):
    # The unsplit job ran every test in ./tofurun and ./tofurun/slotfence once (10 + 8 tagged tests).
    # It is now a matrix: legs that run named tests plus one that skips those same names. Prove from
    # the sources that every test is executed by exactly one leg, and that each leg's exact count is
    # what the sources say it passes.
    template = 'go test -tags fleetpg -count=1 -timeout 20m -json "-$MODE" "^($NAMES)\\$" ./tofurun ./tofurun/slotfence'
    expected = Counter({
        ("fleet-runner", "suite"): 1,
        ("fleet-runner-image", "build and verify image"): 1,
        ("fleet-runner-image", "docker run --pull never --rm fleet-runner:ci check"): 1,
    })
    actual = Counter()
    for name in ("fleet-runner", "fleet-runner-image"):
        job = jobs[name]
        if job.get("needs") != "discover" or job.get("if") != "needs.discover.outputs.fleet_runner == 'true'":
            raise ValueError(f"{name} must follow the fleet-runner plan")
        for step in job["steps"]:
            commands = [line.strip() for line in step.get("run", "").splitlines()
                        if line.strip().startswith("go test ")
                        or (line.strip().startswith("docker run ") and "fleet-runner:ci" in line)]
            if name == "fleet-runner" and commands:
                if len(commands) != 1 or not commands[0].startswith(template) \
                        or "| ../../hack/check-fleetpg-count.sh TestFleetPG 1 \"$TOP\"" not in commands[0]:
                    raise ValueError(f"fleet-runner suite command changed: {commands}")
                if step.get("env", {}).get("MODE") != "${{ matrix.mode }}" \
                        or step["env"].get("NAMES") != "${{ matrix.names }}" or step["env"].get("TOP") != "${{ matrix.top }}":
                    raise ValueError("fleet-runner suite must take its mode, names and count from the matrix")
                commands = ["suite"]
            if step.get("uses", "").startswith("docker/build-push-action@"):
                inputs = step.get("with", {})
                if (inputs.get("file") != "${{ steps.context.outputs.path }}/backend/fleet/tofurun/image/Dockerfile"
                        or inputs.get("no-cache-filters") != "verify" or inputs.get("load") is not True
                        or inputs.get("tags") != "fleet-runner:ci" or "target" in inputs):
                    raise ValueError("fleet-runner must build the final image and execute the verify stage")
                commands.append("build and verify image")
            if commands and ("if" in step or step.get("continue-on-error", False) is not False):
                raise ValueError(f"{name} checks must execute and block ci-complete")
            actual.update((name, command) for command in commands)
    if actual != expected:
        raise ValueError(f"fleet-runner inventory mismatch: missing {list((expected - actual).elements())}, "
                         f"extra {list((actual - expected).elements())}")
    legs = jobs["fleet-runner"].get("strategy", {}).get("matrix", {}).get("include", [])
    if jobs["fleet-runner"]["strategy"].get("fail-fast") is not False or "exclude" in jobs["fleet-runner"]["strategy"]["matrix"]:
        raise ValueError("fleet-runner legs must all run and none may be excluded")
    if [leg.get("leg") for leg in legs] != sorted({leg.get("leg") for leg in legs}) or len(legs) < 2:
        raise ValueError("fleet-runner legs must be uniquely named")
    tests = fleet_tests()
    known = {name for _, name in tests}
    runs = Counter()
    for leg in legs:
        names = leg.get("names", "").split("|")
        if leg.get("mode") not in ("run", "skip") or "" in names or len(set(names)) != len(names):
            raise ValueError(f"fleet-runner leg {leg.get('leg')} has a malformed mode or name list")
        if set(names) - known:
            raise ValueError(f"fleet-runner leg {leg['leg']} names tests that do not exist: {sorted(set(names) - known)}")
        executed = [name for name in known if (name in names) == (leg["mode"] == "run")]
        runs.update(executed)
        want = sum(1 for name in executed if name.startswith("TestFleetPG"))
        if leg.get("top") != want:
            raise ValueError(f"fleet-runner leg {leg['leg']} expects {leg.get('top')} tagged tests but the sources give {want}")
    bad = {name: runs[name] for name in known if runs[name] != 1}
    if bad:
        raise ValueError(f"fleet-runner tests not executed exactly once across the legs: {bad}")


def inspect_go_race(jobs):
    race = jobs["go-race"]
    if (race.get("needs") != "discover"
            or race.get("if") != "github.event_name == 'pull_request' && needs.discover.outputs.go_race_legs != '[]'"
            or race.get("strategy") != {"fail-fast": False,
                                        "matrix": {"entry": "${{ fromJson(needs.discover.outputs.go_race_legs) }}"}}):
        raise ValueError("go-race must run the exact PR plan in parallel with go")
    command = 'bash hack/go-ci-race.sh "$MODULE" "$RUNNER_TEMP/leg-args" "$RUNNER_TEMP"'
    race_steps = [step for step in race["steps"] if step.get("run") == command]
    if (len(race_steps) != 1 or "if" in race_steps[0]
            or race_steps[0].get("env") != {"MODULE": "${{ matrix.entry.module }}",
                                             "DC_RACE_SCOPE": "${{ matrix.entry.race_scope }}",
                                             "RACE_PKGS": "${{ matrix.entry.race_pkgs }}",
                                             "CLAIMS_FIXTURE": "${{ matrix.entry.claims_fixture }}"}
            or any(step.get("continue-on-error", False) is not False for step in race["steps"]
                   if step.get("id") != "go-cache")):
        raise ValueError("each PR race leg must enforce the D23 command once with the planned scope")
    plain = [step for step in jobs["go"]["steps"] if step.get("name") == "go test"]
    if (len(plain) != 1 or plain[0].get("if") != "${{ !matrix.entry.batch && steps.warm.outputs.skip != 'true' }}"
            or plain[0].get("continue-on-error", False) is not False):
        raise ValueError("the plain go test step must run on every event for every unbatched leg and block the job")
    inline = [step for step in jobs["go"]["steps"] if step.get("run") == command]
    if (len(inline) != 1 or inline[0].get("if") !=
            "${{ !matrix.entry.batch && !matrix.entry.parallel_race && steps.warm.outputs.skip != 'true' }}"
            or inline[0].get("continue-on-error", False) is not False):
        raise ValueError("each Go leg must run race inline or on the separate runner exactly once")


def inspect(jobs):
    gate = jobs.get("ci-complete")
    if not gate:
        raise ValueError("missing ci-complete")
    needs = gate.get("needs") or []
    if isinstance(needs, str):
        needs = [needs]
    missing = set(jobs) - set(needs) - {"ci-complete"}
    if missing:
        raise ValueError(f"unguarded jobs: {sorted(missing)}")
    if gate.get("name") != "ci-complete" or gate.get("if") != "always()":
        raise ValueError("ci-complete must report the required check on every run")
    # A tolerated failure can look like success in needs. Check the declaration,
    # including expressions, before trusting any result.
    for name, job in jobs.items():
        if job.get("continue-on-error", False) is not False:
            raise ValueError(f"unreviewed continue-on-error: {name}")
    # A tolerated step could hide a failed integration test or workspace audit.
    for name, output in (("integration", "integration"), ("integration-pg17", "integration_device_pg17")):
        job = jobs[name]
        plan = f"needs.discover.outputs.{output}"
        if (job.get("needs") != "discover" or job.get("if") != f"{plan} != '[]'"
                or job.get("strategy", {}).get("matrix") != {"leg": "${{ fromJson(" + plan + ") }}"}):
            raise ValueError(f"{name} must schedule every planned leg")
        for step in job.get("steps", []):
            if step.get("continue-on-error", False) is not False:
                raise ValueError(f"{name} steps must block ci-complete")
    for job in ("sim-traffic", "demo-platform", "demo-hud", "towerpulse-model", "harborpulse-model", "video-capture"):
        if jobs[job].get("needs") != "discover" or jobs[job].get("if") != "needs.discover.outputs.demo_checks != 'false'":
            raise ValueError(f"{job} must run unless explicitly excluded by discover")
    inspect_fleet_runner(jobs)
    inspect_go_race(jobs)
    versions = {"migrations", "migrations-pg17", "migrations-timescaledb-next"}
    checker = jobs["migrations-complete"]
    if set(checker["needs"]) != versions | {"discover"}:
        raise ValueError("migration receipts must cover every database")
    pinned = "needs.discover.outputs.migrations == 'true'"
    scope = "needs.discover.outputs.postgres_scope"
    extra = pinned + f" && ({scope} == 'full' || {scope} == 'full-pr')"
    for name in versions | {"migrations-complete"}:
        expected_if = {"migrations": pinned, "migrations-complete": "always() && " + pinned}.get(name, extra)
        if jobs[name].get("if") != expected_if:
            raise ValueError(f"{name} must follow the migrations plan")
        if any(step.get("continue-on-error", False) is not False for step in jobs[name]["steps"]):
            raise ValueError(f"{name} must enforce each step")
    for name in versions:
        step, = [s for s in jobs[name]["steps"] if s.get("id") == "verify"]
        major = "17" if name == "migrations-pg17" else "16"
        if (step.get("env", {}).get("MDIFF_EXPECT_PG_MAJOR") != major or "if" in step
                or step.get("run") != 'hack/migration-diff.sh verify "${{ matrix.part }}"'):
            raise ValueError(f"{name} must verify every part against PostgreSQL {major}")
        matrix = jobs[name]["strategy"]["matrix"]
        parts = matrix.get("part", [])
        if set(matrix) != {"part"} or sorted(parts) != ["planner", "replay", "replay-fleet", "schema"]:
            raise ValueError(f"{name} must schedule each part exactly once")
        outputs = {part: "${{ steps.verify.outputs." + part + " }}" for part in parts}
        outputs.update({part + "-count": "${{ steps.verify.outputs." + part + "-count }}"
                        for part in ("replay", "replay-fleet")})
        if jobs[name].get("outputs") != outputs:
            raise ValueError(f"{name} must publish a separate verdict for every matrix part")
    verdict = checker["steps"][-1]
    if (verdict.get("run") != "go run main.go complete" or "if" in verdict
            or verdict.get("working-directory") != "backend/tools/migrationdiff/verifyplan"
            or verdict.get("env", {}).get("NEEDS") != "${{ toJSON(needs) }}"):
        raise ValueError("migration verdict must check the completed stages from all needs")
    steps = gate.get("steps") or []
    verdicts = [step for step in steps if "run" in step]
    if [step.get("name") for step in verdicts] != ["every job succeeded", "Verify integration coverage",
                                                  "Verify split Go coverage", "Verify full race coverage"]:
        raise ValueError("expected ci-complete job, integration, split Go and full-race verdicts")
    step, integration, split, race = verdicts
    if ("if" in integration or integration.get("continue-on-error", False) is not False
            or integration.get("env") != {"INTEGRATION_ALL": "${{ needs.discover.outputs.integration_all }}",
                                          "INTEGRATION_PLAN": "${{ needs.discover.outputs.integration }}",
                                          "INTEGRATION_PG17_PLAN": "${{ needs.discover.outputs.integration_device_pg17 }}"}
            or integration["run"] != 'python3 -I hack/ci-test-inventory.py verify-integration "$RUNNER_TEMP/integration-evidence"'):
        raise ValueError("ci-complete must verify every planned integration leg's receipt")
    if (split.get("if") != "github.event_name == 'pull_request' && needs.discover.outputs.go_race_legs != '[]'"
            or split.get("continue-on-error", False) is not False
            or split.get("env") != {"GO_RACE_LEGS": "${{ needs.discover.outputs.go_race_legs }}"}
            or split["run"] != 'python3 -I hack/ci-go-batch.py verify-pr-race "$RUNNER_TEMP/race-evidence"'):
        raise ValueError("split PR legs must verify both recorded results")
    if (race.get("if") != "github.event_name == 'schedule' || github.event_name == 'workflow_dispatch'"
            or race.get("continue-on-error", False) is not False
            or race["run"] != 'python3 -I hack/ci-go-batch.py verify-race "$RUNNER_TEMP/race-evidence"'):
        raise ValueError("full-race runs must verify their recorded coverage")
    if "if" in step or step.get("continue-on-error", False) is not False:
        raise ValueError("conditional or tolerated verdict")
    if step.get("env", {}).get("NEEDS") != "${{ toJSON(needs) }}":
        raise ValueError("verdict must receive all needs")
    return step["run"]


def run_verdict(bash, script, env, cwd):
    if os.name == "nt":
        # Native jq writes CRLF to pipes by default. Bash reads the CR as
        # part of the job name and never recognizes a planned skip for go.
        script = 'jq() { command jq -b "$@"; }\n' + script
    return subprocess.run([bash, "-e", "-s"], input=script, text=True, encoding="utf-8",
                          cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30)


def exercise(script, *, report=False):
    script = r"""python3() {
  local output
  output=$("$CI_FIXTURE_PYTHON" "$@") || return
  printf '%s\n' "${output//$'\r'/}"
}
""" + script
    root = os.path.dirname(os.path.dirname(os.path.dirname(path)))

    def verdict(label, needs, green, event="merge_group", base="", error=""):
        env = dict(os.environ, NEEDS=json.dumps(needs), GITHUB_EVENT_NAME=event,
                   GITHUB_BASE_REF=base, GITHUB_REF="refs/heads/main", CI_FIXTURE_PYTHON=sys.executable)
        proc = run_verdict(bash, script, env, root)
        diagnostic = error or "::error::"
        if proc.returncode != (0 if green else 1) or (not green and diagnostic not in proc.stdout):
            raise ValueError(f"{label}: unexpected verdict (exit {proc.returncode})\n{proc.stdout}")
        if report and not green:
            detail = next(line for line in proc.stdout.splitlines() if diagnostic in line)
            print(f"  {label}: {detail}")

    # Use the same script for both directions so a missing jq, broken shell or
    # unconditional exit cannot satisfy the negative controls.
    all_success = {name: {"result": "success", "outputs": {}} for name in jobs if name != "ci-complete"}
    for label, job, result, outputs, green in [
        ("all pass", "go", "success", {"draft": "false"}, True),
        ("planned skip", "go", "skipped", {"draft": "false", "go_legs": "[]"}, True),
        ("upstream failure", "go", "failure", {"draft": "false"}, False),
        ("cancellation", "go", "cancelled", {"draft": "false"}, False),
        ("unexpected skip", "go", "skipped", {"draft": "false", "go_legs": "[{}]"}, False),
        ("missing plan", "go", "skipped", {"draft": "false"}, False),
        ("race planned skip", "go-race", "skipped", {"draft": "false", "go_race_legs": "[]"}, True),
        ("race unexpected skip", "go-race", "skipped", {"draft": "false", "go_race_legs": "[{}]"}, False),
        ("race missing plan", "go-race", "skipped", {"draft": "false"}, False),
        ("race result missing", "go-race", None, {"draft": "false", "go_race_legs": "[{}]"}, False),
        ("plain result missing", "go", None, {"draft": "false", "go_legs": "[{}]"}, False),
        ("race failure", "go-race", "failure", {"draft": "false", "go_race_legs": "[{}]"}, False),
        ("race cancellation", "go-race", "cancelled", {"draft": "false", "go_race_legs": "[{}]"}, False),
        ("fleet tests planned skip", "fleet-runner", "skipped", {"draft": "false", "fleet_runner": "false"}, True),
        ("fleet image planned skip", "fleet-runner-image", "skipped", {"draft": "false", "fleet_runner": "false"}, True),
        ("fleet image unexpected skip", "fleet-runner-image", "skipped", {"draft": "false", "fleet_runner": "true"}, False),
        ("fleet image missing plan", "fleet-runner-image", "skipped", {"draft": "false"}, False),
        ("demo planned", "towerpulse-model", "skipped", {"draft": "false", "demo_checks": "false"}, True),
        ("demo required", "towerpulse-model", "skipped", {"draft": "false", "demo_checks": "true"}, False),
        ("demo missing plan", "harborpulse-model", "skipped", {"draft": "false"}, False),
        ("demo failed", "demo-hud", "failure", {"draft": "false", "demo_checks": "false"}, False),
        ("SDK required", "csharp", "skipped", {"draft": "false", "demo_checks": "false"}, False),
        ("missing draft verdict", "go", "success", {}, False),
        ("draft", "go", "success", {"draft": "true"}, False),
        ("integration result missing", "integration", None, {"draft": "false"}, False),
        ("PG17 result missing", "integration-pg17", None, {"draft": "false"}, False),
        ("integration planned skip", "integration", "skipped", {"draft": "false", "integration": "[]"}, True),
        ("integration unexpected skip", "integration", "skipped", {"draft": "false", "integration": "[{}]"}, False),
        ("PG17 planned skip", "integration-pg17", "skipped", {"draft": "false", "integration_device_pg17": "[]"}, True),
        ("planned PG17 job skipped", "integration-pg17", "skipped", {"draft": "false", "integration_device_pg17": "[{}]"}, False),
        ("planned PG17 job cancelled", "integration-pg17", "cancelled", {"draft": "false", "integration_device_pg17": "[{}]"}, False),
        ("reported PG17 failure", "integration-pg17", "failure", {"draft": "false"}, False),
        ("missing migration receipts", "migrations-complete", "failure", {"draft": "false", "migrations": "true"}, False),
        ("migration receipts cancelled", "migrations-complete", "cancelled", {"draft": "false", "migrations": "true"}, False),
        ("migration receipts skipped", "migrations-complete", "skipped", {"draft": "false", "migrations": "true"}, False),
        ("migrations PG16 failure", "migrations", "failure", {"draft": "false", "migrations": "true"}, False),
        ("migrations PG17 failure", "migrations-pg17", "failure", {"draft": "false", "migrations": "true"}, False),
        ("migrations PG17 cancelled", "migrations-pg17", "cancelled", {"draft": "false", "migrations": "true"}, False),
        ("migrations PG17 unexpected skip", "migrations-pg17", "skipped", {"draft": "false", "migrations": "true"}, False),
        ("migrations PG16 unexpected skip", "migrations", "skipped", {"draft": "false", "migrations": "true"}, False),
    ]:
        needs = copy.deepcopy(all_success)
        needs["discover"]["outputs"] = {"migrations": "true", "postgres_scope": "full", **outputs}
        if result is None:
            del needs[job]
        else:
            needs[job]["result"] = result
        verdict(label, needs, green)

    extra = ("migrations-pg17", "migrations-timescaledb-next")
    all_migrations = ("migrations", "migrations-complete", *extra)
    mismatch = "migration results do not match"
    for label, event, base, scope, plan, skipped, missing, error in [
        ("merge group full", "merge_group", "main", "full", "true", (), "", ""),
        ("merge group missing version", "merge_group", "", "full", "true", (), extra[1], mismatch),
        ("merge group rejects skipped version", "merge_group", "", "full", "true", extra[:1], "", mismatch),
        ("merge group rejects narrowed scope", "merge_group", "main", "main-pr", "true", extra, "", mismatch),
        ("merge group cannot opt out", "merge_group", "", "full", "false", all_migrations, "", mismatch),
        ("nightly full", "schedule", "", "full", "true", (), "", ""),
        ("dispatch full", "workflow_dispatch", "", "full", "true", (), "", ""),
        ("main push cache warm-up", "push", "", "cache-warm", "false", all_migrations, "", ""),
        ("main PR pinned only", "pull_request", "main", "main-pr", "true", extra, "", ""),
        ("main PR needs receipt verifier", "pull_request", "main", "main-pr", "true", (*extra, "migrations-complete"), "", mismatch),
        ("main PR without migration inputs", "pull_request", "main", "main-pr", "false", all_migrations, "", ""),
        ("release PR full", "pull_request", "release-1.18", "full-pr", "true", (), "", ""),
        ("release PR rejects the pinned plan", "pull_request", "release-1.18", "full-pr", "true", extra, "", mismatch),
        ("PR base missing", "pull_request", "", "main-pr", "true", extra, "", "no PostgreSQL policy"),
        ("missing migration plan", "pull_request", "main", "main-pr", "", extra, "", mismatch),
        ("unknown event", "unknown", "", "full", "true", (), "", "no PostgreSQL policy"),
    ]:
        needs = copy.deepcopy(all_success)
        needs["discover"]["outputs"] = {"draft": "false", "migrations": plan, "postgres_scope": scope}
        for name in skipped:
            needs[name]["result"] = "skipped"
        if missing:
            del needs[missing]
        verdict(label, needs, not error, event, base, error=error)


def self_test():
    # Plant each defect alone in a fresh copy of the real workflow.
    def fleet_leg(j, leg):
        return next(x for x in j["fleet-runner"]["strategy"]["matrix"]["include"] if x["leg"] == leg)

    def suite_step(j):
        return next(s for s in j["fleet-runner"]["steps"] if s.get("name", "").startswith("runner suite"))

    for label, mutate in [
        ("unguarded job", lambda j, g: g["needs"].remove("go")),
        ("plain go test skipped on the queue", lambda j, g: next(
            s for s in j["go"]["steps"] if s.get("name") == "go test").update(
            {"if": "${{ github.event_name != 'merge_group' && !matrix.entry.batch && steps.warm.outputs.skip != 'true' }}"})),
        ("plain go test tolerated", lambda j, g: next(
            s for s in j["go"]["steps"] if s.get("name") == "go test").update({"continue-on-error": True})),
        ("unguarded Go race job", lambda j, g: g["needs"].remove("go-race")),
        ("serialized Go race job", lambda j, g: j["go-race"].update(needs=["discover", "go"])),
        ("omitted matrix race command", lambda j, g: next(
            s for s in j["go-race"]["steps"] if s.get("name") == "Run the planned D23 race"
        ).update(run="true")),
        ("duplicate matrix race command", lambda j, g: j["go-race"]["steps"].append(next(
            s for s in j["go-race"]["steps"] if s.get("name") == "Run the planned D23 race"))),
        ("conditional matrix race command", lambda j, g: next(
            s for s in j["go-race"]["steps"] if s.get("name") == "Run the planned D23 race"
        ).update({"if": "false"})),
        ("no-op split Go verification", lambda j, g: g["steps"][-2].update(run="true")),
        ("unguarded fleet image leg", lambda j, g: g["needs"].remove("fleet-runner-image")),
        ("omitted fleet test", lambda j, g: fleet_leg(j, "a").update(
            names="|".join(fleet_leg(j, "a")["names"].split("|")[1:]))),
        ("duplicated fleet test", lambda j, g: fleet_leg(j, "b").update(
            names=fleet_leg(j, "b")["names"] + "|" + fleet_leg(j, "a")["names"].split("|")[0])),
        ("dropped fleet leg", lambda j, g: j["fleet-runner"]["strategy"]["matrix"]["include"].pop(0)),
        ("fleet leg count unchecked", lambda j, g: fleet_leg(j, "c").update(top=1)),
        ("fleet leg tolerated", lambda j, g: j["fleet-runner"]["strategy"].update({"fail-fast": True})),
        ("cached fleet image verification", lambda j, g: next(
            s["with"] for s in j["fleet-runner-image"]["steps"] if "no-cache-filters" in s.get("with", {})
        ).pop("no-cache-filters")),
        ("fleet runtime check can pull a tag", lambda j, g: next(
            s for s in j["fleet-runner-image"]["steps"] if s.get("name") == "Check the final runner image"
        ).update(run="docker run --rm fleet-runner:ci check")),
        ("unguarded migration receipt check", lambda j, g: g["needs"].remove("migrations-complete")),
        ("omitted replay shard", lambda j, g: j["migrations"]["strategy"]["matrix"]["part"].remove("replay-fleet")),
        ("duplicate replay shard", lambda j, g: j["migrations"]["strategy"]["matrix"]["part"].append("replay-fleet")),
        ("missing replay shard count", lambda j, g: j["migrations"]["outputs"].pop("replay-fleet-count")),
        ("no-op migration receipt check", lambda j, g: j["migrations-complete"]["steps"][-1].update(run="true")),
        ("unguarded PostgreSQL 17 migrations job", lambda j, g: g["needs"].remove("migrations-pg17")),
        ("unguarded PostgreSQL 16 migrations job", lambda j, g: g["needs"].remove("migrations")),
        ("renamed required check", lambda j, g: g.update(name="validation")),
        ("PG17 expected major changed", lambda j, g: next(
            s for s in j["migrations-pg17"]["steps"] if s.get("id") == "verify"
        )["env"].update(MDIFF_EXPECT_PG_MAJOR="16")),
        ("missing always()", lambda j, g: g.pop("if")),
        ("no steps", lambda j, g: g.pop("steps")),
        ("deleted gate", lambda j, g: j.pop("ci-complete")),
        ("tolerated upstream failure", lambda j, g: j["go"].update({"continue-on-error": True})),
        ("conditional tolerance", lambda j, g: j["go"].update({"continue-on-error": "${{ matrix.experimental }}"})),
        ("unguarded PostgreSQL 17 integration shards", lambda j, g: g["needs"].remove("integration-pg17")),
        ("merge build drops PostgreSQL 17 integration", lambda j, g: j["integration-pg17"].update(
            {"if": j["integration-pg17"]["if"] + " && github.event_name != 'merge_group'"})),
        ("skipped PG17 integration counted as passed", lambda j, g: g["steps"][1].update(
            run=g["steps"][1]["run"].replace('[ "$result" = success ] && continue',
                'if [[ "$result" == success || ( "$job" == integration-pg17 && "$result" == skipped ) ]]; then continue; fi'))),
        ("conditional integration verification", lambda j, g: next(
            s for s in g["steps"] if s.get("name") == "Verify integration coverage").update({"if": "false"})),
        ("tolerated PostgreSQL 17 integration job", lambda j, g: j["integration-pg17"].update({"continue-on-error": True})),
        ("no-op integration verification", lambda j, g: next(
            s for s in g["steps"] if s.get("name") == "Verify integration coverage").update(run="true")),
        ("tolerated PostgreSQL 17 integration step", lambda j, g: next(
            s for s in j["integration-pg17"]["steps"] if "hack/integration-tests.sh" in s.get("run", "")
        ).update({"continue-on-error": True})),
        ("tolerated integration step", lambda j, g: next(
            s for s in j["integration"]["steps"] if "hack/integration-tests.sh" in s.get("run", "")
        ).update({"continue-on-error": True})),
        ("tolerated verdict", lambda j, g: g["steps"][1].update({"continue-on-error": True})),
        ("nightly skips race verification", lambda j, g: g["steps"][-1].update({"if": "false"})),
        ("no-op race verification", lambda j, g: g["steps"][-1].update(run="true")),
        ("no-op verdict", lambda j, g: g["steps"][1].update(run="true")),
        ("merge group drops PostgreSQL 17 migrations", lambda j, g: j["migrations-pg17"].update(
            {"if": j["migrations-pg17"]["if"] + " && github.event_name != 'merge_group'"})),
        ("merge group counts skipped PostgreSQL 17 migrations as passed", lambda j, g: g["steps"][1].update(
            run=g["steps"][1]["run"].replace('.["migrations-pg17"].result == $extra',
                '(.["migrations-pg17"].result == $extra or ($extra == "success" and .["migrations-pg17"].result == "skipped"))'))),
        ("PostgreSQL 17 migrations left out of the skip rule", lambda j, g: g["steps"][1].update(
            run=g["steps"][1]["run"].replace('"migrations","migrations-pg17",', '"migrations",'))),
        ("tolerated PostgreSQL 17 migrations job", lambda j, g: j["migrations-pg17"].update({"continue-on-error": True})),
    ]:
        bad = copy.deepcopy(jobs)
        mutate(bad, bad["ci-complete"])
        try:
            script = inspect(bad)
            exercise(script)
        except ValueError as error:
            print(f"  refused {label}: {str(error).splitlines()[0]}")
        else:
            sys.exit(f"SELF-TEST FAILED: accepted {label}")


try:
    exercise(inspect(jobs), report=bool(mode))
except ValueError as error:
    sys.exit(f"FAILED: {error}")
if mode:
    self_test()
    print("==> Self-test passed.")
else:
    print(f"==> ci-complete covers all {len(jobs) - 1} upstream jobs and passed verdict fixtures.")
PY
