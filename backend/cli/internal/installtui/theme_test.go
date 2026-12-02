// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package installtui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/devicechain-io/dcctl/internal/installtui/result"
	"github.com/devicechain-io/dcctl/internal/installtui/terminal"
)

// themeCaps is every level with Unicode both ways: L3 and L4 with ASCII, and L1 with
// Unicode, are the combinations the screen's level table alone does not reach.
func themeCaps() []struct {
	name string
	caps terminal.Capabilities
} {
	var out []struct {
		name string
		caps terminal.Capabilities
	}
	for _, lv := range levels {
		for _, uni := range []bool{true, false} {
			c := levelCaps(lv.level, 100, 30)
			c.Unicode = uni
			n := lv.name + "-ascii"
			if uni {
				n = lv.name + "-unicode"
			}
			out = append(out, struct {
				name string
				caps terminal.Capabilities
			}{n, c})
		}
	}
	return out
}

// The progress screen takes its palette, colour profile and character choice from the
// shared result theme: at every level and Unicode setting each role renders the same
// bytes, and the shared characters are the shared theme's.
func TestProgressThemeIsTheSharedResultTheme(t *testing.T) {
	const sample = "sample"
	for _, tc := range themeCaps() {
		t.Run(tc.name, func(t *testing.T) {
			p, r := newTheme(tc.caps), result.NewTheme(tc.caps)
			roles := []struct {
				name      string
				got, want lipgloss.Style
			}{{"ok", p.ok, r.OK}, {"warn", p.warn, r.Warn}, {"fail", p.fail, r.Fail},
				{"accent", p.acc, r.Accent}, {"dim", p.dim, r.Dim}, {"bold", p.bold, r.Bold}}
			for _, role := range roles {
				if g, w := role.got.Render(sample), role.want.Render(sample); g != w {
					t.Errorf("%s drew %q, the shared theme draws %q", role.name, g, w)
				}
			}
			shared := [][2]string{{p.g.tl, r.Glyphs.TL}, {p.g.tr, r.Glyphs.TR}, {p.g.bl, r.Glyphs.BL},
				{p.g.br, r.Glyphs.BR}, {p.g.h, r.Glyphs.H}, {p.g.v, r.Glyphs.V}, {p.g.teeL, r.Glyphs.TeeL},
				{p.g.teeR, r.Glyphs.TeeR}, {p.g.focus, r.Glyphs.Focus}, {p.g.dot, r.Glyphs.Dot},
				{p.g.ellipsis, r.Glyphs.Ellipsis}}
			for _, pair := range shared {
				if pair[0] != pair[1] {
					t.Errorf("glyph %q, the shared theme has %q", pair[0], pair[1])
				}
			}
		})
	}
}

// Colour follows the level: none at L1 or L2 (bold on fail at L2 is an attribute, not a
// colour), and Unicode is drawn only when the terminal can, in the frame and the bar alike.
func TestProgressThemeLevelsAndCharacters(t *testing.T) {
	const sample = "sample"
	for _, tc := range themeCaps() {
		t.Run(tc.name, func(t *testing.T) {
			th := newTheme(tc.caps)
			coloured := tc.caps.Level == terminal.L3 || tc.caps.Level == terminal.L4
			for name, st := range map[string]lipgloss.Style{"ok": th.ok, "warn": th.warn, "acc": th.acc, "dim": th.dim} {
				has := strings.Contains(st.Render(sample), "\x1b[")
				if has != coloured {
					t.Errorf("%s: styled=%v at %v, want %v", name, has, tc.caps.Level, coloured)
				}
			}
			switch tc.caps.Level {
			case terminal.L1:
				for name, st := range map[string]lipgloss.Style{"fail": th.fail, "bold": th.bold} {
					if got := st.Render(sample); got != sample {
						t.Errorf("L1 %s carries an attribute: %q", name, got)
					}
				}
			case terminal.L2:
				if got := th.fail.Render(sample); got == sample || strings.Contains(got, "38;") {
					t.Errorf("L2 fail should be bold only: %q", got)
				}
			}
			if th.animate != coloured {
				t.Errorf("animate=%v at %v, want %v", th.animate, tc.caps.Level, coloured)
			}
			// L2 is ASCII whatever it claims; elsewhere Unicode follows the capability.
			wantUni := tc.caps.Unicode && tc.caps.Level != terminal.L2
			if th.unicode() != wantUni {
				t.Errorf("unicode()=%v, want %v", th.unicode(), wantUni)
			}
			all := th.g
			for name, s := range map[string]string{"full": all.full, "empty": all.empty, "wait": all.wait,
				"marker": all.marker, "collapsed": all.collapsed, "expanded": all.expanded, "tl": all.tl,
				"h": all.h, "v": all.v, "teeL": all.teeL, "focus": all.focus, "ellipsis": all.ellipsis, "dot": all.dot} {
				ascii := true
				for _, r := range s {
					if r > 127 {
						ascii = false
					}
				}
				if ascii == wantUni {
					t.Errorf("%s=%q: ascii=%v with Unicode=%v", name, s, ascii, wantUni)
				}
			}
		})
	}
}
