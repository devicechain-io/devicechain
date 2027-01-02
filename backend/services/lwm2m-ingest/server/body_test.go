// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-lwm2m-ingest/session"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/stretchr/testify/require"
)

// Keep another authenticated connection live across a rejected Block1 upload.
// Both devices must still be able to use their original sessions afterwards.
func TestOversizeRegistrationIsolated(t *testing.T) {
	const limit = int(session.MaxBodyBytes)
	srv, err := newServer(Config{Addr: "127.0.0.1:0", MaxSessions: 2,
		Credentials: map[string][]byte{testIdentity: testPSK, "peer": testPSK}}, Metrics{}, false, session.MaxBodyBytes, func(r *mux.Router) error {
		return r.Handle("/rd", mux.HandlerFunc(func(w mux.ResponseWriter, m *mux.Message) {
			body, err := m.ReadBody()
			if err != nil || len(body) > limit {
				t.Errorf("oversized registration reached mux: %d bytes, %v", len(body), err)
			}
			if err := w.SetResponse(codes.Created, message.TextPlain, nil); err != nil {
				t.Error(err)
			}
		}))
	})
	require.NoError(t, err)
	go func() { _ = srv.Serve() }()
	t.Cleanup(srv.Stop)
	peer, err := dialCoap(t, srv.Addr().String(), "peer", testPSK)
	require.NoError(t, err)
	t.Cleanup(func() { _ = peer.Close() })
	device, err := dialCoap(t, srv.Addr().String(), testIdentity, testPSK)
	require.NoError(t, err)
	t.Cleanup(func() { _ = device.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	links := "</3303/0>" + strings.Repeat(" ", limit-len("</3303/0>"))
	first, err := peer.Post(ctx, "/rd", message.AppLinkFormat, strings.NewReader(links))
	require.NoError(t, err)
	require.Equal(t, codes.Created, first.Code())
	peer.ReleaseMessage(first)

	short, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	_, err = device.Post(short, "/rd", message.AppLinkFormat, strings.NewReader(links+"x"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	for _, conn := range []mux.Conn{peer, device} {
		resp, err := conn.Post(ctx, "/rd", message.AppLinkFormat, strings.NewReader("</3303/1>"))
		require.NoError(t, err)
		require.Equal(t, codes.Created, resp.Code())
		conn.ReleaseMessage(resp)
	}
}
