// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bytes"
	"encoding/binary"
	"unicode/utf8"

	"github.com/eclipse/paho.golang/packets"
)

const (
	maxPacketPropertyBytes  = 16 << 10
	maxPacketUserProperties = 32
)

type propertyBudget struct {
	bytes int
	users int
}

// wireFields walks slices of an already bounded packet. Paho allocates some fields from their
// length prefixes and accepts truncated property blocks, so check the framing before Unpack.
type wireFields struct {
	data   []byte
	err    error
	budget propertyBudget
}

func (r *wireFields) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n > len(r.data) {
		r.err = errMalformed
		return nil
	}
	s := r.data[:n]
	r.data = r.data[n:]
	return s
}

func (r *wireFields) ReadByte() (byte, error) {
	if b := r.take(1); b != nil {
		return b[0], nil
	}
	return 0, r.err
}

func (r *wireFields) octet() byte {
	b, _ := r.ReadByte()
	return b
}

func (r *wireFields) uint16() uint16 {
	if b := r.take(2); b != nil {
		return binary.BigEndian.Uint16(b)
	}
	return 0
}

func (r *wireFields) binary() []byte {
	n := r.uint16()
	return r.take(int(n))
}

func (r *wireFields) text() []byte {
	return r.checkText(r.binary())
}

func (r *wireFields) topic(limitError error) []byte {
	n := r.uint16()
	if int(n) > maxTopicBytes {
		r.err = limitError
		return nil
	}
	return r.checkText(r.take(int(n)))
}

func (r *wireFields) checkText(value []byte) []byte {
	if !utf8.Valid(value) || bytes.IndexByte(value, 0) >= 0 {
		r.err = errMalformed
	}
	return value
}

func (r *wireFields) properties(typ byte, will bool) []byte {
	n, err := readVBI(r)
	if err != nil {
		r.err = err
		return nil
	}
	data := r.take(int(n))
	if r.err != nil {
		return nil
	}
	props, err := r.budget.checkFields(data, typ, will)
	r.err = err
	return props
}

func (b *propertyBudget) checkFields(data []byte, typ byte, will bool) ([]byte, error) {
	b.bytes += len(data)
	if b.bytes > maxPacketPropertyBytes {
		return nil, errQuota
	}
	r := wireFields{data: data}
	var seen [256]bool
	var forwarded []byte
	for len(r.data) > 0 && r.err == nil {
		start := r.data
		id := r.octet()
		if !propertyAllowed(typ, id, will) || (seen[id] && id != packets.PropUser) {
			return nil, errProtocol
		}
		seen[id] = true
		switch id {
		case packets.PropPayloadFormat, packets.PropRequestProblemInfo, packets.PropRequestResponseInfo:
			if r.octet() > 1 {
				return nil, errProtocol
			}
		case packets.PropReceiveMaximum:
			if r.uint16() == 0 && r.err == nil {
				return nil, errProtocol
			}
		case packets.PropTopicAlias, packets.PropTopicAliasMaximum:
			r.take(2)
		case packets.PropMaximumPacketSize:
			if b := r.take(4); b != nil && binary.BigEndian.Uint32(b) == 0 {
				return nil, errProtocol
			}
		case packets.PropMessageExpiry, packets.PropSessionExpiryInterval, packets.PropWillDelayInterval:
			r.take(4)
		case packets.PropSubscriptionIdentifier:
			v, err := readVBI(&r)
			if err != nil {
				return nil, err
			}
			if v == 0 {
				return nil, errProtocol
			}
		case packets.PropResponseTopic:
			topic := r.topic(errTopicNameLimit)
			if r.err == nil && (len(topic) == 0 || bytes.ContainsAny(topic, "+#")) {
				return nil, errProtocol
			}
		case packets.PropAuthMethod, packets.PropReasonString, packets.PropContentType:
			r.text()
		case packets.PropCorrelationData, packets.PropAuthData:
			r.binary()
		case packets.PropUser:
			// User Property is the only repeatable property allowed on inbound packets.
			b.users++
			if b.users > maxPacketUserProperties {
				return nil, errQuota
			}
			r.text()
			r.text()
		default:
			return nil, errProtocol
		}
		if typ == packets.PUBLISH && r.err == nil {
			switch id {
			case packets.PropPayloadFormat, packets.PropContentType, packets.PropResponseTopic,
				packets.PropCorrelationData, packets.PropUser:
				forwarded = append(forwarded, start[:len(start)-len(r.data)]...)
			}
		}
	}
	if r.err == nil && typ == packets.CONNECT && !will &&
		(seen[packets.PropAuthMethod] || seen[packets.PropAuthData]) {
		return nil, errEnhancedAuth
	}
	return forwarded, r.err
}

