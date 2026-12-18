#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Candidate recordings. No cluster, credentials or release download."""

import copy
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import types
import unittest
from unittest.mock import Mock, patch

sys.dont_write_bytecode = True
HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("adapter", HERE / "claim-product-adapter.py")
adapter = importlib.util.module_from_spec(spec)
spec.loader.exec_module(adapter)
bridge = adapter.bridge
recordings = importlib.util.spec_from_file_location("records", HERE / "claim-bridge-selftest.py")
records = importlib.util.module_from_spec(recordings)
recordings.loader.exec_module(records)
RC = "v2.0.0-rc.7"
TENANT, PEER = "claims-east", "claims-west"
READY = dict(tenant=TENANT, effectiveMode="SHADOW", active=False, prepared=True, ready=True, blockers=[])
DONE = dict(requestId="start", phase="COMPLETE", fenced=False, requestedMode="ENFORCE",
            effectiveMode="ENFORCE", active=True, deviceAcknowledged=True, commandAcknowledged=True)
STAMP = dict(tenant=TENANT, incarnation=3, epoch=17, revision=7)
STEPS = ("PREPARE", "QUIESCE", "COMMIT", "device-management", "command-delivery")
GOOD = dict(**STAMP, guards=dict(dm="A", cd="A", coverage="A"), oldWriteAcrossPrepare=True,
            sentAcrossDrain=True, commitWhileBusy=False, handoffWhileFenced=False, drained=True,
            barriers=[dict(**STAMP, step=step, beforeUID=str(i), afterUID=str(i+1), recovered=True,
                           fenced=True) for i, step in enumerate(STEPS)],
            activeCount=1, active=True, peer=PEER, peerMode="SHADOW", peerEpoch=None,
            heldBulk="CONTROL_HOLD", heldCommand="CONTROL_HOLD", missingEvidence="DEFER",
            heldWrites=0, heldHandoffs=0, legacySQLState="DCC01", legacyClaims=0, legacyHandoffs=0,
            returnedMode="SHADOW", returnedActive=False, resumedPosts=1, resumedHandoffs=1,
            refusedRejected=True, refusedRequeued=False,
            purgeHeld="DISPATCH_ATTEMPT_UNRESOLVED", purgeLost=False, purgeResumed=True,
            effects=records.EFFECTS["effects"], holderAfterRemoval="TENANT",
            peerTraffic=[dict(row, tenant=PEER) for row in records.EFFECTS["peerTraffic"]])


