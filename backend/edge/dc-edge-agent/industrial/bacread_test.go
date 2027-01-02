// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"testing"
)

// Hand-encoded from bacnet.org/wp-content/uploads/sites/4/2022/08/Encoding.pdf
// sections 5.1 and 5.2, with a local IP envelope and a 480-byte response limit.
var (
	bacAI = bacRead{invoke: 0, kind: bacAnalogInput, instance: 1}
	bacBV = bacRead{invoke: 7, kind: bacBinaryValue, instance: 3}

	aiRequest = []byte{
		// Original unicast, local, expecting reply.
		0x81, 0x0a, 0, 17, 1, 4,
		// Confirmed, 480, invoke 0, ReadProperty.
		2, 0x33, 0, 12,
		0x0c, 0, 0, 0, 1, 0x19, 85, // AI 1, Present_Value
	}

	aiReply = []byte{
		// Local reply, ComplexACK, invoke 0, ReadProperty.
		0x81, 0x0a, 0, 23, 1, 0, 0x30, 0, 12,
		0x0c, 0, 0, 0, 1, 0x19, 85,
		0x3e, 0x44, 0x42, 0x39, 0x99, 0x9a, 0x3f, // [3] REAL 46.4
	}

	bvRequest = []byte{
		0x81, 0x0a, 0, 17, 1, 4, 2, 0x33, 7, 12,
		0x0c, 1, 0x40, 0, 3, 0x19, 85, // type 5, instance 3
	}

	bvReply = []byte{
		0x81, 0x0a, 0, 20, 1, 0, 0x30, 7, 12,
		0x0c, 1, 0x40, 0, 3, 0x19, 85,
		0x3e, 0x91, 1, 0x3f, // [3] Enumerated active
	}
)

var bacGoldens = []struct {
	read  bacRead
	frame []byte
	want  float64
	err   error
}{
	{bacAI, aiRequest, 0, bacMalformed},
	{bacBV, bvRequest, 0, bacMalformed},
	{bacAI, aiReply, float64(float32(46.4)), nil},
	{bacBV, bvReply, 1, nil},
	{bacAI, []byte{0x81, 10, 0, 13, 1, 0, 0x50, 0, 12, 0x91, 2, 0x91, 32},
		0, bacRefusal{0x50, 2, 32}}, // Error, property, unknown property
	{bacAI, []byte{0x81, 10, 0, 9, 1, 0, 0x60, 0, 9},
		0, bacRefusal{0x60, 0, 9}}, // Reject, unrecognized service
	{bacAI, []byte{0x81, 10, 0, 9, 1, 0, 0x71, 0, 4},
		0, bacRefusal{0x71, 0, 4}}, // server Abort, segmentation unsupported
	{bacAI, []byte{0x81, 10, 0, 12, 1, 0, 0x3c, 0, 0, 1, 12, 0x0c},
		0, bacSegmented}, // first segment, sequence 0, window 1, object tag
}

func TestBACReadGolden(t *testing.T) {
	for _, g := range bacGoldens {
		if g.frame[5] == 4 {
			if b, err := g.read.request(); err != nil || !bytes.Equal(b, g.frame) {
				t.Fatalf("request %x, %v, want %x", b, err, g.frame)
			}
		}
		if v, err := g.read.decode(g.frame); err != g.err || v != g.want {
			t.Fatalf("%x returned %g, %v, want %g, %v", g.frame, v, err, g.want, g.err)
		}
	}
}

func TestBACReadTargets(t *testing.T) {
	for _, r := range []bacRead{{0, 1, 1}, {0, 4, 1}, {0, 8, 1}, {0, 1024, 1}, {0, 0, 0x3fffff}, {0, 0, 0x400001}} {
		if frame, err := r.request(); err == nil || frame != nil {
			t.Fatalf("encoded %+v as %x", r, frame)
		}
		if _, err := r.decode(aiReply); err == nil {
			t.Fatalf("accepted invalid target %+v", r)
		}
	}
	// Exercise the other two object types and the high instance bits.
	for _, tc := range []struct {
		read bacRead
		base []byte
		id   uint32
		want float64
	}{
		{bacRead{255, bacAnalogValue, 0x3ffffe}, aiReply, 0x00bffffe, -2},
		{bacRead{255, bacBinaryInput, 0}, bvReply, 0x00c00000, 0},
	} {
		b := slices.Clone(tc.base)
		b[7] = 255
		binary.BigEndian.PutUint32(b[10:], tc.id)
		if tc.want == 0 {
			b[18] = 0
		} else {
			binary.BigEndian.PutUint32(b[18:], 0xc0000000)
		}
		req, err := tc.read.request()
		if err != nil || req[8] != 255 || binary.BigEndian.Uint32(req[11:]) != tc.id {
			t.Fatalf("request %x, %v", req, err)
		}
		if v, err := tc.read.decode(b); err != nil || v != tc.want {
			t.Fatalf("%x returned %g, %v", b, v, err)
		}
	}
}

