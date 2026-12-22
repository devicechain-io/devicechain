// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/stretchr/testify/require"
)

// fenceAuth grants every CONNECT for the tenant its client ID names. granted runs once the grant
// exists and before the listener has it, which is where a paused CONNECT waits.
type fenceAuth struct {
	granted atomic.Pointer[func()]
	closed  atomic.Pointer[string] // the tenant whose route is closed
	grants  atomic.Int64
	modes   atomic.Int64
}

func (a *fenceAuth) Authorize(_ context.Context, _ string, _ []byte, clientID string) (*Grant, error) {
	parts, err := messaging.ParseDeviceClientIDFor(qos1Instance, clientID)
	if err != nil {
		return nil, err
	}
	a.grants.Add(1)
	if granted := a.granted.Load(); granted != nil {
		(*granted)()
	}
	return &Grant{Tenant: parts.Tenant, SuffixLimit: 5, Expires: time.Now().Add(time.Hour)}, nil
}

func (a *fenceAuth) onGrant(f func()) { a.granted.Store(&f) }

func (a *fenceAuth) DownlinkMode(_ context.Context, tenant string) (control.Mode, error) {
	a.modes.Add(1)
	if closed := a.closed.Load(); closed != nil && *closed == tenant {
		return "", errModeUnavailable
	}
	return control.ModeShadow, nil
}

// fenceListener serves with auth. enforcing makes it the listener a build that can enforce starts.
func fenceListener(t *testing.T, auth *fenceAuth, enforcing bool) (*Server, string) {
	t.Helper()
	_, nc := qos1Broker(t, false)
	return qos1Listener(t, nc, nil, qos1Auth{}, func(s *Server) {
		s.auth = auth
		s.routeHealthy.Store(true)
		if enforcing {
			require.NoError(t, s.RecheckDownlinks())
		}
	})
}

func fenceSession(t *testing.T, s *Server, device string) *conn {
	t.Helper()
	id, err := messaging.DeviceClientID(qos1Instance, qos1Tenant, device)
	require.NoError(t, err)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

// answerUntil plants a SHADOW answer that ends at until.
func answerUntil(s *Server, until time.Time) {
	m := s.downlinkModes
	m.mu.Lock()
	defer m.mu.Unlock()
	m.known = map[string]downlinkMode{qos1Tenant: {mode: control.ModeShadow, until: until}}
}

// A grant issued before the closure and released after it opens no session. Another tenant's does.
func TestConnectGrantReleasedAfterClosureOpensNoSession(t *testing.T) {
	auth := &fenceAuth{}
	s, addr := fenceListener(t, auth, true)
	tenant := qos1Tenant
	auth.onGrant(func() { auth.closed.Store(&tenant) })
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackServerUnavailable, 0)
	require.EqualValues(t, 1, auth.grants.Load(), "premise: device-management granted the CONNECT")
	require.Nil(t, fenceSession(t, s, "sensor"))
	require.Zero(t, s.Stats.Connects.Load())
	qos1ConnectDevice(t, addr, "peer", "sensor", packets.ConnackSuccess, 0)

	auth.granted.Store(nil)
	auth.closed.Store(nil)
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	require.NotNil(t, fenceSession(t, s, "sensor"), "the control: an open route admits the same CONNECT")
}

// The answer runs out while the CONNECT waits to register. It must not register on it, nor take
// the device's earlier session over.
func TestConnectAnswerRunsOutBeforeRegistration(t *testing.T) {
	auth := &fenceAuth{}
	s, addr := fenceListener(t, auth, true)
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	before := fenceSession(t, s, "sensor")
	require.NotNil(t, before)

	auth.onGrant(func() {
		until := time.Now().Add(time.Second)
		answerUntil(s, until)
		s.mu.Lock()
		time.AfterFunc(time.Until(until)+20*time.Millisecond, s.mu.Unlock)
	})
	asked := auth.modes.Load()
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackServerUnavailable, 0)
	require.Equal(t, asked, auth.modes.Load(), "premise: the CONNECT held the answer that ran out")
	require.Same(t, before, fenceSession(t, s, "sensor"))
	require.NoError(t, before.ctx.Err())
}

