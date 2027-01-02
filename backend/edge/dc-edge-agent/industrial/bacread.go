// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"encoding/binary"
	"math"
)

const (
	bacReadProperty = 12
	bacPresentValue = 85
	bacAnalogInput  = 0
	bacAnalogValue  = 2
	bacBinaryInput  = 3
	bacBinaryValue  = 5
)

// Keep the fields separate until validated. An overflowing instance would
// otherwise change the object type in the high ten bits.
type bacRead struct {
	invoke   byte
	kind     uint16
	instance uint32
}

func (r bacRead) objectID() (uint32, error) {
	switch r.kind {
	case bacAnalogInput, bacAnalogValue, bacBinaryInput, bacBinaryValue:
		if r.instance < 0x3fffff { // all 22 bits set is reserved
			return uint32(r.kind)<<22 | r.instance, nil
		}
	}
	return 0, bacFailure("invalid BACnet read target")
}

// request can only ask for a single Present_Value, without an array index.
func (r bacRead) request() ([]byte, error) {
	id, err := r.objectID()
	if err != nil {
		return nil, err
	}
	frame := []byte{
		// Original-Unicast-NPDU, local, expecting a reply.
		0x81, 0x0a, 0, 0, 1, 4,
		// Confirmed, accept up to eight segments, max APDU 480.
		2, 0x33, r.invoke, bacReadProperty,
		// [0] object identifier, [1] property.
		0x0c, 0, 0, 0, 0, 0x19, bacPresentValue,
	}
	binary.BigEndian.PutUint16(frame[2:], uint16(len(frame)))
	binary.BigEndian.PutUint32(frame[11:], id)
	return frame, nil
}

func (r bacRead) decode(frame []byte) (float64, error) {
	id, err := r.objectID()
	if err != nil {
		return 0, err
	}
	body, err := bacReply(frame, r.invoke, bacReadProperty)
	if err != nil {
		return 0, err
	}
	if len(body) < 8 || body[0] != 0x0c || body[5] != 0x19 || body[7] != 0x3e {
		return 0, bacMalformed
	}
	if binary.BigEndian.Uint32(body[1:5]) != id || body[6] != bacPresentValue {
		return 0, bacMismatch
	}

	n, tail, err := r.scalar(body[8:])
	if err != nil {
		return 0, err
	}
	if len(tail) != 1 || tail[0] != 0x3f {
		return 0, bacMalformed
	}
	return n, nil
}

// scalar consumes one application value. The caller checks the enclosing tags.
func (r bacRead) scalar(value []byte) (float64, []byte, error) {
	switch r.kind {
	case bacAnalogInput, bacAnalogValue:
		if len(value) < 5 || value[0] != 0x44 {
			return 0, nil, bacMalformed
		}
		n := float64(math.Float32frombits(binary.BigEndian.Uint32(value[1:])))
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, value[5:], bacFailure("non-finite BACnet REAL")
		}
		return n, value[5:], nil
	case bacBinaryInput, bacBinaryValue:
		if len(value) < 2 || value[0] != 0x91 || value[1] > 1 {
			return 0, nil, bacMalformed
		}
		return float64(value[1]), value[2:], nil
	}
	return 0, nil, bacMalformed
}
