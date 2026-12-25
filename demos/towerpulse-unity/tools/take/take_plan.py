#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
take_plan.py -- the 90-second cut's shot plan, cut from two RECORDED runs; or, with --loop, the website loop's story plan, cut from run A alone.

    take_plan.py --run-a RUNDIR_A --run-b RUNDIR_B [--control RUNDIR_C] [--shots shots.json] [--out take-plan.json]
    take_plan.py --loop --run-a RUNDIR_A [--weaker] [--storyboard loop-storyboard.json] [--out take-loop.json]

Run A is the afternoon with the 14:00 meeting (the hot room, the platform's rule, the boost command); run B is the annex chiller going silent and its
restart. Each shot says which run it is filmed from and which span of that run's model clock it covers, and the spans are anchored on what the
recording says happened (the alarm, the command being sent, the room back at setpoint, the restart done), never on a wall-clock guess: re-cut a new
take and the beats follow it. The wait between two beats is CUT, not faked, and TakeRenderer labels every shot whose clock jumps on screen.

With --control (the rule-disabled run, TP-B3) the plan gains one more shot, `control`, filmed from that recording with run A's camera move and cards:
the same seed gives the same day, so it covers the span from just before run A's alarm to just after its room was back at setpoint, and the shot shows the room overheating with no alarm card and
no command card. A recording that holds an alarm, command, received or answered fact, or that does not record the rule as disabled, is not a control run and is refused.

The camera moves are the storyboard's (Assets/Towerpulse/Data/shots.json), split across the sub-shots of a beat so the move is continuous.
The owner's view (beat 4) is filmed from the console, not from the scene; its slot is the gap in the show clock between the chiller and the pull-back.

--loop writes the one-story website loop ("look": "story": the shared demo HUD over the frame): a hot fourth-floor meeting room cooled back to normal, in
five beats of recorded speed with a hard cut, labelled in the top strip, between them. Every claim on screen comes from run A's recording:
  - the ANCHORS are the story layer's facts (story.ndjson): the zone-hot alarm raised and cleared, boost-cooling SENT and SUCCESSFUL, each as the
    platform reported it; a caption or a row waits on screen until its fact is on the replayed boards;
  - the NUMBERS (people in the room, the temperature that raised the alarm, the setpoint, the temperature when the job was done) are what the room's
    own controller sent (device.ndjson);
  - the CUES (the seconds since the row above, on the chain card) are the platform's own times (raisedTime, sentTime, clearedTime, respondedTime),
    which `acceptance_check.py annotate` writes into towerpulse.json as "platformTimes".
A recording with no clear, no SUCCESSFUL, or a clear after the SUCCESSFUL is refused: re-record it (acceptance.sh hot). --weaker accepts one with the
clear or the SUCCESSFUL missing and drops the claim instead ("The room is cooling", no done row), for the maintainer to accept or not.
"""

import argparse
import datetime
import json
import math
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_SHOTS = os.path.join(HERE, "..", "..", "Assets", "Towerpulse", "Data", "shots.json")
OWNER_SLOT_S = 10.0  # show seconds the console's part takes between the chiller beat and the pull-back
RUN_A_START_S = 13.9 * 3600.0  # acceptance.sh starts segment A at 13:54 on the model clock


class PlanError(Exception):
    pass


def facts(rundir):
    """The story facts of a recording, in order."""
    out = []
    with open(os.path.join(rundir, "story.ndjson"), encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                out.append(json.loads(line))
    return out


def first(fs, kind, **want):
    for f in fs:
        if f.get("k") == kind and all(f.get(k) == v for k, v in want.items()):
            return f
    raise PlanError("the recording has no %s fact %s" % (kind, want))


def anchors(fs, dev, alarm_key, command_key):
    """Model seconds of the day of the alarm, the command being sent and the command being done."""
    return {
        "alarm": first(fs, "alarm", dev=dev, key=alarm_key, active=True)["sim"],
        "sent": first(fs, "command", dev=dev, key=command_key, status="SENT")["sim"],
        "done": first(fs, "command", dev=dev, key=command_key, status="SUCCESSFUL")["sim"],
    }


CONTROL_RULE = "tp-rule-zone-hot"
CONTROL_LEAD_S = 60.0  # the control shot opens this long before run A's alarm (same seed, same day)


def check_control(rundir, fs):
    """Refuse a recording that is not the rule-disabled control: it must hold no alarm or command fact, and must not say the rule was enabled."""
    for f in fs:
        if f.get("k") in ("alarm", "command", "received", "answered"):
            raise PlanError("the control recording holds a %s fact (%s): the rule was not disabled, so it is not a control run" % (f.get("k"), f.get("key")))
    path = os.path.join(rundir, "towerpulse.json")
    if not os.path.exists(path):
        raise PlanError("the control recording has no towerpulse.json: nothing says %s was disabled (acceptance_check.py annotate writes it)" % CONTROL_RULE)
    with open(path, encoding="utf-8") as f:
        enabled = json.load(f).get("ruleEnabled", {})
    if enabled.get(CONTROL_RULE) is not False:
        raise PlanError("the control recording does not say %s was disabled (ruleEnabled: %r): it is not a proven control run" % (CONTROL_RULE, enabled.get(CONTROL_RULE)))


def smooth(t):
    return t * t * (3 - 2 * t)


def lerp_pose(a, b, t):
    def v(k):
        return [a[k][i] + (b[k][i] - a[k][i]) * t for i in range(3)]

    return {"pos": [round(x, 3) for x in v("pos")], "look": [round(x, 3) for x in v("look")], "fov": round(a["fov"] + (b["fov"] - a["fov"]) * t, 3)}


def storyboard(shots_path):
    with open(shots_path, encoding="utf-8") as f:
        data = json.load(f)
    return {s["id"]: s for s in data["shots"]}


def split_move(parent, durations):
    """Poses at the edges of consecutive sub-shots that together make the parent's eased move: [(from, to), ...]."""
    total = float(sum(durations))
    acc = 0.0
    poses = [lerp_pose(parent["from"], parent["to"], 0.0)]
    for d in durations:
        acc += d
        poses.append(lerp_pose(parent["from"], parent["to"], smooth(acc / total)))
    return [(poses[i], poses[i + 1]) for i in range(len(durations))]


def hours(sim_s):
    return round(sim_s / 3600.0, 6)


def build(a, b, sb, control=False):
    """The shots, in show order. a and b are the anchors of the two runs, sb the storyboard by id."""
    for need in ("dusk-establishing", "f4-east-push-in", "chiller-close-up", "pull-back"):
        if need not in sb:
            raise PlanError("the storyboard has no shot %r" % need)
    if not (a["alarm"] <= a["sent"] <= a["done"]) or not (b["alarm"] <= b["sent"] <= b["done"]):
        raise PlanError("the recorded events are out of order: %r %r" % (a, b))

    shots = []
    clock = [0.0]

    def add(run, sid, beat, caption, dur, m0, m1, cards, frm, to, ease="linear"):
        shots.append({"id": sid, "beat": beat, "caption": caption, "startS": round(clock[0], 3), "durationS": dur, "ease": ease, "cards": cards,
                      "from": frm, "to": to, "run": run, "modelFromHour": hours(m0), "modelToHour": hours(m1)})
        clock[0] += dur

    est = sb["dusk-establishing"]
    add("A", "establish", "1 Establish", "A working campus, an ordinary afternoon", 10.0, RUN_A_START_S, 14.0 * 3600 + 30, [], est["from"], est["to"], "smooth")

    f4 = sb["f4-east-push-in"]
    d_hot = [12.0, 10.0, 18.0]
    p1, p2, p3 = split_move(f4, d_hot)
    caption = "Tower F4 East: fourteen people, sun on the glass"
    cards = ["zone", "alarm", "command"]
    add("A", "hot-room-heats", "2 A hot room", caption, d_hot[0], 14.0 * 3600 + 30, a["alarm"] - 20, cards, *p1)
    add("A", "hot-room-alarm", "2 A hot room", caption, d_hot[1], a["alarm"] - 20, a["sent"] + 30, cards, *p2)
    add("A", "hot-room-cools", "2 A hot room", "SENT means delivered; done means back at setpoint", d_hot[2], a["sent"] + 30, a["done"] + 20, cards, *p3)

    if control:
        # the rule-disabled run, from run A's camera move (whole, in one shot) and the span of the day run A's alarm fell in
        add("control", "control", "2 A hot room", "The same room, the rule disabled: it overheats and nothing happens", 10.0, a["alarm"] - CONTROL_LEAD_S,
            a["done"] + 20, cards, f4["from"], f4["to"])

    ch = sb["chiller-close-up"]
    d_ch = [6.0, 10.0, 8.0]
    c1, c2, c3 = split_move(ch, d_ch)
    trip = b["alarm"] - 120  # the absence rule needs two minutes of silence: the chiller stopped about two minutes before the alarm
    cards = ["chiller", "alarm", "command"]
    add("B", "chiller-running", "3 A silent chiller", "Annex chiller: the platform notices the silence", d_ch[0], trip - 120, trip - 5, cards, *c1)
    add("B", "chiller-silent", "3 A silent chiller", "Annex chiller: the platform notices the silence", d_ch[1], trip - 5, b["sent"] + 25, cards, *c2)
    add("B", "chiller-restart", "3 A silent chiller", "The restart is done when the chiller reports again", d_ch[2], b["sent"] + 25, b["done"] + 10, cards, *c3)

    clock[0] += OWNER_SLOT_S  # the console's part
    pb = sb["pull-back"]
    add("B", "pull-back", "5 Pull back", "Thirty-one devices, one campus", 6.0, b["done"] + 10, b["done"] + 16, [], ch["to"], pb["to"], "smooth")
    return shots


# ---------------------------------------------------------------------------------------------------------------- the website loop (--loop)

HOT_DEVICE = "TP-VAV-T-F4-E"
ZONE_HOT = "zone-hot"
BOOST = "boost-cooling"
DEFAULT_LOOP_STORYBOARD = os.path.join(HERE, "loop-storyboard.json")
PLACE = "simulated campus"
BEAT1_FROM_S = 14.0 * 3600 + 60  # 14:01:00, the meeting seated; the run starts at 13:54
LEAD_S = 1.5  # each beat's event lands about this far into it
# (show seconds) the five beats: 4 + 4.5 + 5 + 5.5 + 6 = 25
B1_S, B2_S, B3_S, B4_S, B5_S = 4.0, 4.5, 5.0, 5.5, 6.0
SEAM_S = 0.5  # render-take.sh loop dissolves the last half second into the first
CARD_EXIT_S = 0.6  # the shared HUD's ChainCardState.ExitFadeS
# The engineer's words a viewer's cut never shows; the same list as StoryBinding.EngineerWords and frame_check.py.
ENGINEER_WORDS = ("run-", "REPLAY", "as recorded", "zone-hot", "boost-cooling", "TP-", "device (simulated)", "SENT", "SUCCESSFUL", "hex:")
_HEX_RUN = re.compile(r"[0-9a-f]{8}")
NUMBER_WORDS = ("zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "thirteen", "fourteen",
                "fifteen", "sixteen", "seventeen", "eighteen", "nineteen", "twenty")


def engineer_word(text):
    """The first engineer's word in text, or None."""
    for w in ENGINEER_WORDS:
        if w in (text or ""):
            return w
    m = _HEX_RUN.search(text or "")
    return m.group(0) if m else None


def parse_utc(text):
    if not text:
        return None
    s = text.strip()
    if s[-1] in "Zz":
        s = s[:-1] + "+00:00"
    s = re.sub(r"(\.\d+)", lambda m: (m.group(1) + "000000")[:7], s, count=1)
    dt = datetime.datetime.fromisoformat(s)
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=datetime.timezone.utc)
    return dt.astimezone(datetime.timezone.utc)


