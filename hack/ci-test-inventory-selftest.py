#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Planted inventory failures and offline checks of the actual workflow commands."""

import json
import os
import re
import runpy
import shutil
import subprocess
import tempfile
import textwrap
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
guard = runpy.run_path(str(ROOT / "hack/ci-test-inventory.py"))


def listing(*tests, package="a"):
    events = [dict(Package=package, Action="output", Output=name + "\n") for name in tests]
    events.append(dict(Package=package, Action="pass"))
    return "\n".join(map(json.dumps, events))


class Inventory(unittest.TestCase):
    def test_failed_or_empty(self):
        error = subprocess.CalledProcessError(1, "go test", output=listing("TestPG"))
        for evidence in (error, "", listing(), listing("TestPG").splitlines()[0]):
            with patch("subprocess.check_output", side_effect=[evidence]):
                with self.assertRaises((subprocess.CalledProcessError, ValueError)):
                    guard["inventory"]("integration", ["a"])

    def test_unit(self):
        tagged = listing("TestPG", "TestUnit")
        with patch("subprocess.check_output", side_effect=[tagged, listing("TestUnit")]):
            guard["integration"](["a"], {("a", "TestPG")})
        for unit in (listing("TestOther"), listing("TestUnit", package="b"), listing()):
            with patch("subprocess.check_output", side_effect=[tagged, unit]):
                with self.assertRaises(ValueError):
                    guard["integration"](["a"], {("a", "TestPG")})

    def test_dm_shards(self):
        model, processor = guard["DM_MODEL"], guard["DM_PROCESSOR"]
        same_name = (processor, "Test1")
        rest = (guard["DM_MODULE"] + "/schema", "TestSchema")
        required = {(model, f"Test{i}") for i in range(6)} | {rest}
        tagged = required | {same_name, (model, "TestUnitOnly")}
        expected = guard["integration_matches"](tagged, required)
        self.assertEqual(expected, required | {same_name})

        shards = guard["dm_shards"](expected, {"Test1": 9000, "Test2": 8000, "Test3": 7000, "Test4": 1000})
        self.assertEqual(shards["processor"], [same_name])
        self.assertEqual(shards["rest"], [rest])
        self.assertIn((model, "Test1"), shards["model-1"])
        check = guard["check_partition"]
        check(expected, shards)
        with self.assertRaisesRegex(ValueError, r"unassigned=\[.*TestPlantedUnassigned"):
            check(expected | {(model, "TestPlantedUnassigned")}, shards)
        with self.assertRaisesRegex(ValueError, r"duplicate=\[.*processor.*Test1"):
            check(expected, shards | {"model-2": shards["model-2"] + [same_name]})
        with self.assertRaisesRegex(ValueError, r"empty=\['rest'\]"):
            check(expected, shards | {"rest": [], "processor": shards["processor"] + [rest]})

    def test_dm_model_moves(self):
        model, processor = guard["DM_MODEL"], guard["DM_PROCESSOR"]
        driver = (model, "TestFleetDriverPostgresThreeReplicasExactlyOnce2000")
        suppression = (model, "TestSuppressionPostgresStampTransactionAndTimestampPrecision")
        expected = {driver, suppression, (processor, "TestProcessor"),
                    (guard["DM_MODULE"] + "/schema", "TestSchema")}
        expected.update((model, f"Test{i}") for i in range(6))
        shards = guard["dm_shards"](expected, {"Test1": 9000, "Test2": 8000, "Test3": 7000})
        self.assertIn(driver, shards["processor"])
        self.assertIn(suppression, shards["model-1"])

        check = guard["check_partition"]
        with self.assertRaisesRegex(ValueError, r"unassigned=\[.*" + driver[1]):
            check(expected, shards | {"processor": [pair for pair in shards["processor"] if pair != driver]})
        with self.assertRaisesRegex(ValueError, r"duplicate=\[.*" + driver[1]):
            check(expected, shards | {"model-3": shards["model-3"] + [driver]})

    def test_perf(self):
        plain = listing("TestUnit")
        with patch("subprocess.check_output", side_effect=[listing("TestPerf", "TestUnit"), plain]):
            guard["perf"]("a", "integration", ["TestPerf"])
        with patch("subprocess.check_output", side_effect=[listing("TestPerf", "TestNew", "TestUnit"), plain]):
            with self.assertRaises(ValueError):
                guard["perf"]("a", "integration", ["TestPerf"])
        with self.assertRaises(ValueError):
            guard["routes"]([])
        with tempfile.TemporaryDirectory() as tmp:
            new = Path(tmp) / "extra_test.go"
            new.write_text("//go:build perf\n\npackage x\n", encoding="utf8")
            with self.assertRaises(ValueError):
                guard["routes"]([str(new)])


