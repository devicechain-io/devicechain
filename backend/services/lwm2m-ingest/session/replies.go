// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package session

import (
	"errors"
	"sync"

	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/net/responsewriter"
	"github.com/plgd-dev/go-coap/v3/options/config"
	"github.com/plgd-dev/go-coap/v3/udp/client"
)

type exchange struct {
	conn  *client.Conn
	token string
}

// Only outstanding command datagrams have entries. A registration can use
// the same token in the other direction, even on the same DTLS connection.
var replies sync.Map

// ExpectReply reserves one response slot before the command is written.
func ExpectReply(c *client.Conn, token message.Token) (<-chan *pool.Message, func(), error) {
	key := exchange{c, string(token)}
	reply := make(chan *pool.Message, 1)
	if _, loaded := replies.LoadOrStore(key, reply); loaded {
		return nil, nil, errors.New("duplicate command token")
	}
	return reply, func() { replies.CompareAndDelete(key, reply) }, nil
}

// RouteReplies keeps command responses out of go-coap's automatic block
// exchange. All other traffic retains normal reassembly and Observe handling.
func RouteReplies(m *pool.Message, c *client.Conn, next config.HandlerFunc[*client.Conn]) {
	if m.Code() >= 64 && m.Code() < 192 && !m.HasOption(message.Observe) {
		if ch, ok := replies.Load(exchange{c, string(m.Token())}); ok {
			next = func(w *responsewriter.ResponseWriter[*client.Conn], r *pool.Message) {
				if r.Type() == message.Confirmable {
					w.Message().SetToken(nil)
					w.Message().SetType(message.Acknowledgement)
					w.Message().SetMessageID(r.MessageID())
				}
				// The reader releases r on return. Never block it on a
				// duplicate or a dispatcher that has already timed out.
				resp := pool.NewMessage(c.Context())
				if err := r.Clone(resp); err != nil {
					resp = nil
				}
				select {
				case ch.(chan *pool.Message) <- resp:
				default:
				}
			}
		}
	}
	c.ProcessReceivedMessageWithHandler(m, next)
}
