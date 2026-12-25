# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Tests for take_plan.py (the cut follows what the recording says) and the pure part of frame_check.py."""

import datetime
import json
import os
import tempfile
import unittest

import frame_check
import take_plan

POSE = {"pos": [0.0, 10.0, -30.0], "look": [0.0, 5.0, 0.0], "fov": 40.0}
POSE2 = {"pos": [10.0, 20.0, -10.0], "look": [4.0, 5.0, 0.0], "fov": 30.0}


def storyboard():
    return {sid: {"id": sid, "from": POSE, "to": POSE2} for sid in ("dusk-establishing", "f4-east-push-in", "chiller-close-up", "pull-back")}


A = {"alarm": 51140, "sent": 51140, "done": 51705}
B = {"alarm": 59530, "sent": 59535, "done": 60030}


class BuildTests(unittest.TestCase):
    def setUp(self):
        self.shots = take_plan.build(A, B, storyboard())
        self.by = {s["id"]: s for s in self.shots}

    def test_it_is_a_ninety_second_film_with_the_console_gap(self):
        end = self.shots[-1]["startS"] + self.shots[-1]["durationS"]
        self.assertAlmostEqual(end, 90.0)
        gap = self.by["pull-back"]["startS"] - (self.by["chiller-restart"]["startS"] + self.by["chiller-restart"]["durationS"])
        self.assertAlmostEqual(gap, take_plan.OWNER_SLOT_S)

    def test_shots_follow_one_another_with_no_overlap(self):
        for prev, nxt in zip(self.shots, self.shots[1:]):
            self.assertGreaterEqual(nxt["startS"] + 1e-9, prev["startS"] + prev["durationS"])

    def test_the_beats_are_anchored_on_the_recorded_events(self):
        h = lambda s: s / 3600.0
        # the alarm shot starts shortly before the alarm and ends after the command was sent
        self.assertLess(self.by["hot-room-alarm"]["modelFromHour"], h(A["alarm"]))
        self.assertGreater(self.by["hot-room-alarm"]["modelToHour"], h(A["sent"]))
        # the last hot-room shot ends after the command was DONE, not merely sent
        self.assertGreater(self.by["hot-room-cools"]["modelToHour"], h(A["done"]))
        self.assertGreater(self.by["chiller-restart"]["modelToHour"], h(B["done"]))
        self.assertLess(self.by["chiller-silent"]["modelFromHour"], h(B["alarm"]))

    def test_the_model_clock_never_goes_backwards_within_a_run(self):
        for run in ("A", "B"):
            mine = [s for s in self.shots if s["run"] == run]
            for prev, nxt in zip(mine, mine[1:]):
                self.assertGreaterEqual(nxt["modelFromHour"] + 1e-9, prev["modelToHour"])

    def test_a_split_move_is_continuous(self):
        parts = [s for s in self.shots if s["id"].startswith("hot-room")]
        for prev, nxt in zip(parts, parts[1:]):
            self.assertEqual(prev["to"], nxt["from"])
        self.assertEqual(parts[0]["from"], take_plan.lerp_pose(POSE, POSE2, 0.0))
        self.assertEqual(parts[-1]["to"], take_plan.lerp_pose(POSE, POSE2, 1.0))

    def test_a_different_recording_moves_the_beats(self):
        later = take_plan.build(dict(A, alarm=A["alarm"] + 600, sent=A["sent"] + 600, done=A["done"] + 600), B, storyboard())
        a0 = {s["id"]: s for s in later}
        self.assertGreater(a0["hot-room-cools"]["modelToHour"], self.by["hot-room-cools"]["modelToHour"])

    def test_events_out_of_order_are_refused(self):
        with self.assertRaises(take_plan.PlanError):
            take_plan.build({"alarm": 10, "sent": 5, "done": 20}, B, storyboard())
        with self.assertRaises(take_plan.PlanError):
            take_plan.build(A, {"alarm": 10, "sent": 20, "done": 15}, storyboard())

    def test_a_storyboard_without_a_beat_is_refused(self):
        sb = storyboard()
        del sb["pull-back"]
        with self.assertRaises(take_plan.PlanError):
            take_plan.build(A, B, sb)