// The answer runs out between registration and CONNACK: the device is never told it is connected.
func TestConnectAnswerRunsOutBeforeConnack(t *testing.T) {
	auth := &fenceAuth{}
	s, addr := fenceListener(t, auth, true)
	registered := make(chan bool, 1)
	auth.onGrant(func() {
		until := time.Now().Add(time.Second)
		answerUntil(s, until)
		s.mu.Lock()
		defer s.mu.Unlock()
		for c := range s.sockets {
			c.wmu.Lock()
			time.AfterFunc(time.Until(until)+20*time.Millisecond, func() {
				registered <- fenceSession(t, s, "sensor") == c
				c.wmu.Unlock()
			})
		}
	})
	socket, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	defer socket.Close()
	require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = socket.Write(fenceConnect(t))
	require.NoError(t, err)
	got, err := io.ReadAll(socket)
	require.True(t, <-registered, "premise: the CONNECT registered while the answer held")
	require.NoError(t, err)
	require.Empty(t, got, "a CONNACK was written on an answer that had run out")
	require.Eventually(t, func() bool { return fenceSession(t, s, "sensor") == nil }, 5*time.Second, 5*time.Millisecond)

	// The write itself ends with the answer too, and the limit is that packet's alone.
	c, wire := downlinkConn(t, nil, time.Time{})
	c.s.cfg.WriteTimeout = 24 * time.Hour
	c.maxWire = maxInboundPacketBytes
	c.admitBy = time.Now().Add(time.Minute)
	require.True(t, c.accept(packets.NewControlPacket(packets.CONNACK)))
	require.NotEmpty(t, wire.deadlines)
	for _, due := range wire.deadlines {
		require.False(t, due.After(c.admitBy), "the CONNACK may be written until %s, past %s", due, c.admitBy)
	}
	require.True(t, c.writeBy.IsZero())
}

func fenceConnect(t *testing.T) []byte {
	t.Helper()
	id, err := messaging.DeviceClientID(qos1Instance, qos1Tenant, "sensor")
	require.NoError(t, err)
	body := mqttString([]byte{0, 4, 'M', 'Q', 'T', 'T', 5, 2, 0, 30, 0}, id)
	return append([]byte{packets.CONNECT << 4, byte(len(body))}, body...)
}

// This build cannot enforce. A CONNECT asks for the grant once and for nothing else, even when the
// tenant's route is closed, and the CONNACK is byte for byte what it was before the route fence.
func TestDormantConnectIsUnchanged(t *testing.T) {
	const connack = "201200000f27001000002400280129012a002500" // recorded before the fence existed
	require.False(t, control.Enforced)
	for _, enforcing := range []bool{false, true} {
		auth := &fenceAuth{}
		s, addr := fenceListener(t, auth, enforcing)
		if tenant := qos1Tenant; !enforcing {
			auth.closed.Store(&tenant)
		}
		sent := s.nc.Stats().OutMsgs
		socket, err := net.DialTimeout("tcp", addr, 5*time.Second)
		require.NoError(t, err)
		defer socket.Close()
		require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
		_, err = socket.Write(fenceConnect(t))
		require.NoError(t, err)
		got := make([]byte, len(connack)/2)
		_, err = io.ReadFull(socket, got)
		require.NoError(t, err)
		require.Equal(t, connack, hex.EncodeToString(got), "enforcing=%v", enforcing)
		require.Eventually(t, func() bool { return s.Stats.Connects.Load() == 1 }, 5*time.Second, time.Millisecond)
		require.EqualValues(t, 1, auth.grants.Load())
		if enforcing {
			require.EqualValues(t, 1, auth.modes.Load(), "the control: a build that can enforce asks once")
			continue
		}
		require.Zero(t, auth.modes.Load(), "a build that cannot enforce asked for the control mode")
		require.Nil(t, s.downlinkModes)
		require.LessOrEqual(t, s.nc.Stats().OutMsgs-sent, uint64(1), "only the session's presence may be published")
	}
}
