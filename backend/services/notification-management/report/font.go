// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	_ "embed"
	"encoding/binary"
	"sync"
)

// notoSans is Noto Sans Regular 2.015, unhinted, as published at
// https://github.com/notofonts/latin-greek-cyrillic (SIL Open Font License 1.1, fonts/OFL.txt).
// It draws Latin, Greek and Cyrillic.
//
//go:embed fonts/NotoSans-Regular.ttf
var notoSans []byte

// notoSansSC is Noto Sans SC 2.004 (SIL Open Font License 1.1, fonts/OFL-NotoSansSC.txt), which draws
// Chinese. It is published only as a variable font, which the PDF library would draw in its thinnest
// weight, so this is its Regular: ofl/notosanssc/NotoSansSC[wght].ttf of
// https://github.com/google/fonts at a85815a42757, through fontTools 4.68.0
// (instancer.instantiateVariableFont at wght 400, updateFontNames), without the tables a PDF does not
// use: GSUB, GPOS, GDEF, BASE, STAT, gasp, vhea and vmtx.
//
//go:embed fonts/NotoSansSC-Regular.ttf
var notoSansSC []byte

// font is one the PDF can be drawn in, with the characters it has a glyph for.
type font struct {
	data     []byte
	drawable func() map[rune]bool
}

func newFont(data []byte) *font {
	return &font{data: data, drawable: sync.OnceValue(func() map[rune]bool { return glyphs(data) })}
}

// fonts in the order they are tried. A report is drawn in the first that has all its characters; the
// second is many times larger and is not read before a report needs it.
var fonts = []*font{newFont(notoSans), newFont(notoSansSC)}

// canDraw reports whether the font has every character of s. A missing one would be drawn as an
// empty box, and one outside the 16-bit range makes the PDF library panic.
func (f *font) canDraw(s string) bool {
	have := f.drawable()
	for _, r := range s {
		if !have[r] {
			return false
		}
	}
	return true
}

// glyphs reads a TrueType font's format 4 character map: segments of 16-bit characters, each with
// an end, a start, a delta and an offset. The font is part of the program, so its form is given.
func glyphs(font []byte) map[rune]bool {
	u16 := func(at int) int { return int(binary.BigEndian.Uint16(font[at:])) }
	u32 := func(at int) int { return int(binary.BigEndian.Uint32(font[at:])) }
	out := map[rune]bool{}
	for table := 12; table < 12+16*u16(4); table += 16 {
		if string(font[table:table+4]) != "cmap" {
			continue
		}
		cmap := u32(table + 8)
		for i := range u16(cmap + 2) {
			sub := cmap + u32(cmap+4+8*i+4)
			if u16(sub) != 4 {
				continue
			}
			size := u16(sub + 6) // twice the number of segments
			ends, starts := sub+14, sub+16+size
			deltas, offsets := starts+size, starts+2*size
			for seg := 0; seg < size; seg += 2 {
				start, end, offset := u16(starts+seg), u16(ends+seg), u16(offsets+seg)
				for c := start; c <= end && c != 0xFFFF; c++ {
					glyph := c
					if offset != 0 {
						if glyph = u16(offsets + seg + offset + 2*(c-start)); glyph == 0 {
							continue
						}
					}
					if (glyph+u16(deltas+seg))&0xFFFF != 0 {
						out[rune(c)] = true
					}
				}
			}
			return out
		}
	}
	return out
}