class FactTests(unittest.TestCase):
    def write(self, lines):
        d = tempfile.mkdtemp()
        with open(os.path.join(d, "story.ndjson"), "w", encoding="utf-8") as f:
            for line in lines:
                f.write(json.dumps(line) + "\n")
        return d

    def test_anchors_are_read_from_the_facts(self):
        d = self.write([
            {"sim": 100, "k": "alarm", "dev": "X", "key": "hot", "active": True},
            {"sim": 101, "k": "command", "dev": "X", "key": "go", "status": "SENT"},
            {"sim": 150, "k": "alarm", "dev": "X", "key": "hot", "active": False},
            {"sim": 400, "k": "command", "dev": "X", "key": "go", "status": "SUCCESSFUL"},
        ])
        self.assertEqual(take_plan.anchors(take_plan.facts(d), "X", "hot", "go"), {"alarm": 100, "sent": 101, "done": 400})

    def test_a_recording_that_never_finished_the_command_is_refused(self):
        d = self.write([
            {"sim": 100, "k": "alarm", "dev": "X", "key": "hot", "active": True},
            {"sim": 101, "k": "command", "dev": "X", "key": "go", "status": "SENT"},
        ])
        with self.assertRaises(take_plan.PlanError):
            take_plan.anchors(take_plan.facts(d), "X", "hot", "go")

    def test_another_device_does_not_count(self):
        d = self.write([{"sim": 100, "k": "alarm", "dev": "Y", "key": "hot", "active": True}])
        with self.assertRaises(take_plan.PlanError):
            take_plan.anchors(take_plan.facts(d), "X", "hot", "go")


class ControlTests(unittest.TestCase):
    """TP-B3: the rule-disabled run gets its own shot, only when asked for, and only from a recording that really is a control."""

    def setUp(self):
        self.shots = take_plan.build(A, B, storyboard(), control=True)
        self.by = {s["id"]: s for s in self.shots}

    def test_without_the_control_the_plan_is_unchanged(self):
        plain = take_plan.build(A, B, storyboard())
        self.assertNotIn("control", [s["id"] for s in plain])
        strip = lambda shots: [{k: v for k, v in s.items() if k != "startS"} for s in shots]
        self.assertEqual(strip(s for s in self.shots if s["id"] != "control"), strip(plain))

    def test_the_control_shot_is_its_own_run_with_the_hot_rooms_camera_and_cards(self):
        c = self.by["control"]
        self.assertEqual(c["run"], "control")
        self.assertEqual(c["cards"], self.by["hot-room-heats"]["cards"])
        self.assertEqual(c["from"], take_plan.lerp_pose(POSE, POSE2, 0.0))
        self.assertEqual(c["to"], take_plan.lerp_pose(POSE, POSE2, 1.0))

    def test_the_control_shot_covers_the_span_run_a_alarmed_in(self):
        c = self.by["control"]
        self.assertLess(c["modelFromHour"], A["alarm"] / 3600.0)
        self.assertGreater(c["modelToHour"], A["done"] / 3600.0)

    def test_the_control_shot_follows_the_hot_room_and_nothing_overlaps(self):
        order = [s["id"] for s in self.shots]
        self.assertEqual(order.index("control"), order.index("hot-room-cools") + 1)
        for prev, nxt in zip(self.shots, self.shots[1:]):
            self.assertGreaterEqual(nxt["startS"] + 1e-9, prev["startS"] + prev["durationS"])

    def test_the_plan_the_player_reads_has_a_control_shot_with_a_model_clock(self):
        c = self.by["control"]
        self.assertGreater(c["modelToHour"], c["modelFromHour"])
        self.assertGreater(c["durationS"], 0)


class CheckControlTests(unittest.TestCase):
    def write(self, lines, enabled=None):
        d = tempfile.mkdtemp()
        with open(os.path.join(d, "story.ndjson"), "w", encoding="utf-8") as f:
            for line in lines:
                f.write(json.dumps(line) + "\n")
        if enabled is not None:
            with open(os.path.join(d, "towerpulse.json"), "w", encoding="utf-8") as f:
                json.dump({"ruleEnabled": {take_plan.CONTROL_RULE: enabled}}, f)
        return d

    def check(self, d):
        take_plan.check_control(d, take_plan.facts(d))

    def test_a_quiet_recording_with_the_rule_off_is_a_control(self):
        self.check(self.write([{"sim": 100, "k": "zone", "dev": "X"}], enabled=False))

    def test_a_recording_with_an_alarm_is_refused(self):
        with self.assertRaises(take_plan.PlanError):
            self.check(self.write([{"sim": 100, "k": "alarm", "dev": "X", "key": "zone-hot", "active": True}]))

    def test_a_recording_with_a_command_is_refused(self):
        with self.assertRaises(take_plan.PlanError):
            self.check(self.write([{"sim": 100, "k": "command", "dev": "X", "key": "boost-cooling", "status": "SENT"}]))

    def test_device_command_facts_are_refused_too(self):
        for kind in ("received", "answered"):
            with self.assertRaises(take_plan.PlanError):
                self.check(self.write([{"sim": 100, "k": kind, "dev": "X", "key": "boost-cooling"}], enabled=False))

    def test_a_recording_with_no_rule_metadata_is_refused(self):
        with self.assertRaises(take_plan.PlanError):
            self.check(self.write([]))

    def test_a_recording_with_no_entry_for_the_rule_is_refused(self):
        d = self.write([], enabled=False)
        with open(os.path.join(d, "towerpulse.json"), "w", encoding="utf-8") as f:
            json.dump({"ruleEnabled": {}}, f)
        with self.assertRaises(take_plan.PlanError):
            self.check(d)

    def test_a_recording_whose_rule_was_enabled_is_refused(self):
        with self.assertRaises(take_plan.PlanError):
            self.check(self.write([], enabled=True))


