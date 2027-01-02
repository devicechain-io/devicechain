// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
	"time"
)

// Hand-encoded ReadPropertyMultiple reply, invoke 42. Both cuts are inside
// values. The peer proposes a window of four, the client grants one.
var bacParts = [][]byte{
	{0x81, 10, 0, 22, 1, 0, 0x3c, 42, 0, 4, 14, // first, AV 1
		0x0c, 0, 0x80, 0, 1, 0x1e, 0x29, 85, 0x4e, 0x44, 0xc0},
	{0x81, 10, 0, 36, 1, 0, 0x3c, 42, 1, 1, 14, // finish -2, AI 1, BV 3
		0, 0, 0, 0x4f, 0x1f,
		0x0c, 0, 0, 0, 1, 0x1e, 0x29, 85, 0x4e, 0x44, 0x41, 0x48, 0, 0, 0x4f, 0x1f,
		0x0c, 1, 0x40, 0},
	{0x81, 10, 0, 20, 1, 0, 0x38, 42, 2, 1, 14, // finish BV 3, active
		3, 0x1e, 0x29, 85, 0x4e, 0x91, 1, 0x4f, 0x1f},
}

func bacBatchExchange() *bacExchange {
	return &bacExchange{invoke: 42, service: bacReadPropertyMultiple}
}

func checkBACStep(t *testing.T, x *bacExchange, frame, wantAnswer, wantACK []byte, wantErr error) {
	t.Helper()
	answer, ack, err := x.receive(frame, 0)
	if err != wantErr || !bytes.Equal(answer, wantAnswer) || !bytes.Equal(ack, wantACK) {
		t.Fatalf("frame %x: answer %x ACK %x error %v, want %x %x %v", frame, answer, ack, err, wantAnswer, wantACK, wantErr)
	}
}

func TestBACSegmentsOneAndTwo(t *testing.T) {
	// ReadProperty, invoke 7, BV 3 active in a single final segment.
	one := []byte{0x81, 10, 0, 22, 1, 0, 0x38, 7, 0, 1, 12,
		0x0c, 1, 0x40, 0, 3, 0x19, 85, 0x3e, 0x91, 1, 0x3f}
	x := &bacExchange{invoke: 7, service: bacReadProperty}
	checkBACStep(t, x, one, bvReply, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 7, 0, 1}, nil)

	// Same answer split before the Enumerated value. Reuse the receive buffer.
	first := []byte{0x81, 10, 0, 19, 1, 0, 0x3c, 7, 0, 1, 12,
		0x0c, 1, 0x40, 0, 3, 0x19, 85, 0x3e}
	last := []byte{0x81, 10, 0, 14, 1, 0, 0x38, 7, 1, 1, 12, 0x91, 1, 0x3f}
	x = &bacExchange{invoke: 7, service: bacReadProperty}
	checkBACStep(t, x, first, nil, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 7, 0, 1}, nil)
	copy(first, last)
	answer, ack, err := x.receive(first[:len(last)], time.Second-time.Nanosecond)
	if err != nil || !bytes.Equal(ack, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 7, 1, 1}) {
		t.Fatalf("final ACK %x, %v", ack, err)
	}
	if v, err := bacBV.decode(answer); err != nil || v != 1 {
		t.Fatalf("reassembled %x: got %g, %v", answer, v, err)
	}
}

func TestBACSegmentsRepeat(t *testing.T) {
	x := bacBatchExchange()
	for i, part := range bacParts {
		ack := []byte{0x81, 10, 0, 10, 1, 0, 0x40, 42, byte(i), 1}
		var want []byte
		if i == 2 {
			want = multipleReply
		}
		checkBACStep(t, x, part, want, ack, nil)
		checkBACStep(t, x, part, nil, ack, nil)
	}
}

