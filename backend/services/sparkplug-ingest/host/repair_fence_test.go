// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
)

type repairCD struct {
	request cmddownlink.SparkplugRepair
	defect  string
}

func (cd *repairCD) Query(_ context.Context, url, tenant, query string, vars map[string]any, out any) error {
	a := vars["repair"].(cmddownlink.SparkplugRepair)
	cd.request = a
	switch cd.defect {
	case "offline":
		return context.DeadlineExceeded
	case "refused":
		return nil
	case "bytes":
		a.PayloadHash = ""
	case "source":
		a.Source += "2"
	case "session":
		a.Session += "2"
	case "tenant":
		a.Tenant += "2"
	case "replay":
		a.Challenge += "2"
	case "node":
		a.Topic += "2"
	}
	return json.Unmarshal([]byte(`{"authorizeSparkplugRepair":"`+a.Binding()+`"}`), out)
}

func TestRepairRetriesAfterRefusal(t *testing.T) {
	c, broker, _ := bornClient(t, enabledCommands())
	c.runCtx = t.Context()
	c.setRepairFence(true)
	cd := new(repairCD)
	c.SetRepairBegin(c.RepairIssuer(cd, "cd"))
	key := nodeKey{wireNodeT.Group, wireNode}
	s := c.sessions.sessions[key]
	require.True(t, c.sessions.wantRebirth(s))
	for _, cd.defect = range []string{"offline", "refused", "bytes", "source", "session", "tenant", "replay", "node"} {
		require.False(t, c.publishRebirth(key.group, key.node), cd.defect)
		require.False(t, s.rebirthPending)
	}
	require.Empty(t, broker.sentTo(wireNodeT.Topic()))
	require.False(t, c.sessions.wantRebirth(s), "backoff")
	cd.defect = ""
	require.True(t, c.rebirthPub(key.group, key.node))
	require.True(t, s.rebirthPending)
	sent := broker.sentTo(wireNodeT.Topic())
	require.Len(t, sent, 1)
	sum := sha256.Sum256(sent[0].payload)
	require.Equal(t, hex.EncodeToString(sum[:]), cd.request.PayloadHash)
	require.Equal(t, c.SourceID(), cd.request.Source)
	require.Equal(t, c.Tenant(), cd.request.Tenant)
	require.Equal(t, wireNodeT.Topic(), cd.request.Topic)
	require.Contains(t, cd.request.Session, "1000/")
	permit, err := c.repairBegin(c.runCtx, CommandWire{session: 1000, Topic: wireNodeT.Topic(), Name: nodeControlRebirthMetric, Value: true, SHA256: cd.request.PayloadHash})
	require.NoError(t, err)
	consume := func(time.Time) error { return nil }
	require.NoError(t, permit.Consume(consume))
	require.Error(t, permit.Consume(consume))
	c.setRepairFence(false)
	cd.defect = "offline"
	require.True(t, c.publishRebirth(key.group, key.node))
	require.Len(t, broker.sentTo(wireNodeT.Topic()), 2)
}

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
			if enforced {
				c.repairBegin = nil // the subtest is the client no issuer was wired into
			}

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