# ---------------------------------------------------------------------------------------------------------------- the website loop (--loop)

START_UTC = datetime.datetime(2026, 10, 29, 13, 54, 0, tzinfo=datetime.timezone.utc)
START_SIM = 13.9 * 3600.0  # 13:54:00 on the model clock, at recorder t = 0
# the review take's events (14:12:25 alarm and SENT, 14:15:00 clear, 14:21:50 done), in model seconds
EVENTS = {"alarm": 14 * 3600 + 12 * 60 + 25, "sent": 14 * 3600 + 12 * 60 + 25.6, "clear": 14 * 3600 + 15 * 60, "done": 14 * 3600 + 21 * 60 + 50}
POLL_S = 1.2  # the story layer hears of each event this long after the platform's own time


def utc_of(sim):
    return START_UTC + datetime.timedelta(seconds=sim - START_SIM)


def stamp_utc(sim):
    return utc_of(sim).strftime("%Y-%m-%dT%H:%M:%S.%f") + "0Z"


def loop_storyboard():
    return {sid: {"id": sid, "from": POSE, "to": POSE2} for sid in ("dusk-establishing", "f4-east-push-in", "f4-east-table")}


def write_loop_run(events=None, people=14, setpoint=24.0, peak=26.2, done_temp=24.1, times_patch=None, drop=(), extra_facts=(), times=True, observed=True, limit=26.0):
    """A run A folder shaped like the review take: the room's controller every 10 s, the story facts, and the platform's times (annotate)."""
    ev = dict(EVENTS, **(events or {}))
    d = tempfile.mkdtemp()
    story = []

    def fact(sim, **f):
        story.append(dict({"t": round(sim - START_SIM, 3), "sim": sim, "src": "platform", "dev": take_plan.HOT_DEVICE}, **f))

    if "alarm" not in drop:
        fact(ev["alarm"] + POLL_S, k="alarm", key="zone-hot", sev="MAJOR", active=True)
    if "sent" not in drop:
        fact(ev["sent"] + POLL_S, k="command", key="boost-cooling", token="c-1", status="SENT")
        fact(ev["sent"] + POLL_S + 0.4, k="received", key="boost-cooling", token="c-1", src="device")
    if "clear" not in drop:
        fact(ev["clear"] + POLL_S, k="alarm", key="zone-hot", sev="MAJOR", active=False)
    if "done" not in drop:
        fact(ev["done"] - 0.5, k="answered", key="boost-cooling", token="c-1", ok=True, reason="", src="device")
        fact(ev["done"] + POLL_S, k="command", key="boost-cooling", token="c-1", status="SUCCESSFUL")
    for f in extra_facts:
        fact(**f)
    story.sort(key=lambda f: f["sim"])
    device = []
    sim = START_SIM
    while sim <= ev["done"] + 600:
        if sim < 14 * 3600:
            occ, temp = 0, 22.5
        elif sim <= ev["alarm"]:
            occ, temp = people, 22.5 + (peak - 22.5) * (sim - 14 * 3600) / (ev["alarm"] - 14 * 3600)
        elif sim <= ev["done"]:
            occ, temp = people, peak + (done_temp - peak) * (sim - ev["alarm"]) / (ev["done"] - ev["alarm"])
        else:
            occ, temp = people, done_temp
        device.append({"t": round(sim - START_SIM + 0.3, 3), "k": "sample", "dev": take_plan.HOT_DEVICE, "sk": "measurement", "occ": stamp_utc(sim), "ack": stamp_utc(sim + 0.2),
                       "values": {"temp_c": round(temp, 2), "setpoint_c": setpoint, "occupancy": occ, "co2_ppm": 700, "damper_pct": 40}})
        device.append({"t": round(sim - START_SIM + 0.3, 3), "k": "sample", "dev": "TP-VAV-T-F3-E", "sk": "measurement", "occ": stamp_utc(sim), "ack": stamp_utc(sim + 0.2),
                       "values": {"temp_c": 30.0, "setpoint_c": 22, "occupancy": 3}})
        sim += 10.0
    with open(os.path.join(d, "run.json"), "w", encoding="utf-8") as f:
        json.dump({"devices": [{"id": take_plan.HOT_DEVICE, "token": "tp-vav-tower-f4-east", "kind": "vav"}]}, f)
    with open(os.path.join(d, "observed.ndjson"), "w", encoding="utf-8") as f:
        f.write(json.dumps({"t": 1.0, "k": "measurement", "dev": "tp-vav-tower-f4-east" if observed else "tp-vav-tower-f3-east", "n": "temp_c", "v": 22.5}) + "\n")
    info = {"formatVersion": 1, "startHour": 13.9, "speed": 1, "ruleEnabled": {take_plan.CONTROL_RULE: True}}
    if limit is not None:
        info["comfortLimitC"] = limit
    if times:
        info["platformTimes"] = {
            "zoneHot": {"raisedTime": stamp_utc(ev["alarm"]), "clearedTime": stamp_utc(ev["clear"]), "severity": "MAJOR", "state": "CLEARED"},
            "boostCooling": {"queuedTime": stamp_utc(ev["sent"] - 0.2), "sentTime": stamp_utc(ev["sent"]), "respondedTime": stamp_utc(ev["done"]), "status": "SUCCESSFUL"},
        }
        if times_patch:
            times_patch(info["platformTimes"])
    for name, rows in (("story.ndjson", story), ("device.ndjson", device)):
        with open(os.path.join(d, name), "w", encoding="utf-8", newline="\n") as f:
            f.write("".join(json.dumps(r) + "\n" for r in rows))
    with open(os.path.join(d, "towerpulse.json"), "w", encoding="utf-8") as f:
        json.dump(info, f)
    return d


