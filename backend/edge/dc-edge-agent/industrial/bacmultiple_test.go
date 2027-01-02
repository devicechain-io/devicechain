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

// Hand-encoded local unicast frames. The two analog objects share an instance.
var (
	bacBatch = bacMultiple{
		{42, bacAnalogInput, 1},
		{42, bacAnalogValue, 1},
		{42, bacBinaryValue, 3},
	}
	multipleRequest = []byte{
		0x81, 10, 0, 37, 1, 4, // expecting a reply
		2, 0x33, 42, 14, // confirmed, max APDU 480, invoke 42, ReadPropertyMultiple
		0x0c, 0, 0, 0, 1, 0x1e, 0x09, 85, 0x1f, // AI 1, [1] list of [0] Present_Value
		0x0c, 0, 0x80, 0, 1, 0x1e, 0x09, 85, 0x1f, // AV 1
		0x0c, 1, 0x40, 0, 3, 0x1e, 0x09, 85, 0x1f, // BV 3
	}
	multipleReply = []byte{
		0x81, 10, 0, 54, 1, 0, 0x30, 42, 14, // ComplexACK
		0x0c, 0, 0x80, 0, 1, 0x1e, 0x29, 85, // AV 1, [1] list, [2] Present_Value
		0x4e, 0x44, 0xc0, 0, 0, 0, 0x4f, 0x1f, // [4] REAL -2, close list
		0x0c, 0, 0, 0, 1, 0x1e, 0x29, 85, // AI 1
		0x4e, 0x44, 0x41, 0x48, 0, 0, 0x4f, 0x1f, // REAL 12.5
		0x0c, 1, 0x40, 0, 3, 0x1e, 0x29, 85, // BV 3
		0x4e, 0x91, 1, 0x4f, 0x1f, // Enumerated active
	}
	multipleMixed = []byte{
		0x81, 10, 0, 53, 1, 0, 0x30, 42, 14, // ComplexACK
		0x0c, 0, 0x80, 0, 1, 0x1e, 0x29, 85, // AV 1
		0x5e, 0x91, 2, 0x91, 32, 0x5f, 0x1f, // [5] property, unknown property
		0x0c, 0, 0, 0, 1, 0x1e, 0x29, 85, // AI 1
		0x4e, 0x44, 0x41, 0x48, 0, 0, 0x4f, 0x1f, // REAL 12.5
		0x0c, 1, 0x40, 0, 3, 0x1e, 0x29, 85, // BV 3
		0x4e, 0x91, 0, 0x4f, 0x1f, // inactive, a valid zero
	}
)

var multipleGoldens = []struct {
	frame []byte
	err   error
}{
	{multipleRequest, bacMalformed},
	{multipleReply, nil},
	{multipleMixed, nil},
	{[]byte{0x81, 10, 0, 13, 1, 0, 0x50, 42, 14, 0x91, 2, 0x91, 32},
		bacRefusal{0x50, 2, 32}}, // Error, property, unknown property
	{[]byte{0x81, 10, 0, 9, 1, 0, 0x60, 42, 9},
		bacRefusal{0x60, 0, 9}}, // Reject, unrecognized service
	{[]byte{0x81, 10, 0, 9, 1, 0, 0x71, 42, 4},
		bacRefusal{0x71, 0, 4}}, // server Abort, segmentation unsupported
	{[]byte{0x81, 10, 0, 12, 1, 0, 0x3c, 42, 0, 1, 14, 0x0c},
		bacSegmented}, // first segment, sequence 0, window 1, object tag
}

func TestBACMultipleGolden(t *testing.T) {
	frame, err := bacBatch.request()
	if err != nil || !bytes.Equal(frame, multipleRequest) {
		t.Fatalf("request %x, %v, want %x", frame, err, multipleRequest)
	}
	for _, g := range multipleGoldens {
		got, err := bacBatch.decode(g.frame)
		if err != g.err || (err != nil && got != nil) {
			t.Fatalf("%x returned %v, %v, want %v", g.frame, got, err, g.err)
		}
	}
}

func TestBACMultipleReordered(t *testing.T) {
	got, err := bacBatch.decode(multipleReply)
	want := []bacResult{{value: 12.5}, {value: -2}, {value: 1}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v, want AI 1, AV 1, BV 3 = %v", got, err, want)
	}
}

func TestBACMultiplePointError(t *testing.T) {
	got, err := bacBatch.decode(multipleMixed)
	want := []bacResult{{value: 12.5}, {err: bacRefusal{0x30, 2, 32}}, {value: 0}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v, %v, want %v including AV 1 property error", got, err, want)
	}
}

