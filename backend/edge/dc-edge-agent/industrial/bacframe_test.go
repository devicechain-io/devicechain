// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"encoding/binary"
	"slices"
	"testing"
)

func TestBACFrameBounds(t *testing.T) {
	for _, n := range []int{486, 487, 512, 513, 65536 + 486} {
		b := make([]byte, n)
		copy(b, aiReply)
		binary.BigEndian.PutUint16(b[2:], uint16(n))
		p, err := bacAPDU(b)
		if n == 486 {
			if err != nil || len(p) != 480 {
				t.Fatalf("480-byte APDU got %d bytes, %v", len(p), err)
			}
		} else if err != bacMalformed {
			t.Fatalf("%d bytes got %v", n, err)
		}
	}
}

func TestBACReplyIdentity(t *testing.T) {
	for _, g := range bacGoldens {
		if g.frame[5] == 4 {
			continue
		}
		b := slices.Clone(g.frame)
		b[7]++
		if _, err := g.read.decode(b); err != bacMismatch {
			t.Fatalf("wrong invoke in %x got %v", b, err)
		}
		b[7]--
		switch b[6] {
		case 0x60, 0x71:
			continue
		case 0x3c:
			b[10]++
		default:
			b[8]++
		}
		if _, err := g.read.decode(b); err != bacMismatch {
			t.Fatalf("wrong service in %x got %v", b, err)
		}
	}
}

func TestBACRefusalFields(t *testing.T) {
	for _, p := range [][]byte{
		{0x70, 0, 4},
		{0x61, 0, 9},
		{0x38, 0, 1, 0, 12, 1},
		{0x50, 0, 12, 0x21, 2, 0x91, 32},
		{0x50, 0, 12, 0x91, 2, 0x92, 0, 32},
	} {
		b := append(slices.Clone(aiReply[:6]), p...)
		b[3] = byte(len(b))
		if _, err := bacAI.decode(b); err != bacMalformed {
			t.Fatalf("%x got %v", b, err)
		}
	}
}
