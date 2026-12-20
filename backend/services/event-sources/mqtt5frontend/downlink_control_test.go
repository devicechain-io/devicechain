// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"runtime"
	"strings"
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
	shadow := func() bool {
		until, ok := m.shadow(t.Context(), "acme")
		return ok && until.Equal(m.known["acme"].until)
	}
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
	_, ok := m.shadow(t.Context(), "")
	require.False(t, ok, "a grant without a tenant has no SHADOW answer")

	expire()
	require.True(t, shadow(), "a tenant that stays in SHADOW is asked about again, not cut off")
	require.Equal(t, 3, reads)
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

// deadlineConn discards what is written and records each write deadline.
type deadlineConn struct {
	net.Conn
	deadlines []time.Time
	writes    int
}

func (d *deadlineConn) SetWriteDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

func (d *deadlineConn) Write(p []byte) (int, error) {
	d.writes++
	return len(p), nil
}

func downlinkConn(t *testing.T, modes *downlinkModes, expires time.Time) (*conn, *deadlineConn) {
	t.Helper()
	left, right := net.Pipe()
	t.Cleanup(func() { _ = left.Close(); _ = right.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	wire := &deadlineConn{Conn: left}
	s := &Server{cfg: DefaultConfig(), downlinkModes: modes, downlinkAckTimeout: downlinkAckTimeout}
	return &conn{s: s, nc: wire, ctx: ctx, cancel: cancel, done: make(chan struct{}), bw: bufio.NewWriter(wire),
		grant: &Grant{Tenant: "acme", Expires: expires}}, wire
}

// The acknowledgment deadline of a QoS 1 downlink runs from before the wait for the write lock.
// A device that stops reading would otherwise be disconnected later by as long as that wait.
func TestDownlinkAckDeadlineStartsBeforeTheWriteLock(t *testing.T) {
	c, wire := downlinkConn(t, nil, time.Time{})
	c.wmu.Lock()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		c.sendDownlink(downlink{prefix: []byte{0, 0, 0}, idAt: 1})
	}()
	require.Eventually(t, func() bool {
		buf := make([]byte, 1<<20)
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, "sync.(*Mutex).Lock") && strings.Contains(g, "(*conn).sendDownlink") {
				return true
			}
		}
		return false
	}, 10*time.Second, time.Millisecond, "the sender never waited for the write lock")
	blocked, released := time.Now(), time.Time{}
	for !released.After(blocked) { // a coarse clock can answer twice with the same instant
		released = time.Now()
	}
	c.wmu.Unlock()
	<-sent
	require.Equal(t, 1, wire.writes)
	require.True(t, c.down.inflight[1].Before(released.Add(downlinkAckTimeout)), "the wait for the write lock extended the acknowledgment deadline")
}

// The grant and the SHADOW answer can both run out while a downlink waits. Neither may be exceeded
// by the write itself, however long the socket write timeout is.
func TestDownlinkWriteEndsWithItsGrantAndItsAnswer(t *testing.T) {
	answer := func(until time.Time) *downlinkModes {
		return &downlinkModes{base: t.Context(), known: map[string]downlinkMode{"acme": {mode: control.ModeShadow, until: until}}}
	}
	soon, later := time.Now().Add(time.Minute), time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		expires, until time.Time
		limit          time.Time
	}{
		"answer first": {later, soon, soon},
		"grant first":  {soon, later, soon},
		"no expiry":    {time.Time{}, soon, soon},
	} {
		t.Run(name, func(t *testing.T) {
			c, wire := downlinkConn(t, answer(tc.until), tc.expires)
			c.s.cfg.WriteTimeout = 24 * time.Hour
			c.sendDownlink(downlink{prefix: []byte("command")})
			require.Equal(t, 1, wire.writes)
			require.NotEmpty(t, wire.deadlines)
			for _, due := range wire.deadlines {
				require.False(t, due.After(tc.limit), "a write may last until %s, past %s", due, tc.limit)
			}
			wire.deadlines = nil
			c.writeDeadline()
			require.True(t, wire.deadlines[0].After(later), "the limit is the downlink's, not the connection's")
		})
	}

	t.Run("a build that cannot enforce", func(t *testing.T) {
		c, wire := downlinkConn(t, nil, soon)
		c.s.cfg.WriteTimeout = 24 * time.Hour
		c.sendDownlink(downlink{prefix: []byte("command")})
		require.Equal(t, 1, wire.writes)
		require.True(t, wire.deadlines[0].After(later))
	})

	t.Run("the grant ends during the policy wait", func(t *testing.T) {
		var grant *Grant
		modes := &downlinkModes{base: t.Context(), read: func(context.Context, string) (control.Mode, error) {
			grant.Expires = time.Now().Add(-time.Second)
			return control.ModeShadow, nil
		}}
		c, wire := downlinkConn(t, modes, later)
		grant = c.grant
		c.sendDownlink(downlink{prefix: []byte("command")})
		require.Zero(t, wire.writes, "a downlink was written on an expired grant")
		require.NoError(t, c.ctx.Err(), "the expiry timer ends the session, with its reason code")
	})
}
