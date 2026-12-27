#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Offline record controls. Run with python3 -I hack/tokceil/test_judge.py."""

import json
import runpy
import unittest
from copy import deepcopy
from pathlib import Path
from unittest.mock import patch


HERE = Path(__file__).resolve().parent
JUDGE_MODULE = runpy.run_path(str(HERE / "judge.py"))
JUDGE = JUDGE_MODULE["judge"]
PROBE_EVIDENCE = runpy.run_path(str(HERE / "probe.py"))["evidence"]
POD_INVENTORY = runpy.run_path(str(HERE / "podwatch.py"))["inventory"]
FIXTURE = json.loads((HERE / "testdata/records.json").read_text(encoding="utf-8"))
EXEMPTIONS = json.loads((HERE / "exempt.json").read_text(encoding="utf-8"))


def judge_fixture(record, sites, exemptions):
    record = deepcopy(record)
    for leg in record["legs"]:
        pods = {}
        for sample in leg["samples"]:
            key = (sample["uid"], sample["started"], sample["restarts"])
            pods[key] = {field: sample[field] for field in ("uid", "area", "started", "restarts", "at")}
            pods[key].update(retired=False)
            if "mints" in sample and "mint_totals" not in sample:
                sample["mint_totals"] = {result: sum(row[-1] for row in sample["mints"] if row[2] == result)
                                         for result in ("ok", "error")}
        leg.setdefault("pod_inventory", {"complete": True, "pods": list(pods.values())})
    return JUDGE(record, sites, exemptions)


