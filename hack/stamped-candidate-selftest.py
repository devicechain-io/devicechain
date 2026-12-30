# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline checks for release routing, publication, replay handoffs and candidate jq programs."""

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
    assert action_steps[3]["with"] == {"name": "rc-evidence-provider-console-${{ github.run_attempt }}", "path": "${{ runner.temp }}/candidate-receipts"}
    assert action_steps[4]["run"] == 'bash hack/stamped-candidate.sh verdict "$RUNNER_TEMP/candidate-receipts"'
    for name in PUBLISHERS:
        guard, = [step for step in jobs[name]["steps"] if step.get("uses") == PUBLISH_ACTION]
        assert guard["with"]["verdict-session"] == (
            "${{ needs.candidate-verdict.outputs.session || needs.guard.outputs.final_session }}")
        assert guard["if"] == "needs.guard.outputs.candidate == 'true' || github.ref_name == 'v2.0.0'"
        assert "candidate-verdict" in jobs[name]["needs"]
        # The final keeps one session for every attempt, so its failed jobs can run again.
        for tag, good, stale in ((CANDIDATE, f"1234.2 {CANDIDATE} {sha}", (f"1234.1 {CANDIDATE} {sha}",)),
                                 ("v2.0.0", f"1234 v2.0.0 {sha}", (f"1233 v2.0.0 {sha}", f"1234 v2.0.0 {'0' * 40}",
                                                                 f"1234 {CANDIDATE} {sha}", ""))):
            shell(action_steps[0]["run"], env=dict(env, GITHUB_REF_NAME=tag, VERDICT_SESSION=good))
            for session in stale:
                refused = shell(action_steps[0]["run"], status=1,
                                env=dict(env, GITHUB_REF_NAME=tag, VERDICT_SESSION=session))
                assert "Publication verdict is missing or from another release session" in refused.stderr, name
    print("Publisher controls: a candidate's attempt 1 refused in attempt 2, a final's other run, commit, tag "
          "and missing session refused, for " + ", ".join(PUBLISHERS))

    assert jobs["perf"]["needs"] == "release-tag"
    route = jobs["release-tag"]["steps"][1]["run"]
    preflight = jobs["release-tag"]["steps"][2]
    assert preflight["if"] == "steps.route.outputs.candidate == 'true' && github.run_attempt != '1'"
    assert preflight["run"] == "bash hack/release-cli-candidate.sh check-unpublished"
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
                   dict(needs, **{"candidate-rigs": {"result": "skipped"}}),
                   {k: v for k, v in needs.items() if k != "candidate-claims"},
                   dict(needs, **{"candidate-claims": {"result": "skipped"}})):
        run(dependency_filter, data=json.dumps(defect), status=1)

    load = yaml.safe_load((WORKFLOWS / "loadtest-gate.yml").read_text(encoding="utf-8"))["jobs"]["bringup"]
    assert shallow_checkout(load)
    planted = copy.deepcopy(load)
    planted["steps"][0]["with"] = {"fetch-depth": 0}
    assert not shallow_checkout(planted)

    # The load test's shallow checkout has no bridge tag until the handoff action fetches it.
    handoff = yaml.safe_load(Path(".github/actions/stamped-candidate-cli/action.yml").read_text(encoding="utf-8"))
    fetch, = [step["run"] for step in handoff["runs"]["steps"] if "git fetch" in step.get("run", "")]
    commit = "git -c user.name=t -c user.email=t@example.com commit -q --allow-empty -m"
    setup = f"""set -e
git init -q "$T/origin"; cd "$T/origin"
{commit} bridge; git tag v1.18.0; {commit} candidate; git tag {CANDIDATE}
git clone -q --depth=1 --branch {CANDIDATE} "file://$T/origin" "$T/shallow"; cd "$T/shallow"
"""
    peel = '\ngit rev-parse --verify "refs/tags/v1.18.0^{commit}"'
    tag_env = dict(os.environ, T=tmp.as_posix(), BRIDGE="v1.18.0")
    shell(setup + peel, env=tag_env, status=128)
    shell('set -e\ncd "$T/shallow"\n' + fetch + peel, env=tag_env)

    bulk = yaml.safe_load((WORKFLOWS / "bulk-change-nightly.yml").read_text(encoding="utf-8"))["jobs"]["measure"]
    measure, = [s["run"] for s in bulk["steps"] if s.get("name", "").startswith("Measure")]
    assert 'bash hack/f6l-candidate-fixture.sh check "$GITHUB_SHA" "$PLATFORM" "$f6l_dir"' in measure
    assert measure.index("f6l-candidate-fixture.sh check") < measure.index('source "$fixture/tenant.env"')
    assert measure.index('source "$fixture/tenant.env"') < measure.index("bash hack/bulk-change-f6l.sh")

    return next(step["run"] for step in jobs["candidate-intake"]["steps"] if step.get("id") == "intake")


