#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
frame_check.py -- the machine half of a take's frame check, over the frames render-take.sh sampled (Build/take/samples/<shot>/frame_*.jpg).

    frame_check.py --plan take-plan.json --samples Build/take/samples

It checks what a pixel can say: every shot has sampled frames, every frame is the size the cut is made at and is neither black nor blown out, and the
orange chip that labels a jump in the clock is on every frame of a shot whose clock jumps and on no frame of a shot that runs in real time. What a pixel
cannot say (a card clipped by the frame, a wrong label, a preview tag in a take) is for the eyes, on the contact sheet and on the frames themselves.

A story plan ("look": "story", the shared demo HUD) has no orange chip. For it the player writes what the HUD drew on every frame (<shot>/hud.ndjson,
copied beside the samples), and the check reads that instead: every string drawn is one of the plan's own (captions, kickers, chain rows and their cues,
the card's fixed marks) or the top strip, none is an engineer's word (a rule key, a device id, a run id, a raw status, a hex id), and the strip carries a
rate chip exactly on a shot that does not run at recorded speed and the plan's "N min later" chip exactly on a shot that follows a cut in the clock.

Needs ffmpeg and ffprobe on PATH. Exits 0 when every check holds, 1 when one does not, 2 when it could not run.
"""

import argparse
import glob
import json
import os
import re
import subprocess
import sys

WIDTH, HEIGHT = 1920, 1080
JUMP_RATE = 1.05  # the same threshold StoryText.Jump uses
# the chip sits in the status strip at (418, 27) in the 1600x900 layout, 180x26 (502, 32, 216x31 at 1920x1080); this is a crop of its plain fill, left of the text
CHIP = (506, 36, 24, 22)


def average_rgb(path, crop=None):
    vf = "scale=1:1" if crop is None else "crop=%d:%d:%d:%d,scale=1:1" % (crop[2], crop[3], crop[0], crop[1])
    p = subprocess.run(["ffmpeg", "-nostdin", "-loglevel", "error", "-i", path, "-vf", vf, "-f", "rawvideo", "-pix_fmt", "rgb24", "-"], capture_output=True)
    if p.returncode != 0 or len(p.stdout) != 3:
        raise RuntimeError("ffmpeg could not read " + path)
    return tuple(p.stdout)


def size(path):
    p = subprocess.run(["ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=p=0", path], capture_output=True, text=True)
    if p.returncode != 0:
        raise RuntimeError("ffprobe could not read " + path)
    w, h = p.stdout.strip().split(",")
    return int(w), int(h)


# The engineer's words a viewer's cut never shows; the same list as StoryBinding.EngineerWords and take_plan.py.
ENGINEER_WORDS = ("run-", "REPLAY", "as recorded", "zone-hot", "boost-cooling", "TP-", "device (simulated)", "SENT", "SUCCESSFUL", "hex:")
_HEX_RUN = re.compile(r"[0-9a-f]{8}")
# what the shared HUD draws of its own: the card's header and marks
HUD_MARKS = ("PLATFORM RECORD", "SCENARIO")
# the words on the room's graph, the same as RoomGraph's, and its numbers: a temperature, the limit, the two ends of its time span
GRAPH_WORDS = ("Meeting room temperature", "No readings", "Alarm: too warm", "More cooling sent", "Comfortable again")
_GRAPH_NUMBER = re.compile(r"-?\d+\.\d \u00b0C|Comfort limit \d+(\.\d)? \u00b0C|[0-2]\d:[0-5]\d")
STRIP_SEPARATOR = "  \u00b7  "


def engineer_word(text):
    """The first engineer's word in text, or None."""
    for w in ENGINEER_WORDS:
        if w in (text or ""):
            return w
    m = _HEX_RUN.search(text or "")
    return m.group(0) if m else None


def rate_chip(rate):
    """The shared HUD's TopStrip.Rate: "" at recorded speed (within 1 %), else "\u00d7N"."""
    if rate is None or rate != rate or rate <= 0 or abs(rate - 1) <= 0.01:
        return ""
    return "\u00d7" + (("%.0f" % rate) if rate >= 10 else ("%.1f" % rate).rstrip("0").rstrip("."))


def cue_text(seconds):
    """The shared HUD's ChainCardState.CueText."""
    if seconds is None or seconds != seconds or seconds < 0.5:
        return ""
    if seconds < 99.5:
        return "+%d s" % int(seconds + 0.5)
    return "+%d min" % int(seconds / 60.0 + 0.5)


def plan_strings(plan):
    """Every string a story plan may put on screen, besides the strip and the numbers on the room's graph."""
    out = set(HUD_MARKS)
    if any(shot.get("graph") for shot in plan["shots"]):
        out.update(GRAPH_WORDS)
    for shot in plan["shots"]:
        for text in (shot.get("caption"), shot.get("kicker"), (shot.get("kicker") or "").upper()):
            if text:
                out.add(text)
        for row in shot.get("chain", []):
            out.add(row["text"])
            cue = cue_text(row.get("cueS"))
            if cue:
                out.add(cue)
    return out


