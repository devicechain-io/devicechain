# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline checks for release routing, publication and candidate jq programs."""

import base64
import copy
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

import yaml


ROOT = Path(__file__).resolve().parents[1]
os.chdir(ROOT)
WORKFLOWS = Path(".github/workflows")
PUBLISH_ACTION = "./.github/actions/stamped-publication"
PUBLISHERS = ("npm-packages", "nuget", "cli", "edge-agent", "simulator",
              "replay-manifest-sign", "provenance", "publish-manifest")
CANDIDATE = "v2.0.0-rc.1"
DIGEST = "sha256:" + "a" * 64


def run(args, *, env=None, data=None, status=0):
    result = subprocess.run(args, env=env, input=None if data is None else data.encode(), text=False, capture_output=True, check=False)
    result.stdout = result.stdout.decode().replace("\r\n", "\n")
    result.stderr = result.stderr.decode(errors="replace")
    if result.returncode != status:
        raise AssertionError(f"{args}: expected exit {status}, got {result.returncode}\n{result.stdout}{result.stderr}")
    return result


def shell(body, *, env=None, status=0):
    # Stdin works on both Git Bash and Linux without another layer of quoting.
    return run([shutil.which("bash") or "bash", "-se"], env=env, data=body + "\n", status=status)


def function(source, name):
    return re.search(rf"(?ms)^{name}\(\) [{{(]\n.*?^[}})]$", source)[0]


def shallow_checkout(job):
    checkout, = [step for step in job["steps"] if step.get("uses", "").startswith("actions/checkout@")]
    return checkout.get("with", {}).get("fetch-depth", 1) == 1


def workflow_controls(tmp):
    jobs = yaml.safe_load((WORKFLOWS / "release.yml").read_text(encoding="utf-8"))["jobs"]
    sha = run(["git", "rev-parse", "HEAD"]).stdout.strip()
    env = dict(os.environ, GITHUB_RUN_ID="1234", GITHUB_RUN_ATTEMPT="2", GITHUB_SHA=sha,
               GITHUB_REF_NAME=CANDIDATE, GITHUB_OUTPUT=(tmp / "output").as_posix())
    action_steps = yaml.safe_load(Path(PUBLISH_ACTION, "action.yml").read_text(encoding="utf-8"))["runs"]["steps"]
    assert action_steps[2]["with"]["pattern"] == "rc-receipts-*-${{ github.run_attempt }}"
    assert action_steps[3]["run"] == 'bash hack/stamped-candidate.sh verdict "$RUNNER_TEMP/candidate-receipts"'
    for name in PUBLISHERS:
        guard, = [step for step in jobs[name]["steps"] if step.get("uses") == PUBLISH_ACTION]
        assert guard["with"]["verdict-session"] == (
            "${{ needs.candidate-verdict.outputs.session || needs.guard.outputs.final_session }}")
        assert guard["if"] == "needs.guard.outputs.candidate == 'true' || github.ref_name == 'v2.0.0'"
        assert "candidate-verdict" in jobs[name]["needs"]
        for tag in (CANDIDATE, "v2.0.0"):
            shell(action_steps[0]["run"], env=dict(env, GITHUB_REF_NAME=tag, VERDICT_SESSION=f"1234.2 {tag} {sha}"))
            stale = shell(action_steps[0]["run"], status=1,
                          env=dict(env, GITHUB_REF_NAME=tag, VERDICT_SESSION=f"1234.1 {tag} {sha}"))
            assert "Publication verdict is missing or from another release session" in stale.stderr, name
    print("Publisher controls: attempt 1 refused in attempt 2 for " + ", ".join(PUBLISHERS))

    assert jobs["perf"]["needs"] == "release-tag"
    route = jobs["release-tag"]["steps"][1]["run"]
    assert "release-tag" in jobs["guard"]["needs"]
    out = tmp / "output"
    for tag, candidate in (("v2.0.0-rc.0", True), (CANDIDATE, True), ("v2.0.0-rc.10", True),
                           ("v2.0.0", False), ("v1.18.1", False), ("v2.0.1", False), ("v2.1.0", False)):
        out.write_text("")
        shell(route, env=dict(env, GITHUB_REF_NAME=tag))
        assert f"candidate={str(candidate).lower()}" in out.read_text().splitlines()
    for suffix in ("beta.1", "RC.1", "rc.1.extra", "rc.x", "rc.01"):
        out.write_text("")
        shell(route, env=dict(env, GITHUB_REF_NAME=f"v2.0.0-{suffix}"), status=1)
        assert not out.read_text()

    needs = {name: {"result": "success"} for name in jobs["candidate-verdict"]["needs"]}
    dependency_filter = ["jq", "-e", "-f", "hack/lib/candidate-jobs.jq"]
    run(dependency_filter, data=json.dumps(needs))
    for defect in ({}, {k: v for k, v in needs.items() if k != "candidate-rigs"},
                   dict(needs, **{"candidate-rigs": {"result": "skipped"}})):
        run(dependency_filter, data=json.dumps(defect), status=1)

    load = yaml.safe_load((WORKFLOWS / "loadtest-gate.yml").read_text(encoding="utf-8"))["jobs"]["bringup"]
    assert shallow_checkout(load)
    planted = copy.deepcopy(load)
    planted["steps"][0]["with"] = {"fetch-depth": 0}
    assert not shallow_checkout(planted)

    return next(step["run"] for step in jobs["candidate-intake"]["steps"] if step.get("id") == "intake")


