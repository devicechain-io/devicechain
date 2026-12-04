#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Offline record controls. Run with python3 -I hack/tokceil/test_judge.py."""

import json
import runpy
import unittest
from copy import deepcopy
from pathlib import Path


HERE = Path(__file__).resolve().parent
JUDGE = runpy.run_path(str(HERE / "judge.py"))["judge"]
FIXTURE = json.loads((HERE / "testdata/records.json").read_text(encoding="utf-8"))
EXEMPTIONS = json.loads((HERE / "exempt.json").read_text(encoding="utf-8"))


class JudgeRecords(unittest.TestCase):
    def setUp(self):
        self.record = deepcopy(FIXTURE["clean"])
        self.fresh, self.refresh = self.record["legs"]

    def expect(self, verdict, *reasons, exemptions=EXEMPTIONS):
        result = JUDGE(self.record, FIXTURE["sites"], exemptions)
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

    def test_caller_error(self):
        self.fresh["samples"][3]["mints"].append(["event-sources", "device:read", "error", 1])
        self.expect("FAIL", "event-sources {device:read}", "mint error")

    def test_failed_workflow(self):
        self.fresh["workflows"]["stored event"] = False
        self.expect("FAIL", "stored event")

    def test_wrong_mode(self):
        self.fresh["samples"][0]["mode"] = "enforce"
        self.expect("FAIL", "mode", "old", "enforce", "observe")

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
        self.expect("PASS")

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
        self.assertNotIn("conservation", "\n".join(result["reasons"]))


if __name__ == "__main__":
    unittest.main(verbosity=2)
