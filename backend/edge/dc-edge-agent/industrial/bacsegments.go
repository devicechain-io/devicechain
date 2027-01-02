// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"bytes"
	"encoding/binary"
	"time"
)

const (
	bacMaxSegments = 8
	bacMaxAnswer   = 4 << 10
	bacMaxDrops    = 8
	bacExchangeTTL = time.Second

	bacExhausted bacFailure = "BACnet exchange limit exceeded"
	bacExpired   bacFailure = "BACnet exchange expired"
)

// One bacExchange per outstanding typed read on a peer-pinned connection.
// end[i] is the offset just past segment i-1 in the retained reply. Keep the
// boundaries to check retransmissions even after the receive buffer is reused.
type bacExchange struct {
	invoke, service byte
	next            byte
	end             [bacMaxSegments + 1]int
	reply           []byte
	drops           int
	done            bool
	failed          error
}

// receive takes monotonic elapsed time since the request, including any waits.
// Only a complete answer goes to bacRead.decode or bacMultiple.decode. The
// final segment returns both an ACK and the answer. A lost ACK can be
// regenerated without delivering the answer twice.
func (x *bacExchange) receive(frame []byte, elapsed time.Duration) (answer, ack []byte, err error) {
	if x.failed != nil {
		return nil, nil, x.failed
	}
	answer, ack, x.failed = x.step(frame, elapsed)
	return answer, ack, x.failed
}

func (x *bacExchange) step(frame []byte, elapsed time.Duration) (answer, ack []byte, err error) {
	if elapsed < 0 || elapsed >= bacExchangeTTL {
		return nil, nil, bacExpired
	}
	if x.service != bacReadProperty && x.service != bacReadPropertyMultiple {
		return nil, nil, bacMismatch
	}
	// bacReply checks the envelope, invoke, service, window and nonempty
	// segment payload before returning bacSegmented.
	_, err = bacReply(frame, x.invoke, x.service)
	if err != bacSegmented {
		if err != nil {
			return nil, nil, err
		}
		if x.next != 0 || x.done {
			return nil, nil, bacMismatch
		}
		x.done = true
		return frame, nil, nil
	}

	p := frame[bacHeader:]
	seq, more, part := p[2], p[0] == 0x3c, p[5:]
	if seq != x.next {
		if x.drops >= bacMaxDrops {
			return nil, nil, bacExhausted
		}
		x.drops++
		if seq < x.next {
			// Only the final segment of a completed exchange can have
			// More Follows clear. Never accept a conflicting replay.
			wantMore := !x.done || seq+1 < x.next
			if more != wantMore || !bytes.Equal(part, x.reply[x.end[seq]:x.end[seq+1]]) {
				return nil, nil, bacMismatch
			}
			return nil, x.segmentACK(seq, false), nil
		}
		if !x.done {
			// NAK the last contiguous sequence (255 before segment zero).
			return nil, x.segmentACK(x.next-1, true), nil
		}
	}
	if x.done {
		return nil, nil, bacMismatch
	}
	if x.next >= bacMaxSegments || (x.next == bacMaxSegments-1 && more) {
		return nil, nil, bacExhausted
	}
	if x.next == 0 {
		// Retain the received local envelope and ComplexACK for the
		// decoder, removing sequence and window from its in-memory header.
		x.reply = make([]byte, bacHeader+3, bacMaxAnswer)
		copy(x.reply, frame)
		x.reply[bacHeader] = 0x30
		x.reply[bacHeader+2] = x.service
		x.end[0] = len(x.reply)
	}
	if len(x.reply)+len(part) > bacMaxAnswer {
		return nil, nil, bacExhausted
	}
	x.reply = append(x.reply, part...)
	x.next++
	x.end[x.next] = len(x.reply)
	ack = x.segmentACK(seq, false)
	if more {
		return nil, ack, nil
	}
	x.done = true
	binary.BigEndian.PutUint16(x.reply[2:], uint16(len(x.reply)))
	return x.reply, ack, nil
}

// Client SegmentACK, local unicast, actual window one.
func (x *bacExchange) segmentACK(seq byte, negative bool) []byte {
	pdu := byte(0x40)
	if negative {
		pdu |= 2
	}
	return []byte{0x81, 0x0a, 0, 10, 1, 0, pdu, x.invoke, seq, 1}
}
