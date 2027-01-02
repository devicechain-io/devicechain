// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package session

import (
	"bytes"
	"testing"

	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/net/blockwise"
	"github.com/stretchr/testify/require"
)

func TestBodyReadLimit(t *testing.T) {
	m := pool.NewMessage(t.Context())
	data := make([]byte, (64<<10)+1)
	m.SetBody(bytes.NewReader(data))
	m.SetOptionUint32(message.Size2, 1)
	got, err := MaxBodyBytes.ReadBody(m)
	require.Error(t, err)
	require.Nil(t, got)
	got, err = BodyLimit(0).ReadBody(m)
	require.NoError(t, err)
	require.Equal(t, data, got, "Preview off preserves today's reads")
	m.SetBody(bytes.NewReader(data[1:]))
	got, err = MaxBodyBytes.ReadBody(m)
	require.NoError(t, err)
	require.Equal(t, data[1:], got)
}

func TestLowDeclaredSizeCannotHideOverflow(t *testing.T) {
	for _, code := range []codes.Code{codes.POST, codes.Content} {
		block, size := message.Block1, message.Size1
		if code == codes.Content {
			block, size = message.Block2, message.Size2
		}
		m := pool.NewMessage(t.Context())
		m.SetCode(code)
		m.SetOptionUint32(size, 1)
		m.SetBody(bytes.NewReader([]byte{1}))
		m.SetOptionUint32(block, 64<<4|6) // last, offset 65536
		drop, err := MaxBodyBytes.Monitor(nil, m)
		require.NoError(t, err)
		require.True(t, drop, "%v passed a final byte beyond the budget", code)
	}
}

func TestRejectBeforeLastBlock(t *testing.T) {
	m := pool.NewMessage(t.Context())
	m.SetCode(codes.Content)
	m.SetObserve(1)
	m.SetBody(bytes.NewReader(make([]byte, 1024)))
	m.SetOptionUint32(message.Block2, 64<<4|8|6) // M=1, no Size2
	drop, err := MaxBodyBytes.Monitor(nil, m)
	require.NoError(t, err)
	require.True(t, drop, "a continuation over the cap would enter the block cache")
}

func FuzzObserveBlocks(f *testing.F) {
	f.Add(uint32(14), uint32(0), uint16(1024))
	f.Add(uint32(63<<4|6), uint32(65536), uint16(1024))
	f.Add(uint32(64<<4|14), uint32(2), uint16(1024))
	f.Add(uint32(4095<<4), uint32(0), uint16(17))
	f.Add(^uint32(0), ^uint32(0), uint16(0))
	f.Fuzz(func(t *testing.T, option, declared uint32, length uint16) {
		m := pool.NewMessage(t.Context())
		m.SetCode(codes.Content)
		m.SetObserve(0)
		m.SetOptionUint32(message.Block2, option)
		if declared != 0 {
			m.SetOptionUint32(message.Size2, declared)
		}
		m.SetBody(bytes.NewReader(make([]byte, length)))
		drop, err := MaxBodyBytes.Monitor(nil, m)
		require.NoError(t, err)
		szx, num, more, err := blockwise.DecodeBlockOption(option)
		if err != nil || szx > blockwise.SZX1024 {
			require.True(t, drop)
			return
		}
		end := num*szx.Size() + int64(length)
		if declared > 65536 || end > 65536 || more && end == 65536 {
			require.True(t, drop)
		} else if int64(length) == szx.Size() {
			require.False(t, drop)
		}
	})
}