def shot_rate(shot):
    return (shot["modelToHour"] - shot["modelFromHour"]) * 3600.0 / shot["durationS"]


def check_hud_frame(plan, shot, hud, allowed=None):
    """The problems with what the HUD drew on one frame of a story plan's shot (hud: one hud.ndjson line)."""
    allowed = plan_strings(plan) if allowed is None else allowed
    problems = []
    strip = hud.get("strip") or ""
    for text in hud.get("text", []):
        w = engineer_word(text)
        if w:
            problems.append("draws the engineer's word %r in %r" % (w, text))
        elif text != strip and text not in allowed and not text.isdigit() and not (shot.get("graph") and _GRAPH_NUMBER.fullmatch(text)):
            problems.append("draws %r, which is not in the plan" % text)
    parts = strip.split(STRIP_SEPARATOR)
    want = ["RECORDED", plan.get("place", "")]
    if parts[:2] != want:
        problems.append("the strip reads %r, not RECORDED and the place" % strip)
    chip = rate_chip(shot_rate(shot))
    has_rate = any(p.startswith("\u00d7") for p in parts)
    if chip and chip not in parts:
        problems.append("the shot runs at %s but the strip has no rate chip" % chip)
    if not chip and has_rate:
        problems.append("the shot runs at recorded speed but the strip shows a rate chip")
    later = shot.get("stripChip")
    if later and later not in parts:
        problems.append("the shot follows a cut in the clock but the strip does not say %r" % later)
    if not later and any(p.endswith(" later") for p in parts):
        problems.append("the strip labels a cut in the clock the shot does not follow")
    return problems


def read_hud(path):
    """hud.ndjson by frame number."""
    out = {}
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                row = json.loads(line)
                out[int(row["frame"])] = row
    return out


def frame_number(path):
    m = re.search(r"frame_(\d+)\.jpg$", path)
    return int(m.group(1)) if m else None


def is_orange(rgb):
    r, g, b = rgb
    return r > 170 and 60 < g < 150 and b < 90 and r - b > 110


def check(plan_path, samples):
    problems = []
    with open(plan_path, encoding="utf-8") as f:
        plan = json.load(f)
    seen = 0
    story = plan.get("look") == "story"
    allowed = plan_strings(plan) if story else None
    for shot in plan["shots"]:
        frames = sorted(glob.glob(os.path.join(samples, shot["id"], "frame_*.jpg")))
        if not frames:
            problems.append("%s: no sampled frames" % shot["id"])
            continue
        rate = (shot["modelToHour"] - shot["modelFromHour"]) * 3600.0 / shot["durationS"]
        jumps = rate > JUMP_RATE
        hud = None
        if story:
            path = os.path.join(samples, shot["id"], "hud.ndjson")
            if not os.path.exists(path):
                problems.append("%s: no hud.ndjson beside the samples: the player did not say what it drew" % shot["id"])
            else:
                hud = read_hud(path)
        for fr in frames:
            seen += 1
            name = "%s/%s" % (shot["id"], os.path.basename(fr))
            if size(fr) != (WIDTH, HEIGHT):
                problems.append("%s: %dx%d, not %dx%d" % (name, *size(fr), WIDTH, HEIGHT))
                continue
            mean = sum(average_rgb(fr)) / 3.0
            if mean < 15 or mean > 240:
                problems.append("%s: mean brightness %.0f (black or blown out)" % (name, mean))
            if story:
                if hud is not None:
                    row = hud.get(frame_number(fr))
                    if row is None:
                        problems.append("%s: hud.ndjson has no line for this frame" % name)
                    else:
                        problems += ["%s: %s" % (name, p) for p in check_hud_frame(plan, shot, row, allowed)]
                continue
            chip = is_orange(average_rgb(fr, CHIP))
            if jumps and not chip:
                problems.append("%s: the clock jumps x%.0f here but there is no jump chip" % (name, rate))
            if not jumps and chip:
                problems.append("%s: a real-time shot shows a jump chip" % name)
    return seen, problems


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[1])
    ap.add_argument("--plan", required=True)
    ap.add_argument("--samples", required=True)
    a = ap.parse_args(argv)
    try:
        seen, problems = check(a.plan, a.samples)
    except (OSError, RuntimeError, ValueError, KeyError) as e:
        print("frame_check: " + str(e), file=sys.stderr)
        return 2
    for p in problems:
        print("FAIL " + p)
    print("frame_check: %d frames, %d problem(s)" % (seen, len(problems)))
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
