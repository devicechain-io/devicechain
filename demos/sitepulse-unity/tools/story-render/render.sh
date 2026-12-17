#!/bin/bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# render.sh <shots.json> <recording dir (Windows path)> <out dir>: render a story shot file offline with the built player, encode one
# mp4 per shot and the joined cut, then run the frame checks (frame counts, black and frozen stretches, on-screen text audit, HUD text fit, contact sheet).
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
P="$(cd "$HERE/../.." && pwd)"
shots="$1"; rec="$2"; out="$3"
rm -rf "$out"; mkdir -p "$out"
"$P/Build/Sitepulse.exe" -screen-width 1920 -screen-height 1080 -screen-fullscreen 0 \
  -sitepulse-render "$(cygpath -w "$shots")" -sitepulse-replay "$rec" -sitepulse-out "$(cygpath -w "$out")" \
  -logFile "$(cygpath -w "$out")\player.log"
echo "player exit $?"
grep -a "\[sitepulse\]" "$out/player.log" | grep -a -E "render: (complete|story text)|cannot|refus|FAIL" | sed -n '1,20p'
list="$out/concat.txt"; : > "$list"
for d in $(python -c "import json,sys;print(' '.join(s['name'] for s in json.load(open(sys.argv[1],encoding='utf-8'))['shots']))" "$shots"); do
  ffmpeg -nostdin -loglevel error -y -framerate 30 -i "$out/$d/frame_%06d.png" -c:v libx264 -pix_fmt yuv420p -crf 18 "$out/$d.mp4"
  echo "file '$d.mp4'" >> "$list"
done
(cd "$out" && ffmpeg -nostdin -loglevel error -y -f concat -safe 0 -i concat.txt -c copy -movflags +faststart cut.mp4)
python "$HERE/framecheck.py" "$shots" "$out"