func TestBACMultipleBounds(t *testing.T) {
	points := make(bacMultiple, 17)
	for i := range points {
		points[i] = bacRead{42, bacBinaryInput, uint32(i)}
	}
	for _, bad := range []bacMultiple{
		nil, points, {bacAI, bacAI}, {bacAI, bacBV},
		{bacAI, {0, 1, 2}}, {{0, bacAnalogInput, 0x400001}},
	} {
		if frame, err := bad.request(); err == nil || frame != nil {
			t.Fatalf("encoded invalid batch %v as %x", bad, frame)
		}
		if got, err := bad.decode(multipleReply); err == nil || got != nil {
			t.Fatalf("decoded invalid batch %v as %v", bad, got)
		}
	}
	for _, n := range []int{1, 16} {
		m := points[:n]
		frame, err := m.request()
		if err != nil || len(frame) != 10+9*n || int(binary.BigEndian.Uint16(frame[2:])) != len(frame) {
			t.Fatalf("%d points encoded as %x, %v", n, frame, err)
		}
		reply := slices.Clone(multipleReply[:9])
		for i := range m {
			reply = append(reply, 0x0c, 0, 0xc0, 0, byte(i), 0x1e, 0x29, 85, 0x4e, 0x91, 1, 0x4f, 0x1f)
		}
		reply[3] = byte(len(reply))
		got, err := m.decode(reply)
		if err != nil || len(got) != n || got[n-1] != (bacResult{value: 1}) {
			t.Fatalf("%d points returned %v, %v", n, got, err)
		}
	}
}

func rejectMultiple(t *testing.T, frame []byte) {
	t.Helper()
	if got, err := bacBatch.decode(frame); err == nil || got != nil {
		t.Fatalf("invalid %x returned %v, %v", frame, got, err)
	}
}

func TestBACMultipleTruncationAndTail(t *testing.T) {
	for _, g := range multipleGoldens {
		for n := range len(g.frame) {
			b := slices.Clone(g.frame[:n])
			rejectMultiple(t, b)
			if n >= 4 {
				binary.BigEndian.PutUint16(b[2:], uint16(n))
				rejectMultiple(t, b)
			}
		}
		b := append(slices.Clone(g.frame), 0)
		rejectMultiple(t, b)
		if g.err != bacSegmented {
			b[3]++
			rejectMultiple(t, b)
		}
	}
}

func TestBACMultipleIdentity(t *testing.T) {
	for _, g := range multipleGoldens {
		b := slices.Clone(g.frame)
		b[7]++
		rejectMultiple(t, b)
		b[7]--
		switch b[6] {
		case 0x60, 0x71, 2:
			continue
		case 0x3c:
			b[10]++
		default:
			b[8]++
		}
		rejectMultiple(t, b)
	}
	for _, at := range []int{10, 11, 12, 13, 16, 48} {
		b := slices.Clone(multipleReply)
		b[at] ^= 1 // unrequested object or property
		rejectMultiple(t, b)
	}
	b := slices.Clone(multipleReply)
	b[11] = 0 // AI 1 twice, AV 1 missing
	rejectMultiple(t, b)
	b = append(slices.Clone(multipleReply), multipleReply[9:25]...)
	b[3] = byte(len(b))
	rejectMultiple(t, b) // duplicate after a complete set
}

func TestBACMultipleFields(t *testing.T) {
	for _, change := range [][2]byte{
		{9, 0xc4}, {14, 0x2e}, {15, 0x19}, {17, 0x3e}, {18, 0x91},
		{23, 0x3f}, {24, 0x2f}, {50, 0x11}, {51, 2}, {52, 0x5f},
	} {
		b := slices.Clone(multipleReply)
		b[change[0]] = change[1]
		rejectMultiple(t, b)
	}
	for _, change := range [][2]byte{{16, 86}, {18, 0x21}, {20, 0x92}, {22, 0x4f}, {23, 0x2f}} {
		b := slices.Clone(multipleMixed)
		b[change[0]] = change[1]
		rejectMultiple(t, b)
	}
	b := slices.Clone(multipleReply)
	binary.BigEndian.PutUint32(b[19:], 0x7fc00000)
	got, err := bacBatch.decode(b)
	if err != nil || len(got) != 3 || got[1].err == nil || got[0].value != 12.5 || got[2].value != 1 {
		t.Fatalf("non-finite AV 1 returned %v, %v", got, err)
	}
}

func FuzzBACMultiple(f *testing.F) {
	for _, g := range multipleGoldens {
		f.Add(g.frame)
	}
	f.Fuzz(func(t *testing.T, frame []byte) {
		got, err := bacBatch.decode(frame)
		if err != nil {
			if got != nil {
				t.Fatalf("partial results %v on %v", got, err)
			}
			return
		}
		if len(got) != len(bacBatch) {
			t.Fatalf("incomplete results %v", got)
		}
		for i, result := range got {
			n := result.value
			if result.err == nil && (math.IsNaN(n) || math.IsInf(n, 0) || (i == 2 && n != 0 && n != 1)) {
				t.Fatalf("point %d got %g from %x", i, n, frame)
			}
		}
	})
}
