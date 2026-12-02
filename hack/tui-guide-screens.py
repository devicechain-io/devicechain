#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Render the install terminal UI's screens for the docs, from its own golden files.

    hack/tui-guide-screens.py           # (re)write docs/static/img/install-terminal-ui/*.svg
    hack/tui-guide-screens.py --check   # write nothing; exit 1 if any image is out of date

WHY GOLDENS. The screens on docs/docs/deployment/install-terminal-ui.md must be the real
screens, not mockups. The terminal UI's tests already render every screen from the real
code, at fixed sizes and capability levels, and CI fails when a screen changes without its
golden being updated (backend/cli/internal/installtui/testdata, .../result/testdata and
.../brand/testdata). This script only turns those ANSI goldens into SVG images: each cell
of the 100x30 truecolor (L4) golden becomes one cell of the image, with its colour, bold,
dim and inverse attributes. It invents nothing, so an image is exactly as current as the
golden it came from. After a screen's golden changes, run it again and commit the result;
--check says when that is needed.

The goldens use fixture values (instance names, versions, paths), so the images do too.

Standard library only.
"""

from __future__ import annotations

import argparse
import html
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TUI = ROOT / "backend" / "cli" / "internal" / "installtui"
OUT = ROOT / "docs" / "static" / "img" / "install-terminal-ui"

# (golden, image name, accessible title). Every golden is the 100x30 truecolor rendering.
SCREENS = [
    ("brand/testdata/splash-l4-100x30.ansi", "splash", "Splash screen with the DeviceChain mark"),
    ("testdata/prerun/welcome-kind/L4-100x30.ansi", "welcome", "Welcome screen"),
    ("testdata/prerun/preflight-fail/L4-100x30.ansi", "preflight-fail", "Preflight screen with two failing checks"),
    ("testdata/prerun/choices-kind/L4-100x30.ansi", "choices", "Cluster choices screen"),
    ("testdata/prerun/drawer/L4-100x30.ansi", "advanced", "Advanced settings drawer"),
    ("testdata/prerun/review-context-template/L4-100x30.ansi", "review-template",
     "Review screen with a masked credential in the equivalent command"),
    ("testdata/prerun/review-confirm/L4-100x30.ansi", "review-confirm", "Review screen asking to confirm with y"),
    ("testdata/progress/applying/L4-100x30.ansi", "progress", "Progress screen with the log pane open"),
    ("testdata/progress/stopping/L4-100x30.ansi", "stopping", "Progress screen after Ctrl+C"),
    ("result/testdata/succeeded/L4-100x30.ansi", "success", "Install succeeded screen"),
    ("result/testdata/failed/L4-100x30.ansi", "failure", "Install failed screen"),
    ("testdata/bootstrap/instance/L4-100x30.ansi", "bootstrap-instance", "Bootstrap instance choices screen"),
    ("testdata/bootstrap/escrow/L4-100x30.ansi", "bootstrap-escrow", "Bootstrap root-key escrow screen"),
    ("testdata/bootstrap/receipt/L4-100x30.ansi", "bootstrap-receipt", "Bootstrap escrow receipt screen"),
    ("testdata/bootstrap/success/L4-100x30.ansi", "bootstrap-success", "Bootstrap instance ready screen"),
    ("testdata/setup/handover/L4-100x30.ansi", "setup-handover", "Setup hand-over screen between the two stages"),
]

# A dark terminal: the goldens' colours were chosen for one.
BG = "#0f1720"
FG = "#d5dde5"
CELL_W = 8.4
CELL_H = 18  # even, so a half block's edge falls on a whole unit
FONT = 14
PAD = 12
COLS = 100
FONT_FAMILY = "ui-monospace, SFMono-Regular, Menlo, Consolas, 'DejaVu Sans Mono', 'Liberation Mono', monospace"

_GO_ESC = re.compile(r"\\(x[0-9a-fA-F]{2}|u[0-9a-fA-F]{4}|U[0-9a-fA-F]{8}|[abfnrtv\\\"'])")
_SIMPLE = {"a": "\a", "b": "\b", "f": "\f", "n": "\n", "r": "\r", "t": "\t", "v": "\v",
           "\\": "\\", '"': '"', "'": "'"}


def go_unquote(line: str) -> str:
    """The inverse of the goldens' per-line strconv.Quote (without its outer quotes)."""
    def sub(m: re.Match) -> str:
        e = m.group(1)
        if e[0] in "xuU":
            return chr(int(e[1:], 16))
        return _SIMPLE[e]
    return _GO_ESC.sub(sub, line)


