#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# render-take.sh -- turns the RECORDED runs (A, B and, optionally, the rule-disabled control) into the Towerpulse cut and the website loop, from Git Bash on Windows.
#
#   render-take.sh plan   --run-a DIR --run-b DIR [--control DIR]   writes tools/take/take-plan.json from what the recordings say happened
#   render-take.sh plan   --loop --run-a DIR [--weaker]          writes tools/take/take-loop.json, the website loop's story plan, from run A alone
#   render-take.sh render --run-a DIR [--run-b DIR] [--control DIR]  replays each run the plan has shots for through the player's frame renderer and encodes
#                                                            every shot to an mp4 (a run the plan has no shot for is not rendered, and is refused if passed)
#   render-take.sh owner  --stills DIR                       the annex owner's part (10 s) from console_stills.py's PNGs: the annex board with data, then devices, then alarms
#   render-take.sh cut    [--owner-clip FILE]                joins the shots (and the console's part, if there is one) into the 90-second cut
#   render-take.sh loop                                      the 25-second website loop, as mp4 and webp: a story plan ("look": "story", take-loop.json)
#                                                            is the loop itself, its shots joined in order; a classic plan is cut into the old five pieces
#   render-take.sh sheet                                     a contact sheet of sampled frames, one row per shot
#
# Everything is written under Build/take/ (ignored by git): frames/ (deleted after each shot is encoded, only the sampled frames stay in samples/),
# shots/<id>.mp4, towerpulse-cut.mp4, towerpulse-loop.mp4, towerpulse-loop.webp, contact-sheet.jpg. A story render also keeps samples/<id>/hud.ndjson,
# what the HUD drew on every frame, which frame_check.py reads.
#
# --control DIR is the rule-disabled run's recording (acceptance.sh rule-disabled): the plan gains a `control` shot (the room overheats, no alarm, no
# command) and `render` films it like the other runs. A plan that has a control shot cannot be rendered without --control, and the reverse is refused too.
#
# The player is Build/Towerpulse.exe, started once per run with -tp-replay (the recording), -tp-render (the plan), -tp-run A|B|control and -tp-out. There is no
# platform and no network: a take is rendered from what a run recorded, the HUD says REPLAY and the run's id, and every shot whose clock jumps says so.
# Needs ffmpeg and python on PATH. 1920x1080, 30 fps, H.264 yuv420p, no audio. The loop is sized like the Sitepulse one (720x406, 10 fps webp).

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT="$(cd "$HERE/../.." && pwd)"
PLAYER="$PROJECT/Build/Towerpulse.exe"
OUT="${TAKE_OUT:-$PROJECT/Build/take}"
PLAN="$HERE/take-plan.json"
FPS=30
WIDTH=1920
HEIGHT=1080
SAMPLE_EVERY_S=1

log() { printf '[take] %s\n' "$*" >&2; }
die() { log "ERROR: $*"; exit 1; }
win() { cygpath -ma "$1"; }
need() { command -v "$1" >/dev/null 2>&1 || die "'$1' is required on PATH"; }

cmd="${1:-}"
[ -n "$cmd" ] || { sed -n '2,/^set -euo/p' "${BASH_SOURCE[0]}" | sed '$d' | sed 's/^# \{0,1\}//'; exit 2; }
shift
RUN_A="" RUN_B="" RUN_C="" OWNER_CLIP="" STILLS="" LOOP_PLAN="" WEAKER="" PLAN_SET=""
while [ $# -gt 0 ]; do
	case "$1" in
	--loop) LOOP_PLAN=1 ;;
	--weaker) WEAKER=1 ;;
	--run-a) RUN_A="${2:?--run-a needs a recording directory}"; shift ;;
	--run-b) RUN_B="${2:?--run-b needs a recording directory}"; shift ;;
	--control) RUN_C="${2:?--control needs a recording directory}"; shift ;;
	--owner-clip) OWNER_CLIP="${2:?--owner-clip needs a file}"; shift ;;
	--stills) STILLS="${2:?--stills needs a directory}"; shift ;;
	--out) OUT="${2:?--out needs a directory}"; shift ;;
	--plan) PLAN="${2:?--plan needs a file}"; PLAN_SET=1; shift ;;
	*) die "unknown argument $1" ;;
	esac
	shift