func TestBACSegmentsOrders(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		x := bacBatchExchange()
		next := 0
		for _, i := range order {
			if i != next {
				// Client NAK names the last accepted segment, including -1.
				checkBACStep(t, x, bacParts[i], nil, []byte{0x81, 10, 0, 10, 1, 0, 0x42, 42, byte(next - 1), 1}, nil)
				continue
			}
			next++
			var want []byte
			if next == 3 {
				want = multipleReply
			}
			checkBACStep(t, x, bacParts[i], want, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 42, byte(i), 1}, nil)
		}
		// The peer retransmits from the missing segment, including any
		// previously dropped final segment.
		for i := next; i < 3; i++ {
			if _, _, err := x.receive(bacParts[i], 0); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := bacBatch.decode(x.reply); err != nil || len(got) != 3 || got[1].value != -2 {
			t.Fatalf("order %v: %v, %v", order, got, err)
		}
	}
}

func TestBACSegmentsWrongInvoke(t *testing.T) {
	for i, frame := range bacParts {
		x := bacBatchExchange()
		for _, prefix := range bacParts[:i] {
			x.receive(prefix, 0)
		}
		foreign := slices.Clone(frame)
		foreign[7]++
		checkBACStep(t, x, foreign, nil, nil, bacMismatch)
		checkBACStep(t, x, frame, nil, nil, bacMismatch)
	}
}

func TestBACSegmentsRefuse(t *testing.T) {
	for _, change := range []struct{ offset, value byte }{
		{10, 12},  // different service
		{10, 15},  // write service
		{6, 0x38}, // repeated first claims to be final
		{11, 1},   // same sequence with different data
	} {
		x := bacBatchExchange()
		x.receive(bacParts[0], 0)
		b := slices.Clone(bacParts[0])
		b[change.offset] = change.value
		checkBACStep(t, x, b, nil, nil, bacMismatch)
	}
	x := bacBatchExchange()
	x.receive(bacParts[0], 0)
	checkBACStep(t, x, multipleReply, nil, nil, bacMismatch)
	x = bacBatchExchange()
	for _, b := range bacParts {
		x.receive(b, 0)
	}
	b := slices.Clone(bacParts[2])
	b[6] = 0x3c // extend an already completed reply
	checkBACStep(t, x, b, nil, nil, bacMismatch)
	checkBACStep(t, bacBatchExchange(), multipleReply, multipleReply, nil, nil)
	checkBACStep(t, bacBatchExchange(), multipleGoldens[4].frame, nil, nil, bacRefusal{0x60, 0, 9})
}

func TestBACSegmentsTruncation(t *testing.T) {
	for i, part := range bacParts {
		for n := range part {
			x := bacBatchExchange()
			for _, prefix := range bacParts[:i] {
				x.receive(prefix, 0)
			}
			checkBACStep(t, x, part[:n], nil, nil, bacMalformed)
		}
	}
}

func TestBACSegmentsLimits(t *testing.T) {
	// Eight maximum-size APDUs with 475 body octets each.
	b := make([]byte, 486)
	copy(b, bacParts[0])
	binary.BigEndian.PutUint16(b[2:], 486)
	x := bacBatchExchange()
	for seq := byte(0); seq < 8; seq++ {
		b[8] = seq
		if seq == 7 {
			b[6] = 0x38
		}
		answer, ack, err := x.receive(b, 0)
		if err != nil || len(ack) != 10 || ack[8] != seq || (answer != nil) != (seq == 7) {
			t.Fatalf("segment %d returned %d bytes, %x, %v", seq, len(answer), ack, err)
		}
	}
	if len(x.reply) != 9+8*475 || len(x.reply) > 4096 {
		t.Fatalf("assembled %d bytes", len(x.reply))
	}

	// Refuse a ninth segment as soon as the eighth promises one.
	x = bacBatchExchange()
	b[6] = 0x3c
	for seq := byte(0); seq < 7; seq++ {
		b[8] = seq
		checkBACStep(t, x, b, nil, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 42, seq, 1}, nil)
	}
	b[8] = 7
	checkBACStep(t, x, b, nil, nil, bacExhausted)
	b[8], b[6] = 8, 0x38
	checkBACStep(t, x, b, nil, nil, bacExhausted)
	b = append(b, 0)
	binary.BigEndian.PutUint16(b[2:], 487)
	checkBACStep(t, bacBatchExchange(), b, nil, nil, bacMalformed)
}