def load(path: Path) -> list[str]:
    text = path.read_text(encoding="utf-8").replace("\r\n", "\n")
    lines = text.split("\n")
    while lines and lines[-1] == "":
        lines.pop()
    # Most goldens hold each line Go-quoted (an escape reads \x1b); the splash's hold raw bytes.
    if "\x1b" not in text:
        lines = [go_unquote(line) for line in lines]
    return lines


_SGR = re.compile(r"\x1b\[([0-9;]*)m")


class Style:
    __slots__ = ("fg", "bg", "bold", "dim", "inverse")

    def __init__(self):
        self.fg = self.bg = None
        self.bold = self.dim = self.inverse = False

    def key(self):
        return (self.fg, self.bg, self.bold, self.dim, self.inverse)

    def apply(self, params: str) -> None:
        codes = [int(p) if p else 0 for p in params.split(";")] if params else [0]
        i = 0
        while i < len(codes):
            c = codes[i]
            if c == 0:
                self.__init__()
            elif c == 1:
                self.bold = True
            elif c == 2:
                self.dim = True
            elif c == 7:
                self.inverse = True
            elif c == 22:
                self.bold = self.dim = False
            elif c == 27:
                self.inverse = False
            elif c == 39:
                self.fg = None
            elif c == 49:
                self.bg = None
            elif c in (38, 48) and i + 4 < len(codes) and codes[i + 1] == 2:
                rgb = "#%02x%02x%02x" % tuple(codes[i + 2:i + 5])
                if c == 38:
                    self.fg = rgb
                else:
                    self.bg = rgb
                i += 4
            else:
                raise SystemExit(f"unsupported SGR code {c} in {params!r}")
            i += 1


def cells(line: str) -> list[tuple[str, tuple]]:
    """One (character, style) per terminal cell."""
    out, style, pos = [], Style(), 0
    for m in _SGR.finditer(line):
        out.extend((ch, style.key()) for ch in line[pos:m.start()])
        style.apply(m.group(1))
        pos = m.end()
    out.extend((ch, style.key()) for ch in line[pos:])
    if any(ch == "\x1b" for ch, _ in out):
        raise SystemExit("unsupported escape sequence in a golden line")
    return out


def colours(key) -> tuple[str, str | None, bool, bool]:
    fg, bg, bold, dim, inverse = key
    fg = fg or FG
    if inverse:
        fg, bg = (bg or BG), fg
    return fg, bg, bold, dim


BLOCKS = {"█": (0.0, 1.0), "▀": (0.0, 0.5), "▄": (0.5, 1.0)}


