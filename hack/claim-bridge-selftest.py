#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline recordings and source mutations for the claims fault judges and the release artifact checks."""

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


release = load("claims_release_install")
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
    def test_refs_and_cli_stamp(self):
        sha = "sha256:" + "0" * 64
        refs = "\n".join(f"{release.REGISTRY}/{name}@{sha}"
                         for name in sorted(release.REQUIRED_IMAGES | release.CHARTS.keys()))
        self.assertIn("charts/devicechain-fleet", release.artifact_refs(refs))
        for candidate in (refs + "\n" + refs.splitlines()[0], "\n".join(refs.splitlines()[1:]),
                          refs.replace("@sha256:", ":v1.18.0@", 1),
                          refs.replace(release.REGISTRY, "example.org/devicechain", 1)):
            with self.assertRaises(ValueError):
                release.artifact_refs(candidate)
        tag = "v1.18.0"
        commit = "1" * 40
        version = f"dcctl 1.18.0\n  images: {tag}\n  commit: {commit[:12]}\n  manifest: {sha} (21 images)"
        release.cli_stamp(version, tag, commit, sha)
        for bad in (version.replace("1.18.0", "1.18.1"), version.replace(sha, "none"),
                    version.replace(commit[:12], commit[:12] + " (dirty)")):
            with self.assertRaises(ValueError):
                release.cli_stamp(bad, tag, commit, sha)

    def test_chart_templates_are_bound_to_the_verified_oci_artifact(self):
        data = b"apiVersion: apps/v1\nkind: Deployment\n"
        chart = io.BytesIO()
        with tarfile.open(fileobj=chart, mode="w:gz") as tar:
            entry = tarfile.TarInfo("devicechain/templates/deployment.yaml")
            entry.size = len(data)
            tar.addfile(entry, io.BytesIO(data))
        package = chart.getvalue()
        layer = release.digest(package)
        manifest = json.dumps({"layers": [{"mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
                                           "digest": layer}]}).encode()
        def secret(content):
            deployed = {"chart": {"templates": [{"name": "templates/deployment.yaml",
                                                 "data": base64.b64encode(content).decode()}]}}
            release = base64.b64encode(gzip.compress(json.dumps(deployed).encode()))
            return {"data": {"release": base64.b64encode(release).decode()}}

        with patch.object(release, "run", side_effect=[manifest, package]):
            verified = release.published_templates("charts/devicechain", release.digest(manifest))
        self.assertEqual(release.installed_templates(secret(data)), verified)
        self.assertNotEqual(release.installed_templates(secret(data + b"changed")), verified)
        with patch.object(release, "run", side_effect=[manifest, package + b"tampered"]):
            with self.assertRaisesRegex(ValueError, "wrong Helm layer"):
                release.published_templates("charts/devicechain", release.digest(manifest))

    def test_running_images_and_catalogue(self):
        tag = "v2.0.0-rc.1"
        area = "device-management"
        repo = f"{release.REGISTRY}/{area}"
        index = "sha256:" + "1" * 64
        child = "sha256:" + "2" * 64
        manifest = "sha256:" + "3" * 64
        refs = {area: index}
        indexes = {area: {"linux/amd64": child}}
        spec = {"name": area, "image": f"{repo}:{tag}@{index}"}
        status = {"imageID": f"docker-pullable://{repo}@{child}", "state": {"running": {}}}
        release.platform_digest("dm", spec, status, refs, indexes, "linux/amd64", tag)
        for bad_id in (f"{repo}@{manifest}", f"example.org/{area}@{child}", child):
            with self.assertRaises(ValueError):
                release.platform_digest("dm", spec, {**status, "imageID": bad_id}, refs, indexes,
                                       "linux/amd64", tag)
        with self.assertRaises(ValueError):
            release.platform_digest("dm", {**spec, "image": f"{repo}:{tag}"}, status, refs, indexes,
                                   "linux/amd64", tag)
        refs["command-delivery"] = index
        indexes["command-delivery"] = indexes[area]
        catalogue = {"schema": 1, "registry": release.REGISTRY, "manifestDigest": manifest, "release": tag,
                     "images": [{"name": name, "repository": name, "digest": index,
                                 "children": [{"platform": "linux/amd64", "digest": child}]}
                                for name in refs]}
        release.check_catalogue(catalogue, tag, manifest, refs, indexes, [area])
        for bad in ({**catalogue, "images": catalogue["images"][:1]}, {**catalogue, "release": "v1.18.0"},
                    {**catalogue, "manifestDigest": index}):
            with self.assertRaises(ValueError):
                release.check_catalogue(bad, tag, manifest, refs, indexes, [area])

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