def upgrade_controls():
    source = Path("hack/upgrade-rig.sh").read_text(encoding="utf-8")
    fixtures = Path("hack/testdata/v117-fingerprint.json")
    data = json.loads(fixtures.read_text())
    k_stub = """
fail() { echo "$*" >&2; exit 1; }
helm_fingerprint() { echo 'dc-fixture 1 deployed'; }
operator_images() { echo 'operator:v1.17.0'; }
operator_namespace() { echo operator-system; }
instance_namespace() { echo dci-fixture; }
baseline_tag=v1.17.0
instance=fixture
k() {
  if [[ "$1" == get ]]; then
    printf '%s\n' "$INSTANCE"
  else
    printf '%s\n' "$PODS"
  fi
}
"""
    env = dict(os.environ, INSTANCE=json.dumps(data["instance"]), PODS=json.dumps(data["pods"]))
    judge = function(source, "v117_fingerprint")
    clean = shell(k_stub + judge + "\nv117_fingerprint", env=env)
    assert len(clean.stdout.splitlines()) == 5
    mutant = judge.replace("length > 0))))", "length > 0)))", 1)
    assert mutant != judge
    assert "jq: error" in shell(k_stub + mutant + "\nv117_fingerprint", env=env, status=1).stderr
    bad = copy.deepcopy(data["pods"])
    bad["items"][0]["status"]["containerStatuses"][0]["ready"] = False
    assert "unhealthy or unreadable v1.17 pods" in shell(
        k_stub + judge + "\nv117_fingerprint", env=dict(env, PODS=json.dumps(bad)), status=1).stderr

    protocol = function(source, "bc_protocol_of")
    shell(protocol + '\ngrep() { echo hit; return 2; }\nbc_protocol_of .', status=2)
    # Exercise the actual skip branches and wrapper together. Cluster commands
    # fail if reached. The wrapper receives a status marker only from the rig.
    phase_functions = "\n".join(function(source, name) for name in (
        "bc_protocol_of", "attr_phase_gate", "mark_upgrade_phase_skipped", "attr_phase_skips",
        "cmd_attrlock", "cmd_attrguard", "rr_expected", "cmd_reviewroll_seed", "cmd_reviewroll"))
    with tempfile.TemporaryDirectory(dir=".") as directory:
        tmp = Path(directory).relative_to(ROOT)
        (tmp / "backend/services/user-management/graphql").mkdir(parents=True)
        (tmp / "backend/services/user-management/graphql/schema.graphql").write_text("type Query { unused: String }\n")
        (tmp / "seed").write_text("fixture\n")
        # Stub the subprocess boundary so the real wrapper runs
        # while the extracted rig functions use local recorded sources.
        stub = """
bash() {
  [[ "$1" == hack/upgrade-rig.sh ]] || return 2
  shift
  local repo_root="$RUNNER_TEMP" baseline_src="$RUNNER_TEMP" baseline_tag=v1.17.0
  local receipt="$RUNNER_TEMP/seed"
  "cmd_${1//-/_}"
}
fail() { echo "$*" >&2; exit 1; }
need() { :; }
resolve_baseline_tag() { :; }
control_not_run() { :; }
say() { :; }
"""
        sha = run(["git", "rev-parse", "HEAD"]).stdout.strip()
        env = dict(os.environ, RUNNER_TEMP=tmp.as_posix(), GITHUB_RUN_ID="1234", GITHUB_RUN_ATTEMPT="2",
                   GITHUB_REF_NAME=CANDIDATE, GITHUB_SHA=sha, GITHUB_JOB="drill", DC_UPGRADE_CANDIDATE="1")
        wrapper = 'source hack/stamped-candidate.sh "$@"'
        for phase in ("attrlock", "attrguard", "reviewroll-seed", "reviewroll"):
            # reviewroll does not call require tools before its skip, and must
            # never try to load a cluster target on this input.
            shell(phase_functions + "\n" + stub +
                  f"\nset -- upgrade {phase} {phase}\n" + wrapper, env=env)
            receipt = tmp / "rc-receipts" / f"upgrade-{phase}.receipt"
            assert receipt.read_text() == f"1234.2 {CANDIDATE} {sha} upgrade-{phase} skipped\n"