class IntegrationReceipts(unittest.TestCase):
    """verify_integration over both download-artifact layouts (one match is extracted flat)."""

    RUN = "700"

    def leg(self, name="small", modules="backend/cli", shard=""):
        return dict(name=name, modules=modules, shard=shard)

    def receipt(self, leg, job="integration", tests=3):
        return json.dumps(dict(job=job, name=leg["name"], modules=leg["modules"], shard=leg["shard"], tests=tests))

    def check(self, files, plan, pg17=(), *, full=None, event="pull_request", base="release-1.20",
              ref="refs/heads/main"):
        """files: {relative path: receipt text}. Raises ValueError when the evidence is refused."""
        if full is None:
            full = [leg for leg in plan if leg["modules"] == guard["DM_DIR"]] or [self.leg("dm", guard["DM_DIR"], "rest")]
        with tempfile.TemporaryDirectory() as work, patch.dict(os.environ, GITHUB_RUN_ID=self.RUN):
            for rel, text in files.items():
                path = Path(work, rel)
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(text, encoding="utf-8")
            guard["verify_integration"](Path(work), full, plan, list(pg17), event=event, ref=ref, base=base)

    def name(self, index=0, attempt=1, run=None, job="integration"):
        return f"integration-receipt-{run or self.RUN}-{job}-{index}-{attempt}/integration-receipt.json"

    def test_single_receipt_flat(self):
        leg = self.leg()
        self.check({"integration-receipt.json": self.receipt(leg)}, [leg])

    def test_single_receipt_nested(self):
        leg = self.leg()
        self.check({self.name(): self.receipt(leg)}, [leg])

    def test_several(self):
        a, b = self.leg("a", "backend/cli"), self.leg("b", "backend/core")
        self.check({self.name(0): self.receipt(a), self.name(1): self.receipt(b)}, [a, b])

    def test_none(self):
        with self.assertRaisesRegex(ValueError, "missing"):
            self.check({}, [self.leg()])

    def test_missing_one_of_several(self):
        a, b = self.leg("a", "backend/cli"), self.leg("b", "backend/core")
        with self.assertRaisesRegex(ValueError, "missing"):
            self.check({self.name(0): self.receipt(a)}, [a, b])
        with self.assertRaisesRegex(ValueError, "missing"):
            self.check({"integration-receipt.json": self.receipt(a)}, [a, b])

    def test_duplicate_in_one_attempt(self):
        leg = self.leg()
        with self.assertRaisesRegex(ValueError, "duplicate"):
            self.check({self.name(0): self.receipt(leg), self.name(1): self.receipt(leg)}, [leg])

    def test_rerun_attempt_supplies_the_receipt_again(self):
        # A full rerun leaves the first attempt's artifact beside the second's.
        leg = self.leg()
        self.check({self.name(0, 1): self.receipt(leg), self.name(0, 2): self.receipt(leg)}, [leg])

    def test_rerun_of_only_the_other_leg(self):
        a, b = self.leg("a", "backend/cli"), self.leg("b", "backend/core")
        self.check({self.name(0, 1): self.receipt(a), self.name(1, 1): self.receipt(b),
                    self.name(1, 2): self.receipt(b)}, [a, b])

    def test_wrong_key(self):
        leg, other = self.leg(), self.leg("other", "backend/core")
        for files in ({"integration-receipt.json": self.receipt(other)}, {self.name(): self.receipt(other)}):
            with self.assertRaisesRegex(ValueError, "missing"):
                self.check(files, [leg])
        with self.assertRaisesRegex(ValueError, "unexpected"):
            self.check({self.name(0): self.receipt(leg), self.name(1): self.receipt(other)}, [leg])

    def test_wrong_job_is_not_the_planned_leg(self):
        leg = self.leg()
        with self.assertRaisesRegex(ValueError, "missing"):
            self.check({"integration-receipt.json": self.receipt(leg, job="integration-pg17")}, [leg])
        with self.assertRaisesRegex(ValueError, "job does not match"):
            self.check({self.name(job="integration-pg17"): self.receipt(leg)}, [leg])

    def test_empty_receipt(self):
        leg = self.leg()
        for tests in (0, "3", None):
            for rel in ("integration-receipt.json", self.name()):
                with self.assertRaisesRegex(ValueError, "no tests"):
                    self.check({rel: self.receipt(leg, tests=tests)}, [leg])

    def test_another_run_or_unknown_artifact(self):
        leg = self.leg()
        with self.assertRaisesRegex(ValueError, "another run"):
            self.check({self.name(run="701"): self.receipt(leg)}, [leg])
        with self.assertRaisesRegex(ValueError, "another run"):
            self.check({"stray/integration-receipt.json": self.receipt(leg)}, [leg])

    def test_flat_receipt_beside_others(self):
        leg = self.leg()
        with self.assertRaisesRegex(ValueError, "flat"):
            self.check({"integration-receipt.json": self.receipt(leg), self.name(): self.receipt(leg)}, [leg])

    def test_pg17_leg_needs_its_own_receipt(self):
        dm = self.leg("dm", guard["DM_DIR"], "rest")
        files = {self.name(0): self.receipt(dm), self.name(0, job="integration-pg17"): self.receipt(dm, "integration-pg17")}
        self.check(files, [dm], [dm])
        del files[self.name(0, job="integration-pg17")]
        with self.assertRaisesRegex(ValueError, "missing"):
            self.check(files, [dm], [dm])

    def test_event_scope(self):
        dm = self.leg("dm", guard["DM_DIR"], "rest")
        full = [dm, self.leg()]
        selected = [leg | {"cache_group": "group"} for leg in full]
        pg16_receipts = {self.name(i): self.receipt(leg) for i, leg in enumerate(full)}
        all_receipts = pg16_receipts | {self.name(job="integration-pg17"): self.receipt(dm, "integration-pg17")}
        self.check(pg16_receipts, selected, full=full, base="main")
        self.check({}, [], full=full, event="push", base="")
        self.check({}, [], full=full, base="main")  # PR diff reached no integration suites.
        for event in ("merge_group", "schedule", "workflow_dispatch", "pull_request"):
            with self.subTest(event=event):
                self.check(all_receipts, selected, [selected[0]], full=full, event=event)
                with self.assertRaisesRegex(ValueError, "PostgreSQL 17 integration plan"):
                    self.check(pg16_receipts, selected, full=full, event=event)
        for plan in ([], selected[:1], selected[1:]):
            with self.assertRaisesRegex(ValueError, "full PostgreSQL 16 integration plan"):
                self.check({}, plan, full=full, event="merge_group", base="")
        for event, base in (("pull_request", ""), ("unknown", "main")):
            with self.assertRaisesRegex(ValueError, "no PostgreSQL policy"):
                self.check({}, [], full=full, event=event, base=base)