def build_loop(weaker=False, **kw):
    return take_plan.build_loop(take_plan.LoopRecord(write_loop_run(**kw)), loop_storyboard(), weaker=weaker)


def span(shot):
    return shot["modelFromHour"] * 3600.0, shot["modelToHour"] * 3600.0


FACT_SIM = {("alarm", "raised"): "alarm", ("alarm", "cleared"): "clear", ("command", "SENT"): "sent", ("command", "SUCCESSFUL"): "done"}


def fact_sim(fact, events=EVENTS):
    """The model time the story layer hears of a selector's fact, in write_loop_run's record."""
    if fact["k"] == "reading":
        return fact["atHour"] * 3600.0
    return events[FACT_SIM[(fact["k"], fact.get("state") or fact.get("status"))]] + POLL_S


class LoopPlanTests(unittest.TestCase):
    def setUp(self):
        self.shots = build_loop()
        self.by = {s["beat"][0]: s for s in self.shots}

    def test_five_beats_of_at_least_four_seconds_make_twenty_five(self):
        self.assertEqual(len(self.shots), 5)
        for s in self.shots:
            self.assertGreaterEqual(s["durationS"], 4.0, s["id"])
        end = self.shots[-1]["startS"] + self.shots[-1]["durationS"]
        self.assertAlmostEqual(end, 25.0, delta=0.5)
        for prev, nxt in zip(self.shots, self.shots[1:]):
            self.assertAlmostEqual(nxt["startS"], prev["startS"] + prev["durationS"], places=6)

    def test_every_beat_runs_at_recorded_speed(self):
        for s in self.shots:
            a, b = span(s)
            self.assertAlmostEqual((b - a) / s["durationS"], 1.0, delta=0.01, msg=s["id"])

    def test_the_clear_and_the_done_fall_in_their_own_beat_within_its_first_two_seconds(self):
        for key, beat in (("clear", "4"), ("done", "5")):
            at = EVENTS[key] + POLL_S
            for s in self.shots:
                a, b = span(s)
                if a <= at <= b:
                    self.assertEqual(s["beat"][0], beat, "%s falls in %s" % (key, s["id"]))
                    self.assertLessEqual(at - a, 2.0 + 1e-6, "%s is %.1f s into %s: the jump would hide it" % (key, at - a, s["id"]))
            a, b = span(self.by[beat])
            self.assertTrue(a <= at <= b, "%s is in beat %s" % (key, beat))

    def test_the_alarm_and_the_send_are_seen_in_beat_three_or_just_before_it(self):
        a3, b3 = span(self.by["3"])
        self.assertLessEqual(a3, EVENTS["sent"] + POLL_S)
        self.assertLessEqual(EVENTS["sent"] + POLL_S - a3, 2.5 + 1e-6, "the platform caption stands for at least 2.5 s")
        self.assertGreaterEqual(EVENTS["alarm"] + POLL_S, span(self.by["2"])[0])

    def test_no_row_or_caption_waits_for_a_fact_after_its_shot_ends(self):
        for s in self.shots:
            _, end = span(s)
            for row in s["chain"]:
                self.assertLessEqual(fact_sim(row["fact"]), end + 1e-6, "%s/%s" % (s["id"], row["id"]))
            if "captionFact" in s:
                self.assertLessEqual(fact_sim(s["captionFact"]), end - 2.0, "%s: its caption must stand for 2 s" % s["id"])

    def test_platform_words_wait_for_a_platform_fact(self):
        for s in self.shots:
            if s["captionTone"] == "platform":
                self.assertIn(s["captionFact"]["k"], ("alarm", "command"), s["id"])
            for row in s["chain"]:
                if row["kind"] == "platform":
                    self.assertIn(row["fact"]["k"], ("alarm", "command"), row["id"])

    def test_the_card_builds_one_recorded_step_at_a_time(self):
        self.assertEqual([[r["id"] for r in s["chain"]] for s in self.shots],
                         [[], ["hot"], ["hot", "alarm", "sent"], ["hot", "alarm", "sent", "cleared"], ["hot", "sent", "cleared", "done"]])

    def test_the_cues_are_the_platforms_own_times(self):
        rows = {r["id"]: r for r in self.shots[-1]["chain"] + self.shots[3]["chain"]}
        self.assertAlmostEqual(rows["sent"]["cueS"], EVENTS["sent"] - EVENTS["alarm"], places=2)
        self.assertAlmostEqual(rows["cleared"]["cueS"], EVENTS["clear"] - EVENTS["sent"], places=2)
        self.assertAlmostEqual(rows["done"]["cueS"], EVENTS["done"] - EVENTS["clear"], places=2)
        self.assertEqual(take_plan.cue_text(rows["cleared"]["cueS"]), "+3 min")
        self.assertEqual(take_plan.cue_text(rows["done"]["cueS"]), "+7 min")

    def test_a_platform_time_moves_the_cue_and_nothing_else(self):
        def later_send(t):
            t["boostCooling"]["sentTime"] = stamp_utc(EVENTS["sent"] + 7)
        moved = build_loop(times_patch=later_send)
        rows = {r["id"]: r for r in moved[2]["chain"]}
        self.assertAlmostEqual(rows["sent"]["cueS"], EVENTS["sent"] - EVENTS["alarm"] + 7, places=2)
        self.assertEqual([span(s) for s in moved], [span(s) for s in self.shots], "the beats follow the story's facts, not the cues")

    def test_the_recorded_numbers_are_the_captions_numbers(self):
        self.assertEqual(self.by["1"]["caption"], "Fourteen people in a fourth-floor meeting room")
        self.assertEqual(self.by["2"]["caption"], "It's 26 °C in there. It should be 24.")
        self.assertEqual(self.by["5"]["caption"], "Back to 24 °C. The meeting carried on.")
        hot = self.by["2"]["chain"][0]
        self.assertTrue(hot["text"].startswith("Room reaches 26."), hot["text"])
        other = {s["beat"][0]: s for s in build_loop(people=12, peak=27.4, setpoint=23.0, done_temp=23.2)}
        self.assertEqual(other["1"]["caption"], "Twelve people in a fourth-floor meeting room")
        self.assertEqual(other["2"]["caption"], "It's 27 °C in there. It should be 23.")
        self.assertEqual(other["2"]["chain"][0]["text"], "Room reaches 27.4 °C")
        self.assertEqual(other["5"]["caption"], "Back to 23 °C. The meeting carried on.")

    def test_the_other_rooms_do_not_count(self):
        # TP-VAV-T-F3-E reads 30 C throughout; the captions are the hot room's own
        self.assertNotIn("30", self.by["2"]["caption"])

    def test_the_strip_labels_each_cut_in_the_clock_and_only_those(self):
        self.assertNotIn("stripChip", self.by["1"])
        self.assertEqual(self.by["2"]["stripChip"], "11 min later")
        self.assertNotIn("stripChip", self.by["3"], "beat 3 follows beat 2 with no cut in the clock")
        self.assertEqual(self.by["4"]["stripChip"], "3 min later", "2 min 30 s, rounded like the card's cues")
        self.assertEqual(self.by["5"]["stripChip"], "7 min later")

    def test_the_hud_is_gone_before_the_seam_dissolves(self):
        last = self.shots[-1]
        self.assertLessEqual(last["hudExitS"] + take_plan.CARD_EXIT_S, last["durationS"] - take_plan.SEAM_S + 1e-9)
        a, _ = span(last)
        self.assertLessEqual(fact_sim(last["captionFact"]) - a + 2.0, last["hudExitS"], "the last caption stands 2 s before it goes")

    def test_no_word_on_screen_is_an_engineers(self):
        for s in self.shots:
            for text in [s["caption"]] + [r["text"] for r in s["chain"]] + [s.get("stripChip", "")]:
                self.assertIsNone(frame_check.engineer_word(text), text)

    def test_the_plan_is_a_story_plan_the_player_reads(self):
        d = tempfile.mkdtemp()
        out = os.path.join(d, "take-loop.json")
        sb = os.path.join(d, "sb.json")
        with open(sb, "w", encoding="utf-8") as f:
            json.dump({"shots": list(loop_storyboard().values())}, f)
        self.assertEqual(take_plan.main(["--loop", "--run-a", write_loop_run(), "--storyboard", sb, "--out", out]), 0)
        with open(out, encoding="utf-8") as f:
            plan = json.load(f)
        self.assertEqual(plan["look"], "story")
        self.assertEqual(plan["place"], "simulated campus")
        self.assertIn("°C", plan["shots"][1]["caption"])
        self.assertTrue(all(s["run"] == "A" for s in plan["shots"]))

    def test_loop_mode_is_run_a_alone(self):
        self.assertEqual(take_plan.main(["--loop", "--run-a", write_loop_run(), "--run-b", "x"]), 2)