class JudgeRecords(unittest.TestCase):
    def setUp(self):
        self.record = deepcopy(FIXTURE["clean"])
        self.fresh, self.refresh = self.record["legs"]

    def expect(self, verdict, *reasons, exemptions=EXEMPTIONS):
        result = judge_fixture(self.record, FIXTURE["sites"], exemptions)
        self.assertEqual(result["verdict"], verdict, result)
        for reason in reasons:
            self.assertIn(reason, "\n".join(result["reasons"]))
        return result

    def test_clean(self):
        result = self.expect("PASS")
        self.assertCountEqual(result["exemptions"], EXEMPTIONS)

    def test_unplanted_non_within(self):
        # Exchange a within check for the negative verdict so conservation still holds.
        self.fresh["samples"][1]["checks"][0][-1] = 80
        for caller, verdict, value in FIXTURE["non_within"]:
            with self.subTest(verdict=verdict):
                self.fresh["samples"][2]["checks"].append([caller, verdict, value])
                self.expect("FAIL", verdict, caller)
                self.fresh["samples"][2]["checks"].pop()

    def test_required_pair_never_mints_in_refresh(self):
        self.refresh["samples"][-2:] = FIXTURE["never_minted_refresh_final"]
        self.expect("GAP", "refresh", "event-sources {tenant:read}")

    def test_user_management_mint_is_exempt_only_while_the_recorder_is_its_only_site(self):
        for leg in self.record["legs"]:
            for sample in leg["samples"]:
                if sample["area"] == "user-management":
                    sample["mints"] = []
                    sample["checks"] = [c for c in sample["checks"] if c[0] != "user-management"]
        self.expect("PASS")
        # A second caller makes the pair drivable, and the exemption itself then fails the run.
        sites = [*FIXTURE["sites"], {"caller": "user-management", "grant": "tenant:read", "file": "x.go",
                                     "func": "new", "kind": "direct"}]
        result = judge_fixture(self.record, sites, EXEMPTIONS)
        self.assertEqual(result["verdict"], "FAIL")
        self.assertIn("user-management {tenant:read}: drivable", str(result["reasons"]))

    def test_a_missing_usage_or_rebirth_workflow_is_a_gap(self):
        for area, grant in (("event-management", "usage:read"), ("sparkplug-ingest", "command:claim")):
            sites = [*FIXTURE["sites"], {"caller": area, "grant": grant, "file": "main.go", "func": "run",
                                         "kind": "direct"}]
            for driven in (True, False):
                with self.subTest(area=area, driven=driven):
                    record = deepcopy(FIXTURE["clean"])
                    for leg, points in zip(record["legs"], (((5, 1),), ((10, 1), (15, 2)))):
                        for at, count in points:
                            count *= driven
                            leg["samples"].append({"at": at, "uid": area, "area": area, "started": 1, "restarts": 0,
                                                   "mints": [[area, grant, "ok", count]]})
                            next(s for s in leg["samples"] if s["at"] == at and s["area"] == "user-management")[
                                "checks"].append([area, "within_ceiling", count])
                    result = judge_fixture(record, sites, EXEMPTIONS)
                    self.assertEqual(result["verdict"], "PASS" if driven else "GAP", result["reasons"])
                    if not driven:
                        self.assertIn(f"fresh: {area} {{{grant}}} has no successful mint", result["reasons"])

    def test_missing_within_for_a_required_caller(self):
        for sample in self.fresh["samples"][:3]:
            sample["checks"][0][0] = "device-state"
        self.expect("GAP", "event-sources has no within_ceiling")

    def test_dropped_final_sample_of_retired_pod(self):
        dropped = FIXTURE["dropped_final_sample"]
        self.fresh["samples"] = [
            sample for sample in self.fresh["samples"]
            if (sample["uid"], sample["at"]) != (dropped["uid"], dropped["at"])
        ]
        self.expect("GAP", "fresh", "conservation", "mints=2", "checks=1")

    def test_conservation_also_rejects_more_checks_than_mints(self):
        self.fresh["samples"][2]["checks"][0][-1] += 1
        self.expect("GAP", "conservation", "mints=2", "checks=3")

    def test_exemptions_refuse_drivable_and_stale_pairs(self):
        for exemption, reason in zip(FIXTURE["bad_exemptions"], ("drivable", "no mint site")):
            with self.subTest(reason=reason):
                self.expect("FAIL", reason, exemptions=[*EXEMPTIONS, exemption])

    def test_skew_uses_the_issuer_image_for_user_management_as_a_caller(self):
        old_pair = ("event-sources", "device:read")
        new_pair = ("event-sources", "tenant:read")
        claims_pair = ("user-management", "tenant:read")
        required = [new_pair, claims_pair]
        for leg, expected in {
            "K0": [old_pair],
            "K1-observe": [old_pair, claims_pair],
            "K1-enforce": [old_pair, claims_pair],
            "K2": [new_pair],
            "K4-fresh": required,
        }.items():
            with self.subTest(leg=leg):
                self.assertEqual(JUDGE_MODULE["leg_requirements"](leg, required, [old_pair]), expected)

    def test_caller_error(self):
        self.fresh["samples"][3]["mints"].append(["event-sources", "device:read", "error", 1])
        self.expect("FAIL", "event-sources {device:read}", "mint error")

    def test_failed_workflow(self):
        self.fresh["workflows"]["stored event"] = False
        self.expect("FAIL", "stored event")

    def test_wrong_mode(self):
        self.fresh["samples"][0]["mode"] = "enforce"
        self.expect("FAIL", "mode", "old", "enforce", "observe")

    def test_two_sided_restart_can_hide_an_over_ceiling_mint(self):
        # Both processes die after a successful but unsafe mint. Their replacements have
        # zero counters, so the surviving deltas balance and earlier mints cover the grants.
        after_um, after_caller = self.refresh["samples"][-2:]
        self.refresh["samples"].extend([
            dict(after_um, at=20, started=19, restarts=1, checks=[]),
            dict(after_caller, at=20, started=19, restarts=1, mints=[]),
        ])
        self.expect("GAP", "missing terminal sample")

    def test_two_sided_replacement_can_hide_an_over_ceiling_mint(self):
        after_um, after_caller = self.refresh["samples"][-2:]
        replacement = [
            dict(after_um, at=20, uid="replacement-um", started=19, checks=[]),
            dict(after_caller, at=20, uid="replacement-caller", started=19, mints=[]),
        ]
        self.refresh["samples"].extend(replacement)
        self.refresh["pod_inventory"] = {"complete": True, "pods": [
            dict(sample, retired=sample["at"] == 15) for sample in (after_um, after_caller, *replacement)
        ]}
        self.expect("GAP", "missing terminal sample for pod new", "missing terminal sample for pod source")

    def test_watch_detects_a_pod_entirely_between_scrapes(self):
        self.fresh["pod_inventory"] = {"complete": True, "pods": [
            {"uid": "unseen", "area": "event-sources", "started": 3, "restarts": 0, "retired": True},
        ]}
        self.expect("GAP", "unobserved pod lifetime", "unseen")

    def test_terminal_user_management_requires_checks(self):
        sample = dict(self.refresh["samples"][-2], at=20)
        del sample["checks"]
        self.refresh["samples"].append(sample)
        self.expect("GAP", "missing checks")

    def test_ordinary_observe_conserves_aggregate_mints(self):
        self.fresh["samples"][3]["mint_totals"] = {"ok": 3, "error": 0}
        self.expect("GAP", "aggregate")

    def test_mint_subject_must_match_its_pod(self):
        self.fresh["samples"][3]["mints"].append(["device-state", "tenant:read", "ok", 1])
        self.fresh["samples"][2]["checks"].append(["device-state", "within_ceiling", 1])
        self.expect("FAIL", "mint subject device-state")

    def test_only_a_known_second_caller_may_be_seeded_and_it_may_not_mint(self):
        for area, caller, count, clean in (
                ("device-management", "fleet-ota", 0, True), ("device-management", "fleet-ota", 1, False),
                ("user-management", "user-management-control-readiness", 0, True),
                ("user-management", "user-management-control-readiness", 1, False),
                ("user-management", "fleet-ota", 0, False), ("device-management", "other", 0, False)):
            with self.subTest(area=area, caller=caller, count=count):
                record = deepcopy(FIXTURE["clean"])
                sample = next(s for s in record["legs"][0]["samples"] if s["area"] == area or area == "device-management")
                sample["area"] = area
                sample.setdefault("mints", []).append([caller, "", "ok", count])
                reasons = judge_fixture(record, FIXTURE["sites"], EXEMPTIONS)["reasons"]
                self.assertEqual(any(f"mint subject {caller} on {area}" in r for r in reasons), not clean, reasons)

    def test_missing_required_leg(self):
        self.record["legs"].pop()
        self.expect("GAP", "refresh")

    def test_plant_is_bounded_by_time_and_count(self):
        self.fresh["plants"] = [
            {"start": 3, "end": 5, "caller": "event-sources", "verdict": "over_ceiling", "count": 1},
        ]
        checks = self.fresh["samples"][2]["checks"]
        checks.append(["event-sources", "over_ceiling", 1])
        self.expect("PASS")
        checks[-1][-1] += 1
        self.expect("FAIL", "over_ceiling")
        checks[-1][-1] -= 1
        self.fresh["plants"][0]["start"] = 4
        self.expect("FAIL", "over_ceiling")

    def test_restart_counters_and_decreases_split_lifetimes(self):
        before_um, before_caller, after_um, after_caller = self.refresh["samples"]
        # Counters may already exceed the previous value on the first scrape after restart.
        after_um["restarts"] = 1
        after_um["checks"][0][-1] = 2
        # A falling counter is evidence of a reset even when restart metadata did not change.
        for entry in before_caller["mints"]:
            entry[-1] = 8
        for entry in after_caller["mints"]:
            entry[-1] = 1
        self.expect("GAP", "missing terminal sample")

    def test_already_restarted_pod_has_no_known_birth_baseline(self):
        self.fresh["samples"][3]["restarts"] = 1
        self.expect("GAP", "conservation", "mints=0", "checks=2")

    def test_enforce_conservation_counts_only_http_403_errors(self):
        self.record["required_legs"] = ["fresh"]
        self.record["legs"].pop()
        self.fresh["mode"] = "enforce"
        for sample in self.fresh["samples"][:3]:
            sample["mode"] = "enforce"
        self.fresh["samples"][2]["checks"].append(["other", "unknown_caller", 1])
        self.fresh["samples"][3]["mints"].append(["event-sources", "device:read", "error", 2])
        self.fresh["samples"][3]["forbidden"] = 1
        result = self.expect("FAIL", "mint error", "unknown_caller")
        self.assertNotIn("fresh: conservation", "\n".join(result["reasons"]))