def fixture_controls(tmp):
    checkout = tmp / "checkout"
    (checkout / "hack").mkdir(parents=True)
    sha = "a" * 40
    bridge_digest = "sha256:" + "b" * 64
    repo = "ghcr.io/devicechain-io/device-management"
    for script in ("f6l-candidate-fixture.sh", "stamped-candidate.sh"):
        shutil.copyfile(Path("hack", script), checkout / "hack" / script)
    (checkout / "hack/verify-release-signatures.sh").write_text(
        'set -e\n'
        '[[ "$*" == "v2.0.0-rc.1 --image device-management --source-digest $SHA --expect-refs "* ]]\n'
        '[[ "$(<"$7")" == "$F6L_WRITER_REF" ]]\n', newline="\n")
    setup = tmp / "f6l"
    setup.mkdir()
    config = dict(F6L_IMAGE=f"{repo}:{sha}", F6L_WRITER_REF=f"{repo}@{DIGEST}", F6L_IMAGE_DIGEST=DIGEST,
                  F6L_PREVIOUS=f"{repo}:v1.18.0", F6L_BRIDGE_WRITER_REF=f"{repo}@{bridge_digest}",
                  F6L_PREVIOUS_DIGEST=bridge_digest, F6L_NAMESPACE="dci-fixture",
                  F6L_INSTANCE="fixture", F6L_KUBECONFIG="fixture.kubeconfig", F6L_SERVER="fixture.test")
    for platform in ("kind", "gke"):
        (setup / f"{platform}.env").write_text("".join(f"{key}={value}\n" for key, value in config.items()))
    probe = tmp / "apiprobe"
    probe.write_text("""#!/usr/bin/env bash
set -eu
if [[ "$*" == 'bulkchange f6l --phase revision' ]]; then
  echo "$SHA"
else
  [[ "$*" == 'bulkchange f6l-fixture --tenant fresh --instance fixture --server fixture.test --scheme https --receipt receipt.json --env tenant.env' ]]
  echo '{"tenant":"fresh","instance":"fixture"}' > receipt.json
  printf 'F6L_RECEIPT=receipt.json\nF6L_GROUP=fresh-group\nF6L_KEY=fresh-mode\n' > tenant.env
fi
""", newline="\n")
    env = dict(os.environ, **config, FIXTURE_TEST_ROOT=tmp.as_posix(), SHA=sha)
    stubs = """
cd "$FIXTURE_TEST_ROOT"
export F6L_PROBE="$PWD/apiprobe" alias_digest="$PWD/alias-digest"
chmod +x "$F6L_PROBE"
export setup="$PWD/f6l"
cd checkout
git() {
  case "$*" in
    'rev-parse HEAD') echo "$SHA" ;;
    'status --porcelain --untracked-files=all') printf '%s' "${DIRTY:-}" ;;
    *) return 2 ;;
  esac
}
oras() {
  case "$*" in
    "resolve $F6L_PREVIOUS") echo "$F6L_PREVIOUS_DIGEST" ;;
    "resolve $F6L_IMAGE")
      if [[ -f "$alias_digest" ]]; then
        cat "$alias_digest"
      else
        echo "${ORAS_ERR:-Error response from registry: failed to resolve digest: $F6L_IMAGE: not found}" >&2
        return 1
      fi ;;
    "tag $F6L_WRITER_REF $SHA") echo "$F6L_IMAGE_DIGEST" > "$alias_digest" ;;
    *) return 2 ;;
  esac
}
kubectl() {
  case "${*:5:2}" in
    'get namespace') echo fixture-cluster ;;
    'get pods')
      jq -n --arg image "$F6L_IMAGE" --arg id "$F6L_WRITER_REF" '
        {items:[{spec:{containers:[{name:"writer",image:$image}]},
        status:{containerStatuses:[{name:"writer",ready:true,imageID:$id}]}}]}' ;;
    *) return 2 ;;
  esac
}
export -f git oras kubectl
fixture() { bash hack/f6l-candidate-fixture.sh "$@"; }
"""
    tag = 'fixture tag "$SHA" v2.0.0-rc.1 "$F6L_WRITER_REF"'
    # An unreadable registry (auth, transport) is never read as "no such tag": nothing is created.
    for err in ("Error response from registry: denied: requested access to the resource is denied",
                "Get https://ghcr.io/v2/: dial tcp: i/o timeout"):
        refused = shell(stubs + tag, env=dict(env, ORAS_ERR=err), status=1)
        assert "cannot resolve SHA tag" in refused.stderr
        assert not (tmp / "alias-digest").exists()
    print("KILLED tag creation after an unreadable registry")
    shell(stubs + tag, env=env)
    shell(stubs + tag, env=env)  # Selecting an existing identical alias is safe.
    for platform in ("kind", "gke"):
        shell(stubs + f'fixture seed "$SHA" {platform} "$setup" fresh', env=env)
        shell(stubs + f'fixture check "$SHA" {platform} "$setup"', env=env)
    check = 'fixture check "$SHA" gke "$setup"'
    artifact = setup / "gke" / sha
    receipt = artifact / "receipt.json"
    original_receipt = receipt.read_bytes()
    receipt.unlink()
    assert "missing completed gke fixture" in shell(stubs + check, env=env, status=1).stderr
    receipt.write_bytes(original_receipt)
    print("KILLED missing scale fixture")

    stamp = artifact / "stamp.json"
    original_stamp = stamp.read_bytes()
    stamp.write_bytes(original_stamp.replace(sha.encode(), b"0" * 40, 1))
    assert "fixture is from another commit" in shell(stubs + check, env=env, status=1).stderr
    stamp.write_bytes(original_stamp)
    print("KILLED scale fixture from another commit")

    receipt.write_bytes(original_receipt + b" ")
    assert "fixture receipt, runtime digests or target changed" in shell(stubs + check, env=env, status=1).stderr
    receipt.write_bytes(original_receipt)
    alias = tmp / "alias-digest"
    alias.write_text(bridge_digest + "\n")
    assert "candidate tag digest changed" in shell(stubs + check, env=env, status=1).stderr
    assert "SHA tag already points to another digest" in shell(stubs + tag, env=env, status=1).stderr
    assert alias.read_text().strip() == bridge_digest
    print("KILLED changed scale fixture digest")

    assert "full lowercase commit SHA" in shell(
        stubs + 'fixture tag "${SHA:0:12}" v2.0.0-rc.1 "$F6L_WRITER_REF"', env=env, status=1).stderr
    assert "checkout is dirty" in shell(stubs + tag, env=dict(env, DIRTY=" M tracked"), status=1).stderr
    # The real git, not the stub: an untracked file makes the checkout dirty.
    real = tmp / "realrepo"
    (real / "hack").mkdir(parents=True)
    shutil.copyfile(Path("hack", "f6l-candidate-fixture.sh"), real / "hack" / "f6l-candidate-fixture.sh")
    git_env = dict(os.environ, GIT_AUTHOR_NAME="t", GIT_AUTHOR_EMAIL="t@t", GIT_COMMITTER_NAME="t", GIT_COMMITTER_EMAIL="t@t")
    for argv in (["init", "-q"], ["add", "-A"], ["commit", "-qm", "i"]):
        subprocess.run(["git", *argv], cwd=real, env=git_env, check=True)
    head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=real, check=True, capture_output=True, text=True).stdout.strip()
    (real / "stray.txt").write_text("untracked")
    refused = subprocess.run([shutil.which("bash") or "bash", "hack/f6l-candidate-fixture.sh", "tag", head, "v2.0.0-rc.1", f"{repo}@{DIGEST}"],
                             cwd=real, capture_output=True, text=True)
    assert refused.returncode == 1 and "checkout is dirty" in refused.stderr, refused
    print("KILLED untracked file in the checkout")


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
        "shared_login_baseline", "old_writer_phase_skips",
        "cmd_attrlock", "cmd_attrguard", "cmd_bulkchange", "rr_expected", "cmd_reviewroll_seed", "cmd_reviewroll"))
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
        for phase, detail in (("attrlock", " v1.17.0"), ("attrguard", " v1.17.0"), ("bulkchange", " v1.17.0"),
                              ("reviewroll-seed", ""), ("reviewroll", "")):
            # reviewroll does not call require tools before its skip, and must
            # never try to load a cluster target on this input.
            shell(phase_functions + "\n" + stub +
                  f"\nset -- upgrade {phase} {phase}\n" + wrapper, env=env)
            receipt = tmp / "rc-receipts" / f"upgrade-{phase}.receipt"
            assert receipt.read_text() == f"1234.2 {CANDIDATE} {sha} upgrade-{phase} skipped{detail}\n"


