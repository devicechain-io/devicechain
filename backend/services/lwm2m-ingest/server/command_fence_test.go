// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	replies "github.com/devicechain-io/dc-lwm2m-ingest/session"
	piondtls "github.com/pion/dtls/v3"
	coapdtls "github.com/plgd-dev/go-coap/v3/dtls"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/options"
	"github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An actual DTLS session must leave a Block2 reply to the dispatcher.
// Otherwise go-coap issues a second GET under the first confirmation.
func TestCommandFenceNoAutomaticBlockGET(t *testing.T) {
	large := strings.Repeat("</3441/0>,", 250)
	session := make(chan mux.Conn, 1)
	srv, err := newServer(Config{Addr: "127.0.0.1:0", MaxSessions: 1,
		Credentials: map[string][]byte{testIdentity: testPSK}}, Metrics{}, true, replies.MaxBodyBytes, func(r *mux.Router) error {
		return r.Handle("/rd", mux.HandlerFunc(func(w mux.ResponseWriter, m *mux.Message) {
			body, err := replies.MaxBodyBytes.ReadBody(m.Message)
			assert.NoError(t, err)
			assert.Equal(t, large, string(body))
			session <- w.Conn()
			if err := w.SetResponse(codes.Created, message.TextPlain, nil); err != nil {
				t.Error(err)
			}
		}))
	})
	require.NoError(t, err)
	go func() { _ = srv.Serve() }()
	t.Cleanup(srv.Stop)

	var gets atomic.Int32
	router := mux.NewRouter()
	router.HandleFunc("/3/0/0", func(w mux.ResponseWriter, r *mux.Message) {
		assert.NoError(t, w.SetResponse(codes.Content, message.TextPlain, strings.NewReader(large)))
	})
	// Observe follow-up GETs must serve the same value as block zero.
	var current atomic.Value
	current.Store(large)
	router.HandleFunc("/3441/0", func(w mux.ResponseWriter, r *mux.Message) {
		assert.NoError(t, w.SetResponse(codes.Content, message.TextPlain, strings.NewReader(current.Load().(string))))
		if r.HasOption(message.Observe) {
			w.Message().SetObserve(1)
		}
	})
	device, err := coapdtls.Dial(srv.Addr().String(), &piondtls.Config{
		PSK:             func([]byte) ([]byte, error) { return testPSK, nil },
		PSKIdentityHint: []byte(testIdentity),
		CipherSuites:    []piondtls.CipherSuiteID{piondtls.TLS_PSK_WITH_AES_128_CCM_8},
	}, options.WithMux(router), options.WithRequestMonitor(func(_ *client.Conn, m *pool.Message) (bool, error) {
		if path, _ := m.Path(); path == "/3/0/0" {
			gets.Add(1)
		}
		return false, nil
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = device.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reg, err := device.Post(ctx, "/rd", message.AppLinkFormat, strings.NewReader(large))
	require.NoError(t, err)
	require.Equal(t, codes.Created, reg.Code())
	device.ReleaseMessage(reg)
	conn := <-session
	require.Implements(t, (*interface{ GetMessageID() int32 })(nil), conn)
	req, err := conn.NewGetRequest(ctx, "/3/0/0")
	require.NoError(t, err)
	defer conn.ReleaseMessage(req)
	req.SetType(message.NonConfirmable)
	cc := conn.(*client.Conn)
	req.SetMessageID(cc.GetMessageID())
	reply, forget, err := replies.ExpectReply(cc, req.Token())
	require.NoError(t, err)
	defer forget()
	require.NoError(t, cc.Session().WriteMessage(req))
	select {
	case resp := <-reply:
		require.True(t, resp.HasOption(message.Block2))
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// While that token is still reserved, Observe reassembles on the same session.
	observed := make(chan string, 1)
	watch, err := conn.NewObserveRequest(ctx, "/3441/0")
	require.NoError(t, err)
	defer conn.ReleaseMessage(watch)
	token := append(message.Token(nil), watch.Token()...)
	_, err = conn.DoObserve(watch, func(m *pool.Message) {
		body, err := replies.MaxBodyBytes.ReadBody(m)
		assert.NoError(t, err)
		observed <- string(body)
	})
	require.NoError(t, err)
	select {
	case got := <-observed:
		require.Equal(t, large, got)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	update := device.AcquireMessage(ctx)
	defer device.ReleaseMessage(update)
	update.SetCode(codes.Content)
	update.SetToken(token)
	update.SetType(message.Confirmable)
	update.SetObserve(2)
	update.SetContentFormat(message.TextPlain)
	changed := strings.ReplaceAll(large, "/0>", "/1>")
	current.Store(changed)
	update.SetBody(strings.NewReader(changed))
	require.NoError(t, device.WriteMessage(update))
	select {
	case got := <-observed:
		require.Equal(t, changed, got)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Equal(t, int32(1), gets.Load())
	// A normal Read uses automatic Block2 reassembly.
	read, err := conn.Get(ctx, "/3/0/0")
	require.NoError(t, err)
	defer conn.ReleaseMessage(read)
	body, err := replies.MaxBodyBytes.ReadBody(read)
	require.NoError(t, err)
	require.Equal(t, large, string(body))
}
