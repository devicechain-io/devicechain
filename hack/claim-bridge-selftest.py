#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline checks of the release artifact judges, and source mutants of the writer overlap judge."""

import base64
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
        def pod(name, **changes):
            container = {**spec, "name": name, "image": f"{release.REGISTRY}/{name}:{tag}@{index}", **changes}
            ran = {"name": name, "imageID": f"{release.REGISTRY}/{name}@{child}", "state": {"running": {}}}
            return {"metadata": {"name": name, "uid": name, "namespace": "n"},
                    "spec": {"nodeName": "node", "containers": [container]},
                    "status": {"phase": "Running", "containerStatuses": [ran],
                               "conditions": [{"type": "Ready", "status": "True"}]}}

        def evidence(*extra):
            names = release.RUNNING_IMAGES
            return release.rollout_evidence([pod(n) for n in names] + list(extra), {"node": "linux/amd64"},
                                            dict.fromkeys(names, index), dict.fromkeys(names, indexes[area]), tag)

        store = f"{release.REGISTRY}/postgresql-timescaledb"
        for image in (f"{store}:17", f"{store}@{child}"):
            self.assertEqual(len(evidence(pod("postgres", image=image))), len(release.RUNNING_IMAGES))
        for image in (f"{store}-copy:17", f"{release.REGISTRY}/other:17", f"{repo}:{tag}"):
            with self.assertRaisesRegex(ValueError, "does not declare a verified image index"):
                evidence(pod("postgres", image=image))
        labelled = pod(area)
        labelled["metadata"]["labels"] = {"devicechain.io/functional-area": area}
        labelled["spec"]["containers"].append({"name": "postgres", "image": f"{store}:17"})
        labelled["status"]["containerStatuses"].append({"name": "postgres"})
        with self.assertRaisesRegex(ValueError, "does not declare a verified image index"):
            evidence(labelled)
        refs["command-delivery"] = index
        indexes["command-delivery"] = indexes[area]
        catalogue = {"schema": 1, "registry": release.REGISTRY, "manifestDigest": manifest, "release": tag,
                     "images": [{"name": name, "repository": name, "digest": index,
                                 "children": [{"platform": "linux/amd64", "digest": child}]}
                                for name in refs]}
        release.check_catalogue(catalogue, tag, manifest, refs, indexes, [area, "frontend"])
        with self.assertRaises(ValueError):
            release.check_catalogue(catalogue, tag, manifest, refs, indexes, [area, "event-sources"])
        for bad in ({**catalogue, "images": catalogue["images"][:1]}, {**catalogue, "release": "v1.18.0"},
                    {**catalogue, "manifestDigest": index}):
            with self.assertRaises(ValueError):
                release.check_catalogue(bad, tag, manifest, refs, indexes, [area])

    def test_owner_certificates_are_awaited(self):
        cluster = release.Cluster({}, "kind-x", "x")
        cluster.obj = lambda *args: {"items": [{"metadata": {"name": args[-1].partition("=")[2]}}]}
        asked = []
        answers = iter((False, True, False, True))
        cluster.has_certificate = lambda pod: asked.append(pod) or next(answers)
        with patch.object(release.time, "sleep"):
            cluster.owners_answer()
            self.assertEqual(asked, [area for area in release.OWNERS for _ in range(2)])
            cluster.has_certificate = lambda pod: False
            with self.assertRaisesRegex(ValueError, "did not get its owner certificate"):
                cluster.owners_answer(seconds=0)

    def test_writer_overlap_source_mutants(self):
        script = (HACK / "claim-activation-rig.sh").read_text(encoding="utf-8")
        exact = '(.blockers | sort_by(.area,.code,.subject)) == ($expected | sort_by(.area,.code,.subject))'
        self.assertEqual(script.count(exact), 1)
        bash = bash_executable()
        with tempfile.TemporaryDirectory(prefix="claims-mutant-") as scratch:
            mutant = Path(scratch) / "claim-rig.sh"
            mutant.write_text(script.replace(exact, "true"), encoding="utf-8", newline="\n")
            for name in ("v1.18.0", "relabeled", "wrong-uid", "unreachable", "terminating"):
                with self.subTest(plant=name):
                    probe = subprocess.run((bash, mutant.as_posix(), "selftest-overlap", name),
                                           text=True, capture_output=True, check=False)
                    self.assertEqual(probe.returncode, 1, probe.stdout + probe.stderr)
                    self.assertIn(f"{name} accepted the wrong pod", probe.stderr)
                    print(f"KILLED overlap-{name}")


if __name__ == "__main__":
    subprocess.run((bash_executable(), "hack/claim-activation-rig.sh", "selftest"),
                   cwd=HACK.parent, check=True)
    unittest.main()
