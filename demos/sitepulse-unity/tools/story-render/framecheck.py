# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# framecheck.py <shots.json> <render dir>: the frame checks for a story render.
#  1. every shot has duration x fps frames;  2. no black stretch and no frozen stretch over 0.5 s (ffmpeg blackdetect / freezedetect);
#  3. the text the HUD drew (the player's "story text drawn" log line) holds no engineer words (rule keys, device ids, "(WORLD)", "runner");
#  4. a contact sheet per shot (first, middle, last frame) for the eye;
#  5. the HUD record of every frame (hud.ndjson beside the frames): each text on a background is no wider than its box less the
#     box's padding on both sides, and its glyphs lie inside the box (half a pixel of rounding allowed).
import json, os, re, subprocess, sys
shots, out = sys.argv[1], sys.argv[2]
doc = json.load(open(shots, encoding="utf-8"))
fail = []
hudchecked = [0]
for s in doc["shots"]:
    d = os.path.join(out, s["name"])
    n = len([f for f in os.listdir(d) if f.endswith(".png")]) if os.path.isdir(d) else 0
    want = round(s["duration"] * doc["fps"])
    if n != want: fail.append(f"{s['name']}: {n} frames, want {want}")
    mp4 = os.path.join(out, s["name"] + ".mp4")
    r = subprocess.run(["ffmpeg", "-nostdin", "-i", mp4, "-vf", "blackdetect=d=0.5:pix_th=0.08,freezedetect=n=0.0005:d=0.5", "-an", "-f", "null", "-"],
                       capture_output=True, text=True)
    for line in r.stderr.splitlines():
        if "black_start" in line or "freeze_start" in line:
            fail.append(f"{s['name']}: {line.split(']')[-1].strip()}")
    if doc.get("look") == "story":
        rec = os.path.join(d, "hud.ndjson")
        if not os.path.isfile(rec): fail.append(f"{s['name']}: no HUD record (hud.ndjson)")
        else:
            recs = [json.loads(l) for l in open(rec, encoding="utf-8") if l.strip()]
            if len(recs) != n: fail.append(f"{s['name']}: {len(recs)} HUD records for {n} frames")
            bad = 0
            for r in recs:
                for t in r["texts"]:
                    bx, g, pad = t["box"], t["glyphs"], t["padX"]
                    room = (bx[2] - bx[0]) - 2 * pad; width = g[2] - g[0]
                    inside = g[0] >= bx[0] + pad - 0.5 and g[2] <= bx[2] - pad + 0.5 and g[1] >= bx[1] - 0.5 and g[3] <= bx[3] + 0.5
                    if width > room + 0.5 or not inside:
                        bad += 1
                        if bad <= 3: fail.append(f"{s['name']} frame {r['frame']}: {t['panel']} text {t['text'][:50]!r} is {width:.1f} px wide in {room:.1f} px of room (box {bx}, glyphs {g})")
            if bad > 3: fail.append(f"{s['name']}: {bad} text overflows in all")
            hudchecked[0] += sum(len(r["texts"]) for r in recs)
    sheet = os.path.join(out, "sheet-" + s["name"] + ".jpg")
    frames = sorted(f for f in os.listdir(d) if f.endswith(".png")) if n else []
    if frames:
        pick = [frames[0], frames[len(frames) // 2], frames[-1]]
        args = ["ffmpeg", "-nostdin", "-loglevel", "error", "-y"]
        for f in pick: args += ["-i", os.path.join(d, f)]
        args += ["-filter_complex", "[0][1][2]hstack=inputs=3,scale=1800:-1", sheet]
        subprocess.run(args)
log = open(os.path.join(out, "player.log"), encoding="utf-8", errors="replace").read()
drawn = " | ".join(m.group(1) for m in re.finditer(r"story text drawn: (.*)", log))
for bad in [r"SP-[A-Z]{2}-\d{4}", r"low-fuel\b", r"tyre-pressure-low", r"goto-(area|refuel)", r"\(WORLD\)", r"runner", r"sp-zone", r"sp-hauler"]:
    if re.search(bad, drawn): fail.append(f"engineer text on screen: /{bad}/")
print("story text drawn:", drawn[:1500])
print("HUD texts checked:", hudchecked[0])
print("FRAME CHECKS:", "PASS" if not fail else "FAIL")
for f in fail: print("  -", f)
sys.exit(1 if fail else 0)
