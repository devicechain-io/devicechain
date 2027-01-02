// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"encoding/binary"
	"fmt"
)

const (
	bacMaxDatagram = 512
	bacMaxAPDU     = 480
	bacHeader      = 6 // BVLC (4) and local NPDU (2)
)

type bacFailure string

func (e bacFailure) Error() string { return string(e) }

const (
	bacMalformed bacFailure = "invalid BACnet frame"
	bacMismatch  bacFailure = "unexpected BACnet reply"
	bacSegmented bacFailure = "segmented BACnet reply"
)

// bacAPDU admits only Original-Unicast-NPDU, version 1, local normal-priority
// replies. The control byte excludes network messages and both address fields.
func bacAPDU(frame []byte) ([]byte, error) {
	if len(frame) <= bacHeader || len(frame) > bacMaxDatagram ||
		frame[0] != 0x81 || frame[1] != 0x0a || int(binary.BigEndian.Uint16(frame[2:])) != len(frame) ||
		frame[4] != 1 || frame[5] != 0 || len(frame)-bacHeader > bacMaxAPDU {
		return nil, bacMalformed
	}
	return frame[bacHeader:], nil
}

// Only a complete, correlated refusal carries a remote reason. In particular,
// Reject (unrecognized service) matters for future multiple-read fallback.
type bacRefusal struct {
	pdu   byte
	class uint16
	code  uint16
}

func (e bacRefusal) Error() string {
	return fmt.Sprintf("BACnet PDU %#x class %d code %d", e.pdu, e.class, e.code)
}

// bacReply returns only the service body of an unsegmented ComplexACK.
func bacReply(frame []byte, invoke, service byte) ([]byte, error) {
	p, err := bacAPDU(frame)
	if err != nil {
		return nil, err
	}
	if len(p) < 3 {
		return nil, bacMalformed
	}
	if p[1] != invoke {
		return nil, bacMismatch
	}
	switch p[0] {
	case 0x60, 0x71: // Reject or server Abort: no service choice on the wire
		if len(p) != 3 {
			return nil, bacMalformed
		}
		return nil, bacRefusal{pdu: p[0], code: uint16(p[2])}
	case 0x38, 0x3c: // segmented ComplexACK, final or more follows
		if len(p) < 6 || p[3] == 0 || p[3] > 127 {
			return nil, bacMalformed
		}
		if p[4] != service {
			return nil, bacMismatch
		}
		return nil, bacSegmented
	case 0x30, 0x50: // ComplexACK or Error
		if p[2] != service {
			return nil, bacMismatch
		}
		if p[0] == 0x30 {
			return p[3:], nil
		}
		class, rest := bacErrorEnum(p[3:])
		code, tail := bacErrorEnum(rest)
		if tail == nil || len(tail) != 0 {
			return nil, bacMalformed
		}
		return nil, bacRefusal{pdu: p[0], class: class, code: code}
	}
	return nil, bacMalformed
}

// Error class and code use minimally encoded application Enumerated values.
// A nil remainder signals a malformed field, distinct from an empty suffix.
func bacErrorEnum(b []byte) (uint16, []byte) {
	if len(b) >= 2 && b[0] == 0x91 {
		return uint16(b[1]), b[2:]
	}
	if len(b) >= 3 && b[0] == 0x92 && b[1] != 0 {
		return binary.BigEndian.Uint16(b[1:]), b[3:]
	}
	return 0, nil
}
