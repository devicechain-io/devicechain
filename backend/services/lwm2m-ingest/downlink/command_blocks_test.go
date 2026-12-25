// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	coapnet "github.com/plgd-dev/go-coap/v3/net"
	"github.com/plgd-dev/go-coap/v3/net/blockwise"
	"github.com/plgd-dev/go-coap/v3/options"
	"github.com/plgd-dev/go-coap/v3/udp"
	"github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/plgd-dev/go-coap/v3/udp/coder"
	"github.com/plgd-dev/go-coap/v3/udp/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const blockPath = "/3/0/0"

func blockPeer(t *testing.T, observe func(*pool.Message), serve mux.HandlerFunc, opts ...server.Option) *routeDevice {
	t.Helper()
	l, err := coapnet.NewListenUDP("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	router := mux.NewRouter()
	router.HandleFunc(blockPath, serve)
	s := udp.NewServer(append(opts, options.WithMux(router), options.WithRequestMonitor(func(_ *client.Conn, m *pool.Message) (bool, error) {
		if m.Code() >= codes.GET && m.Code() <= codes.PUT {
			observe(m)
		}
		return false, nil
	}))...)
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	t.Cleanup(func() { s.Stop(); _ = l.Close(); require.NoError(t, <-done) })
	return &routeDevice{addr: l.LocalAddr().String()}
}

// Pinned on 0ca270971. Only MID and random token bytes vary. The adapter has
// no SQL client. Its one confirm RPC costs two SQL statements (one command
// UPDATE) in command-delivery TestExternalHistoryDormantQueryCount.
func TestShadowCommandBlocks(t *testing.T) {
	var mu sync.Mutex
	var packets [][]byte
	var token message.Token
	value := strings.Repeat("0123456789abcdef", 65)
	dev := blockPeer(t, func(m *pool.Message) {
		mu.Lock()
		defer mu.Unlock()
		if token == nil {
			token = bytes.Clone(m.Token())
		}
		assert.Equal(t, token, m.Token())
		p, err := m.MarshalWithEncoder(coder.DefaultCoder)
		assert.NoError(t, err)
		packets = append(packets, append(bytes.Clone(p[:2]), p[12:]...))
	}, func(w mux.ResponseWriter, _ *mux.Message) {
		assert.NoError(t, w.SetResponse(codes.Content, message.TextPlain, strings.NewReader(value)))
	})
	cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: CommandRead, payload: `{"path":"/3/0/0"}`}
	d := dev.newPod(cd, false)
	d.opTimeout = 3 * time.Second
	d.dispatch(t.Context(), cd.live("broker"))
	require.Equal(t, []string{"confirm broker"}, cd.calls)
	require.Equal(t, []responseEnvelope{{CommandToken: "cmd", Success: true, Payload: &value, DispatchNonce: confirmation("n1")}}, d.responses.(*fakePublisher).responses())
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, [][]byte{[]byte("\x48\x01\xb13\x010\x010"), []byte("\x48\x01\xb13\x010\x010\xc1\x1e")}, packets)
}

func TestConfirmedShadowExchange(t *testing.T) {
	for _, wake := range []bool{false, true} {
		var count atomic.Int32
		value := strings.Repeat("x", 1300)
		dev := blockPeer(t, func(m *pool.Message) {
			assert.Equal(t, message.Confirmable, m.Type())
			count.Add(1)
		}, func(w mux.ResponseWriter, _ *mux.Message) {
			assert.NoError(t, w.SetResponse(codes.Content, message.TextPlain, strings.NewReader(value)))
		})
		cd := &routeCD{t: t, status: "SENT", nonce: "old", name: CommandRead, payload: `{"path":"/3/0/0"}`, confirm: "shadow"}
		d := dev.pod(cd)
		d.opTimeout = 5 * time.Second
		if wake {
			cd.status = statusParked
			require.False(t, d.drain(t.Context(), drainJob{"t", "device"}).failed)
			require.Equal(t, []string{"pending", "mark", "confirm n2"}, cd.calls)
		} else {
			d.dispatch(t.Context(), cd.live("old"))
			require.Equal(t, []string{"confirm old"}, cd.calls)
		}
		require.Equal(t, []responseEnvelope{{CommandToken: "cmd", Success: true, Payload: &value, DispatchNonce: cd.nonce}}, d.responses.(*fakePublisher).responses())
		require.Equal(t, int32(3), count.Load())
	}
}

