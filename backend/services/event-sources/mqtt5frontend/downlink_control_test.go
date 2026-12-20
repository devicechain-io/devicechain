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
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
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
				s := &Server{cfg: DefaultConfig(), downlinkModes: &downlinkModes{base: ctx, read: func(_ context.Context, name string) (control.Mode, error) {
					require.Equal(t, tenant, name)
					if name == "acme" && enforcing {
						return control.ModeEnforce, nil
					}
					return control.ModeShadow, nil
				}}}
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
				s.downlinkModes.known = nil // the lease on the SHADOW answer has run out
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

func TestDownlinkModesLeaseAndFailure(t *testing.T) {
	reads := 0
	var answer control.Mode
	var failure error
	m := &downlinkModes{base: t.Context(), read: func(ctx context.Context, _ string) (control.Mode, error) {
		reads++
		due, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(due), messaging.MQTT5DownlinkPolicyLease)
		return answer, failure
	}}
	shadow := func() bool { return m.shadow(t.Context(), "acme") }
	expire := func() {
		v := m.known["acme"]
		v.until = time.Now()
		m.known["acme"] = v
	}

	failure = errModeUnavailable
	require.False(t, shadow())
	failure, answer = nil, control.ModeShadow
	require.True(t, shadow(), "a failure must not be remembered")
	require.True(t, shadow())
	require.Equal(t, 2, reads, "a current answer is shared")
	require.False(t, m.shadow(t.Context(), ""), "a grant without a tenant has no SHADOW answer")

	expire()
	answer = control.ModeEnforce
	require.False(t, shadow(), "an expired SHADOW answer must not be used")
	expire()
	failure = errModeUnavailable
	require.False(t, shadow())
	for _, unknown := range []control.Mode{"", control.ModeInherit, "SOMETHING"} {
		failure, answer = nil, unknown
		expire()
		require.False(t, shadow(), "mode %q", unknown)
	}

	// An answer that arrives after its own lease is not an answer about now.
	m.read = func(context.Context, string) (control.Mode, error) {
		return control.ModeShadow, nil
	}
	late, err := m.ask("acme")
	require.NoError(t, err)
	late.until = time.Now().Add(-time.Nanosecond)
	m.known["acme"] = late
	m.read = func(context.Context, string) (control.Mode, error) { return "", errModeUnavailable }
	require.False(t, shadow())
}

type connectOnly struct{ Authorizer }

// A build that can enforce must not start a listener that would refuse every downlink.
func TestRecheckNeedsAnAuthorizerThatReadsTheMode(t *testing.T) {
	nc := &nats.Conn{}
	_, err := newServer(DefaultConfig(), nc, connectOnly{}, true)
	require.Error(t, err)
	s, err := newServer(DefaultConfig(), nc, &CalloutAuthorizer{}, true)
	require.NoError(t, err)
	require.NotNil(t, s.downlinkModes)
	for _, auth := range []Authorizer{connectOnly{}, &CalloutAuthorizer{}} {
		s, err = newServer(DefaultConfig(), nc, auth, false)
		require.NoError(t, err)
		require.Nil(t, s.downlinkModes, "a build that cannot enforce asks nothing per downlink")
	}
}