def jq_sources(intake):
    """Read the actual filters in the parts introduced for candidate qualification."""
    upgrade = Path("hack/upgrade-rig.sh").read_text(encoding="utf-8")
    intent = Path("hack/intent-rig.sh").read_text(encoding="utf-8")
    f6l = Path("hack/bulk-change-f6l.sh").read_text(encoding="utf-8")
    yield "candidate-intake", intake
    for name in ("check_candidate_census", "v117_fingerprint", "cmd_v117_refusal",
                 "bulkroll_topology", "selftest_bulkroll", "selftest_images"):
        yield name, function(upgrade, name)
    yield "shadow_roll", function(intent, "shadow_roll")
    yield "f6l-pods", "\n".join(line for line in f6l.splitlines() if "jq --arg d" in line)
    for name in ("stamped-candidate", "stamped-snapshot-roll", "instance-storage-rewrite-rig",
                 "lib/upgrade-v20"):
        yield name, Path("hack", f"{name}.sh").read_text(encoding="utf-8")


# The candidate filters use single-quoted programs or simple field accessors.
# Consume option arguments first, including shell substitutions in double
# quotes. Source the filter text here and bind its inputs from fixtures below.
JQ_CALL = re.compile(r"""(?<![\w./-])jq[ \t]+(?P<options>(?:
    --(?:arg|argjson|slurpfile|rawfile)\ +\w+\ +"(?:\$\([^\n]*?\)|[^"\n])*"\s*
    | -[a-zA-Z]+(?:\ +(?:"[^"\n]*"|[\w/.-]+))?(?=\s)\s*
    | \\\n\s*
)*?)(?P<program>'[^']+'|\.[A-Za-z_][\w.]*|"\$defect")""", re.VERBOSE)