func TestCommandBlockConfirmations(t *testing.T) {
	value := strings.Repeat("a", 1024) + strings.Repeat("b", 1024) + "tail"
	for _, name := range []string{CommandRead, CommandWrite, CommandExecute} {
		for _, closed := range []bool{false, true} {
			test := name
			if closed {
				test += "/closed"
			}
			t.Run(test, func(t *testing.T) {
				cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: name, payload: `{"path":"/3/0/0"}`}
				code := codes.GET
				switch name {
				case CommandWrite:
					code, cd.payload = codes.PUT, `{"path":"/3/0/0","value":"`+value+`"}`
				case CommandExecute:
					code, cd.payload = codes.POST, `{"path":"/3/0/0","args":"`+value+`"}`
				}
				var count atomic.Int32
				dev := blockPeer(t, func(m *pool.Message) {
					assert.Equal(t, code, m.Code())
					assert.Equal(t, message.NonConfirmable, m.Type())
					n := count.Add(1) - 1
					if closed {
						cd.fenced.Store(true)
					}
					if code == codes.GET && n > 0 {
						b, err := m.GetOptionUint32(message.Block2)
						assert.NoError(t, err)
						assert.Equal(t, uint32(n<<4|6), b)
					}
				}, func(w mux.ResponseWriter, m *mux.Message) {
					if code == codes.GET {
						assert.NoError(t, w.SetResponse(codes.Content, message.TextPlain, strings.NewReader(value)))
						return
					}
					b, err := m.ReadBody()
					assert.NoError(t, err)
					assert.Equal(t, value, string(b))
					assert.NoError(t, w.SetResponse(codes.Changed, message.TextPlain, nil))
				})
				d := dev.pod(cd)
				d.opTimeout = 3 * time.Second
				d.dispatch(t.Context(), cd.live("broker"))
				answers := d.responses.(*fakePublisher).responses()
				if closed {
					require.Equal(t, int32(1), count.Load())
					require.Equal(t, []string{"confirm broker", "confirm n1"}, cd.calls)
					require.Empty(t, answers)
					return
				}
				require.Equal(t, int32(3), count.Load())
				require.Equal(t, []string{"confirm broker", "confirm n1", "confirm n2"}, cd.calls)
				want := responseEnvelope{CommandToken: "cmd", Success: true, DispatchNonce: "n3"}
				if code == codes.GET {
					want.Payload = &value
				}
				require.Equal(t, []responseEnvelope{want}, answers)
			})
		}
	}
}

func TestCommandBlockStops(t *testing.T) {
	for _, mode := range []string{"replaced", "wrong-number", "too-large"} {
		t.Run(mode, func(t *testing.T) {
			var count atomic.Int32
			cd := &routeCD{t: t, status: "SENT", nonce: "broker", name: CommandRead, payload: `{"path":"/3/0/0"}`}
			dev := blockPeer(t, func(*pool.Message) { count.Add(1) }, func(w mux.ResponseWriter, _ *mux.Message) {
				assert.NoError(t, w.SetResponse(codes.Content, message.TextPlain, strings.NewReader("0123456789abcdef")))
				b := uint32(8)
				if mode == "wrong-number" {
					b += 16
				}
				if mode == "too-large" {
					w.Message().SetOptionUint32(message.Size2, maxReadPayloadBytes+1)
				}
				w.Message().SetOptionUint32(message.Block2, b)
			}, options.WithBlockwise(false, blockwise.SZX1024, 0))
			d := dev.pod(cd)
			cd.onRotate = func(previous string) {
				if previous == "n1" {
					d.conns.(*ConnTable).End("id", 1)
				}
			}
			d.dispatch(t.Context(), cd.live("broker"))
			require.Equal(t, int32(1), count.Load())
			want := []string{"confirm broker"}
			if mode == "replaced" {
				want = append(want, "confirm n1")
			}
			require.Equal(t, want, cd.calls)
			got := d.responses.(*fakePublisher).responses()
			require.Len(t, got, 1)
			require.False(t, got[0].Success)
			require.Equal(t, cd.nonce, got[0].DispatchNonce)
		})
	}
}
