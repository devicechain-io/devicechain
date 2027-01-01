// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-lwm2m-ingest/session"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/net/blockwise"
)

var errCommandBlock = errors.New("invalid or unsupported LwM2M command block")

// Keep one prepared method, URI and token for the transfer. Derive each
// offset locally. A peer cannot request a replay or turn a PUT/POST result
// into a second actuation by returning Block2.
func commandBlocks(ctx context.Context, req *pool.Message, body string,
	send func(context.Context, *pool.Message) (*pool.Message, error)) (*pool.Message, error) {
	szx := blockwise.SZX1024
	if req.Code() != codes.GET {
		total := int64(len(body)) // prepareCommand already enforced maxWriteValueBytes
		split := total > szx.Size()
		for off := int64(0); ; {
			end := min(off+szx.Size(), total)
			num := off / szx.Size()
			if split {
				option, err := blockwise.EncodeBlockOption(szx, num, end < total)
				if err != nil {
					return nil, err
				}
				req.SetOptionUint32(message.Block1, option)
				req.SetOptionUint32(message.Size1, uint32(total))
				req.SetBody(strings.NewReader(body[off:end]))
			}
			resp, err := send(ctx, req)
			if err != nil || !isSuccess(resp.Code()) {
				return resp, err
			}
			if resp.HasOption(message.Block2) || (resp.Code() == codes.Continue) != (end < total) {
				return nil, errCommandBlock
			}
			if !split {
				if resp.HasOption(message.Block1) {
					return nil, errCommandBlock
				}
				return resp, nil
			}
			ack, err := resp.GetOptionUint32(message.Block1)
			size, n, more, decodeErr := blockwise.DecodeBlockOption(ack)
			if err != nil || decodeErr != nil || size > szx || n != num || more != (end < total) {
				return nil, errCommandBlock
			}
			if end == total {
				return resp, nil
			}
			off, szx = end, size
		}
	}

	var data, etag []byte
	var format message.MediaType
	var total uint32
	for num := int64(0); ; num++ {
		resp, err := send(ctx, req)
		if err != nil || !isSuccess(resp.Code()) {
			return resp, err
		}
		if resp.HasOption(message.Block1) || resp.Code() == codes.Continue {
			return nil, errCommandBlock
		}
		if num == 0 && !resp.HasOption(message.Block2) {
			return resp, nil
		}
		block, err := resp.GetOptionUint32(message.Block2)
		size, n, more, decodeErr := blockwise.DecodeBlockOption(block)
		if err != nil || decodeErr != nil || size > blockwise.SZX1024 || n != num || resp.Code() != codes.Content {
			return nil, errCommandBlock
		}
		tag, _ := resp.GetOptionBytes(message.ETag)
		current, _ := resp.ContentFormat()
		if num == 0 {
			szx, etag, format = size, tag, current
		}
		if resp.HasOption(message.Size2) {
			length, err := resp.GetOptionUint32(message.Size2)
			if err != nil || length > maxReadPayloadBytes || total != 0 && total != length {
				return nil, errCommandBlock
			}
			total = length
		}
		remaining := int64(maxReadPayloadBytes - len(data))
		part, err := session.BodyLimit(min(size.Size(), remaining)).ReadBody(resp)
		if err != nil || size != szx || !bytes.Equal(tag, etag) || current != format ||
			more && int64(len(part)) != size.Size() {
			return nil, errCommandBlock
		}
		data = append(data, part...)
		if total != 0 && (len(data) > int(total) || more != (len(data) < int(total))) {
			return nil, errCommandBlock
		}
		if !more {
			resp.SetBody(bytes.NewReader(data))
			return resp, nil
		}
		if len(data) == maxReadPayloadBytes {
			return nil, errCommandBlock
		}
		next, err := blockwise.EncodeBlockOption(szx, num+1, false)
		if err != nil {
			return nil, err
		}
		req.SetOptionUint32(message.Block2, next)
	}
}