def small_node_controls():
    """A default-size install does not schedule on a 4-CPU runner. Every such candidate rig passes the small
    requests, and passes them again on each upgrade --values, which replaces the recorded overlay."""
    small = "/hack/lib/rig-small-node-values.yaml"

    def missing(source):
        lines = re.sub(r"\\\n\s*", " ", source).splitlines()
        calls = [line for line in lines if not line.lstrip().startswith("#") and (
            re.search(r'dcctl" (?:"\$baseline" )?bootstrap ', line) or
            re.search(r"\bupgrade (?:local )?\"\$instance\" .*--values", line))]
        assert calls
        return [line for line in calls if small not in line], len(calls)

    for rig, count in (("intent", 1), ("sharelink", 2), ("ota", 1), ("x509", 3), ("decoder", 2), ("tokceil", 1)):
        source = Path(f"hack/{rig}-rig.sh").read_text(encoding="utf-8")
        assert missing(source) == ([], count), (rig, missing(source))
        assert len(missing(source.replace(small, "/other.yaml"))[0]) == count

    # A released dcctl pins images by digest; the rig compares the tag before it.
    source = Path("hack/ota-rig.sh").read_text(encoding="utf-8")
    assert '"$(image_tag "$image")" == "$want_tag"' in source
    ledger = Path("hack/lib/ota-ledger.sh").read_text(encoding="utf-8")
    assert '"$(image_tag "$image")" == "$tag"' in ledger and "image##*:" not in source + ledger
    for image, tag in ((f"ghcr.io/x/update-management:{CANDIDATE}@{DIGEST}", CANDIDATE),
                       ("localhost:5000/update-management:ota-1", "ota-1"), (f"localhost:5000/x@{DIGEST}", "")):
        assert shell(function(source, "image_tag") + f"\nimage_tag {image}").stdout == tag