class ExerciseRecords(unittest.TestCase):
    def setUp(self):
        self.sites = [{"caller": "event-sources", "grant": "tenant:read", "kind": "direct"}]
        self.leg = {
            "name": "K1-enforce", "mode": "enforce", "start": 10,
            "workflows": {"stored event": True},
            "strategy": "pinned", "caller_images": {"event-sources": "caller:old"},
            "identity_image": "identity:new",
            "samples": [
                {"at": 12, "started": 11, "uid": "caller", "area": "event-sources",
                 "image": "caller:old", "restarts": 0, "mint_totals": {"ok": 1, "error": 0}},
                {"at": 12, "started": 11, "uid": "um", "area": "user-management",
                 "image": "identity:new", "restarts": 0, "mode": "enforce",
                 "checks": [["event-sources", "within_ceiling", 1]]},
            ],
        }
        self.record = {
            "required_legs": ["K1-enforce"], "legs": [self.leg],
            "skew": {"baseline": "v1.11.0", "baseline_has_grants": False,
                     "s9": {"baseline": "v1.11.0", "verdict": "PASS"}},
        }

    def expect(self, verdict, reason=None):
        result = judge_fixture(self.record, self.sites, [])
        self.assertEqual(result["verdict"], verdict, result)
        if reason is not None:
            self.assertIn(reason, json.dumps(result))
        return result

    def test_pre_counter_k1_passes_and_names_s9(self):
        self.expect("PASS", "delegated to S9")

    def test_k1_requires_s9_pass_for_same_tag(self):
        for outcome in (None, {"baseline": "v1.10.0", "verdict": "PASS"},
                        {"baseline": "v1.11.0", "verdict": "FAIL"}):
            with self.subTest(outcome=outcome):
                self.record["skew"]["s9"] = outcome
                self.expect("GAP", "S9 PASS for v1.11.0")

    def test_counter_capable_baseline_requires_pair_coverage(self):
        self.record["skew"]["baseline_has_grants"] = True
        self.expect("GAP", "event-sources {tenant:read}")

    def test_baseline_legs_require_the_baseline_sites(self):
        # HEAD added dashboard-management {member:verify}; the baseline image cannot mint it.
        self.record["skew"]["baseline_has_grants"] = True
        self.sites = self.sites + [{"caller": "dashboard-management", "grant": "member:verify", "kind": "direct"}]
        self.leg["caller_images"]["dashboard-management"] = "dash:old"
        self.leg["samples"][0]["mints"] = [["event-sources", "tenant:read", "ok", 1]]
        self.leg["samples"].append({"at": 12, "started": 11, "uid": "dash", "area": "dashboard-management",
                                    "image": "dash:old", "restarts": 0, "mint_totals": {"ok": 0, "error": 0},
                                    "mints": []})
        # Without the baseline's own sites the HEAD pair is required, as before.
        self.expect("GAP", "dashboard-management {member:verify} has no successful mint")
        self.record["skew"]["baseline_sites"] = [{"caller": "event-sources", "grant": "tenant:read", "kind": "direct"},
                                                 {"caller": "dashboard-management", "grant": "tenant:read",
                                                  "kind": "direct"}]
        # The baseline's own pairs stay required on its legs...
        self.expect("GAP", "dashboard-management {tenant:read} has no successful mint")
        self.leg["samples"][2]["mints"] = [["dashboard-management", "tenant:read", "ok", 1]]
        self.leg["samples"][2]["mint_totals"]["ok"] = 1
        self.leg["samples"][1]["checks"].append(["dashboard-management", "within_ceiling", 1])
        result = self.expect("PASS")
        self.assertNotIn("member:verify", json.dumps(result))
        # ...and a leg whose callers run HEAD still requires the pair HEAD added.
        self.leg.update(name="K2", mode="observe")
        self.leg["samples"][1]["mode"] = "observe"
        self.leg["identity_config"] = {"head": "d", "baseline": "d"}
        self.record["skew"]["baseline_has_mode"] = True
        self.record["required_legs"] = ["K2"]
        self.expect("GAP", "K2: dashboard-management {member:verify} has no successful mint")

    def refused_k2(self):
        """K2 on a baseline identity without the share issuer, issuing refused as it must be."""
        self.record["skew"].update(baseline_has_grants=True, baseline_has_mode=True, k2_share_links="refused")
        self.record["required_legs"] = ["K2"]
        self.sites = self.sites + [{"caller": "dashboard-management", "grant": "share-link:read", "kind": "direct"}]
        self.leg.update(name="K2", mode="observe", identity_config={"head": "d", "baseline": "d"})
        self.leg["caller_images"]["dashboard-management"] = "dash:new"
        self.leg["workflows"].update({"dash-share-link-identity-refused": True, "dash-share-link-no-row": True})
        self.leg["samples"][0]["mints"] = [["event-sources", "tenant:read", "ok", 1]]
        self.leg["samples"][1]["mode"] = "observe"
        self.leg["samples"][1]["checks"].append(["dashboard-management", "within_ceiling", 1])
        self.leg["samples"].append({"at": 12, "started": 11, "uid": "dash", "area": "dashboard-management",
                                    "image": "dash:new", "restarts": 0, "mint_totals": {"ok": 1, "error": 0},
                                    "mints": [["dashboard-management", "share-link:read", "ok", 0],
                                              ["dashboard-management", "tenant:read", "ok", 1]]})

    def test_k2_share_link_refused_by_a_baseline_identity(self):
        self.refused_k2()
        result = self.expect("PASS")
        self.assertNotIn("share-link:read", json.dumps(result["reasons"]))
        # The flag is K2's alone: a HEAD-identity leg in the same record still needs the pair.
        k4 = deepcopy(self.record)
        k4["legs"][0]["name"], k4["required_legs"] = "K4-fresh", ["K4-fresh"]
        result = judge_fixture(k4, self.sites, [])
        self.assertIn("K4-fresh: dashboard-management {share-link:read} has no successful mint",
                      json.dumps(result["reasons"]), result)
        # Without the ruling's flag the same K2 is a GAP for the pair, as before.
        flagged = self.record["skew"].pop("k2_share_links")
        self.expect("GAP", "K2: dashboard-management {share-link:read} has no successful mint")
        self.record["skew"]["k2_share_links"] = flagged
        base = deepcopy(self.record)
        for label, plant, reason in (
                ("issued", lambda leg: leg["workflows"].update({"dash-share-link-identity-refused": False}),
                 "workflow failed: dash-share-link-identity-refused"),
                ("row written", lambda leg: leg["workflows"].update({"dash-share-link-no-row": False}),
                 "workflow failed: dash-share-link-no-row"),
                ("not attempted", lambda leg: leg["workflows"].pop("dash-share-link-identity-refused"),
                 "no dash-share-link-identity-refused outcome"),
                ("rows not checked", lambda leg: leg["workflows"].pop("dash-share-link-no-row"),
                 "no dash-share-link-no-row outcome"),
                ("pair minted", lambda leg: (leg["samples"][2]["mints"].__setitem__(
                    0, ["dashboard-management", "share-link:read", "ok", 1]),
                    leg["samples"][2]["mint_totals"].__setitem__("ok", 2),
                    leg["samples"][1]["checks"][-1].__setitem__(2, 2)),
                 "{share-link:read} minted 1 while the identity has no share issuer")):
            with self.subTest(label):
                self.record = deepcopy(base)
                self.leg = self.record["legs"][0]
                plant(self.leg)
                self.expect("FAIL", reason)

    def test_k1_conservation_is_by_caller(self):
        self.leg["samples"][1]["checks"][0][0] = "other"
        self.expect("GAP", "conservation")

    def test_k1_checks_all_non_within_verdicts(self):
        for verdict in ("over_ceiling", "wildcard", "unknown_caller"):
            with self.subTest(verdict=verdict):
                self.leg["samples"][1]["checks"] = [["event-sources", verdict, 1]]
                self.expect("FAIL", verdict)

    def test_k1_rejects_aggregate_mint_error_and_failed_workflow(self):
        self.leg["samples"][0]["mint_totals"]["error"] = 1
        self.leg["workflows"]["stored event"] = False
        self.expect("FAIL", "mint error")
        self.expect("FAIL", "stored event")

    def test_pinned_direction_requires_correct_image(self):
        self.leg["samples"][1]["image"] = "identity:old"
        self.expect("FAIL", "identity:new")

    def test_enforce_skew_leg_requires_enforce_mode(self):
        self.leg["mode"] = "observe"
        self.leg["samples"][1]["mode"] = "observe"
        self.expect("FAIL", "wrong strategy or mode")

    def test_pinned_direction_requires_single_identity(self):
        extra_identity = deepcopy(self.leg["samples"][1])
        extra_identity.update(uid="second-identity", checks=[])
        self.leg["samples"].append(extra_identity)
        self.expect("GAP", "one serving user-management pod")

    def test_missing_workflows_are_a_gap(self):
        self.leg["workflows"].clear()
        self.expect("GAP", "no workflow")

    def test_enforce_probe_counts_the_refused_request(self):
        self.record = {"required_legs": ["N1"], "legs": [{
            "name": "N1", "strategy": "probes", "mode": "enforce", "start": 10, "workflows": {},
            "response": {"status": 403, "code": "SERVICE_TOKEN_CEILING_VIOLATION", "token_present": False},
            "plants": [{"start": 11, "end": 12, "caller": "event-sources", "verdict": "over_ceiling", "count": 1}],
            "samples": [
                {"at": at, "started": 5, "uid": "um", "area": "user-management",
                 "image": "identity:new", "restarts": 0, "mode": "enforce",
                 "checks": [["event-sources", "over_ceiling", count]]}
                for at, count in ((11, 5), (12, 6))
            ],
        }]}
        leg = self.record["legs"][0]
        self.expect("PASS")
        for field, bad in (("status", 200), ("code", "OTHER"), ("token_present", True)):
            with self.subTest(field=field):
                original = leg["response"][field]
                leg["response"][field] = bad
                self.expect("FAIL", "expected HTTP 403")
                leg["response"][field] = original
        leg["samples"][1]["checks"][0][-1] = 5
        self.expect("GAP", "missing expected over_ceiling check")
        leg["samples"][1]["checks"][0][-1] = 6
        self.record["required_legs"] = ["N7"]
        leg.update(name="N7", mode="observe", response={"status": 200, "code": None, "token_present": True})
        for sample in leg["samples"]:
            sample["mode"] = "observe"
        self.assertEqual(self.expect("FAIL")["reasons"],
                         ["N7: expected HTTP 403 SERVICE_TOKEN_CEILING_VIOLATION without a token"])

    def test_probe_evidence_does_not_export_tokens_or_arbitrary_code(self):
        result = PROBE_EVIDENCE(403, b'{"code":"SERVICE_TOKEN_CEILING_VIOLATION"}')
        self.assertEqual(result, {"status": 403, "code": "SERVICE_TOKEN_CEILING_VIOLATION", "token_present": False})
        result = PROBE_EVIDENCE(200, b'{"code":"secret-example","token":"secret-example"}')
        self.assertEqual(result, {"status": 200, "code": None, "token_present": True})

    def test_k2_requires_baseline_identity_to_load_head_config(self):
        self.leg.update(name="K2", mode="observe")
        self.record["skew"]["baseline_has_mode"] = False
        self.record["required_legs"] = ["K2"]
        del self.leg["samples"][1]["mode"]
        self.leg["samples"][0]["mints"] = [["event-sources", "tenant:read", "ok", 1]]
        self.expect("FAIL", "no Ready baseline identity")
        self.leg["identity_config"] = {"head": "head-digest", "baseline": "different-digest"}
        self.expect("FAIL", "no Ready baseline identity")
        self.leg["identity_config"]["baseline"] = "head-digest"
        self.expect("PASS")

    def test_overlap_requires_positive_activity_and_preserves_image_attribution(self):
        self.leg.update(name="K3", mode="observe", strategy="overlap",
                        baseline_images={"event-sources": "caller:old", "user-management": "identity:old"},
                        head_images={"event-sources": "caller:new", "user-management": "identity:new"})
        self.record["required_legs"] = ["K3"]
        self.record["skew"]["baseline_has_mode"] = False
        self.leg["samples"][1]["mode"] = "observe"
        result = self.expect("PASS")
        self.assertEqual(result["attribution"]["K3"]["checks"],
                         [["identity:new", "event-sources", "within_ceiling", 1]])
        self.assertEqual(result["attribution"]["K3"]["cross_version"],
                         [["event-sources", "caller:old", "identity:new", 1]])
        self.leg["samples"][0]["mint_totals"]["ok"] = 2
        self.expect("GAP", "conservation mismatch")
        self.leg["samples"][0]["mint_totals"]["ok"] = 1
        self.leg["samples"][0]["image"] = "caller:new"
        self.expect("GAP", "no cross-version mint")
        self.leg["samples"][0]["image"] = "caller:unexpected"
        self.expect("FAIL", "unexpected rollout image")

    def test_overlap_does_not_credit_unrelated_head_pod(self):
        self.leg.update(name="K3", mode="observe", strategy="overlap",
                        baseline_images={"event-sources": "caller:old", "user-management": "identity:old",
                                         "other": "other:old"},
                        head_images={"event-sources": "caller:new", "user-management": "identity:new",
                                     "other": "other:new"})
        self.record["required_legs"] = ["K3"]
        self.record["skew"]["baseline_has_mode"] = False
        caller, identity = self.leg["samples"]
        identity["image"] = "identity:old"
        del identity["mode"]
        self.leg["samples"].append(dict(caller, uid="unrelated", area="other", image="other:new",
                                        mint_totals={"ok": 0, "error": 0}))
        self.expect("GAP", "cross-version")

    def test_refresh_cannot_credit_a_process_started_between_legs(self):
        for skew in (False, True):
            with self.subTest(skew=skew):
                fresh, refresh = deepcopy(FIXTURE["clean"]["legs"])
                refresh["name"] = "K4-refresh" if skew else "refresh"
                fresh["name"] = "K4-fresh" if skew else "fresh"
                for item in refresh["samples"]:
                    if item["area"] == "event-sources":
                        item.update(uid="replacement", started=9)
                if skew:
                    for leg in (fresh, refresh):
                        leg.update(strategy="pinned", identity_image="identity:new",
                                   caller_images={"event-sources": "caller:new"})
                        for item in leg["samples"]:
                            if item["area"] == "event-sources":
                                item.update(image="caller:new", mint_totals={"ok": sum(row[-1] for row in item["mints"]), "error": 0})
                            elif item["area"] == "user-management":
                                item["image"] = "identity:new"
                result = judge_fixture({"required_legs": [fresh["name"], refresh["name"]], "legs": [fresh, refresh]},
                                       FIXTURE["sites"], EXEMPTIONS)
                self.assertEqual(result["verdict"], "GAP", result)
                self.assertIn("fresh mint from the same process", "\n".join(result["reasons"]))

    def test_refresh_requires_the_same_processes(self):
        self.leg.update(name="K4-refresh", mode="observe")
        caller, identity = self.leg["samples"]
        caller.update(started=5, mints=[["event-sources", "tenant:read", "ok", 1]])
        identity.update(started=5, mode="observe")
        fresh = deepcopy(self.leg)
        fresh.update(name="K4-fresh", start=0)
        for sample in fresh["samples"]:
            sample["at"] = 8
        self.record = {"required_legs": ["K4-fresh", "K4-refresh"], "legs": [fresh, self.leg]}
        end_caller, end_identity = deepcopy(caller), deepcopy(identity)
        end_caller.update(at=20, mint_totals={"ok": 2, "error": 0})
        end_caller["mints"][0][-1] = 2
        end_identity["at"] = 20
        end_identity["checks"][0][-1] = 2
        self.leg["samples"].extend([end_caller, end_identity])
        self.expect("PASS")
        end_caller.update(uid="replacement", started=16, mint_totals={"ok": 1, "error": 0})
        end_caller["mints"][0][-1] = 1
        self.expect("GAP", "fresh mint from the same process")


