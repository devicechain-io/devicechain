// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
)

func TestDownlinkRefusesActivationBeforeWire(t *testing.T) {
	for _, queued := range []bool{false, true} {
		for _, tenant := range []string{"acme", "peer"} {
			t.Run(tenant+map[bool]string{true: "/puback", false: "/live"}[queued], func(t *testing.T) {
				var wire bytes.Buffer
				left, right := net.Pipe()
				defer left.Close()
				defer right.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				enforcing := false
				s := &Server{cfg: DefaultConfig(), downlinkPolicy: func(_ context.Context, name string) (control.Activation, error) {
					require.Equal(t, tenant, name)
					a := control.Activation{Mode: control.ModeShadow, Verified: true, PolicyStamp: control.PolicyStamp{Tenant: name}}
					if name == "acme" && enforcing {
						a.Mode = control.ModeEnforce
						a.Revision = 3
						a.Epoch = 17
					}
					return a, nil
				}}
				c := &conn{s: s, nc: left, ctx: ctx, cancel: cancel, done: make(chan struct{}), bw: bufio.NewWriter(&wire), grant: &Grant{Tenant: tenant}}
				msg := downlink{prefix: []byte("command")}
				c.sendDownlink(msg)
				require.Equal(t, "command", wire.String())
				wire.Reset()
				if queued {
					c.down.inflight = map[uint16]time.Time{1: time.Now()}
					c.down.waiting = []downlink{msg}
					c.down.bytes = len(msg.prefix)
				}
				enforcing = true
				if queued {
					c.onDownlinkAck(1)
				} else {
					c.sendDownlink(msg)
				}
				if tenant == "acme" {
					require.Empty(t, wire.Bytes())
					require.ErrorIs(t, ctx.Err(), context.Canceled)
				} else {
					require.Equal(t, "command", wire.String())
				}
			})
		}
	}
}