RECEIPT_CALL = '-es -L hack/lib --arg session "$current" -f hack/lib/provider-console-receipt.jq'


def provider_receipt_controls(tmp):
    """Run hack/lib/provider-console-receipt.jq against good and bad companions, then prove the
    battery itself can fail: a filter that is removed or always true must be caught by it."""
    index, child, archive = "sha256:" + "b" * 64, "sha256:" + "c" * 64, "c" * 64
    repos = ["dc-nats-server", "fleet-provider", "frontend", "operator", "user-management"]
    refs = {r: f"ghcr.io/devicechain-io/{r}@{index}" for r in repos}
    names = dict(
        checks=["networkPolicy", "backendTLS", "ordinary", "interrupt", "retry", "publication"],
        judges=["exposure", "certificates", "signin", "isolation", "revocation", "observer", "databases",
                "clusters"],
        controls=["early-console", "early-issuer", "wrong-leaf", "bad-callback", "extra-grant",
                  "surviving-grant", "changed-spec", "skip-empty", "owner-login", "missing-bundle"])
    good = dict(session="session", archive="sha256:" + archive, manifest=index, retries=0,
                checks=dict.fromkeys(names["checks"], "passed"), judges=dict.fromkeys(names["judges"], "passed"),
                controls=dict.fromkeys(names["controls"], "rejected"),
                images={r: dict(index=index, runtime=child, platform=child) for r in repos})
    env = dict(os.environ, PROVIDER_ARCHIVE_SHA=archive, PROVIDER_MANIFEST=index, PROVIDER_REFS=json.dumps(refs))

    def accepts(filter_file, doc, session="session", env=env, many=False):
        data = "\n".join(json.dumps(d) for d in (doc if many else [doc]))
        result = subprocess.run(["jq", "-es", "-L", "hack/lib", "--arg", "session", session, "-f", filter_file],
                                input=data.encode(), capture_output=True, env=env, check=False)
        assert result.returncode in (0, 1, 4), result.stderr.decode(errors="replace")
        return result.returncode == 0  # the callers test the exit status of -e

    bad = {}
    for key in good:
        bad["without " + key] = dict(doc={k: v for k, v in good.items() if k != key})
    bad["extra key"] = dict(doc=dict(good, cookie="private"))
    bad["stale session"] = dict(doc=good, session="stale")
    bad["negative retries"] = dict(doc=dict(good, retries=-1))
    bad["fractional retries"] = dict(doc=dict(good, retries=0.5))
    bad["string retries"] = dict(doc=dict(good, retries="0"))
    for group in names:
        for name in names[group]:
            bad[f"{group}.{name} skipped"] = dict(doc=dict(good, **{group: dict(good[group], **{name: "skipped"})}))
    bad["image index differs"] = dict(doc=dict(good, images=dict(good["images"], operator=dict(
        good["images"]["operator"], index="sha256:" + "d" * 64))))
    bad["runtime is neither"] = dict(doc=dict(good, images=dict(good["images"], operator=dict(
        good["images"]["operator"], runtime="sha256:" + "e" * 64))))
    bad["another archive"] = dict(doc=dict(good, archive="sha256:" + "f" * 64))
    bad["another manifest"] = dict(doc=dict(good, manifest="sha256:" + "f" * 64))
    bad["ref for another index"] = dict(doc=good, env=dict(env, PROVIDER_REFS=json.dumps(
        dict(refs, operator="ghcr.io/devicechain-io/operator@sha256:" + "f" * 64))))
    bad["two documents"] = dict(doc=[good, good], many=True)
    bad["no document"] = dict(doc=[], many=True)

    def battery(filter_file):
        """The cases a filter wrongly accepts; a filter that wrongly rejects the good one is an error."""
        assert accepts(filter_file, good), f"{filter_file} rejects the good companion"
        return [name for name, case in bad.items() if accepts(filter_file, **case)]

    real = "hack/lib/provider-console-receipt.jq"
    assert battery(real) == [], battery(real)
    # Negative controls: the same battery must go red on a removed or always-true filter.
    for label, body in (("always true", "true"), ("no filter", "."), ("session only", "length == 1 and .[0].session == $session")):
        mutant = tmp / "receipt-mutant.jq"
        mutant.write_text(body + "\n", encoding="utf-8")
        assert battery(str(mutant)), f"receipt battery cannot tell the {label} filter from the real one"
    # Both places that publish or check the receipt must name this very filter.
    for source in ("hack/stamped-candidate.sh", "hack/lib/provider-console-live.sh"):
        assert "provider-console-receipt.jq" in Path(source).read_text(encoding="utf-8"), source
    assert RECEIPT_CALL in Path("hack/stamped-candidate.sh").read_text(encoding="utf-8")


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
                # The provider-console receipt filter is run for real, good and bad, by
                # provider_receipt_controls below.
                assert tail.startswith(("-e -f ", '"$change"', RECEIPT_CALL)), (source, tail.splitlines()[0])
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