class DriverControls(unittest.TestCase):
    def setUp(self):
        with patch.dict("os.environ", {"DC_INSTANCE": "test", "SU_PASSWORD": "private-password"}):
            self.driver = runpy.run_path(str(HERE / "drivers.py"))["drive"].__globals__

    def test_graphql_errors_are_safe_before_logging(self):
        driver = self.driver
        payload = b'{"errors":[{"message":"echo private-password and abc-device-credential", "extensions":{"code":"abc-device-credential"}}]}'
        with patch("time.sleep"), patch.dict(driver, {"post": lambda *args: (200, payload), "say": lambda line: lines.append(line)}):
            lines = []
            driver["step"]("login", lambda: driver["gql"]("user-management", None, "test"))
        self.assertEqual(len(lines), 1)
        self.assertNotIn("private-password", lines[0])
        self.assertNotIn("abc-device-credential", lines[0])

    def test_provider_refusal_requires_sink_receipt(self):
        both = {"ai-inference", "event-processing"}
        for delivered in (set(), {"event-processing"}, both):
            with self.subTest(delivered=delivered):
                driver, lines, requests, receipts = self.driver, [], [], set()

                def gql(area, token, query, variables):
                    prompt = variables["p"] if area == "ai-inference" else variables["i"]["text"]
                    marker = prompt.rsplit("[tokceil-receipt:", 1)[-1].removesuffix("]")
                    requests.append(marker)
                    if area in delivered:
                        receipts.add(marker)
                    if area == "ai-inference":
                        raise driver["GqlError"]("expected inference refusal")
                    return {"draftDetectionRuleFromText": {"ok": False}}

                with patch.dict(driver, {
                    "step": lambda name, fn: fn() if name == "ai-infer-refused" else None,
                    "tenant": lambda: "tenant-token", "gql": gql,
                    "get": lambda url: (200 if url.rsplit("/", 1)[-1] in receipts else 404, b""),
                    "say": lines.append,
                }):
                    driver["drive"]("control", 70)
                self.assertEqual(len(requests), 2)
                self.assertEqual(len(set(requests)), 2)
                self.assertTrue(all(len(marker) == 32 for marker in requests))
                self.assertEqual(" ok " in lines[0], delivered == both, lines)


