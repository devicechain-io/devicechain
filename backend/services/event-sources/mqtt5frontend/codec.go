// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"

	"github.com/eclipse/paho.golang/packets"
)

// The wire codec is Eclipse Paho's (github.com/eclipse/paho.golang/packets). Its ReadPacket is not
// used: it allocates whatever Remaining Length the peer declares before reading a byte of it, and it
// decodes a 3.1.1 CONNECT as if it were 5 (it reads a properties block that is not there). So the
// fixed header is read here, the size is capped BEFORE any allocation, the protocol version is
// checked before the CONNECT is unpacked, the fixed-header flags are validated, and only then is the
// body handed to paho's per-packet Unpack.

var (
	errMalformed        = errors.New("malformed packet")
	errProtocol         = errors.New("protocol error")
	errQuota            = errors.New("packet exceeds a decoding quota")
	errTooLarge         = errors.New("packet exceeds the maximum packet size")
	errNotVersion5      = errors.New("protocol version is not 5")
	errEnhancedAuth     = errors.New("enhanced authentication is unsupported")
	errTopicNameLimit   = errors.New("topic name exceeds the size limit")
	errTopicFilterLimit = errors.New("topic filter exceeds the size limit")
)

const maxRemainingLength = (1 << 28) - 1

type incomingPacket struct {
	*packets.ControlPacket
	forwardedProperties []byte
}

func vbiSize(n uint32) int {
	return max(1, (bits.Len32(n)+6)/7)
}

// readPacket checks the complete wire size and validates lengths within the body before decoding.
func readPacket(r *bufio.Reader, maxSize uint32) (incomingPacket, error) {
	var in incomingPacket
	first, err := r.ReadByte()
	if err != nil {
		return in, err
	}
	typ, flags := first>>4, first&0x0F
	remaining, err := readVBI(r)
	if err != nil {
		return in, err
	}
	if remaining+uint32(1+vbiSize(remaining)) > maxSize {
		return in, errTooLarge
	}
	if !flagsValid(typ, flags) {
		return in, errMalformed
	}
	var body []byte
	if remaining <= uint32(r.Size()) {
		body = make([]byte, remaining)
		if _, err := io.ReadFull(r, body); err != nil {
			return in, err
		}
	} else {
		// Grow with bytes received so a peer declaring a large packet cannot reserve that
		// much memory while it waits out the read deadline.
		body, err = io.ReadAll(io.LimitReader(r, int64(remaining)))
		if err != nil {
			return in, err
		}
		if len(body) != int(remaining) {
			return in, io.ErrUnexpectedEOF
		}
	}
	if typ == packets.CONNECT {
		if v, ok := connectVersion(body); !ok {
			return in, errMalformed
		} else if v != 5 {
			return in, errNotVersion5
		}
	}
	props, err := checkPacketBody(typ, flags, body)
	if err != nil {
		return in, err
	}
	cp := packets.NewControlPacket(typ)
	cp.Flags = flags
	// MQTT 5 allows a zero-length DISCONNECT to imply Normal Disconnection.
	if typ == packets.DISCONNECT && len(body) == 0 {
		return incomingPacket{ControlPacket: cp}, nil
	}
	if typ == packets.PUBLISH {
		p := cp.Content.(*packets.Publish)
		p.QoS = (flags >> 1) & 0x3
		p.Duplicate = flags&0x8 != 0
		p.Retain = flags&0x1 != 0
	}
	if err := cp.Content.Unpack(bytes.NewBuffer(body)); err != nil {
		return in, errMalformed
	}
	return incomingPacket{ControlPacket: cp, forwardedProperties: props}, nil
}

// readVBI reads a Variable Byte Integer of at most four bytes (a fifth is malformed).
func readVBI(r io.ByteReader) (uint32, error) {
	var v uint32
	for i := 0; i < 4; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		v |= uint32(b&0x7F) << (7 * i)
		if b&0x80 == 0 {
			if vbiSize(v) != i+1 {
				return 0, errMalformed
			}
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
	if len(body) >= 7 && binary.BigEndian.Uint16(body) == 4 && string(body[2:6]) == "MQTT" {
		return body[6], true
	}
	if len(body) >= 9 && binary.BigEndian.Uint16(body) == 6 && string(body[2:8]) == "MQIsdp" && body[8] == 3 {
		return 3, true
	}
	return 0, false
}