func TestBACReadWrongObject(t *testing.T) {
	for _, offset := range []int{10, 11, 12, 13} {
		b := slices.Clone(aiReply)
		b[offset] ^= 1
		if _, err := bacAI.decode(b); err != bacMismatch {
			t.Fatalf("object byte %d changed, got %v", offset, err)
		}
	}
}

func TestBACReadFields(t *testing.T) {
	for _, tc := range []struct {
		frame []byte
		at    int
		bad   byte
	}{
		{aiReply, 0, 0x82}, {aiReply, 1, 0x0b}, {aiReply, 1, 4},
		{aiReply, 2, 1}, {aiReply, 3, 24}, {aiReply, 4, 2},
		{aiReply, 5, 0x80}, {aiReply, 5, 0x20}, {aiReply, 5, 8}, {aiReply, 5, 4},
		{aiReply, 6, 0x20}, {aiReply, 6, 0x34}, {aiReply, 6, 0x31},
		{aiReply, 9, 0xc4}, {aiReply, 14, 0x91}, {aiReply, 15, 86},
		{aiReply, 16, 0x2e}, {aiReply, 17, 0x94}, {aiReply, 22, 0x4f},
		{bvReply, 17, 0x11}, {bvReply, 18, 2}, {bvReply, 19, 0x4f},
	} {
		b := slices.Clone(tc.frame)
		b[tc.at] = tc.bad
		r := bacAI
		if len(b) == len(bvReply) {
			r = bacBV
		}
		if _, err := r.decode(b); err == nil {
			t.Fatalf("accepted byte %d in %x", tc.at, b)
		}
	}
	for _, bits := range []uint32{0x7fc00000, 0x7f800000, 0xff800000} {
		b := slices.Clone(aiReply)
		binary.BigEndian.PutUint32(b[18:], bits)
		if _, err := bacAI.decode(b); err == nil {
			t.Fatalf("accepted REAL %#x", bits)
		}
	}
}

func TestBACReadTruncation(t *testing.T) {
	for _, g := range bacGoldens {
		for n := range len(g.frame) {
			b := slices.Clone(g.frame[:n])
			if _, err := g.read.decode(b); err != bacMalformed {
				t.Fatalf("truncated %x at %d got %v", g.frame, n, err)
			}
			if n >= 4 {
				binary.BigEndian.PutUint16(b[2:], uint16(n))
				if _, err := g.read.decode(b); err != bacMalformed {
					t.Fatalf("short body %x got %v", b, err)
				}
			}
		}
	}
}

func TestBACReadTrailingBytes(t *testing.T) {
	for _, g := range bacGoldens {
		b := append(slices.Clone(g.frame), 0)
		if _, err := g.read.decode(b); err != bacMalformed {
			t.Fatalf("trailing datagram byte %x got %v", b, err)
		}
		if g.err == bacSegmented {
			continue // segment payload is opaque
		}
		binary.BigEndian.PutUint16(b[2:], uint16(len(b)))
		if _, err := g.read.decode(b); err != bacMalformed {
			t.Fatalf("trailing service byte %x got %v", b, err)
		}
	}
}

func FuzzBACRead(f *testing.F) {
	for _, g := range bacGoldens {
		f.Add(g.frame)
	}
	f.Fuzz(func(t *testing.T, frame []byte) {
		for _, r := range []bacRead{bacAI, bacBV} {
			n, err := r.decode(frame)
			if err != nil {
				switch err.(type) {
				case bacFailure, bacRefusal:
					continue
				default:
					t.Fatalf("unexpected error type %T", err)
				}
			}
			if math.IsNaN(n) || math.IsInf(n, 0) || (r == bacBV && n != 0 && n != 1) {
				t.Fatalf("invalid sample %g from %x", n, frame)
			}
		}
	})
}