def jq_controls(tmp, intake):
    storage = json.loads(Path("hack/testdata/instance-storage-rewrite.json").read_text())
    v117 = json.loads(Path("hack/testdata/v117-fingerprint.json").read_text())
    continuity = json.loads(Path("backend/cli/internal/v118rig/testdata/v20.json").read_text())
    pods = v117["pods"]
    manifest = {"manifests": [{"platform": {"os": "linux", "architecture": "amd64"}, "digest": DIGEST}],
                "layers": [{"mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip", "digest": DIGEST}]}
    captured = storage["before"]["objects"][0]
    etcd = {"kvs": [{"value": base64.b64encode(json.dumps(captured).encode()).decode(), "mod_revision": 13}]}
    sample = dict(v117["instance"], items=pods["items"], issuerId="recorded-issuer",
                  data=storage["after"]["checkpoint"], commandsByToken=[{"token": "recorded", "sentTime": None}])
    declarations = {"spec": {"extraFunctionalAreas": ["automation"]}}
    shapes = [sample, manifest, etcd, storage, continuity[0]["evidence"],
              [["reg/device-management:v1.17.0", DIGEST]], [{"imageID": DIGEST}, {"imageID": DIGEST}]]
    data = "\n".join(map(json.dumps, shapes)) + "\n"
    args = {"runtime": DIGEST, "d": DIGEST, "image": DIGEST, "v": "v1.17.0", "tag": CANDIDATE,
            "spec": storage["before"], "cp": storage["after"]["checkpoint"],
            "declaration": declarations, "pods": pods, "history": [{"revision": 1, "status": "deployed"}],
            "before": continuity[0]["evidence"]["before"], "cut": continuity[0]["evidence"]["cut"],
            "after": continuity[0]["evidence"]["after"], "variables": {"token": "recorded"}}
    count = 0
    for source, text in jq_sources(intake):
        calls = list(JQ_CALL.finditer(text))
        starts = {call.start() for call in calls}
        for command in re.finditer(r"""(?<![\w./-])jq[ 	]+(?=[-'".$])""", text):
            if command.start() not in starts:
                tail = text[command.end():]
                # File-based programs are replayed separately. The old image
                # controls are already exercised by upgrade-rig selftest.
                assert tail.startswith(("-e -f ", '"$change"')), (source, tail.splitlines()[0])
        for call in calls:
            program = call["program"].strip("'").strip()
            if program == '"$defect"':
                # This loop's filters are executed by the storage selftest.
                continue
            bindings = []
            for flag, name in re.findall(r"--(arg|argjson|slurpfile|rawfile) +(\w+)", call["options"]):
                if flag in ("arg", "rawfile"):
                    bindings.extend(("--arg", name, args.get(name, "recorded")))
                else:
                    value = args.get(name, 1)
                    bindings.extend(("--argjson", name, json.dumps([value] if flag == "slurpfile" else value)))
            # Some filters operate on incompatible evidence shapes. Evaluate
            # each against the recorded corpus, tolerating runtime type errors
            # on mismatched shapes. jq still compiles the entire source first.
            includes, body = "", program
            if program.startswith('include "'):
                includes, body = program.split(";", 1)
                includes += ";"
            program_file = tmp / "program.jq"
            program_file.write_text(f"{includes} try ({body}) catch empty\n", encoding="utf-8")
            try:
                run(["jq", "-L", "hack/lib", *bindings, "-f", str(program_file)], data=data)
            except AssertionError as exc:
                raise AssertionError(f"{source}: {program}\n{exc}") from exc
            count += 1
    # Both file-based judges are also exercised directly, including the
    # dynamic storage fault filters in its dedicated selftest.
    shell("bash hack/instance-storage-rewrite-rig.sh selftest")
    run(["jq", "-ef", "hack/lib/bridge-oauth-enforced.jq"], data=json.dumps({"items": [{
        "metadata": {}, "status": {"conditions": [{"type": "Ready", "status": "True"}]},
        "spec": {"containers": [{"name": "user-management",
                                "env": [{"name": "DC_UNSCOPED_CLIENT_CREDENTIALS", "value": "enforce"}]}]},
    }]}))
    print(f"Candidate jq replay: {count} inline programs, storage and OAuth judges, and job dependency predicate")


def main():
    with tempfile.TemporaryDirectory() as directory:
        tmp = Path(directory)
        intake = workflow_controls(tmp)
        upgrade_controls()
        jq_controls(tmp, intake)


if __name__ == "__main__":
    main()