def render(lines: list[str], title: str) -> str:
    grid = [cells(line) for line in lines]
    # Every golden is 100 columns wide; the splash's trims its trailing blank cells, so it is
    # padded back out to keep its centring. Rows below the last drawn one are left off.
    cols = max([COLS] + [len(row) for row in grid])
    rows = len(grid)
    width = round(cols * CELL_W + 2 * PAD, 1)
    height = rows * CELL_H + 2 * PAD
    out = [
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {width} {height}" '
        f'width="{width}" height="{height}" role="img" aria-labelledby="t">',
        f"<title id=\"t\">{html.escape(title)}</title>",
        f'<rect width="100%" height="100%" rx="6" fill="{BG}"/>',
        f'<g font-family="{html.escape(FONT_FAMILY, quote=True)}" font-size="{FONT}" '
        f'xml:space="preserve">',
    ]
    for r, row in enumerate(grid):
        y0 = PAD + r * CELL_H
        # Backgrounds and block glyphs are drawn as rectangles, merged along the row, so
        # they tile without seams.
        rects = []  # (first column, columns, top, bottom, fill, dim)
        for c, (ch, key) in enumerate(row):
            fg, bg, _, dim = colours(key)
            if bg:
                rects.append((c, 1, 0.0, 1.0, bg, False))
            if ch in BLOCKS:
                top, bottom = BLOCKS[ch]
                rects.append((c, 1, top, bottom, fg, dim))
            elif ch == "│":  # a font's vertical rule rarely spans the whole line height
                op = ' opacity="0.6"' if dim else ""
                out.append(f'<rect x="{round(PAD + c * CELL_W + CELL_W / 2 - 0.6, 2)}" y="{y0}" width="1.2" '
                           f'height="{CELL_H}" fill="{fg}"{op}/>')
        rects.sort(key=lambda t: (t[2], t[3], t[4], t[5], t[0]))
        merged = []
        for rc in rects:
            last = merged[-1] if merged else None
            if last and last[2:] == rc[2:] and last[0] + last[1] == rc[0]:
                merged[-1] = (last[0], last[1] + 1) + last[2:]
            else:
                merged.append(rc)
        # Full-height fills first, so a half block's colour lands on its background.
        merged.sort(key=lambda t: (t[3] - t[2] < 1.0, t[0]))
        for c, n, top, bottom, fill, dim in merged:
            op = ' opacity="0.6"' if dim else ""
            out.append(f'<rect x="{round(PAD + c * CELL_W, 2)}" y="{round(y0 + top * CELL_H, 2)}" '
                       f'width="{round(n * CELL_W, 2)}" height="{round((bottom - top) * CELL_H, 2)}" '
                       f'fill="{fill}"{op}/>')
        # Text: every word is pinned to its first column and fitted to its cell count, so
        # the grid holds whatever monospace font the reader has.
        c = 0
        while c < len(row):
            ch, key = row[c]
            if ch in " │" or ch in BLOCKS:
                c += 1
                continue
            start = c
            while c < len(row) and row[c][1] == key and row[c][0] not in " │" and row[c][0] not in BLOCKS:
                c += 1
            text = "".join(ch for ch, _ in row[start:c])
            fg, _, bold, dim = colours(key)
            attrs = f'fill="{fg}"'
            if bold:
                attrs += ' font-weight="bold"'
            if dim:
                attrs += ' opacity="0.6"'
            x = round(PAD + start * CELL_W, 2)
            y = round(y0 + CELL_H * 0.76, 2)
            fit = ""
            if c - start > 1:
                fit = f' textLength="{round((c - start) * CELL_W, 2)}" lengthAdjust="spacingAndGlyphs"'
            out.append(f'<text x="{x}" y="{y}" {attrs}{fit}>{html.escape(text, quote=False)}</text>')
    out.append("</g></svg>")
    return "\n".join(out) + "\n"


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--check", action="store_true", help="write nothing; exit 1 if an image is out of date")
    args = ap.parse_args()
    stale = []
    if not args.check:
        OUT.mkdir(parents=True, exist_ok=True)
    expected = set()
    for golden, name, title in SCREENS:
        src = TUI / golden
        if not src.is_file():
            print(f"missing golden: {src.relative_to(ROOT)}", file=sys.stderr)
            return 1
        svg = render(load(src), title)
        dst = OUT / f"{name}.svg"
        expected.add(dst.name)
        current = dst.read_text(encoding="utf-8") if dst.is_file() else None
        if current == svg:
            continue
        if args.check:
            stale.append(dst.name)
        else:
            dst.write_bytes(svg.encode("utf-8"))
            print(f"wrote {dst.relative_to(ROOT).as_posix()}")
    extra = sorted(p.name for p in OUT.glob("*.svg") if p.name not in expected) if OUT.is_dir() else []
    if args.check:
        for name in stale:
            print(f"out of date: {name} (run hack/tui-guide-screens.py)", file=sys.stderr)
        for name in extra:
            print(f"no golden renders {name}: remove it or add it to SCREENS", file=sys.stderr)
        return 1 if stale or extra else 0
    for name in extra:
        print(f"note: {name} is not rendered by this script", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
