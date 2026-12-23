// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/eclipse/paho.golang/packets"
	"github.com/stretchr/testify/require"
)

func TestTenantDrainRejectsOldListener(t *testing.T) {
	auth := &fenceAuth{}
	s, addr := fenceListener(t, auth, false)
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), errModeUnavailable)
	require.NotNil(t, fenceSession(t, s, "sensor"))
	require.Zero(t, auth.modes.Load())
}

// Advance just the local elapsed-time witness. No database timestamp can satisfy this wait.
func expireDrainWait(s *Server) {
	m := s.downlinkModes
	m.mu.Lock()
	m.sealed[qos1Tenant] = time.Now().Add(-time.Second)
	m.mu.Unlock()
}

func TestTenantDrainWaitsForLease(t *testing.T) {
	auth := &fenceAuth{}
	s, addr := fenceListener(t, auth, true)
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	c := fenceSession(t, s, "sensor")
	require.NotNil(t, c)
	answerUntil(s, time.Now().Add(messaging.MQTT5DownlinkPolicyLease))
	started := time.Now()
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending)
	m := s.downlinkModes
	m.mu.Lock()
	until := m.sealed[qos1Tenant]
	// Hold the wait open while the socket finishes, even on a slow test runner.
	m.sealed[qos1Tenant] = until.Add(time.Minute)
	m.mu.Unlock()
	require.False(t, until.Before(started.Add(messaging.MQTT5DownlinkPolicyLease)), "the seal lasts at least one policy lease")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-c.finished:
	case <-ctx.Done():
		t.Fatal("session did not finish after closure")
	}
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending, "the socket is gone but the local lease interval has not elapsed")
	expireDrainWait(s)
	require.NoError(t, s.DrainTenant(qos1Tenant), "retry observes the original seal")
	grants := auth.grants.Load()
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackServerUnavailable, 0)
	require.Equal(t, grants, auth.grants.Load(), "the local fence precedes the next authorization")
	qos1ConnectDevice(t, addr, "peer", "sensor", packets.ConnackSuccess, 0)
}

func TestTenantDrainWaitsForPolicyRead(t *testing.T) {
	pause := handoffqual.ArmCheckpoint(handoffqual.BeforeSettlement)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := &downlinkModes{base: ctx, read: func(context.Context, string) (control.Mode, error) {
		return control.ModeShadow, pause.Hit(ctx, handoffqual.Mark{Point: handoffqual.BeforeSettlement})
	}}
	s := &Server{cfg: Config{Instance: qos1Instance}, downlinkModes: m}
	answer := make(chan bool, 1)
	go func() {
		_, ok := m.shadow(ctx, qos1Tenant)
		answer <- ok
	}()
	require.NoError(t, pause.Wait(ctx))
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending)
	expireDrainWait(s)
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending, "an earlier policy request is still running")
	require.NoError(t, pause.Release())
	require.False(t, <-answer, "a late SHADOW answer may never authorize a closed tenant")
	require.NoError(t, s.DrainTenant(qos1Tenant))
	m.mu.Lock()
	_, cached := m.known[qos1Tenant]
	m.mu.Unlock()
	require.False(t, cached)
}

func TestTenantDrainJoinsPendingConnect(t *testing.T) {
	auth := &fenceAuth{}
	s, addr := fenceListener(t, auth, true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pause := handoffqual.ArmCheckpoint(handoffqual.BeforeSettlement)
	auth.onGrant(func() { _ = pause.Hit(ctx, handoffqual.Mark{Point: handoffqual.BeforeSettlement}) })
	socket, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	defer socket.Close()
	require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = socket.Write(fenceConnect(t))
	require.NoError(t, err)
	require.NoError(t, pause.Wait(ctx))
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending)
	expireDrainWait(s)
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending, "authorization has yet to return")
	require.NoError(t, pause.Release())
	reply, err := io.ReadAll(socket)
	require.NoError(t, err)
	require.Empty(t, reply, "a grant issued before the fence did not open a session")
	require.Eventually(t, func() bool { return s.DrainTenant(qos1Tenant) == nil }, time.Second, time.Millisecond)
}

type pausedDownlink struct {
	ctx   context.Context
	pause *handoffqual.Pause
}

func (w pausedDownlink) Write(p []byte) (int, error) {
	if err := w.pause.Hit(w.ctx, handoffqual.Mark{Point: handoffqual.AtWire}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func TestTenantDrainJoinsUnregisteredWriter(t *testing.T) {
	s, addr := fenceListener(t, &fenceAuth{}, true)
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	c := fenceSession(t, s, "sensor")
	require.NotNil(t, c)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pause := handoffqual.ArmCheckpoint(handoffqual.AtWire)
	c.wmu.Lock()
	c.bw = bufio.NewWriter(pausedDownlink{ctx, pause})
	c.wmu.Unlock()
	go func() {
		c.down.mu.Lock()
		defer c.down.mu.Unlock()
		c.sendDownlink(downlink{prefix: []byte("command")})
	}()
	require.NoError(t, pause.Wait(ctx))
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending)
	require.Eventually(t, func() bool { return fenceSession(t, s, "sensor") == nil }, time.Second, time.Millisecond)
	expireDrainWait(s)
	require.ErrorIs(t, s.DrainTenant(qos1Tenant), ErrTenantDrainPending, "unregister did not finish the pending write")
	require.NoError(t, pause.Release())
	select {
	case <-c.finished:
	case <-ctx.Done():
		t.Fatal("connection cleanup did not join the writer")
	}
	require.NoError(t, s.DrainTenant(qos1Tenant))
}