def replay_dryrun_controls(tmp):
    jobs = yaml.safe_load((WORKFLOWS / "replay-manifest-dryrun.yml").read_text(encoding="utf-8"))["jobs"]
    approval = yaml.safe_load((WORKFLOWS / "replay-manifest-dryrun-attest.yml").read_text(encoding="utf-8"))
    approver = approval["jobs"]["attest"]
    for name, producer in (("manifest", jobs["generate"]), ("publication", jobs["sign"]),
                           ("approval", approver), ("fixture", jobs["verify"])):
        upload, = [s for s in producer["steps"] if s.get("uses", "").startswith("actions/upload-artifact@")]
        assert upload["with"]["name"] == (
            f"replay-manifest-dryrun-{name}"
            "${{ github.run_attempt != '1' && format('-{0}', github.run_attempt) || '' }}")
        assert "overwrite" not in upload["with"]
        if name != "fixture":
            assert producer["outputs"]["artifact-id"] == "${{ steps.handoff.outputs.artifact-id }}"
            assert upload["id"] == "handoff"

    assert approval[True]["workflow_call"]["outputs"]["artifact-id"]["value"] == (
        "${{ jobs.attest.outputs.artifact-id }}")
    verify = jobs["verify"]
    assert set(verify["needs"]) == {"generate", "sign", "attest"}
    steps = verify["steps"]
    inputs, = [s for s in steps if s.get("id") == "inputs"]
    download, = [s for s in steps if s.get("uses", "").startswith("actions/download-artifact@")]
    assert steps.index(inputs) < steps.index(download) and "if" not in inputs
    assert download["with"]["artifact-ids"] == "${{ steps.inputs.outputs.ids }}"
    assert {"name", "pattern"}.isdisjoint(download["with"]), "a retained fixture can match a wildcard"
    assert inputs["env"] == {
        "MANIFEST_ID": "${{ needs.generate.outputs.artifact-id }}",
        "PUBLICATION_ID": "${{ needs.sign.outputs.artifact-id }}",
        "APPROVAL_ID": "${{ needs.attest.outputs.artifact-id }}",
    }

    # An old fixture may include a valid approval. A missing producer output still
    # has to stop the verifier before any artifact download can run.
    out = tmp / "replay-artifact-ids"
    env = dict(os.environ, GITHUB_OUTPUT=out.as_posix(), MANIFEST_ID="17", PUBLICATION_ID="18")
    for approval_id, reason in (("", "a producer recorded no artifact ID"),
                                ("18", "the producers must hand over distinct artifacts")):
        refused = shell(inputs["run"], env=dict(env, APPROVAL_ID=approval_id), status=1)
        assert reason in refused.stdout and not out.exists()
    shell(inputs["run"], env=dict(env, APPROVAL_ID="19"))
    assert out.read_text() == "ids=17,18,19\n"
    print("Replay dry-run controls: missing and repeated producer IDs refused before download")


