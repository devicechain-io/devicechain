// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/eclipse/paho.golang/packets"
)

// The wire codec is Eclipse Paho's (github.com/eclipse/paho.golang/packets). Its ReadPacket is not
// used: it allocates whatever Remaining Length the peer declares before reading a byte of it, and it
// decodes a 3.1.1 CONNECT as if it were 5 (it reads a properties block that is not there). So the
// fixed header is read here, the size is capped BEFORE any allocation, the protocol version is
// checked before the CONNECT is unpacked, the fixed-header flags are validated, and only then is the
// body handed to paho's per-packet Unpack.

var (
	errMalformed   = errors.New("malformed packet")
	errTooLarge    = errors.New("packet exceeds the maximum packet size")
	errNotVersion5 = errors.New("protocol version is not 5")
)

// readPacket reads one control packet of at most maxSize bytes of Remaining Length.
func readPacket(r *bufio.Reader, maxSize uint32) (cp *packets.ControlPacket, err error) {
	first, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	typ, flags := first>>4, first&0x0F
	remaining, err := readVBI(r)
	if err != nil {
		return nil, err
	}
	if uint64(remaining) > uint64(maxSize) {
		return nil, errTooLarge
	}
	if !flagsValid(typ, flags) {
		return nil, errMalformed
	}
	body := make([]byte, remaining)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	if typ == packets.CONNECT {
		if v, ok := connectVersion(body); !ok {
			return nil, errMalformed
		} else if v != 5 {
			return nil, errNotVersion5
		}
	}
	cp = packets.NewControlPacket(typ)
	if cp == nil {
		return nil, errMalformed
	}
	if typ == packets.PUBLISH {
		p := cp.Content.(*packets.Publish)
		p.QoS = (flags >> 1) & 0x3
		p.Duplicate = flags&0x8 != 0
		p.Retain = flags&0x1 != 0
		if p.QoS == 3 {
			return nil, errMalformed
		}
	}
	// A decoder bug must cost one connection, never the process.
	defer func() {
		if rec := recover(); rec != nil {
			cp, err = nil, fmt.Errorf("%w: decoder panic: %v", errMalformed, rec)
		}
	}()
	if err := cp.Content.Unpack(bytes.NewBuffer(body)); err != nil {
		return nil, fmt.Errorf("%w: %v", errMalformed, err)
	}
	return cp, nil
}

// readVBI reads a Variable Byte Integer of at most four bytes (a fifth is malformed).
func readVBI(r *bufio.Reader) (uint32, error) {
	var v uint32
	for i := 0; i < 4; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		v |= uint32(b&0x7F) << (7 * i)
		if b&0x80 == 0 {
			return v, nil
		}
	}
	return 0, errMalformed
}

// flagsValid applies the fixed-header flag rules of MQTT 5 §2.1.3.
func flagsValid(typ, flags byte) bool {
	switch typ {
	case packets.PUBLISH:
		return true
	case packets.PUBREL, packets.SUBSCRIBE, packets.UNSUBSCRIBE:
		return flags == 0x2
	case packets.CONNECT, packets.PUBACK, packets.PUBREC, packets.PUBCOMP, packets.PINGREQ,
		packets.DISCONNECT, packets.AUTH:
		return flags == 0
	default: // server-to-client types, or reserved
		return false
	}
}

// connectVersion reads the protocol level from a CONNECT body ("MQTT" then the level byte).
func connectVersion(body []byte) (byte, bool) {
	if len(body) < 7 || body[0] != 0 || body[1] != 4 || string(body[2:6]) != "MQTT" {
		return 0, false
	}
	return body[6], true
}
