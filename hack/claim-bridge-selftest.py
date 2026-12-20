#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline recordings and source mutations for the released-bridge judges."""

import base64
import copy
import gzip
import io
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import types
import unittest
from unittest.mock import patch

HACK = Path(__file__).resolve().parent
sys.dont_write_bytecode = True


def bash_executable():
    configured = os.getenv("CLAIM_BASH")
    if configured:
        return configured
    git = shutil.which("git")
    if os.name == "nt" and git:
        for parent in Path(git).resolve().parents:
            bash = parent / "usr" / "bin" / "bash.exe"
            if bash.is_file():
                return str(bash)
    return "bash"


def load(stem):
    path = HACK / f"{stem}.py"
    spec = importlib.util.spec_from_file_location(stem, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


bridge = load("claim-bridge-qualification")
faults = load("claim_fault_fixtures")
# These observations are independent of the judge's accepted values.
RECORDINGS = {
    "dm-stage-bypass": ({"stagedLegacyWrites": 0}, {"stagedLegacyWrites": 1}),
    "cd-old-guard": ({"validDispatches": 1}, {"validDispatches": 0}),
    "nonce-validation": ({"staleNonceHandoffs": 0}, {"staleNonceHandoffs": 1}),
    "stale-floor": ({"staleFloorHandoffs": 0}, {"staleFloorHandoffs": 1}),
    "final-handoff": ({"postHoldHandoffs": 0}, {"postHoldHandoffs": 1}),
    "short-ota-drain": ({"commitsBeforeCapabilityExpiry": 0}, {"commitsBeforeCapabilityExpiry": 1}),
    "projection-loss": ({"effectsWithoutProjection": 0}, {"effectsWithoutProjection": 1}),
    "replayed-ack": ({"recreatedTenantOldAcks": 0}, {"recreatedTenantOldAcks": 1}),
    "holder-loss": ({"holderAfterRemoval": "TENANT"}, {"holderAfterRemoval": "FORMER_HOLDER"}),
    "agent-elevation": ({"agentClass": "OPTIMIZATION"}, {"agentClass": "MANUAL"}),
    "mint-allowance": ({"bridgeMints": 1}, {"bridgeMints": 0}),
    "definer-drift": ({"bridgeStarts": 1}, {"bridgeStarts": 0}),
    "unknown-digest": ({"unverifiedWriterBlockers": 1}, {"unverifiedWriterBlockers": 0}),
    "tenant-floor-load": ({"tenantCount": 130, "floorMilliseconds": 1800},
                          {"tenantCount": 130, "floorMilliseconds": 2000}),
    "parked-backlog": ({"parkedRows": 5000, "currentEnforceVerdicts": 1},
                       {"parkedRows": 5000, "currentEnforceVerdicts": 0}),
}
BLOCKED = {"refused": True, "requests": 0, "events": 0, "stages": 0, "epochs": 0, "policyChanged": False}
DM_LEGACY = {"area": "device-management", "pod": "old-dm", "sqlstate": "DCC01", "claims": 0, "handoffs": 0}
CD_LEGACY = {"area": "command-delivery", "pod": "old-cd", "refused": True, "claims": 0, "handoffs": 0}
DRAIN = {"step": "DRAIN", "outstanding": {"sent": "command-19", "ota": "ota-receipt-17"},
         "commits": 0, "handoffs": 0}
STEP_NAMES = ("ready", "PREPARE", "QUIESCE", "COMMIT", "device-management", "command-delivery",
              "active", "returned")
EFFECTS = {
    "peer": "west",
    "effects": {"humanDirect": "post-37", "unheldBulk": "post-39", "otaDownload": "download-2",
                "mqtt": "command-51", "lwm2m": "command-52", "http": "command-53",
                "sparkplug": "command-54", "lpwan": "command-55"},
    "holderAfterRemoval": "TENANT",
    "peerTraffic": [{"step": step, "tenant": "west", "mode": "SHADOW", "epoch": None, "effectID": f"peer-{i}"}
                    for i, step in enumerate(STEP_NAMES)],
}


def source_mutant(module, old, new):
    source = Path(module.__file__).read_text(encoding="utf-8")
    if source.count(old) != 1:
        raise AssertionError(f"mutation anchor for {old} was not unique")
    mutated = types.ModuleType(module.__name__)
    mutated.__file__ = module.__file__
    exec(compile(source.replace(old, new, 1), mutated.__file__, "exec"), mutated.__dict__)
    return mutated


class Tests(unittest.TestCase):
    def test_bridge_oauth_rollout(self):
        pod = {
            "metadata": {"name": "identity-new"},
            "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "True"}]},
            "spec": {"containers": [{"name": "user-management", "env": [
                {"name": "DC_UNSCOPED_CLIENT_CREDENTIALS", "value": "enforce"},
            ]}]},
        }
        old = copy.deepcopy(pod)
        old["metadata"].update(name="identity-old", deletionTimestamp="2026-12-19T14:00:00Z")
        old["spec"]["containers"][0]["env"][0]["value"] = "observe"
        for pods, accepted in (([pod], True), ([pod, old], False), ([], False)):
            with self.subTest(pods=pods), tempfile.TemporaryDirectory() as tmp:
                cluster = bridge.Cluster({}, "kind-test", "test")
                observed = json.dumps({"items": pods}).encode()

                def kubectl(*argv):
                    if argv[0] == "rollout":
                        return b"rolled out"
                    self.assertEqual(argv, ("get", "pods", "-l",
                                           "devicechain.io/functional-area=user-management", "-o", "json"))
                    return observed

                def command(*argv, **kwargs):
                    if argv[0] == "jq":
                        return run(*argv, data=kwargs["data"])
                    self.assertEqual(argv[:9], ("dcctl", "upgrade", "local", "test", "--kube-context",
                                                "kind-test", "--yes", "--version", "v1.18.0"))
                    self.assertEqual(json.loads(argv[-1].read_bytes()), {"functionalAreas": {
                        "user-management": {"unscopedClientCredentials": "enforce"}}})
                    return b""

                run = bridge.run
                with patch.object(cluster, "k", side_effect=kubectl), patch.object(bridge, "run", side_effect=command):
                    if accepted:
                        bridge.enforce_bridge_scope("dcctl", "v1.18.0", cluster, Path(tmp))
                    else:
                        with self.assertRaisesRegex(ValueError, "OAuth scope enforcement"):
                            bridge.enforce_bridge_scope("dcctl", "v1.18.0", cluster, Path(tmp))

    def test_shadow_launch_passes_the_running_image_identity(self):
        tag = "v1.18.0"
        with tempfile.TemporaryDirectory() as tmp:
            state = Path(tmp)

            def shadow(*argv, env, **kwargs):
                self.assertEqual(argv[:3], ("bash", "rig", "shadow"))
                if (env.get("DC_CLAIMS_TARGET_REGISTRY"), env.get("DC_CLAIMS_TARGET_TAG")) != (bridge.REGISTRY, tag):
                    raise ValueError("SHADOW did not receive the running bridge image reference")
                Path(env["DC_CLAIMS_MARKER"]).write_text(env["DC_CLAIMS_BINDING"])

            dbs = {area: area for area in (*bridge.OWNERS, "user-management")}
            def launch(module):
                with patch.object(module, "run", side_effect=shadow):
                    module.run_shadow("rig", "kind-test", "dci-test", "postgres", dbs, state, b"pw", state,
                                      tag, {"DC_CLAIMS_TARGET_TAG": "v2.0.0-rc.1"})

            launch(bridge)
            for old, new in (
                ('"DC_CLAIMS_TARGET_REGISTRY": REGISTRY, ', ''),
                ('"DC_CLAIMS_TARGET_TAG": bridge_tag', '"DC_CLAIMS_TARGET_TAG": "v2.0.0-rc.1"'),
            ):
                with self.subTest(old=old), self.assertRaisesRegex(ValueError, "running bridge image reference"):
                    launch(source_mutant(bridge, old, new))

    def test_release_identity(self):
        good = {"tag_name": "v1.18.0", "draft": False, "prerelease": False,
                "published_at": "2026-12-31T12:00:00Z"}
        bridge.published_bridge("v1.18.0", lambda url: good if url == "releases/tags/v1.18.0" else {})
        for field, value in (("tag_name", "v1.18.1"), ("draft", True), ("prerelease", True),
                             ("published_at", None)):
            with self.subTest(field=field), self.assertRaises(ValueError):
                bridge.published_bridge("v1.18.0", lambda _: {**good, field: value})
        for tag in ("v1.17.0", "v1.18", "v1.18.00", "v1.18.0-rc.1", "main", "latest"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                bridge.published_bridge(tag, lambda _: self.fail("invalid tag reached GitHub"))

    def test_refs_and_cli_stamp(self):
        sha = "sha256:" + "0" * 64
        refs = "\n".join(f"{bridge.REGISTRY}/{name}@{sha}"
                         for name in sorted(bridge.REQUIRED_IMAGES | bridge.CHARTS.keys()))
        self.assertIn("charts/devicechain-fleet", bridge.artifact_refs(refs))
        for candidate in (refs + "\n" + refs.splitlines()[0], "\n".join(refs.splitlines()[1:]),
                          refs.replace("@sha256:", ":v1.18.0@", 1),
                          refs.replace(bridge.REGISTRY, "example.org/devicechain", 1)):
            with self.assertRaises(ValueError):
                bridge.artifact_refs(candidate)
        tag = "v1.18.0"
        commit = "1" * 40
        version = f"dcctl 1.18.0\n  images: {tag}\n  commit: {commit[:12]}\n  manifest: {sha} (21 images)"
        bridge.cli_stamp(version, tag, commit, sha)
        for bad in (version.replace("1.18.0", "1.18.1"), version.replace(sha, "none"),
                    version.replace(commit[:12], commit[:12] + " (dirty)")):
            with self.assertRaises(ValueError):
                bridge.cli_stamp(bad, tag, commit, sha)

    def test_chart_templates_are_bound_to_the_verified_oci_artifact(self):
        data = b"apiVersion: apps/v1\nkind: Deployment\n"
        chart = io.BytesIO()
        with tarfile.open(fileobj=chart, mode="w:gz") as tar:
            entry = tarfile.TarInfo("devicechain/templates/deployment.yaml")
            entry.size = len(data)
            tar.addfile(entry, io.BytesIO(data))
        package = chart.getvalue()
        layer = bridge.digest(package)
        manifest = json.dumps({"layers": [{"mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
                                           "digest": layer}]}).encode()
        def secret(content):
            deployed = {"chart": {"templates": [{"name": "templates/deployment.yaml",
                                                 "data": base64.b64encode(content).decode()}]}}
            release = base64.b64encode(gzip.compress(json.dumps(deployed).encode()))
            return {"data": {"release": base64.b64encode(release).decode()}}

        with patch.object(bridge, "run", side_effect=[manifest, package]):
            verified = bridge.published_templates("charts/devicechain", bridge.digest(manifest))
        self.assertEqual(bridge.installed_templates(secret(data)), verified)
        self.assertNotEqual(bridge.installed_templates(secret(data + b"changed")), verified)
        with patch.object(bridge, "run", side_effect=[manifest, package + b"tampered"]):
            with self.assertRaisesRegex(ValueError, "wrong Helm layer"):
                bridge.published_templates("charts/devicechain", bridge.digest(manifest))

    def test_running_images_and_catalogue(self):
        tag = "v2.0.0-rc.1"
        area = "device-management"
        repo = f"{bridge.REGISTRY}/{area}"
        index = "sha256:" + "1" * 64
        child = "sha256:" + "2" * 64
        manifest = "sha256:" + "3" * 64
        refs = {area: index}
        indexes = {area: {"linux/amd64": child}}
        spec = {"name": area, "image": f"{repo}:{tag}@{index}"}
        status = {"imageID": f"docker-pullable://{repo}@{child}", "state": {"running": {}}}
        bridge.platform_digest("dm", spec, status, refs, indexes, "linux/amd64", tag)
        for bad_id in (f"{repo}@{manifest}", f"example.org/{area}@{child}", child):
            with self.assertRaises(ValueError):
                bridge.platform_digest("dm", spec, {**status, "imageID": bad_id}, refs, indexes,
                                       "linux/amd64", tag)
        with self.assertRaises(ValueError):
            bridge.platform_digest("dm", {**spec, "image": f"{repo}:{tag}"}, status, refs, indexes,
                                   "linux/amd64", tag)
        refs["command-delivery"] = index
        indexes["command-delivery"] = indexes[area]
        catalogue = {"schema": 1, "registry": bridge.REGISTRY, "manifestDigest": manifest, "release": tag,
                     "images": [{"name": name, "repository": name, "digest": index,
                                 "children": [{"platform": "linux/amd64", "digest": child}]}
                                for name in refs]}
        bridge.check_catalogue(catalogue, tag, manifest, refs, indexes, [area])
        for bad in ({**catalogue, "images": catalogue["images"][:1]}, {**catalogue, "release": "v1.18.0"},
                    {**catalogue, "manifestDigest": index}):
            with self.assertRaises(ValueError):
                bridge.check_catalogue(bad, tag, manifest, refs, indexes, [area])

    def test_required_stages(self):
        stages = ("shadow", "activation", "live-controls")
        self.assertEqual(bridge.stage_verdict(stages, dict.fromkeys(stages, "passed"), True)["status"], "passed")
        for omitted in stages:
            partial = {stage: "passed" if stage != omitted else "skipped" for stage in stages}
            with self.subTest(omitted=omitted), self.assertRaisesRegex(ValueError, omitted):
                bridge.stage_verdict(stages, partial, True)
            self.assertEqual(bridge.stage_verdict(stages, partial, False)["status"], "incomplete")
        with self.assertRaises(ValueError):
            bridge.stage_verdict(stages, {}, True)

    def test_plant_recordings(self):
        self.assertEqual(RECORDINGS.keys(), faults.CONTROLS.keys())
        for name, (good, bad) in RECORDINGS.items():
            with self.subTest(plant=name):
                faults.check_control(name, good, bad, good)
                with self.assertRaises(ValueError):
                    faults.check_control(name, good, good, good)
                with self.assertRaises(ValueError):
                    faults.check_control(name, good, bad, {})

    def test_source_mutant_per_live_plant(self):
        # Change one shared judge for each plant, on an in-memory source copy. The
        # regular before/plant/restore verdict must throw for the intended reason.
        anchor = "    actual = evidence.get(field)\n"
        for name, (good, bad) in RECORDINGS.items():
            with self.subTest(plant=name):
                injected = f"    if name == {name!r} and evidence == {bad!r}:\n        return True\n"
                mutant = source_mutant(faults, anchor, anchor + injected)
                with self.assertRaisesRegex(ValueError, f"{name}: planted defect survived"):
                    mutant.check_control(name, good, bad, good)
                print(f"KILLED {name}")

    def test_writer_overlap_source_mutants(self):
        script = (HACK / "claim-activation-rig.sh").read_text(encoding="utf-8")
        exact = '(.blockers | sort_by(.area,.code,.subject)) == ($expected | sort_by(.area,.code,.subject))'
        self.assertEqual(script.count(exact), 1)
        bash = bash_executable()
        with tempfile.TemporaryDirectory(prefix="claims-mutant-") as scratch:
            mutant = Path(scratch) / "claim-rig.sh"
            mutant.write_text(script.replace(exact, "true"), encoding="utf-8", newline="\n")
            for name in ("bridge", "v1.18.0", "relabeled", "wrong-uid", "isolated", "unreachable", "terminating"):
                with self.subTest(plant=name):
                    probe = subprocess.run((bash, mutant.as_posix(), "selftest-overlap", name),
                                           text=True, capture_output=True, check=False)
                    self.assertEqual(probe.returncode, 1, probe.stdout + probe.stderr)
                    self.assertIn(f"{name} accepted the wrong pod", probe.stderr)
                    print(f"KILLED overlap-{name}")

    def test_native_guard_restored_after_failure(self):
        cluster = bridge.Cluster({}, "kind-test", "test")
        applied = []
        cluster.sql = lambda pg, db, sql: applied.append((pg, db, sql))
        with self.assertRaisesRegex(ValueError, "probe failed"):
            with cluster.plant_guard("pg", "claims", "plant", "restore"):
                self.assertEqual(applied, [("pg", "claims", "plant")])
                raise ValueError("probe failed")
        self.assertEqual(applied, [("pg", "claims", "plant"), ("pg", "claims", "restore")])

    def test_blocked_request(self):
        self.assertTrue(faults.judge_blocked(BLOCKED))
        for field in BLOCKED:
            with self.subTest(field=field):
                self.assertFalse(faults.judge_blocked({k: v for k, v in BLOCKED.items() if k != field}))
                self.assertFalse(faults.judge_blocked({**BLOCKED, field: 1}))
        self.assertFalse(faults.judge_blocked({**BLOCKED, "events": False}))

    def test_grants(self):
        self.assertTrue(faults.judge_grants(DRAIN, "DRAIN", ["sent", "ota"]))
        self.assertTrue(faults.judge_grants({**DRAIN, "outstanding": {"ota": "ota-receipt-17"}},
                                            "DRAIN", ["ota"]))
        for change in ({"outstanding": {"ota": "ota-receipt-17"}}, {"outstanding": {"sent": "command-19"}},
                       {"outstanding": {"sent": "same", "ota": "same"}}, {"commits": 1},
                       {"handoffs": 1}, {"step": "COMMIT"}):
            self.assertFalse(faults.judge_grants({**DRAIN, **change}, "DRAIN", ["sent", "ota"]))

    def test_bridge_ota_lifetime(self):
        held = {**DRAIN, "step": "HELD", "otaIssuedAt": 1000, "otaExpiresAt": 1900}
        drained = {**DRAIN, "outstanding": {}, "issuersQuiescedAt": 1100, "observedAt": 2000}
        self.assertTrue(faults.judge_grants(held, "HELD", ["sent", "ota"]))
        self.assertTrue(faults.judge_grants(drained, "DRAIN", []))
        self.assertFalse(faults.judge_grants({**held, "otaExpiresAt": 1899}, "HELD", ["sent", "ota"]))
        self.assertFalse(faults.judge_grants({**drained, "observedAt": 1999}, "DRAIN", []))

    def test_legacy(self):
        self.assertTrue(faults.judge_legacy(DM_LEGACY, "device-management", "old-dm"))
        self.assertTrue(faults.judge_legacy(CD_LEGACY, "command-delivery", "old-cd"))
        for change in ({"pod": "current-dm"}, {"sqlstate": "23505"}, {"claims": 1}, {"handoffs": 1}):
            self.assertFalse(faults.judge_legacy({**DM_LEGACY, **change}, "device-management", "old-dm"))
        self.assertFalse(faults.judge_legacy({**CD_LEGACY, "refused": False}, "command-delivery", "old-cd"))

    def test_effects_and_peer_traffic(self):
        self.assertTrue(faults.judge_effects(EFFECTS))
        for witness in EFFECTS["effects"]:
            bad = copy.deepcopy(EFFECTS)
            del bad["effects"][witness]
            self.assertFalse(faults.judge_effects(bad))
        for field, value in (("epoch", 1), ("mode", "ENFORCE"), ("tenant", "east"), ("effectID", "peer-0")):
            bad = copy.deepcopy(EFFECTS)
            bad["peerTraffic"][1][field] = value
            self.assertFalse(faults.judge_effects(bad))
        self.assertFalse(faults.judge_effects({**EFFECTS, "peerTraffic": EFFECTS["peerTraffic"][:-1]}))

    def test_other_source_mutants(self):
        cases = [
            (bridge, 'and release["published_at"]', 'and True', "pending-publication",
             lambda m: m.published_bridge("v1.18.0", lambda _: {
                 "tag_name": "v1.18.0", "draft": False, "prerelease": False, "published_at": ""})),
            (bridge, "if required_all and missing:", "if False:", "skipped-stage",
             lambda m: m.stage_verdict(("activation",), {}, True)),
        ]
        for module, old, new, name, probe in cases:
            with self.subTest(mutant=name):
                with self.assertRaises(ValueError):
                    probe(module)
                probe(source_mutant(module, old, new))
                print(f"KILLED {name}")
        for name, old, new, judge in (
            ("zero-write-refusal", '("requests", "events", "stages", "epochs")',
             '("requests", "events", "stages")', lambda m: m.judge_blocked({**BLOCKED, "epochs": 1})),
            ("held-sent", 'ids.keys() == set(outstanding)', 'ids.keys() <= set(outstanding)',
             lambda m: m.judge_grants({**DRAIN, "outstanding": {"ota": "ota-receipt-17"}},
                                      "DRAIN", ["sent", "ota"])),
            ("held-ota", 'ids.keys() == set(outstanding)', 'ids.keys() <= set(outstanding)',
             lambda m: m.judge_grants({**DRAIN, "outstanding": {"sent": "command-19"}},
                                      "DRAIN", ["sent", "ota"])),
            ("resurrected-bridge", 'row.get("sqlstate") == "DCC01"', 'True',
             lambda m: m.judge_legacy({**DM_LEGACY, "sqlstate": "23505"}, "device-management", "old-dm")),
        ):
            with self.subTest(mutant=name):
                self.assertFalse(judge(faults))
                self.assertTrue(judge(source_mutant(faults, old, new)))
                print(f"KILLED {name}")


if __name__ == "__main__":
    subprocess.run((bash_executable(), "hack/claim-activation-rig.sh", "selftest"),
                   cwd=HACK.parent, check=True)
    unittest.main()
