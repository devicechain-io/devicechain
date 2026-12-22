// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"github.com/stretchr/testify/require"
	"net"
	"os"
	"testing"
	"time"
)

func TestSourceLimit(t *testing.T) {
	now := time.Now()
	rate := &OwnerLimit{total: 3, perSource: 2, window: time.Second}
	require.True(t, rate.Take("a", now))
	require.True(t, rate.Take("a", now))
	require.False(t, rate.Take("a", now), "its share")
	require.True(t, rate.Take("b", now))
	require.False(t, rate.Take("c", now), "the total")
	require.Len(t, rate.held, 2, "a refused source takes no memory")
	require.False(t, rate.Take("a", now.Add(time.Second-1)))
	require.True(t, rate.Take("a", now.Add(time.Second)), "the next window")

	held := &OwnerLimit{total: 1, perSource: 1}
	require.True(t, held.Take("a", now))
	require.False(t, held.Take("b", now.Add(time.Hour)), "held, not timed")
	held.Give("a")
	require.Empty(t, held.held)
	require.True(t, held.Take("b", now))

	require.Equal(t, "10.0.0.1", OwnerSource("10.0.0.1:99"))
	require.Equal(t, "::1", OwnerSource("[::1]:99"))
}

func TestOwnerListenerClosesConnectionsOverTheLimit(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer inner.Close()
	l := boundedListener{inner, &OwnerLimit{total: 5, perSource: 1}}
	accepted := make(chan net.Conn, 5)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", inner.Addr().String())
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		require.NoError(t, c.SetReadDeadline(time.Now().Add(10*time.Second)))
		return c
	}
	dial()
	first := <-accepted
	_, err = dial().Read(make([]byte, 1))
	require.Error(t, err)
	require.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the second connection was left open")
	require.Empty(t, accepted)
	require.NoError(t, first.Close())
	_ = first.Close() // closing twice gives one place back
	dial()
	defer (<-accepted).Close()
	require.Equal(t, 1, l.conns.count)
}