done

PY="$(command -v python3 || command -v python)" || die "python is required"
# plan --loop writes the loop's own plan unless --plan names another file
if [ -n "$LOOP_PLAN" ] && [ -z "$PLAN_SET" ]; then PLAN="$HERE/take-loop.json"; fi

cmd_plan() {
	if [ -n "$LOOP_PLAN" ]; then
		[ -d "$RUN_A" ] || die "--run-a must be a recording directory"
		[ -z "$RUN_B$RUN_C" ] || die "the loop is cut from run A alone: --run-b and --control belong to the 90-second cut"
		"$PY" -I "$HERE/take_plan.py" --loop --run-a "$RUN_A" --out "$PLAN" ${WEAKER:+--weaker}
		return
	fi
	[ -z "$WEAKER" ] || die "--weaker belongs to plan --loop"
	[ -d "$RUN_A" ] && [ -d "$RUN_B" ] || die "--run-a and --run-b must be recording directories"
	if [ -n "$RUN_C" ]; then
		[ -d "$RUN_C" ] || die "--control must be a recording directory"
		"$PY" -I "$HERE/take_plan.py" --run-a "$RUN_A" --run-b "$RUN_B" --control "$RUN_C" --out "$PLAN"
	else
		"$PY" -I "$HERE/take_plan.py" --run-a "$RUN_A" --run-b "$RUN_B" --out "$PLAN"
	fi
}

plan_shots() { # plan_shots <run>: the shot ids of a run in show order
	"$PY" -I -c 'import json,sys; [print(s["id"]) for s in json.load(open(sys.argv[1], encoding="utf-8"))["shots"] if s["run"]==sys.argv[2]]' "$PLAN" "$1" | tr -d '\015'
}

plan_look() { # the plan's look: story or classic
	"$PY" -I -c 'import json,sys; print(json.load(open(sys.argv[1], encoding="utf-8")).get("look", "classic"))' "$PLAN" | tr -d '\015'
}

all_shots() { # every shot id in show order
	"$PY" -I -c 'import json,sys; [print(s["id"]) for s in json.load(open(sys.argv[1], encoding="utf-8"))["shots"]]' "$PLAN" | tr -d '\015'
}

encode_shot() { # encode_shot <frames dir> <out mp4>
	ffmpeg -nostdin -loglevel error -y -framerate "$FPS" -i "$1/frame_%06d.jpg" -c:v libx264 -pix_fmt yuv420p -crf 17 -movflags +faststart "$2"
}

render_run() { # render_run <A|B|control> <recording dir>
	local run="$1" rec="$2" frames="$OUT/frames/$1"
	[ -d "$rec" ] || die "$rec is not a recording directory"
	rm -rf "$frames"
	mkdir -p "$frames" "$OUT/shots" "$OUT/samples"
	log "rendering run $run from $(basename "$rec")"
	"$PLAYER" -force-d3d11 -screen-width "$WIDTH" -screen-height "$HEIGHT" -screen-fullscreen 0 -tp-replay "$(win "$rec")" -tp-render "$(win "$PLAN")" -tp-run "$run" \
		-tp-out "$(win "$frames")" -tp-fps "$FPS" -logFile "$(win "$OUT/render-$run.log")" || die "the player failed rendering run $run (see $OUT/render-$run.log)"
	[ -f "$frames/render.json" ] || die "the render left no render.json: it did not finish"
	local id n
	while IFS= read -r id; do
		[ -f "$frames/$id/frame_000001.jpg" ] || die "shot $id has no frames"
		n="$(find "$frames/$id" -maxdepth 1 -name 'frame_*.jpg' | wc -l)"
		log "shot $id: $n frames"
		# keep one frame a second (and the last) for the frame check and the contact sheet, then encode, then drop the frames; an earlier render's samples
		# of the same shot go first, or the check would read them too
		rm -rf "${OUT:?}/samples/${id:?}"
		mkdir -p "$OUT/samples/$id"
		[ ! -f "$frames/$id/hud.ndjson" ] || cp "$frames/$id/hud.ndjson" "$OUT/samples/$id/"
		local i=1
		while [ "$i" -le "$n" ]; do
			cp "$frames/$id/$(printf 'frame_%06d.jpg' "$i")" "$OUT/samples/$id/"
			i=$((i + FPS * SAMPLE_EVERY_S))
		done
		cp "$frames/$id/$(printf 'frame_%06d.jpg' "$n")" "$OUT/samples/$id/"
		encode_shot "$frames/$id" "$OUT/shots/$id.mp4"
		rm -rf "${frames:?}/${id:?}"
	done < <(plan_shots "$run")
}