class ProductTests(unittest.TestCase):
    def test_closed_before_mutation(self):
        product = object.__new__(adapter.Product)
        product.tenant = TENANT
        product.tag = RC
        product.readiness = Mock(return_value={"data": {"tenantControlAdmissionReadiness": READY}})
        product.path = Mock()
        product.path.exists.return_value = False
        for closed in (False, None, 1, "true"):
            product.query = Mock(return_value={"controlAdmission": {"enforced": closed}})
            with self.assertRaisesRegex(ValueError, "switch is closed"):
                product.prepare()
            product.readiness.assert_not_called()
            product.query.assert_called_once_with(adapter.DM, adapter.SWITCH, tenant=TENANT)

    def test_tenant_and_operator_routes(self):
        product = object.__new__(adapter.Product)
        product.auth = {None: "operator", TENANT: "member"}
        product.url = Mock(return_value="http://127.0.0.1")
        for tenant, route in ((None, "/admin/graphql"), (TENANT, "/graphql")):
            with patch.object(adapter.urllib.request, "urlopen") as send:
                send.return_value.__enter__.return_value.read.return_value = b'{"data":{"ok":true}}'
                product.query(adapter.UM, "{ok}", tenant=tenant)
                req = send.call_args.args[0]
                self.assertEqual(req.selector, route)
                self.assertEqual(req.get_header("Authorization"), "Bearer " + product.auth[tenant])

    def test_refused_downlink(self):
        clean = dict(status="SENT", held=True, attempts=1, rejected=True)
        cases = ((clean, clean, False), (clean, dict(clean, status="FAILED"), False),
                 (clean, dict(clean, status="QUEUED"), True), (clean, dict(clean, status="PARKED"), True),
                 (clean, dict(clean, attempts=2), True), (clean, dict(clean, held=False), True),
                 (dict(clean, status="QUEUED"), clean, True), (clean, None, True))
        for first, last, requeued in cases:
            product = object.__new__(adapter.Product)
            product.tenant, product.facts = TENANT, {}
            product.transport_command = Mock(return_value=("batch", dict(batch=dict(accepted=1))))
            product.sql = Mock(side_effect=[json.dumps(r) if r else "" for r in (first, last)])
            with self.subTest(last=last), patch.object(adapter.time, "sleep"):
                product.refused_downlink()
            product.transport_command.assert_called_once_with("lpwan", refuse=True)
            self.assertEqual(product.facts, dict(refusedRejected=True, refusedRequeued=requeued))

    def purge(self, held, rows="1", after=()):
        product = object.__new__(adapter.Product)
        product.tenant, product.facts = TENANT, {}
        product.query = Mock(return_value=dict(deleteTenant=True))
        settled = []

        def sql(area, statement):
            if statement.startswith("UPDATE"):
                settled.append(statement)
            return rows if "count(*)" in statement else "7"
        product.sql = sql
        product.deletion = lambda tenant: after if settled else held
        with patch.object(adapter.time, "sleep"):
            product.purge_unresolved()
        return product.facts

    def test_purge_waits_for_an_unresolved_attempt(self):
        waiting = dict(erased=False, blockedBy=["command-delivery: DISPATCH_ATTEMPT_UNRESOLVED (attempt)"])
        going = dict(erased=False, blockedBy=["rdb: 3 rows left"])
        good = dict(purgeHeld=adapter.PURGE_HELD, purgeLost=False, purgeResumed=True)
        for after in (going, None):
            self.assertEqual(self.purge(waiting, after=after), good)
        self.assertEqual(self.purge(waiting, rows="0", after=going), dict(good, purgeLost=True))
        self.assertEqual(self.purge(dict(waiting, erased=True), after=going), dict(good, purgeLost=True))
        with self.assertRaisesRegex(ValueError, "over an unresolved attempt"):
            self.purge(None)
        clock = iter(range(0, 10**6, 100))
        with patch.object(adapter.time, "monotonic", lambda: next(clock)):
            for held, after in ((going, going), (waiting, waiting)):
                with self.assertRaisesRegex(ValueError, "no live evidence"):
                    self.purge(held, after=after)

    def test_candidate_only(self):
        adapter.check_switch(RC, True, READY)
        for tag in ("v1.18.0", "v2.0.0", "v2.0.0-rc.01", "main", ""):
            with self.assertRaises(ValueError):
                adapter.check_switch(tag, True, READY)
        for code in ("WRITER_ENFORCEMENT_UNAVAILABLE", "ENFORCEMENT_UNAVAILABLE",
                     "LIVE_OLD_WRITER", "WRITER_UNVERIFIED", "WRITER_TRANSPORT_UNSUPPORTED"):
            with self.subTest(code=code), self.assertRaises(ValueError):
                adapter.check_switch(RC, True, dict(READY, blockers=[{"code": code}]))

    def test_active_needs_both_acks(self):
        self.assertTrue(adapter.completed(DONE, "start", "ENFORCE"))
        for k, v in DONE.items():
            bad = dict(DONE, **{k: not v if type(v) is bool else "other"})
            self.assertFalse(adapter.completed(bad, "start", "ENFORCE"), k)
        shadow = dict(DONE, effectiveMode="SHADOW", requestedMode="SHADOW", active=False)
        self.assertTrue(adapter.completed(shadow, "start", "SHADOW"))

    def test_blocked_snapshot(self):
        product = object.__new__(adapter.Product)
        product.request = Mock(return_value=dict(phase="BLOCKED", epoch=None, blockers=[{"code": "LIVE_OLD_WRITER"}]))
        product.data = {"blockers": [{"code": "LIVE_OLD_WRITER"}]}
        owner = dict(stages=0, activation_epoch=None)
        clean = dict(requests=0, events=0, policy=[], **{adapter.DM: owner, adapter.CD: owner})
        for change in ({}, {"requests": 1}, {"events": 1}, {"policy": [1]},
                       {adapter.DM: dict(owner, stages=1)}, {adapter.CD: dict(owner, activation_epoch=1)}):
            product.snapshot = Mock(side_effect=[clean, {**clean, **change}])
            self.assertEqual(bridge.faults.judge_blocked(product.request_blocked()), not change)

        product.snapshot = Mock(return_value=clean)
        product.data["blockers"] = [{"code": "WRITER_UNVERIFIED"}]
        self.assertFalse(bridge.faults.judge_blocked(product.request_blocked()))

    def test_driver_vocabulary(self):
        for op in adapter.OPERATIONS:
            method = "barrier" if op == "wait-barrier" else op.replace("-", "_")
            self.assertTrue(callable(getattr(adapter.Product, method)), op)
        with tempfile.TemporaryDirectory() as root:
            driver = bridge.executable_adapter(Path(root))
            self.assertIn("claim-product-adapter.py", driver.read_text())
            self.assertNotIn("release-ota", adapter.OPERATIONS)

    def test_adapter_mutants(self):
        for name, old, new, test in (
                ("noncandidate", "bridge.CANDIDATE.fullmatch(tag)", "True", "test_candidate_only"),
                ("closed", "check(enforced is True, CLOSED)\n        row", "check(True, CLOSED)\n        row",
                 "test_closed_before_mutation"),
                ("one-ack", "and row[\"commandAcknowledged\"] is True", "", "test_active_needs_both_acks"),
                ("fence", 'and row["fenced"] is False', "", "test_active_needs_both_acks"),
                ("other-blocker", "all(b in reply[\"blockers\"] for b in expected)", "True", "test_blocked_snapshot")):
            mutant = records.source_mutant(adapter, old, new)
            result = unittest.TestResult()
            with patch.dict(globals(), adapter=mutant):
                ProductTests(test).run(result)
            self.assertEqual(len(result.failures), 1, (name, result.errors))
            print("KILLED", name)

    def test_migrations(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(bridge, "run") as run:
            report = (b"replay   12 migration(s) replay cleanly across 3 area(s); "
                      b"1 known-bad confirmed still bad; 0 failing\n")
            # What the harness prints: its exit trap reports the cleanup after Done.
            done = (b"==> Done.\n2027-01-02T03:04:05Z migration-diff start PostgreSQL cleanup\n"
                    b"2027-01-02T03:04:06Z migration-diff end PostgreSQL cleanup\n")
            run.return_value = report * 2 + done
            stages = {}
            bridge.verify_migrations(Path(tmp), stages, {"MDIFF_IMAGE": "wrong"})
            self.assertEqual(stages, {"pg16-verify-replay": "passed", "pg17-verify-replay": "passed"})
            pg16, build, pg17, remove = run.call_args_list
            self.assertNotIn("MDIFF_IMAGE", pg16.kwargs["env"])
            self.assertEqual(pg17.kwargs["env"]["MDIFF_LAUNCH"], "operand")
            self.assertEqual(build.args[-1], pg17.kwargs["env"]["MDIFF_IMAGE"])
            self.assertEqual(build.args[-1], remove.args[-1])
            for call in (pg16, pg17):
                self.assertEqual(call.args[1:], (bridge.HACK / "migration-diff.sh", "verify"))
            for log in (report + done, report * 3 + done, report * 2, done,
                        report + report.replace(b"0 failing", b"1 failing") + done):
                run.return_value = log
                stages = {}
                with self.subTest(log=log), self.assertRaisesRegex(ValueError, "missing replay"):
                    bridge.verify_migrations(Path(tmp), stages, {})
                self.assertEqual(stages, {})

    def test_verdict(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            digest = "sha256:" + "1" * 64
            args = types.SimpleNamespace(evidence=root, bridge="v1.18.0", candidate=RC, archive_digest=digest)
            release = dict(tag=RC, archive=digest, commit="a"*40, manifest="sha256:" + "2"*64)
            cap = dict(candidate=RC, enforced=True, tenant=TENANT, peer=PEER)
            bridge.write_json(root / (RC + "-artifacts.json"), release)
            bridge.write_json(root / "capability.json", cap)
            bridge.write_json(root / "activation.json", GOOD)
            controls = []
            for name, (clean, bad) in records.RECORDINGS.items():
                controls.append(dict(control=name, before=dict(clean, control=name),
                                     planted=dict(bad, control=name), after=dict(clean, control=name)))
            def write(rows):
                (root / "live-controls.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))
            write(controls)
            stages = dict.fromkeys(("shadow", "activation", "live-controls", "cleanup", *bridge.MIGRATIONS), "passed")
            def verdict():
                return bridge.candidate_verdict(args, stages, stages.keys(), True)
            for stage in bridge.MIGRATIONS:
                del stages[stage]
                with self.assertRaisesRegex(ValueError, stage):
                    verdict()
                stages[stage] = "passed"
            passed = verdict()
            self.assertEqual(passed["status"], "passed")
            self.assertEqual(passed["scope"], ["config.set", "commands"])
            self.assertIs(passed["enforced"], True)
            self.assertEqual(passed["commit"], release["commit"])
            for key, value in (("sentAcrossDrain", False), ("heldCommand", "SENT"), ("heldWrites", 1),
                               ("active", False), ("returnedActive", True), ("refusedRequeued", True), ("purgeHeld", None),
                               ("barriers", GOOD["barriers"][:-1])):
                bridge.write_json(root / "activation.json", dict(GOOD, **{key: value}))
                with self.subTest(field=key), self.assertRaises(subprocess.CalledProcessError):
                    verdict()
            bridge.write_json(root / "activation.json", GOOD)
            # The shell's clean and planted activation evidence was checked above.
            with patch.object(bridge, "run"):
                for i, row in enumerate(controls):
                    broken = copy.deepcopy(controls)
                    broken[i]["planted"] = row["before"]
                    write(broken)
                    with self.subTest(name=row["control"]), self.assertRaisesRegex(ValueError, row["control"]):
                        verdict()
                for bad in (controls[:-1], controls[::-1], controls + controls[:1]):
                    write(bad)
                    with self.assertRaises(ValueError):
                        verdict()
                write(controls)
                for bad in (dict(cap, candidate="v2.0.0-rc.8"), dict(cap, enforced=False),
                            dict(cap, enforced=1), dict(cap, peer=TENANT)):
                    bridge.write_json(root / "capability.json", bad)
                    with self.assertRaises(ValueError):
                        verdict()
                bridge.write_json(root / "capability.json", cap)
                self.assertEqual(verdict()["status"], "passed")
                for name in ("capability.json", "activation.json", "live-controls.jsonl", RC + "-artifacts.json"):
                    kept = (root / name).read_bytes()
                    (root / name).unlink()
                    with self.subTest(missing=name), self.assertRaises(OSError):
                        verdict()
                    (root / name).write_bytes(kept)


if __name__ == "__main__":
    unittest.main()
