// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
)

// Even a source without command downlink can publish NCMD. Exercise all
// three automatic callers on the broker. A refused probe cannot declare
// the silent device disconnected.
func TestSparkplugAutomaticRepairRequiresGrant(t *testing.T) {
	for _, enforced := range []bool{false, true} {
		t.Run(map[bool]string{false: "shipped", true: "no-grant"}[enforced], func(t *testing.T) {
			r := newSpRig(t, spWindow, 0)
			m := newSpMetrics()
			c := r.client(r.writer, m)
			require.False(t, c.Commands().Enabled)
			require.Equal(t, control.Enforced, c.requireRepairGrant)
			c.SetPresenceProbeWindow(10 * time.Millisecond)
			c.recoveryInitial = 0
			c.recoveryTick = time.Hour
			c.requireRepairGrant = enforced

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			peer, err := handoffqual.NewPeer(handoffqual.SparkplugWake)
			require.NoError(t, err)
			opts := mqtt.NewClientOptions().AddBroker(r.mqttURL).SetClientID("repair-observer")
			sub, err := peer.SubscribeSparkplug(ctx, *opts, wireNodeT.Topic(), "observe/repair")
			require.NoError(t, err)
			finished := false
			t.Cleanup(func() {
				if !finished {
					sub.Close()
				}
			})
			stop := sync.OnceFunc(func() { stopWithin(t, c, 10*time.Second) })
			t.Cleanup(stop)
			// Nothing may attempt a repair publish before the connection exists.
			require.Zero(t, testutil.ToFloat64(m.requests), "a repair publish was attempted before connecting")
			r.online(c)
			c.sessions.Observe(Topic{GroupID: wireNodeT.Group, EdgeNodeID: wireNode, MessageType: NBIRTH}, pl(0, bdSeqM(7)))
			require.True(t, c.sessions.NodeOnline(wireNodeT.Group, wireNode))
			c.noteUnregistered([]string{wireNodeT.String()}, errNoType)
			c.recoverOnce()
			c.recovery.mu.Lock()
			tracked := c.recovery.nodes[nodeKey{wireNodeT.Group, wireNode}]
			c.recovery.mu.Unlock()
			require.NotNil(t, tracked)
			require.Equal(t, 1, tracked.asks)
			c.reconcileProbe(ctx, []AssertedDevice{{ExternalId: wireNodeT.String()}}, time.Time{}, ProbeTriggerConnect)
			if enforced {
				assert.True(t, c.sessions.NodeOnline(wireNodeT.Group, wireNode))
			}
			// The session gap worker publishes independently of the probe.
			c.enqueueRebirth(wireNodeT.Group, wireNode)
			require.Eventually(t, func() bool {
				return len(c.rebirthCh) == 0 && (enforced || testutil.ToFloat64(m.requests) >= 3)
			}, 5*time.Second, 5*time.Millisecond)
			stop()
			window, err := sub.Finish(ctx)
			finished = true
			require.NoError(t, err)
			require.True(t, window.Complete)
			want := 3
			if enforced {
				want = 0
			}
			assert.Len(t, window.Frames, want)
			assert.Equal(t, float64(want), testutil.ToFloat64(m.requests))
		})
	}
}

func TestSparkplugAutomaticRepairSpendsGrantOnce(t *testing.T) {
	r := newSpRig(t, spWindow, 0)
	c := r.client(r.writer, newSpMetrics())
	c.requireRepairGrant = true
	var once sync.Once
	permit := testCommandPermit(func(send func(time.Time) error) error {
		err := ErrCommandAuthorization
		once.Do(func() { err = send(time.Now().Add(time.Second)) })
		return err
	})
	c.SetRepairBegin(func(_ context.Context, w CommandWire) (CommandPermit, error) {
		assert.Equal(t, wireNodeT.Topic(), w.Topic)
		assert.Equal(t, nodeControlRebirthMetric, w.Name)
		return permit, nil
	})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	peer, err := handoffqual.NewPeer(handoffqual.SparkplugWake)
	require.NoError(t, err)
	opts := mqtt.NewClientOptions().AddBroker(r.mqttURL).SetClientID("repair-observer")
	sub, err := peer.SubscribeSparkplug(ctx, *opts, wireNodeT.Topic(), "observe/repair")
	require.NoError(t, err)
	t.Cleanup(sub.Close)
	stop := sync.OnceFunc(func() { stopWithin(t, c, 10*time.Second) })
	t.Cleanup(stop)
	r.online(c)

	require.True(t, c.publishRebirth(wireNodeT.Group, wireNodeT.Node))
	require.False(t, c.publishRebirth(wireNodeT.Group, wireNodeT.Node))
	stop()
	window, err := sub.Finish(ctx)
	require.NoError(t, err)
	require.True(t, window.Complete)
	require.Len(t, window.Frames, 1)
}