cmd_render() {
	[ -f "$PLAYER" ] || die "no player at $PLAYER: build it first"
	[ -f "$PLAN" ] || die "no plan at $PLAN: run '$0 plan' first"
	need ffmpeg
	# the plan and the arguments must agree about every run: a run's shots with no recording, or a recording the plan has no shot for, is a mistake.
	# Only the runs the plan uses are rendered (the loop is run A alone; the player refuses a run it has no shot for).
	local run rec n rendered=0
	for run in A B control; do
		case "$run" in A) rec="$RUN_A" ;; B) rec="$RUN_B" ;; control) rec="$RUN_C" ;; esac
		n="$(plan_shots "$run" | wc -l)"
		if [ "$n" -gt 0 ] && [ -z "$rec" ]; then die "the plan has shots from run $run: pass its recording (--run-a, --run-b or --control)"; fi
		if [ "$n" -eq 0 ] && [ -n "$rec" ]; then die "a recording was given for run $run but the plan has no shot from it: re-run '$0 plan' with the runs it should use"; fi
	done
	for run in A B control; do
		case "$run" in A) rec="$RUN_A" ;; B) rec="$RUN_B" ;; control) rec="$RUN_C" ;; esac
		[ -n "$rec" ] || continue
		render_run "$run" "$rec"
		rendered=$((rendered + 1))
	done
	[ "$rendered" -gt 0 ] || die "the plan has no shot from any run"
	log "done: $(find "$OUT/shots" -name "*.mp4" | wc -l) shot clips in $OUT/shots"
}

cmd_cut() {
	need ffmpeg
	local list="$OUT/cut.txt" id
	: >"$list"
	# show order is the plan's order; the console's part sits in the plan's gap, between the last chiller shot and the pull-back
	while IFS= read -r id; do
		if [ "$id" = pull-back ] && [ -n "$OWNER_CLIP" ]; then printf "file '%s'\n" "$(win "$OWNER_CLIP")" >>"$list"; fi
		[ -f "$OUT/shots/$id.mp4" ] || die "no clip for shot $id: render first"
		printf "file '%s'\n" "$(win "$OUT/shots/$id.mp4")" >>"$list"
	done < <("$PY" -I -c 'import json,sys; [print(s["id"]) for s in json.load(open(sys.argv[1]))["shots"]]' "$PLAN" | tr -d '\015')
	ffmpeg -nostdin -loglevel error -y -f concat -safe 0 -i "$list" -c:v libx264 -pix_fmt yuv420p -crf 18 -r "$FPS" -movflags +faststart "$OUT/towerpulse-cut.mp4"
	log "cut: $(ffprobe -v error -show_entries format=duration -of csv=p=0 "$OUT/towerpulse-cut.mp4") s -> $OUT/towerpulse-cut.mp4"
}