class LoopRefusalTests(unittest.TestCase):
    def refused(self, **kw):
        with self.assertRaises(take_plan.PlanError) as cm:
            build_loop(**kw)
        return str(cm.exception)

    def test_a_run_with_no_clear_is_refused(self):
        self.assertIn("no clear", self.refused(drop=("clear",)))

    def test_a_run_with_no_successful_is_refused(self):
        self.assertIn("SUCCESSFUL", self.refused(drop=("done",)))

    def test_a_clear_after_the_job_was_done_is_refused(self):
        self.assertIn("after the job was done", self.refused(events={"clear": EVENTS["done"] + 30}))

    def test_a_clear_inside_beat_three_is_refused(self):
        # the negative control: the clear would land in the alarm's beat, which the story cannot show in order
        self.assertIn("too close together", self.refused(events={"clear": EVENTS["sent"] + 2.0}))

    def test_platform_times_out_of_order_are_refused(self):
        def sent_before_raise(t):
            t["boostCooling"]["sentTime"] = stamp_utc(EVENTS["alarm"] - 30)
        self.assertIn("out of order", self.refused(times_patch=sent_before_raise))

    def test_a_run_with_no_platform_times_is_refused(self):
        self.assertIn("platformTimes", self.refused(times=False))

    def test_an_empty_room_is_refused(self):
        self.assertIn("empty", self.refused(people=0))

    def test_a_run_with_no_alarm_or_no_send_is_refused(self):
        self.refused(drop=("alarm",))
        self.refused(drop=("sent",))

    def test_a_preview_fact_does_not_count(self):
        # the only SUCCESSFUL is a preview's: refused like none at all
        self.assertIn("SUCCESSFUL", self.refused(drop=("done",), extra_facts=[dict(sim=EVENTS["done"], k="command", key="boost-cooling", token="c-1", status="SUCCESSFUL", src="preview")]))

    def test_weaker_drops_the_claim_it_cannot_make(self):
        shots = build_loop(weaker=True, drop=("done",))
        last = shots[-1]
        self.assertEqual(last["caption"], "The room is cooling")
        self.assertNotIn("done", [r["id"] for r in last["chain"]])
        self.assertNotIn("captionFact", last)
        self.assertFalse(any("24 °C" in s["caption"] for s in shots))
        shots = build_loop(weaker=True, drop=("clear",))
        self.assertEqual(shots[3]["caption"], "The room is cooling down")
        self.assertNotIn("cleared", [r["id"] for s in shots for r in s["chain"]])


