// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	piondtls "github.com/pion/dtls/v3"
	coapdtls "github.com/plgd-dev/go-coap/v3/dtls"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/net/blockwise"
	"github.com/plgd-dev/go-coap/v3/options"
	"github.com/stretchr/testify/require"
)

// An actual DTLS session must leave a Block2 reply to the dispatcher.
// Otherwise go-coap issues a second GET under the first confirmation.
func TestCommandFenceNoAutomaticBlockGET(t *testing.T) {
	session := make(chan mux.Conn, 1)
	srv, err := newServer(Config{Addr: "127.0.0.1:0", MaxSessions: 1,
		Credentials: map[string][]byte{testIdentity: testPSK}}, Metrics{}, true, func(r *mux.Router) error {
		return r.Handle("/rd", mux.HandlerFunc(func(w mux.ResponseWriter, _ *mux.Message) {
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
		// 16-byte blocks. The first reply advertises another block.
		block := byte(0x08)
		if gets.Add(1) > 1 {
			block = 0x10
		}
		if err := w.SetResponse(codes.Content, message.TextPlain, strings.NewReader("0123456789abcdef"),
			message.Option{ID: message.Block2, Value: []byte{block}}); err != nil {
			t.Error(err)
		}
	})
	device, err := coapdtls.Dial(srv.Addr().String(), &piondtls.Config{
		PSK:             func([]byte) ([]byte, error) { return testPSK, nil },
		PSKIdentityHint: []byte(testIdentity),
		CipherSuites:    []piondtls.CipherSuiteID{piondtls.TLS_PSK_WITH_AES_128_CCM_8},
	}, options.WithMux(router), options.WithBlockwise(false, blockwise.SZX1024, 0))
	require.NoError(t, err)
	t.Cleanup(func() { _ = device.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reg, err := device.Post(ctx, "/rd", message.TextPlain, nil)
	require.NoError(t, err)
	require.Equal(t, codes.Created, reg.Code())
	device.ReleaseMessage(reg)
	conn := <-session
	require.Implements(t, (*interface{ GetMessageID() int32 })(nil), conn)
	req, err := conn.NewGetRequest(ctx, "/3/0/0")
	require.NoError(t, err)
	defer conn.ReleaseMessage(req)
	req.SetType(message.NonConfirmable)
	resp, err := conn.Do(req)
	require.Equal(t, int32(1), gets.Load())
	require.NoError(t, err)
	defer conn.ReleaseMessage(resp)
	require.True(t, resp.HasOption(message.Block2))
}
