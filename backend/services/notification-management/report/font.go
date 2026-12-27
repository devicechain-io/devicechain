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

// drawable are the characters the font has a glyph for.
var drawable = sync.OnceValue(func() map[rune]bool { return glyphs(notoSans) })

// canDraw reports whether the font has every character of s. A missing one would be drawn as an
// empty box, and one outside the 16-bit range makes the PDF library panic.
func canDraw(s string) bool {
	have := drawable()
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