class LoopFormatTests(unittest.TestCase):
    def test_the_cue_and_the_strip_round_like_the_hud(self):
        self.assertEqual(take_plan.cue_text(0.2), "")
        self.assertEqual(take_plan.cue_text(0.6), "+1 s")
        self.assertEqual(take_plan.cue_text(99.4), "+99 s")
        self.assertEqual(take_plan.cue_text(155), "+3 min")
        self.assertEqual(take_plan.later_chip(0.1), None)
        self.assertEqual(take_plan.later_chip(40), "40 s later")
        self.assertEqual(take_plan.later_chip(150), "3 min later")

    def test_platform_times_with_seven_fraction_digits_parse(self):
        self.assertEqual(take_plan.parse_utc("2026-10-29T14:12:25.1234567Z"), datetime.datetime(2026, 10, 29, 14, 12, 25, 123456, tzinfo=datetime.timezone.utc))


class LoopGraphTests(unittest.TestCase):
    """The room's graph in the loop: from the hot beat on, and only when the platform's readings and its limit are in the recording."""

    def plan(self, weaker=False, **run):
        return take_plan.build_loop(take_plan.LoopRecord(write_loop_run(**run)), loop_storyboard(), weaker=weaker)

    def test_the_graph_stands_from_the_hot_beat_to_the_end(self):
        self.assertEqual([s.get("graph") for s in self.plan()], [None] + [take_plan.HOT_DEVICE] * 4)

    def test_a_recording_without_the_platforms_readings_is_refused(self):
        with self.assertRaisesRegex(take_plan.PlanError, "observed.ndjson"):
            self.plan(observed=False)
        self.assertEqual([s.get("graph") for s in self.plan(weaker=True, observed=False)], [None] * 5)

    def test_a_recording_without_the_platforms_limit_is_refused(self):
        with self.assertRaisesRegex(take_plan.PlanError, "comfortLimitC"):
            self.plan(limit=None)