def ndjson(path):
    out = []
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                out.append(json.loads(line))
    return out


def round_half_up(x):
    return int(math.floor(x + 0.5))


def cue_text(seconds):
    """The shared HUD's ChainCardState.CueText: "+4 s" under 99.5 s, whole minutes past it, "" under half a second."""
    if seconds is None or seconds < 0.5:
        return ""
    if seconds < 99.5:
        return "+%d s" % round_half_up(seconds)
    return "+%d min" % round_half_up(seconds / 60.0)


def later_chip(gap_s):
    """The top strip's label for a hard cut in the clock: "11 min later" (whole minutes, the card's rounding), "40 s later" under 99.5 s."""
    if gap_s < 0.5:
        return None
    if gap_s < 99.5:
        return "%d s later" % round_half_up(gap_s)
    return "%d min later" % round_half_up(gap_s / 60.0)


def spell(n):
    return NUMBER_WORDS[n] if 0 <= n < len(NUMBER_WORDS) else str(n)


class LoopRecord:
    """What run A recorded about the hot room: the story anchors (model seconds), the room's readings (model seconds and UTC), the platform's times."""

    def __init__(self, rundir):
        self.rundir = rundir
        self.facts = facts(rundir)
        info_path = os.path.join(rundir, "towerpulse.json")
        if not os.path.exists(info_path):
            raise PlanError("the recording has no towerpulse.json")
        with open(info_path, encoding="utf-8") as f:
            self.info = json.load(f)
        self.speed = float(self.info.get("speed", 1.0) or 1.0)
        # the recorder's clock (t) and the model clock (sim) both run on the app's frames: every story line carries both, so the offset is read off them
        pairs = [f["sim"] - self.speed * f["t"] for f in self.facts if "t" in f and "sim" in f]
        if not pairs:
            raise PlanError("story.ndjson has no line with both t and sim: the device readings cannot be placed on the model clock")
        pairs.sort()
        self.offset = pairs[len(pairs) // 2]
        self.samples = []  # (sim, utc, values) of the hot room's controller, in order
        for line in ndjson(os.path.join(rundir, "device.ndjson")):
            if line.get("k") == "sample" and line.get("dev") == HOT_DEVICE and isinstance(line.get("values"), dict):
                self.samples.append((self.offset + self.speed * float(line["t"]), parse_utc(line.get("occ")), line["values"]))
        if not self.samples:
            raise PlanError("device.ndjson has no reading from %s" % HOT_DEVICE)
        times = self.info.get("platformTimes")
        if not isinstance(times, dict):
            raise PlanError("towerpulse.json has no platformTimes: the chain card's cues come from the platform's own times, which "
                            "`acceptance_check.py annotate` writes after the run")
        self.times = times

    def graph_problem(self):
        """Why the room's graph cannot be drawn from this recording, or None: it shows the PLATFORM's readings against the platform's own limit."""
        with open(os.path.join(self.rundir, "run.json"), encoding="utf-8") as f:
            tokens = {d.get("token") for d in json.load(f).get("devices", []) if d.get("id") == HOT_DEVICE}
        path = os.path.join(self.rundir, "observed.ndjson")
        lines = ndjson(path) if os.path.exists(path) else []
        if not any(o.get("k") == "measurement" and o.get("n") == "temp_c" and o.get("dev") in tokens for o in lines):
            return "observed.ndjson has no temperature the platform reported for %s" % HOT_DEVICE
        if not isinstance(self.info.get("comfortLimitC"), (int, float)):
            return "towerpulse.json has no comfortLimitC: the player reads the platform's limit when a run begins, and this run has none"
        return None

    def platform(self, *path):
        node = self.times
        for p in path:
            node = node.get(p) if isinstance(node, dict) else None
        return parse_utc(node) if isinstance(node, str) else None

    def fact(self, kind, after=None, **want):
        for f in self.facts:
            if f.get("k") != kind or f.get("src", "platform") != "platform":
                continue
            if after is not None and f["sim"] < after:
                continue
            if all(f.get(k) == v for k, v in want.items()):
                return f
        return None

    def reading_at_sim(self, sim):
        """The room's last reading at or before model time sim."""
        best = None
        for s in self.samples:
            if s[0] <= sim + 1e-6:
                best = s
        if best is None:
            raise PlanError("%s sent no reading by %s" % (HOT_DEVICE, clock_text(sim)))
        return best

    def reading_at_utc(self, when):
        """The room's last reading stamped at or before the UTC instant `when` (a platform time)."""
        best = None
        for s in self.samples:
            if s[1] is not None and s[1] <= when:
                best = s
        if best is None:
            raise PlanError("%s sent no reading stamped before %s" % (HOT_DEVICE, when.isoformat()))
        return best


def clock_text(sim):
    sim = int(math.floor(sim))
    return "%02d:%02d:%02d" % ((sim // 3600) % 24, (sim // 60) % 60, sim % 60)


def loop_anchors(rec, weaker=False):
    """The model seconds of the four events the loop shows, from the story facts; None for an event a --weaker plan may go without."""
    alarm = rec.fact("alarm", dev=HOT_DEVICE, key=ZONE_HOT, active=True)
    if alarm is None:
        raise PlanError("the recording has no %s alarm on %s: there is no story" % (ZONE_HOT, HOT_DEVICE))
    sent = next((f for f in rec.facts if f.get("k") == "command" and f.get("src", "platform") == "platform" and f.get("dev") == HOT_DEVICE
                 and f.get("key") == BOOST and f.get("status") in ("SENT", "SUCCESSFUL")), None)
    if sent is None:
        raise PlanError("the recording has no %s SENT by the platform" % BOOST)
    clear = rec.fact("alarm", after=alarm["sim"], dev=HOT_DEVICE, key=ZONE_HOT, active=False)
    done = rec.fact("command", dev=HOT_DEVICE, key=BOOST, status="SUCCESSFUL")
    if not weaker:
        if clear is None:
            raise PlanError("the recording has no clear of the %s alarm: re-record (acceptance.sh hot), or accept the weaker wording with --weaker" % ZONE_HOT)
        if done is None:
            raise PlanError("the recording has no %s SUCCESSFUL: re-record (acceptance.sh hot), or accept the weaker wording with --weaker" % BOOST)
    if clear is not None and done is not None and clear["sim"] > done["sim"]:
        raise PlanError("the alarm cleared (%s) after the job was done (%s): the story's order is not what was recorded" % (clock_text(clear["sim"]), clock_text(done["sim"])))
    if sent["sim"] < alarm["sim"]:
        raise PlanError("the command was sent (%s) before the alarm (%s)" % (clock_text(sent["sim"]), clock_text(alarm["sim"])))
    return {"alarm": alarm["sim"], "sent": sent["sim"], "clear": clear["sim"] if clear else None, "done": done["sim"] if done else None,
            "severity": alarm.get("sev") or ""}


def selector_alarm(state):
    return {"k": "alarm", "dev": HOT_DEVICE, "key": ZONE_HOT, "state": state}


def selector_command(status):
    return {"k": "command", "dev": HOT_DEVICE, "key": BOOST, "status": status}


def loop_storyboard(path):
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    sb = {s["id"]: s for s in data["shots"]}
    for need in ("dusk-establishing", "f4-east-push-in", "f4-east-table"):
        if need not in sb:
            raise PlanError("the loop storyboard has no pose %r" % need)
    return sb


def build_loop(rec, sb, weaker=False):
    """The loop's five beats, in show order, from run A's record."""
    a = loop_anchors(rec, weaker)
    seconds = lambda x, y: (y - x).total_seconds()

    # the platform's own times, for the cues
    raised = rec.platform("zoneHot", "raisedTime")
    sent_at = rec.platform("boostCooling", "sentTime")
    cleared_at = rec.platform("zoneHot", "clearedTime")
    responded = rec.platform("boostCooling", "respondedTime")
    if raised is None or sent_at is None:
        raise PlanError("platformTimes has no raisedTime or sentTime for the hot room: re-run `acceptance_check.py annotate` on the recording")
    if a["clear"] is not None and cleared_at is None:
        raise PlanError("the story saw the clear but platformTimes has no clearedTime")
    if a["done"] is not None and responded is None:
        raise PlanError("the story saw SUCCESSFUL but platformTimes has no respondedTime")
    if seconds(raised, sent_at) < 0 or (cleared_at and seconds(raised, cleared_at) < 0) or (responded and seconds(sent_at, responded) < 0):
        raise PlanError("the platform's times are out of order: raised %s, sent %s, cleared %s, responded %s" % (raised, sent_at, cleared_at, responded))

    # the numbers, as the room's controller sent them
    hot_sim, hot_utc, hot_values = rec.reading_at_utc(raised)
    temp, setpoint = hot_values.get("temp_c"), hot_values.get("setpoint_c")
    if temp is None or setpoint is None:
        raise PlanError("the reading that raised the alarm has no temp_c or setpoint_c")
    people = int(round(rec.reading_at_sim(BEAT1_FROM_S + B1_S)[2].get("occupancy", 0)))
    if people <= 0:
        raise PlanError("the meeting room is empty at %s: the first beat's caption would not be true" % clock_text(BEAT1_FROM_S))

    # the beats' model spans: each event about LEAD_S into its beat; the alarm and SENT share a beat (3), which starts early enough that its caption
    # (waiting on SENT) stands for at least 2.5 s
    b1 = (BEAT1_FROM_S, BEAT1_FROM_S + B1_S)
    b3_from = max(a["sent"] - 2.5, a["alarm"] - LEAD_S)
    b2 = (b3_from - B2_S, b3_from)
    b3 = (b3_from, b3_from + B3_S)
    b4 = (a["clear"] - LEAD_S, a["clear"] - LEAD_S + B4_S) if a["clear"] is not None else (b3[1] + 120.0, b3[1] + 120.0 + B4_S)
    b5 = (a["done"] - LEAD_S, a["done"] - LEAD_S + B5_S) if a["done"] is not None else (b4[1] + 300.0, b4[1] + 300.0 + B5_S)
    spans = [b1, b2, b3, b4, b5]
    for i in range(1, 5):
        if spans[i][0] < spans[i - 1][1] - 1e-6:
            raise PlanError("beat %d (%s) would start before beat %d ends (%s): the recorded events are too close together for five beats"
                            % (i + 1, clock_text(spans[i][0]), i, clock_text(spans[i - 1][1])))

    severity = (a["severity"] or "").lower()
    alarm_text = "Alarm: room too warm" + (" · " + severity if severity else "")
    rows = {
        "hot": {"id": "hot", "text": "Room reaches %.1f °C" % temp, "kind": "scenario",
                "fact": {"k": "reading", "dev": HOT_DEVICE, "key": "temp_c", "atHour": hours(hot_sim)}},
        "alarm": {"id": "alarm", "text": alarm_text, "kind": "platform", "fact": selector_alarm("raised"), "cueS": round(max(0.0, seconds(hot_utc, raised)), 3)},
        "sent": {"id": "sent", "text": "More cooling sent to the room", "kind": "platform", "fact": selector_command("SENT"), "cueS": round(seconds(raised, sent_at), 3)},
    }
    if a["clear"] is not None:
        rows["cleared"] = {"id": "cleared", "text": "Alarm cleared", "kind": "platform", "fact": selector_alarm("cleared"), "cueS": round(seconds(sent_at, cleared_at), 3)}
    done_temp = None
    if a["done"] is not None:
        _, _, done_values = rec.reading_at_utc(responded)
        done_temp = done_values.get("temp_c")
        if done_temp is None:
            raise PlanError("the reading at the job's end has no temp_c")
        since = cleared_at if cleared_at is not None else sent_at
        rows["done"] = {"id": "done", "text": "Room back at %d °C, job done" % round_half_up(done_temp), "kind": "platform",
                        "fact": selector_command("SUCCESSFUL"), "cueS": round(seconds(since, responded), 3)}

    def window(ids):
        """The shared HUD's ChainCardState.Window: the trigger row stays and the newest steps under it, four rows in all."""
        chosen = [rows[i] for i in ids if i in rows]
        if len(chosen) <= 4:
            return chosen
        return [chosen[0]] + chosen[-3:]

    # the graph stands in the frame from the moment the room is too warm; --weaker leaves it out when the recording cannot carry it
    problem = rec.graph_problem()
    if problem and not weaker:
        raise PlanError(problem)
    graph = None if problem else HOT_DEVICE

    est, push, table = sb["dusk-establishing"], sb["f4-east-push-in"], sb["f4-east-table"]
    p2 = (lerp_pose(push["from"], push["to"], 0.0), lerp_pose(push["from"], push["to"], 0.45))
    p3 = (p2[1], lerp_pose(push["from"], push["to"], 1.0))
    split = B4_S / (B4_S + B5_S)
    p4 = (lerp_pose(table["from"], table["to"], 0.0), lerp_pose(table["from"], table["to"], split))
    p5 = (p4[1], lerp_pose(table["from"], table["to"], 1.0))

    beat4_caption = "The alarm clears as the room cools" if a["clear"] is not None else "The room is cooling down"
    if a["done"] is not None:
        carried_on = rec.reading_at_utc(responded)[2].get("occupancy", 0) > 0
        beat5_caption = "Back to %d °C." % round_half_up(done_temp) + (" The meeting carried on." if carried_on else "")
    else:
        beat5_caption = "The room is cooling"

    shots = []
    clock = [0.0]

    def add(sid, beat, caption, tone, fact, chain, span, dur, poses, ease, prev=None, pin=None, graph=None, exit_s=None):
        shot = {"id": sid, "beat": beat, "caption": caption, "captionTone": tone}
        if fact is not None:
            shot["captionFact"] = fact
        shot["chain"] = chain
        if pin:
            shot["pin"] = pin
        if graph:
            shot["graph"] = graph
        chip = later_chip(span[0] - prev[1]) if prev is not None else None
        if chip:
            shot["stripChip"] = chip
        if exit_s is not None:
            shot["hudExitS"] = exit_s
        shot.update({"startS": round(clock[0], 3), "durationS": dur, "ease": ease, "from": poses[0], "to": poses[1], "run": "A",
                     "modelFromHour": hours(span[0]), "modelToHour": hours(span[1])})
        shots.append(shot)
        clock[0] += dur

    add("loop-1-room", "1 Where to look", "%s people in a fourth-floor meeting room" % spell(people).capitalize(), "scenario", None, [], b1, B1_S,
        (est["from"], est["to"]), "smooth")
    add("loop-2-hot", "2 What went wrong", "It's %d °C in there. It should be %d." % (round_half_up(temp), round_half_up(setpoint)), "scenario", None,
        window(["hot"]), b2, B2_S, p2, "linear", prev=b1, pin=HOT_DEVICE, graph=graph)
    add("loop-3-alarm", "3 What DeviceChain did", "DeviceChain turns up the cooling in that room", "platform", selector_command("SENT"),
        window(["hot", "alarm", "sent"]), b3, B3_S, p3, "linear", prev=b2, pin=HOT_DEVICE, graph=graph)
    add("loop-4-clear", "4 It is working", beat4_caption, "platform" if a["clear"] is not None else "scenario",
        selector_alarm("cleared") if a["clear"] is not None else None, window(["hot", "alarm", "sent", "cleared"]), b4, B4_S, p4, "linear", prev=b3, pin=HOT_DEVICE, graph=graph)
    add("loop-5-done", "5 How it ended", beat5_caption, "platform" if a["done"] is not None else "scenario",
        selector_command("SUCCESSFUL") if a["done"] is not None else None, window(["hot", "alarm", "sent", "cleared", "done"]), b5, B5_S, p5, "linear",
        prev=b4, graph=graph, exit_s=round(B5_S - SEAM_S - CARD_EXIT_S, 3))

    for shot in shots:
        for text in [shot["caption"]] + [r["text"] for r in shot["chain"]]:
            w = engineer_word(text)
            if w:
                raise PlanError("shot %s would show the engineer's word %r in %r" % (shot["id"], w, text))
    return shots


def write_plan(path, plan):
    # utf-8 by name: the default on Windows is the ANSI code page, which cannot hold the degree sign
    with open(path, "w", encoding="utf-8", newline="\n") as f:
        json.dump(plan, f, indent=2, ensure_ascii=False)
        f.write("\n")


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[1])
    ap.add_argument("--run-a", required=True)
    ap.add_argument("--run-b", default=None)
    ap.add_argument("--control", default=None, help="the rule-disabled run's recording: adds the control shot")
    ap.add_argument("--shots", default=DEFAULT_SHOTS)
    ap.add_argument("--out", default=None)
    ap.add_argument("--loop", action="store_true", help="the website loop's story plan, from run A alone")
    ap.add_argument("--weaker", action="store_true", help="--loop only: accept a run with no clear or no SUCCESSFUL and drop that claim")
    ap.add_argument("--storyboard", default=DEFAULT_LOOP_STORYBOARD, help="--loop only: the loop's camera poses")
    a = ap.parse_args(argv)
    if a.loop:
        if a.run_b or a.control:
            print("take_plan: --loop is cut from run A alone; --run-b and --control belong to the 90-second cut", file=sys.stderr)
            return 2
        out = a.out or os.path.join(HERE, "take-loop.json")
        try:
            shots = build_loop(LoopRecord(a.run_a), loop_storyboard(a.storyboard), weaker=a.weaker)
        except (PlanError, OSError, KeyError, ValueError, TypeError) as e:
            print("take_plan: " + str(e), file=sys.stderr)
            return 1
        plan = {"version": 1, "look": "story", "place": PLACE,
                "note": "The website loop, cut from run A by tools/take/take_plan.py --loop%s; regenerate it for a new take." % (" --weaker" if a.weaker else ""),
                "shots": shots}
        write_plan(out, plan)
        print("take_plan: loop, %d beats, %.1f s -> %s" % (len(shots), shots[-1]["startS"] + shots[-1]["durationS"], out))
        return 0
    if not a.run_b:
        print("take_plan: --run-b is required (or --loop)", file=sys.stderr)
        return 2
    a.out = a.out or os.path.join(HERE, "take-plan.json")
    try:
        if a.control:
            check_control(a.control, facts(a.control))
        shots = build(anchors(facts(a.run_a), "TP-VAV-T-F4-E", "zone-hot", "boost-cooling"),
                      anchors(facts(a.run_b), "TP-CH-A", "chiller-silent", "restart"), storyboard(a.shots), control=bool(a.control))
    except (PlanError, OSError, KeyError, ValueError) as e:
        print("take_plan: " + str(e), file=sys.stderr)
        return 1
    plan = {"version": 1, "note": "Cut from the recorded runs by tools/take/take_plan.py; regenerate it for a new take. Show seconds; the console's part fills the gap before pull-back.", "shots": shots}
    with open(a.out, "w", encoding="utf-8", newline="\n") as f:
        json.dump(plan, f, indent=2)
        f.write("\n")
    print("take_plan: %d shots, %.1f s -> %s" % (len(shots), shots[-1]["startS"] + shots[-1]["durationS"], a.out))
    return 0


if __name__ == "__main__":
    sys.exit(main())
