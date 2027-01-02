// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import "encoding/binary"

const (
	bacReadPropertyMultiple = 14
	bacMaxPoints            = 16
)

// bacMultiple reads Present_Value once per object in a single exchange.
type bacMultiple []bacRead

type bacResult struct {
	value float64
	err   error // only a nil error makes value a sample
}

func (m bacMultiple) index() (map[uint32]int, error) {
	if len(m) == 0 || len(m) > bacMaxPoints {
		return nil, bacFailure("invalid BACnet batch size")
	}
	index := make(map[uint32]int, len(m))
	for i, point := range m {
		id, err := point.objectID()
		if err != nil {
			return nil, err
		}
		if _, exists := index[id]; exists || point.invoke != m[0].invoke {
			return nil, bacFailure("duplicate BACnet object or mixed invoke IDs")
		}
		index[id] = i
	}
	return index, nil
}

func (m bacMultiple) request() ([]byte, error) {
	index, err := m.index()
	if err != nil {
		return nil, err
	}
	// Four confirmed-request octets and nine per ReadAccessSpecification.
	size := bacHeader + 4 + 9*len(m)
	if size > bacMaxDatagram || size-bacHeader > bacMaxAPDU {
		return nil, bacMalformed
	}
	frame := make([]byte, size)
	// Local unicast, expecting reply, accept up to eight segments, max APDU 480.
	copy(frame, []byte{0x81, 0x0a, 0, 0, 1, 4, 2, 0x33, m[0].invoke, bacReadPropertyMultiple})
	binary.BigEndian.PutUint16(frame[2:], uint16(size))
	for id, i := range index {
		spec := frame[bacHeader+4+9*i:]
		spec[0] = 0x0c
		binary.BigEndian.PutUint32(spec[1:], id)
		copy(spec[5:], []byte{0x1e, 0x09, bacPresentValue, 0x1f}) // [1] list of [0] properties
	}
	return frame, nil
}

// decode returns results in request order only after every object has matched
// exactly once. A malformed list invalidates the entire exchange.
func (m bacMultiple) decode(frame []byte) ([]bacResult, error) {
	pending, err := m.index()
	if err != nil {
		return nil, err
	}
	body, err := bacReply(frame, m[0].invoke, bacReadPropertyMultiple)
	if err != nil {
		return nil, err
	}
	results := make([]bacResult, len(m))
	for len(body) > 0 {
		// [0] object, [1] list containing exactly one [2] property and its result.
		if len(body) < 9 || body[0] != 0x0c || body[5] != 0x1e || body[6] != 0x29 {
			return nil, bacMalformed
		}
		id := binary.BigEndian.Uint32(body[1:])
		i, ok := pending[id]
		if !ok || body[7] != bacPresentValue {
			return nil, bacMismatch
		}
		delete(pending, id)
		result, rest, err := m[i].readResult(body[8:])
		if err != nil {
			return nil, err
		}
		results[i] = result
		body = rest
	}
	if len(pending) != 0 {
		return nil, bacMismatch
	}
	return results, nil
}

// readResult consumes the choice and the enclosing list's closing tag.
func (r bacRead) readResult(b []byte) (bacResult, []byte, error) {
	var result bacResult
	var tail []byte
	switch b[0] {
	case 0x4e: // [4] propertyValue
		result.value, tail, result.err = r.scalar(b[1:])
		if result.err == bacMalformed {
			return bacResult{}, nil, bacMalformed
		}
	case 0x5e: // [5] propertyAccessError inside the ComplexACK
		class, rest := bacErrorEnum(b[1:])
		code, end := bacErrorEnum(rest)
		result.err = bacRefusal{pdu: 0x30, class: class, code: code}
		tail = end
	default:
		return bacResult{}, nil, bacMalformed
	}
	if len(tail) < 2 || tail[0] != b[0]+1 || tail[1] != 0x1f {
		return bacResult{}, nil, bacMalformed
	}
	return result, tail[2:], nil
}