cmd_owner() {
	need ffmpeg
	[ -f "$STILLS/annex-owner-board.png" ] && [ -f "$STILLS/annex-owner-devices.png" ] && [ -f "$STILLS/annex-owner-alarms.png" ] || die "--stills must hold annex-owner-board.png, annex-owner-devices.png and annex-owner-alarms.png (tools/console_stills.py)"
	local font="C\:/Windows/Fonts/segoeuib.ttf" cap pan
	cap="Console capture  -  the annex owner sees seven of thirty-one devices, only the annex alarm"
	# the board is a tall image (1920x2320): a 1080-high window drifts down it for 5 s, from just under the page header (the owner is a viewer; nothing to edit is shown) to the bottom
	pan="crop=w=1920:h=1080:x=0:y='140+(ih-1080-140)*min(t/5\,1)'"
	ffmpeg -nostdin -loglevel error -y -loop 1 -t 5 -framerate "$FPS" -i "$STILLS/annex-owner-board.png" -loop 1 -t 2.5 -framerate "$FPS" -i "$STILLS/annex-owner-devices.png" -loop 1 -t 2.5 -framerate "$FPS" -i "$STILLS/annex-owner-alarms.png" -filter_complex 		"[0:v]${pan}[b];[b][1:v][2:v]concat=n=3:v=1:a=0,scale=$WIDTH:$HEIGHT,format=yuv420p,drawbox=x=0:y=ih-110:w=iw:h=110:color=0x101820@0.92:t=fill,drawtext=fontfile='$font':text='$cap':fontcolor=white:fontsize=34:x=40:y=h-72,fade=t=in:st=0:d=0.3,fade=t=out:st=9.7:d=0.3[v]" -map "[v]" -c:v libx264 -pix_fmt yuv420p -crf 17 -r "$FPS" "$OUT/owner.mp4"
	log "owner clip -> $OUT/owner.mp4"
	# four frames for the contact sheet, kept apart from the plan's shots (the frame check reads only those)
	rm -rf "$OUT/owner-samples"
	mkdir -p "$OUT/owner-samples"
	local t k=0
	for t in 1 3.5 6 8.5; do
		ffmpeg -nostdin -loglevel error -y -ss "$t" -i "$OUT/owner.mp4" -frames:v 1 -q:v 3 "$OUT/owner-samples/frame_$k.jpg"
		k=$((k + 1))
	done
}

# The loop: five pieces of the SAME footage that run forward in each recorded run, opening and closing on the wide campus, and a half-second
# cross-dissolve at the loop point. Pieces are (shot, start s, length s).
LOOP_PIECES=("establish 0 4" "hot-room-alarm 1 6" "hot-room-cools 12 6" "chiller-silent 0 6" "pull-back 0 3.5")