def workflow(name):
    return (ROOT / ".github/workflows" / (name + ".yml")).read_text(encoding="utf8")


def command(source, step):
    block = source.split("- name: " + step + "\n", 1)[1].split("\n      - ", 1)[0]
    return textwrap.dedent(block.split("        run: ", 1)[1].removeprefix("|\n")).strip()


def succeeds(script, **env):
    return subprocess.call([shutil.which("bash"), "-ec", script], env=dict(os.environ, **env),
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) == 0


class Workflow(unittest.TestCase):
    def test_release(self):
        release = workflow("release")
        self.assertIn("\n  perf:\n    needs: release-tag\n    uses: ./.github/workflows/perf.yml", release)
        self.assertIn("\n  guard:\n    needs: [release-tag, perf]\n", release)
        self.assertIn("PERF_SHA: ${{ needs.perf.outputs.sha }}", release)
        check = command(release, "Require a green perf verdict for this commit")
        for sha in ("abc", "", "old"):
            self.assertEqual(succeeds(check, PERF_SHA=sha, GITHUB_SHA="abc"), sha == "abc")
        race = command(release, "Require a green full race verdict for this commit")
        # Exercise the actual tag guard, including its copyable recovery command.
        stub = ('git() { case "$1" in rev-parse) [[ "$2" == "$GITHUB_SHA^{commit}" ]] && echo "$TAG_SHA";; for-each-ref) echo release-test;; esac; }\n'
                'go() { [[ "$*" == "run ./backend/core/cmd/release-race-check/main.go $TAG_SHA" ]] && return "$RESULT"; }\n')
        for rc in (0, 1):
            result = subprocess.run([shutil.which("bash"), "-ec", stub + race],
                                    env=dict(os.environ, GITHUB_SHA="b" * 40, TAG_SHA="a" * 40, RESULT=str(rc)),
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, rc, result.stderr)
            if rc:
                self.assertIn("gh workflow run ci.yml --ref release-test", result.stdout)
        verdict = command(workflow("perf"), "Name what went red")
        for result in ("success", "failure", "skipped", "cancelled"):
            for group in ("decoder", "settlement"):
                script = re.sub(r"\$\{\{ needs\.(\w+)\.result \}\}",
                                lambda m: result if m[1] == group else "success", verdict)
                with tempfile.TemporaryDirectory() as tmp:
                    output = Path(tmp) / "output"
                    ok = succeeds(script, GITHUB_OUTPUT=output.as_posix(), GITHUB_SHA="abc")
                    self.assertEqual(ok, result == "success")
                    self.assertEqual(output.exists(), ok)

    def test_decoder(self):
        script = command(workflow("ci"), "payload decoder perf gate")
        names = ["TestFixedCostNativesDoNotScaleWithTheFrame", "TestNativeCostChecksFlagUnderDeclaration"]
        for tests in (names, [], names[:1]):
            events = "\n".join(json.dumps(dict(Package="x", Action="pass", Test=n)) for n in tests)
            events += '\n{"Action":"pass","Package":"x"}'
            stub = 'go() { printf "%s\\n" "$EVENTS"; }\n'
            ok = succeeds(stub + script, GITHUB_WORKSPACE=ROOT.as_posix(), EVENTS=events)
            self.assertEqual(ok, tests == names)


if __name__ == "__main__":
    unittest.main()
