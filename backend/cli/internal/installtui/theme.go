// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package installtui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/devicechain-io/dcctl/internal/installtui/result"
	"github.com/devicechain-io/dcctl/internal/installtui/terminal"
)

// glyphs is the character set for one rung of the capability ladder. The frame, dot,
// focus and ellipsis characters are the shared result theme's (result.NewTheme); the
// bar, wait-line and disclosure characters are the progress screen's own.
type glyphs struct {
	full, empty, wait, marker string
	tl, tr, bl, br, h, v      string
	teeL, teeR                string
	collapsed, expanded       string
	focus                     string
	ellipsis, dot             string
}

// The progress-only characters: the stage bar, its wait line and moving marker, and the
// disclosure triangles. Nothing else draws them, so the shared theme has no such field.
type barGlyphs struct{ full, empty, wait, marker, collapsed, expanded string }

var unicodeBar = barGlyphs{full: "█", empty: "░", wait: "─", marker: "█", collapsed: "▸", expanded: "▾"}

var asciiBar = barGlyphs{full: "#", empty: ".", wait: "-", marker: "#", collapsed: ">", expanded: "v"}

// theme is how the screen draws at one capability level. Every state is a WORD; colour
// only repeats what the word says, so L1 (NO_COLOR) loses nothing.
//
//	L4 truecolor + Unicode: brand colours, moving marker for indeterminate work
//	L3 256 colours + Unicode: the nearest 256 colours, moving marker
//	L2 16 colours or uncertain Unicode: ASCII, words and borders only, static "working"
//	L1 NO_COLOR: monochrome, static "working"
//
// The palette, the colour profile per level and the ASCII/Unicode choice are the shared
// result theme's: this type adds only what the progress screen alone needs (motion and
// the bar glyphs), so the two cannot drift.
type theme struct {
	g       glyphs
	animate bool
	ok      lipgloss.Style
	warn    lipgloss.Style
	fail    lipgloss.Style
	acc     lipgloss.Style
	dim     lipgloss.Style
	bold    lipgloss.Style
}

func newTheme(caps terminal.Capabilities) theme {
	rt := result.NewTheme(caps)
	bar := asciiBar
	if rt.Unicode {
		bar = unicodeBar
	}
	g := rt.Glyphs
	return theme{
		g: glyphs{
			full: bar.full, empty: bar.empty, wait: bar.wait, marker: bar.marker,
			collapsed: bar.collapsed, expanded: bar.expanded,
			tl: g.TL, tr: g.TR, bl: g.BL, br: g.BR, h: g.H, v: g.V, teeL: g.TeeL, teeR: g.TeeR,
			focus: g.Focus, ellipsis: g.Ellipsis, dot: g.Dot,
		},
		// Motion is progress-only: the moving marker needs colour (L3 and up), and
		// nothing below that moves.
		animate: caps.Level == terminal.L4 || caps.Level == terminal.L3,
		ok:      rt.OK, warn: rt.Warn, fail: rt.Fail, acc: rt.Accent, dim: rt.Dim, bold: rt.Bold,
	}
}

// unicode reports whether t draws Unicode characters.
func (t theme) unicode() bool { return t.g.full == unicodeBar.full }

// plain is t with every style removed and the same glyphs and motion: what a line
// drawn in t says, as text, for the composed-line check (see line).
func (t theme) plain() theme {
	p := lipgloss.NewStyle()
	t.ok, t.warn, t.fail, t.acc, t.dim, t.bold = p, p, p, p, p, p
	return t
}

// paint styles s, and leaves an empty string empty: no escape pair around nothing.
func paint(st lipgloss.Style, s string) string {
	if s == "" {
		return ""
	}
	return st.Render(s)
}

// width is a string's display width in cells.
func width(s string) int { return lipgloss.Width(s) }

// truncate cuts plain text to w cells, marking the cut. It is for text that has not
// been styled yet; styling happens after.
func truncate(s string, w int, ellipsis string) string {
	if w <= 0 {
		return ""
	}
	if width(s) <= w {
		return s
	}
	ew := width(ellipsis)
	if ew >= w {
		ellipsis, ew = "", 0
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := width(string(r))
		if used+rw > w-ew {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + ellipsis
}

// pad right-pads styled text to w cells (measured by display width, never bytes).
func pad(s string, w int) string {
	if d := w - width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}