cmd_loop() {
	need ffmpeg
	local parts=() pieces=() p id ss len i=0 f
	# a story plan IS the loop: its shots, whole, in order. A classic plan is cut into the old pieces.
	if [ "$(plan_look)" = story ]; then
		while IFS= read -r id; do pieces+=("$id 0 $("$PY" -I -c 'import json,sys; print([s["durationS"] for s in json.load(open(sys.argv[1], encoding="utf-8"))["shots"] if s["id"]==sys.argv[2]][0])' "$PLAN" "$id" | tr -d '\015')"); done < <(all_shots)
	else
		pieces=("${LOOP_PIECES[@]}")
	fi
	[ "${#pieces[@]}" -gt 0 ] || die "the plan has no shot to loop"
	# a failed earlier run leaves its list behind: start this one empty, or its lines are joined in again
	: >"$OUT/loop.txt.new"
	for p in "${pieces[@]}"; do
		read -r id ss len <<<"$p"
		[ -f "$OUT/shots/$id.mp4" ] || die "no clip for shot $id: render first"
		f="$OUT/loop-part-$i.mp4"
		ffmpeg -nostdin -loglevel error -y -ss "$ss" -t "$len" -i "$OUT/shots/$id.mp4" -c:v libx264 -pix_fmt yuv420p -crf 17 -r "$FPS" "$f"
		printf "file '%s'\n" "$(win "$f")" >>"$OUT/loop.txt.new"
		parts+=("$f")
		i=$((i + 1))
	done
	mv "$OUT/loop.txt.new" "$OUT/loop.txt"
	ffmpeg -nostdin -loglevel error -y -f concat -safe 0 -i "$OUT/loop.txt" -c:v libx264 -pix_fmt yuv420p -crf 17 -r "$FPS" "$OUT/loop-full.mp4"
	local total
	total="$(ffprobe -v error -show_entries format=duration -of csv=p=0 "$OUT/loop-full.mp4")"
	local xf=0.5
	# body = everything between the first and the last half second; blend = the last half second dissolving into the first; loop = body then blend
	ffmpeg -nostdin -loglevel error -y -i "$OUT/loop-full.mp4" -filter_complex \
		"[0:v]trim=start=$xf:end=$(awk "BEGIN{print $total-$xf}"),setpts=PTS-STARTPTS[body];\
[0:v]trim=start=$(awk "BEGIN{print $total-$xf}"),setpts=PTS-STARTPTS[tail];\
[0:v]trim=end=$xf,setpts=PTS-STARTPTS[head];\
[tail][head]xfade=transition=fade:duration=$xf:offset=0[blend];\
[body][blend]concat=n=2:v=1:a=0[v]" -map "[v]" -c:v libx264 -pix_fmt yuv420p -crf 17 -r "$FPS" -movflags +faststart "$OUT/towerpulse-loop.mp4"
	# the website image: the Sitepulse loop's size, 720 wide at 10 fps
	local q="${WEBP_Q:-45}"
	ffmpeg -nostdin -loglevel error -y -i "$OUT/towerpulse-loop.mp4" -vf "fps=10,scale=720:-2:flags=lanczos" -c:v libwebp -lossless 0 -q:v "$q" -compression_level 6 -loop 0 -an "$OUT/towerpulse-loop.webp"
	rm -f "$OUT"/loop-part-*.mp4 "$OUT/loop-full.mp4"
	log "loop: $(ffprobe -v error -show_entries format=duration -of csv=p=0 "$OUT/towerpulse-loop.mp4") s; webp $(stat -c %s "$OUT/towerpulse-loop.webp") bytes (q $q)"
}

cmd_sheet() {
	need ffmpeg
	local id
	# a row per shot: its sampled frames at the start, middle and end, scaled down, tiled into one image
	local list="$OUT/sheet.txt"
	: >"$list"
	while IFS= read -r id; do
		local frames=("$OUT/samples/$id"/frame_*.jpg)
		local n=${#frames[@]}
		[ "$n" -gt 0 ] || continue
		for k in 0 $((n / 3)) $((2 * n / 3)) $((n - 1)); do printf "file '%s'\nduration 1\n" "$(win "${frames[$k]}")" >>"$list"; done
	done < <("$PY" -I -c 'import json,sys; [print(s["id"]) for s in json.load(open(sys.argv[1]))["shots"]]' "$PLAN" | tr -d '\015')
	# the console's part, if it has been cut: one more row
	if [ -f "$OUT/owner-samples/frame_0.jpg" ]; then
		for k in 0 1 2 3; do printf "file '%s'
duration 1
" "$(win "$OUT/owner-samples/frame_$k.jpg")" >>"$list"; done
	fi
	# one row per shot, plus the console's part (the plan has 8 shots, 9 with the control run)
	local rows
	rows="$("$PY" -I -c 'import json,sys; print(len(json.load(open(sys.argv[1]))["shots"]) + (1 if sys.argv[2] == "1" else 0))' "$PLAN" "$([ -f "$OUT/owner-samples/frame_0.jpg" ] && echo 1 || echo 0)" | tr -d '\015')"
	ffmpeg -nostdin -loglevel error -y -f concat -safe 0 -i "$list" -vf "fps=1,scale=480:-2,tile=4x${rows}:padding=4:margin=4:color=0x20242c" -frames:v 1 -q:v 3 "$OUT/contact-sheet.jpg"
	log "contact sheet -> $OUT/contact-sheet.jpg"
}

case "$cmd" in
plan) cmd_plan ;;
render) cmd_render ;;
cut) cmd_cut ;;
loop) cmd_loop ;;
owner) cmd_owner ;;
sheet) cmd_sheet ;;
*) die "unknown command $cmd (plan, render, owner, cut, loop, sheet)" ;;
esac