class StoryFrameCheckTests(unittest.TestCase):
    """frame_check.py on a story plan: what the HUD drew (hud.ndjson) against the plan's own words and the strip's rules."""

    def setUp(self):
        self.plan = {"version": 1, "look": "story", "place": "simulated campus", "shots": build_loop()}
        self.by = {s["beat"][0]: s for s in self.plan["shots"]}

    def strip(self, shot, *extra):
        parts = ["RECORDED", "simulated campus", "14:12"] + list(extra)
        if shot.get("stripChip"):
            parts.append(shot["stripChip"])
        return frame_check.STRIP_SEPARATOR.join(parts)

    def frame(self, shot, texts, strip=None):
        strip = self.strip(shot) if strip is None else strip
        return {"frame": 1, "strip": strip, "text": [strip] + texts}

    def test_a_clean_frame_passes(self):
        b3 = self.by["3"]
        rows = [r["text"] for r in b3["chain"]] + [frame_check.cue_text(r.get("cueS")) for r in b3["chain"] if frame_check.cue_text(r.get("cueS"))]
        self.assertEqual(frame_check.check_hud_frame(self.plan, b3, self.frame(b3, [b3["caption"], "PLATFORM RECORD", "SCENARIO"] + rows)), [])
        b4 = self.by["4"]
        self.assertEqual(frame_check.check_hud_frame(self.plan, b4, self.frame(b4, [b4["caption"]])), [])

    def test_an_engineers_word_fails(self):
        b3 = self.by["3"]
        problems = frame_check.check_hud_frame(self.plan, b3, self.frame(b3, ["Alarm zone-hot raised"]))
        self.assertTrue(any("zone-hot" in p for p in problems), problems)
        plan = json.loads(json.dumps(self.plan))
        plan["shots"][2]["caption"] = "zone-hot fired"  # the negative control: a planted caption the plan itself carries
        problems = frame_check.check_hud_frame(plan, plan["shots"][2], self.frame(plan["shots"][2], ["zone-hot fired"]))
        self.assertTrue(any("engineer" in p for p in problems), problems)

    def test_a_string_the_plan_does_not_hold_fails(self):
        b2 = self.by["2"]
        problems = frame_check.check_hud_frame(self.plan, b2, self.frame(b2, ["As recorded on the day"]))
        self.assertTrue(any("not in the plan" in p for p in problems), problems)

    def test_the_graphs_words_and_numbers_pass_only_on_a_shot_that_has_the_graph(self):
        words = list(frame_check.GRAPH_WORDS) + ["26.3 °C", "Comfort limit 26 °C", "14:05", "14:35"]
        b3 = self.by["3"]
        self.assertEqual(frame_check.check_hud_frame(self.plan, b3, self.frame(b3, words)), [])
        self.assertTrue(frame_check.check_hud_frame(self.plan, b3, self.frame(b3, ["26.3 °F"])))
        b1 = self.by["1"]
        self.assertTrue(frame_check.check_hud_frame(self.plan, b1, self.frame(b1, ["26.3 °C"])))
        self.assertTrue(frame_check.check_hud_frame(self.plan, b3, self.frame(b3, ["Meeting room temperature (preview)"])))

    def test_a_cut_in_the_clock_with_no_chip_fails_and_a_chip_with_no_cut_fails(self):
        b2 = self.by["2"]
        bare = frame_check.STRIP_SEPARATOR.join(["RECORDED", "simulated campus", "14:12"])
        problems = frame_check.check_hud_frame(self.plan, b2, self.frame(b2, [], strip=bare))
        self.assertTrue(any("cut in the clock" in p for p in problems), problems)
        b3 = self.by["3"]
        problems = frame_check.check_hud_frame(self.plan, b3, self.frame(b3, [], strip=bare + frame_check.STRIP_SEPARATOR + "2 min later"))
        self.assertTrue(any("does not follow" in p for p in problems), problems)

    def test_the_rate_chip_is_there_exactly_when_the_shot_is_not_at_recorded_speed(self):
        b3 = dict(self.by["3"])
        problems = frame_check.check_hud_frame(self.plan, b3, self.frame(b3, [], strip=self.strip(b3, "×2")))
        self.assertTrue(any("recorded speed" in p for p in problems), problems)
        fast = dict(b3, modelToHour=b3["modelFromHour"] + 60 * b3["durationS"] / 3600.0)
        self.assertEqual(frame_check.rate_chip(60.0), "×60")
        problems = frame_check.check_hud_frame(self.plan, fast, self.frame(fast, []))
        self.assertTrue(any("no rate chip" in p for p in problems), problems)
        self.assertEqual(frame_check.check_hud_frame(self.plan, fast, self.frame(fast, [], strip=self.strip(fast, "×60"))), [])

    def test_the_strip_must_say_recorded_and_the_place(self):
        b1 = self.by["1"]
        problems = frame_check.check_hud_frame(self.plan, b1, self.frame(b1, [], strip="REPLAY  ·  run-1"))
        self.assertTrue(problems)

    def test_the_two_lists_of_engineers_words_agree(self):
        self.assertEqual(frame_check.ENGINEER_WORDS, take_plan.ENGINEER_WORDS)
        for text in ("TP-VAV-T-F4-E", "3fa85f64", "Fine words", "boost-cooling"):
            self.assertEqual(frame_check.engineer_word(text), take_plan.engineer_word(text))

    def test_the_two_cue_roundings_agree(self):
        for x in (0.2, 0.5, 12.4, 12.5, 99.4, 99.6, 150, 154, 425):
            self.assertEqual(frame_check.cue_text(x), take_plan.cue_text(x), x)

    def test_check_reads_hud_ndjson_beside_the_samples(self):
        d = tempfile.mkdtemp()
        plan_path = os.path.join(d, "plan.json")
        with open(plan_path, "w", encoding="utf-8") as f:
            json.dump(self.plan, f)
        os.makedirs(os.path.join(d, "s", "loop-1-room"))
        # no frames at all: reported per shot, and no ffmpeg needed
        seen, problems = frame_check.check(plan_path, os.path.join(d, "s"))
        self.assertEqual(seen, 0)
        self.assertEqual(len(problems), 5)


class ChipTests(unittest.TestCase):
    def test_orange_is_the_chip_and_the_strip_is_not(self):
        self.assertTrue(frame_check.is_orange((245, 120, 70)))
        self.assertFalse(frame_check.is_orange((40, 48, 62)))   # the status strip
        self.assertFalse(frame_check.is_orange((120, 150, 190)))  # sky
        self.assertFalse(frame_check.is_orange((255, 255, 255)))


if __name__ == "__main__":
    unittest.main()