func propertyAllowed(typ, id byte, will bool) bool {
	switch id {
	case packets.PropPayloadFormat, packets.PropContentType, packets.PropResponseTopic,
		packets.PropCorrelationData, packets.PropMessageExpiry:
		return will || typ == packets.PUBLISH
	case packets.PropWillDelayInterval:
		return will
	case packets.PropUser:
		return true
	case packets.PropServerReference:
		return false // server-to-client only
	case packets.PropSubscriptionIdentifier:
		return typ == packets.SUBSCRIBE
	default:
		return !will && packets.ValidateID(typ, id)
	}
}

func checkPacketBody(typ, flags byte, body []byte) ([]byte, error) {
	r := wireFields{data: body}
	var props []byte
	switch typ {
	case packets.CONNECT:
		r.take(7) // protocol name and level already checked
		connectFlags := r.octet()
		if connectFlags&1 != 0 || connectFlags&0x1c == 0x1c ||
			(connectFlags&4 == 0 && connectFlags&0x38 != 0) {
			return nil, errMalformed
		}
		r.take(2) // keepalive
		r.properties(typ, false)
		r.text() // client ID
		if connectFlags&4 != 0 {
			r.properties(typ, true)
			r.topic(errTopicNameLimit)
			r.binary()
		}
		if connectFlags&0x80 != 0 {
			r.text() // username
		}
		if connectFlags&0x40 != 0 {
			r.binary() // password
		}
	case packets.PUBLISH:
		qos := (flags >> 1) & 3
		if qos == 3 || (qos == 0 && flags&8 != 0) {
			return nil, errMalformed
		}
		r.topic(errTopicNameLimit)
		if qos > 0 {
			r.packetID()
		}
		props = r.properties(typ, false)
		r.data = nil // payload consumes the rest of the packet
	case packets.SUBSCRIBE, packets.UNSUBSCRIBE:
		r.packetID()
		r.properties(typ, false)
		if len(r.data) == 0 && r.err == nil {
			return nil, errMalformed
		}
		for count := 0; len(r.data) > 0 && r.err == nil; count++ {
			if count >= 4*maxSubscriptions {
				return nil, errQuota
			}
			filter := r.topic(errTopicFilterLimit)
			if typ == packets.SUBSCRIBE {
				options := r.octet()
				if options&0xc0 != 0 || options&3 == 3 || options&0x30 == 0x30 {
					return nil, errMalformed
				}
				if options&4 != 0 && bytes.HasPrefix(filter, []byte("$share/")) {
					return nil, errProtocol
				}
			}
		}
	case packets.PUBACK, packets.PUBREC, packets.PUBREL, packets.PUBCOMP:
		r.packetID()
		fallthrough
	case packets.DISCONNECT, packets.AUTH:
		if len(r.data) > 0 {
			r.octet() // reason code
		}
		if len(r.data) > 0 {
			r.properties(typ, false)
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	if len(r.data) != 0 {
		return nil, errMalformed
	}
	return props, nil
}

func (r *wireFields) packetID() {
	if r.uint16() == 0 && r.err == nil {
		r.err = errProtocol
	}
}