def claims_controls(tmp):
    """The claims phase runs the qualification with this run's files, and hands over only a matching pair."""
    checkout = tmp / "claims-checkout"
    (checkout / "hack").mkdir(parents=True)
    (checkout / "backend/tools/apiprobe").mkdir(parents=True)
    shutil.copyfile("hack/stamped-candidate-rig.sh", checkout / "hack/stamped-candidate-rig.sh")
    (checkout / "hack/claims-release-qualification-rig.sh").write_text(
        'set -e\nprintf "%s\\n" "$@" >"$RUNNER_TEMP/args"\n[[ -z "$RIG_FAILS" ]]\n'
        'pair="$RUNNER_TEMP/claims/out/1234.2"\nmkdir -p "$pair"\n'
        'echo \'{"artifacts":{"manifest":"good"}}\' >"$pair/claims-qualification.json"\n'
        'echo receipt >"$pair/claims-qualification.receipt"\n', newline="\n")
    body = """kind() { [[ "$*" == "get clusters" ]]; }
go() { : >"$3"; }
export -f kind go
export DC_TARGET_CLI="$BASH" DC_BASELINE_CLI="$BASH"
bash hack/stamped-candidate-rig.sh claims-qualification"""
    for name, manifest, bundles, fails, status in (
            ("good", "good", 1, "", 0), ("wrong manifest", "other", 1, "", 1), ("rig red", "good", 1, "1", 1),
            ("no bundle", "good", 0, "", 1), ("two bundles", "good", 2, "", 1)):
        work = tmp / ("claims " + name)
        for part, count in (("pushed-refs/ref-{}/ref.txt", 2), ("bundle/{}.jsonl", bundles)):
            for n in range(count):
                path = work / part.format(n)
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(f"ref{n}\n", newline="\n")
        env = dict(os.environ, RUNNER_TEMP=work.as_posix(), GITHUB_RUN_ID="1234", GITHUB_RUN_ATTEMPT="2",
                   GITHUB_REF_NAME=CANDIDATE, DC_UPGRADE_CANDIDATE="1", PROVIDER_ARCHIVE_SHA="ab",
                   PROVIDER_MANIFEST=manifest, RIG_FAILS=fails)
        shell(f"cd '{checkout.as_posix()}'\n{body}", env=env, status=status)
        handed = {p.name for p in work.glob("rc-receipts/*")}
        assert handed == ({"claims-qualification.json", "claims-qualification.receipt"} if name == "good" else set()), name
        if name == "good":
            root = work.as_posix()
            archive = f"{root}/pair/dcctl_{CANDIDATE[1:]}_linux_amd64.tar.gz"
            assert (work / "args").read_text().splitlines() == [
                "run", "--archive-digest", "sha256:ab", "--archive", archive, "--bundle", f"{root}/bundle/0.jsonl",
                "--refs", f"{root}/claims/refs", "--apiprobe", f"{root}/claims/apiprobe", "--out", f"{root}/claims/out"]
            assert (work / "claims/refs").read_text() == "ref0\nref1\n"
    print("Claims handoff controls: another manifest, a red rig and a missing or second bundle hand over nothing")


def main():
    with tempfile.TemporaryDirectory() as directory:
        tmp = Path(directory)
        intake = workflow_controls(tmp)
        replay_dryrun_controls(tmp)
        fixture_controls(tmp)
        upgrade_controls()
        small_node_controls()
        jq_controls(tmp, intake)
        provider_receipt_controls(tmp)
        claims_controls(tmp)


if __name__ == "__main__":
    main()
