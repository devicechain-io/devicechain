#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
master.py: assembles a Sitepulse story film from a story render, the series logo intro, an optional console clip, an end card and the
series music, and cuts the website loop from the same render.

    master.py film  --plan plan.json --out <dir>
    master.py loop  --plan plan.json --out <dir>

plan.json:
    {"render": "<story render dir (one <shot>.mp4 per shot)>",
     "shots": ["sp2-0a-site-plant", ..., {"clip": "<console mp4>", "ss": 0.0, "dur": 7.0}, ...],   film order; a dict inserts a clip
     "intro": "<intro.mp4: the neutral logo intro, ends on the clean logo>", "irisAt": 3.2667, "irisDur": 0.2667,
     "endCard": "<end card PNG, 1920x1080>", "endCardDur": 6.0,
     "music": {"bed": "...mp3", "introSting": "...mp3", "outroSting": "...mp3", "whoosh": "...mp3", "whooshPeak": 0.40},
     "loop": {"shots": [{"shot": "sp2-0a-site-plant", "ss": 0.0, "dur": 4.0}, ...], "dissolve": 0.5, "poster": {"shot": ..., "t": 2.0}}}

The film: the intro plays to the frame before its iris, then its last frame (the clean logo) irises open (circleopen) onto the FIRST shot,
which is already running under it, so the logo opens onto live footage, never onto black or another video. The film's first frame is the
intro's own first frame; no logo is ever drawn over the render. Then the shots in order (and any console clip at 1920x1080), a short
cross-fade to the end card, held. Music: the intro sting under the logo, the whoosh peaking on the iris, the bed from the iris to the end card
(looped with a cross-fade when the film is longer), the outro sting under the end card; mixed to -14 LUFS integrated, true peak <= -1 dBTP.
Also written: <out>/film-silent.mp4 (no audio, for a re-score) and <out>/film.json (each part's start and length in the master).

The loop: the plan's loop cuts joined in order, with a cross-dissolve from the last cut back into the first so it loops seamlessly; no
intro, no logo, no audio. Written at 1280x720 as H.264 and VP9 (the website's sitepulse-720.mp4/.webm) with a poster JPEG, and at 720 wide
as an animated WebP (the README's loop).
"""
import argparse
import json
import os
import subprocess
import sys
import tempfile

FPS = 30
VF = f"scale=1920:1080:flags=lanczos,fps={FPS},setsar=1,format=yuv420p"
ENC = ["-c:v", "libx264", "-preset", "slow", "-crf", "17", "-pix_fmt", "yuv420p", "-r", str(FPS)]


def ff(args):
    r = subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-y"] + args, capture_output=True, text=True)
    if r.returncode:
        sys.exit("ffmpeg failed: " + r.stderr[-1500:])


def dur(path):
    return float(subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path],
                                capture_output=True, text=True, check=True).stdout)


def parts_of(plan):
    out = []
    for s in plan["shots"]:
        if isinstance(s, str):
            out.append({"name": s, "src": os.path.join(plan["render"], s + ".mp4"), "ss": 0.0, "dur": None})
        else:
            out.append({"name": os.path.basename(s["clip"]), "src": s["clip"], "ss": s.get("ss", 0.0), "dur": s.get("dur")})
    for p in out:
        if p["dur"] is None:
            p["dur"] = dur(p["src"]) - p["ss"]
    return out


def film(plan, out):
    os.makedirs(out, exist_ok=True)
    work = tempfile.mkdtemp(prefix="spmaster-")
    parts = parts_of(plan)
    iris_at, iris_d = plan.get("irisAt", 196 / 60), plan.get("irisDur", 16 / 60)
    segs, timeline, t = [], [], 0.0
    # 1. the intro up to its iris
    s0 = os.path.join(work, "s000.mp4")
    ff(["-i", plan["intro"], "-vf", VF + f",trim=0:{iris_at:.4f},setpts=PTS-STARTPTS", "-an"] + ENC + [s0])
    segs.append(s0); timeline.append({"part": "intro", "start": 0.0, "dur": dur(s0)}); t += dur(s0)
    # 2. every part; the first opens out of the intro's last frame through the iris
    for i, p in enumerate(parts):
        o = os.path.join(work, f"s{i + 1:03d}.mp4")
        if i == 0:
            last = round(iris_at * 60) - 1   # the intro is 60 fps; its frame 195 is the clean logo
            fc = (f"[0:v]trim=start_frame={last},setpts=PTS-STARTPTS,{VF},tpad=stop_mode=clone:stop_duration={iris_d + 1:.3f},"
                  f"trim=end_frame={round(iris_d * FPS)},setpts=PTS-STARTPTS,settb=1/{FPS}[logo];"
                  f"[1:v]{VF},trim=0:{p['dur']:.4f},setpts=PTS-STARTPTS,settb=1/{FPS}[shot];"
                  f"[logo][shot]xfade=transition=circleopen:duration={iris_d:.4f}:offset=0[v]")
            ff(["-i", plan["intro"], "-ss", f"{p['ss']:.3f}", "-i", p["src"], "-filter_complex", fc, "-map", "[v]", "-an",
                "-t", f"{p['dur']:.4f}"] + ENC + [o])
        else:
            ff(["-ss", f"{p['ss']:.3f}", "-t", f"{p['dur']:.4f}", "-i", p["src"], "-vf", VF, "-an"] + ENC + [o])
        segs.append(o); timeline.append({"part": p["name"], "start": round(t, 3), "dur": round(dur(o), 3)}); t += dur(o)
    # 3. the end card, faded in over the last frame of the last part
    ec = os.path.join(work, "end.mp4"); ed = plan.get("endCardDur", 6.0)
    ff(["-sseof", "-0.1", "-i", segs[-1], "-loop", "1", "-t", f"{ed:.3f}", "-i", plan["endCard"], "-filter_complex",
        f"[0:v]{VF},tpad=stop_mode=clone:stop_duration={ed + 1:.2f},trim=0:{ed:.3f},setpts=PTS-STARTPTS[bg];"
        f"[1:v]scale=1920:1080,format=yuva420p,fade=t=in:st=0:d=0.8:alpha=1[card];[bg][card]overlay=0:0,format=yuv420p[v]",
        "-map", "[v]", "-t", f"{ed:.3f}", "-an"] + ENC + [ec])
    segs.append(ec); timeline.append({"part": "end card", "start": round(t, 3), "dur": round(dur(ec), 3)}); t += dur(ec)
    lst = os.path.join(work, "concat.txt")
    with open(lst, "w", encoding="utf-8") as f:
        f.write("".join("file '" + s.replace("\\", "/") + "'\n" for s in segs))
    silent = os.path.join(out, "film-silent.mp4")
    ff(["-f", "concat", "-safe", "0", "-i", lst, "-c", "copy", "-movflags", "+faststart", silent])
    total = dur(silent)
    # 4. music
    m = plan.get("music")
    master = os.path.join(out, "film.mp4")
    if m:
        bed_from, bed_to = iris_at, total - ed
        bed_len = bed_to - bed_from
        one = dur(m["bed"])
        reps = int(bed_len // (one - 3.0)) + 1
        # the bed, repeated with 3 s cross-fades, cut to length and faded in and out
        bed_inputs, bed_fc, prev = [], [], "[b0]"
        for k in range(reps):
            bed_inputs += ["-i", m["bed"]]
            bed_fc.append(f"[{k}:a]aresample=48000,aformat=channel_layouts=stereo[b{k}]")
        for k in range(1, reps):
            bed_fc.append(f"{prev}[b{k}]acrossfade=d=3:c1=tri:c2=tri[x{k}]"); prev = f"[x{k}]"
        bed_fc.append(f"{prev}atrim=0:{bed_len:.3f},afade=t=in:st=0:d=1.5,afade=t=out:st={bed_len - 2.0:.3f}:d=2.0,"
                      f"adelay={int(bed_from * 1000)}|{int(bed_from * 1000)},volume=0.8[bed]")
        n = reps
        ins = bed_inputs + ["-i", m["introSting"], "-i", m["whoosh"], "-i", m["outroSting"]]
        whoosh_at = max(0.0, iris_at + iris_d / 2 - m.get("whooshPeak", 0.4))
        fc = ";".join(bed_fc) + ";" + (
            f"[{n}:a]aresample=48000,aformat=channel_layouts=stereo[st];"
            f"[{n + 1}:a]aresample=48000,aformat=channel_layouts=stereo,adelay={int(whoosh_at * 1000)}|{int(whoosh_at * 1000)},volume=0.7[wh];"
            f"[{n + 2}:a]aresample=48000,aformat=channel_layouts=stereo,adelay={int((total - ed + 0.3) * 1000)}|{int((total - ed + 0.3) * 1000)}[os];"
            # padded past the end before loudnorm, which holds back its last few seconds (its look-ahead) and would otherwise drop
            # them, then cut to the film's length after it
            f"[bed][st][wh][os]amix=inputs=4:normalize=0:duration=longest,apad=whole_dur={total + 5.0:.3f},"
            f"loudnorm=I=-14:TP=-1.5:LRA=11,atrim=0:{total:.3f}[a]")
        mix = os.path.join(work, "mix.wav")
        ff(ins + ["-filter_complex", fc, "-map", "[a]", "-ar", "48000", mix])
        ff(["-i", silent, "-i", mix, "-map", "0:v", "-map", "1:a", "-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-t", f"{total:.3f}",
            "-movflags", "+faststart", master])
    else:
        os.replace(silent, master)
    with open(os.path.join(out, "film.json"), "w", encoding="utf-8") as f:
        json.dump({"duration": round(total, 3), "fps": FPS, "timeline": timeline}, f, indent=2)
        f.write("\n")
    print(f"film: {master} ({total:.1f} s)")


def loop(plan, out):
    os.makedirs(out, exist_ok=True)
    work = tempfile.mkdtemp(prefix="sploop-")
    L = plan["loop"]; xd = L.get("dissolve", 0.5)
    cuts = []
    for i, c in enumerate(L["shots"]):
        o = os.path.join(work, f"c{i:02d}.mp4")
        ff(["-ss", f"{c['ss']:.3f}", "-t", f"{c['dur']:.3f}", "-i", os.path.join(plan["render"], c["shot"] + ".mp4"), "-vf", VF, "-an"] + ENC + [o])
        cuts.append(o)
    lst = os.path.join(work, "concat.txt")
    with open(lst, "w", encoding="utf-8") as f:
        f.write("".join("file '" + s.replace("\\", "/") + "'\n" for s in cuts))
    joined = os.path.join(work, "joined.mp4")
    ff(["-f", "concat", "-safe", "0", "-i", lst, "-c", "copy", joined])
    total = dur(joined)
    # seamless: the loop's last xd seconds dissolve into its first xd seconds, and the loop starts after them
    seam = os.path.join(work, "seam.mp4")
    ff(["-i", joined, "-filter_complex",
        f"[0:v]split[a][b];[a]trim={xd:.3f}:{total:.3f},setpts=PTS-STARTPTS[body];[b]trim=0:{xd:.3f},setpts=PTS-STARTPTS[head];"
        f"[body][head]xfade=transition=fade:duration={xd:.3f}:offset={total - 2 * xd:.3f}[v]", "-map", "[v]", "-an"] + ENC + [seam])
    mp4 = os.path.join(out, "sitepulse-720.mp4"); webm = os.path.join(out, "sitepulse-720.webm")
    ff(["-i", seam, "-vf", "scale=1280:720:flags=lanczos", "-c:v", "libx264", "-preset", "slow", "-crf", "27", "-pix_fmt", "yuv420p",
        "-movflags", "+faststart", "-an", mp4])
    ff(["-i", seam, "-vf", "scale=1280:720:flags=lanczos", "-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "38", "-row-mt", "1", "-an", webm])
    p = L.get("poster")
    if p:
        ff(["-ss", f"{p['t']:.3f}", "-i", os.path.join(plan["render"], p["shot"] + ".mp4"), "-frames:v", "1",
            "-vf", "scale=1280:720:flags=lanczos", "-q:v", "3", os.path.join(out, "sitepulse-poster.jpg")])
    ff(["-i", seam, "-vf", "fps=10,scale=720:-2:flags=lanczos", "-c:v", "libwebp", "-lossless", "0", "-q:v", "55",
        "-compression_level", "6", "-loop", "0", "-an", os.path.join(out, "sitepulse-loop.webp")])
    print(f"loop: {mp4} ({dur(mp4):.1f} s)")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("mode", choices=["film", "loop"])
    ap.add_argument("--plan", required=True)
    ap.add_argument("--out", required=True)
    a = ap.parse_args()
    plan = json.load(open(a.plan, encoding="utf-8"))
    (film if a.mode == "film" else loop)(plan, a.out)


if __name__ == "__main__":
    main()