func TestBACSegmentsDropBudget(t *testing.T) {
	x := bacBatchExchange()
	for i := 0; i < 4; i++ {
		checkBACStep(t, x, bacParts[1], nil, []byte{0x81, 10, 0, 10, 1, 0, 0x42, 42, 255, 1}, nil)
	}
	x.receive(bacParts[0], 0)
	for i := 0; i < 4; i++ {
		checkBACStep(t, x, bacParts[0], nil, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 42, 0, 1}, nil)
	}
	checkBACStep(t, x, bacParts[2], nil, nil, bacExhausted)
	checkBACStep(t, x, bacParts[1], nil, nil, bacExhausted)
}

func TestBACSegmentsDeadline(t *testing.T) {
	for _, elapsed := range []time.Duration{-1, time.Second, time.Second + 1} {
		x := bacBatchExchange()
		for i, b := range bacParts[:2] {
			if _, _, err := x.receive(b, time.Duration(i+1)*450*time.Millisecond); err != nil {
				t.Fatal(err)
			}
		}
		if answer, ack, err := x.receive(bacParts[2], elapsed); err != bacExpired || answer != nil || ack != nil {
			t.Fatalf("at %v got %x, %x, %v", elapsed, answer, ack, err)
		}
		checkBACStep(t, x, bacParts[2], nil, nil, bacExpired)
	}
}

func FuzzBACSegments(f *testing.F) {
	// Length-prefixed datagrams, with an independent elapsed-time increment.
	var stream []byte
	for _, i := range []int{2, 0, 0, 1, 2, 2} {
		stream = binary.BigEndian.AppendUint16(stream, uint16(len(bacParts[i])))
		stream = append(stream, bacParts[i]...)
	}
	f.Add(stream, uint32(1))
	f.Add(stream, uint32(250000000))
	f.Add(binary.BigEndian.AppendUint16(nil, 0), uint32(0))
	f.Add(append([]byte{0, 54}, multipleReply...), uint32(0))
	f.Fuzz(func(t *testing.T, data []byte, delay uint32) {
		x := bacBatchExchange()
		var elapsed time.Duration
		delivered := false
		for step := 0; len(data) >= 2 && step < 18; step++ {
			n := min(int(binary.BigEndian.Uint16(data)), len(data)-2)
			frame := data[2 : 2+n]
			data = data[2+n:]
			before := len(x.reply)
			answer, ack, err := x.receive(frame, elapsed)
			if x.next > 8 || len(x.reply) > 4096 || x.drops > 8 || (elapsed >= time.Second && err != bacExpired) {
				t.Fatalf("step %d exceeded exchange bounds", step)
			}
			if err != nil {
				if answer != nil || ack != nil {
					t.Fatal("output on failure")
				}
				checkBACStep(t, x, bacParts[0], nil, nil, err)
				return
			}
			if ack != nil {
				if len(frame) < 12 || frame[7] != 42 || frame[10] != 14 || len(ack) != 10 ||
					!bytes.Equal(ack[:6], []byte{0x81, 10, 0, 10, 1, 0}) ||
					(ack[6] != 0x40 && ack[6] != 0x42) || ack[7] != 42 || ack[9] != 1 {
					t.Fatalf("unexpected ACK %x for %x", ack, frame)
				}
				if (ack[6] == 0x42 || frame[8] < x.next-1) && len(x.reply) != before {
					t.Fatal("appended discarded segment")
				}
			}
			if answer != nil {
				if delivered || !x.done || len(answer) > 4096 || (ack != nil && frame[6] != 0x38) {
					t.Fatal("invalid delivery")
				}
				delivered = true
				_, _ = bacBatch.decode(answer)
			}
			elapsed += time.Duration(delay)
		}
	})
}