class WatchControls(unittest.TestCase):
    @staticmethod
    def pod(uid, area, restart=0, started="1970-01-01T00:00:01Z"):
        return {"metadata": {"uid": uid, "labels": {"devicechain.io/functional-area": area}},
                "status": {"containerStatuses": [{"name": area, "restartCount": restart,
                                                  "containerID": f"containerd://{uid}-{restart}",
                                                  "state": {"running": {"startedAt": started}}}]}}

    def test_watch_preserves_lifetimes_that_never_reach_a_listing(self):
        caller = self.pod("caller", "event-sources")
        issuer = self.pod("issuer", "user-management")
        replacement = self.pod("caller", "event-sources", 1)
        transient = self.pod("transient", "event-sources")
        marker = deepcopy(issuer)
        marker["metadata"]["annotations"] = {"devicechain.io/tokceil-watch-end": "finished"}
        events = [{"type": kind, "object": pod} for kind, pod in (
            ("ADDED", transient), ("DELETED", transient), ("MODIFIED", replacement), ("MODIFIED", marker),
        )]
        initial = {"items": [caller, issuer]}
        areas = ["event-sources", "user-management"]
        result = POD_INVENTORY(initial, events, areas, "finished")
        self.assertTrue(result["complete"])
        self.assertCountEqual([(pod["uid"], pod["restarts"], pod["retired"]) for pod in result["pods"]],
                              [("caller", 0, True), ("caller", 1, False), ("transient", 0, True), ("issuer", 0, False)])
        self.assertFalse(POD_INVENTORY(initial, events[:-1], areas, "finished")["complete"])
        self.assertFalse(POD_INVENTORY(initial, [{"type": "ERROR", "object": {}}, *events], areas, "finished")["complete"])


if __name__ == "__main__":
    unittest.main(verbosity=2)
