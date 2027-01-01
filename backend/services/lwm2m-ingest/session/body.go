// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package session

import (
	"errors"

	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/net/blockwise"
	"github.com/plgd-dev/go-coap/v3/udp/client"
)

// BodyLimit bounds one representation. Zero preserves the default wire
// behavior. 64 KiB allows 64 full 1024-byte blocks
// for SenML batches, registration links and Device Info text/TLV.
type BodyLimit int64

const (
	MaxBodyBytes     BodyLimit = 64 << 10
	PreviewBodyLimit BodyLimit = 0
)

// LimitFor selects the same byte budget before reassembly and before copying.
func LimitFor(preview bool) BodyLimit {
	if preview {
		return MaxBodyBytes
	}
	return PreviewBodyLimit
}

// ErrBodyTooLarge distinguishes an oversized registration from a failed read.
var ErrBodyTooLarge = errors.New("LwM2M body exceeds limit")

// Monitor runs on each decoded DTLS datagram, before either RouteReplies or
// go-coap's block cache. In v3.9.2 dtls/server.createConn keeps BlockWise
// private. net/blockwise.processCachedReceivedBlock only appends at the
// current payload length, so NUM * block size is the accumulated length for
// every append, even across size changes. Retransmits incur no second charge.
// Drop only this datagram. A monitor error would tear down the connection.
func (limit BodyLimit) Monitor(_ *client.Conn, m *pool.Message) (bool, error) {
	if limit == 0 {
		return false, nil
	}
	block, size := message.Block1, message.Size1
	if m.Code() >= 64 { // CoAP response classes carry payloads in Block2.
		block, size = message.Block2, message.Size2
	}
	if m.HasOption(size) {
		declared, err := m.GetOptionUint32(size)
		if err != nil || int64(declared) > int64(limit) {
			return true, nil
		}
	}

	var offset int64
	var more bool
	if m.HasOption(block) {
		raw, err := m.GetOptionUint32(block)
		szx, num, next, decodeErr := blockwise.DecodeBlockOption(raw)
		if err != nil || decodeErr != nil || szx > blockwise.SZX1024 {
			return true, nil
		}
		offset, more = num*szx.Size(), next
	}
	n, err := m.BodySize()
	end := offset + n
	return err != nil || end > int64(limit) || more && end == int64(limit), nil
}

// ReadBody checks the actual seekable body before pool.Message.ReadBody
// allocates its copy. This covers single messages and completed assemblies.
func (limit BodyLimit) ReadBody(m *pool.Message) ([]byte, error) {
	if limit > 0 {
		n, err := m.BodySize()
		if err != nil {
			return nil, err
		}
		if n > int64(limit) {
			return nil, ErrBodyTooLarge
		}
	}
	return m.ReadBody()
}
