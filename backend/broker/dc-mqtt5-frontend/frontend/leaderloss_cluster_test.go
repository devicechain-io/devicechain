// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package frontend

import (
	"context"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// 🔴 THE QUEUE LOSES ITS LEADER IN THE MIDDLE OF A PIPELINED BATCH, on a three-node broker with
// replicated queues. Whatever the device saw, three things must hold: PUBACKs arrive in the order
// the publishes were sent; every success PUBACK names a record the queue holds; and a device that
// resends what it holds unacknowledged gets every record in. Duplicates are allowed (at-least-once),
// a success for a record the queue does not hold is not.
//
// Unix only: the cluster fixture holds a refusing route address that only unix implements. CI runs
// it on Linux.
func TestPreviewLeaderLossMidBatchNeverAcknowledgesARecordTheQueueLacks(t *testing.T) {
	servers := dctest.StartJetStreamCluster(t, 3)
	w := startFaultWire(t, servers[0].ClientURL(), messaging.MQTT5QueueLimits{MaxBytes: 4 << 20, MaxMsgs: 1000, Replicas: 3},
		grantFor(sensorGrant), func(c *Config) { c.AckTimeout = 2 * time.Second })
	stream := messaging.MQTT5QueueStream(faultInstance, messaging.MQTT5LaneEvents)
	before, err := w.js.StreamInfo(stream)
	require.NoError(t, err)
	require.NotNil(t, before.Cluster)
	require.Len(t, before.Cluster.Replicas, 2, "the queue is replicated across the cluster")
	// Check the wire while the request is held out of JetStream across a leader loss.
	// A final read of the stream alone cannot distinguish an early PUBACK from a commit.
	barrier, release := holdPreviewAppend(t, w)
	_, err = w.nc.Request("$JS.API.STREAM.LEADER.STEPDOWN."+stream, nil, 5*time.Second)
	require.NoError(t, err)
	assertNoEarlyPuback(t, barrier)
	previousLeader := before.Cluster.Leader
	require.Eventually(t, func() bool {
		info, err := w.js.StreamInfo(stream)
		return err == nil && info.Cluster != nil && info.Cluster.Leader != "" && info.Cluster.Leader != previousLeader
	}, 20*time.Second, 100*time.Millisecond)
	before, err = w.js.StreamInfo(stream)
	require.NoError(t, err)
	release()
	require.NoError(t, barrier.SetReadDeadline(time.Now().Add(10*time.Second)))
	barrierAcks, _ := readAcks(t, barrier, 1)
	require.Equal(t, []wireAck{{1, packets.PubackSuccess}}, barrierAcks)
	require.NoError(t, barrier.Close())

	// The listener's own refresh loop, as main runs it: the serving lease and the queue sample.
	refresh, stop := context.WithCancel(t.Context())
	var refresher sync.WaitGroup
	refresher.Go(func() {
		for refresh.Err() == nil {
			_ = w.check(refresh)
			select {
			case <-refresh.Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
	t.Cleanup(func() { stop(); refresher.Wait() })

	const n = 60
	payload := func(k int) string { return fmt.Sprintf("m%02d", k) }
	succeeded := map[string]int{}
	judge := func(round int, sent []int, acks []wireAck) {
		t.Helper()
		var order []uint16
		for _, a := range acks {
			order = append(order, a.pid)
			require.Contains(t, []byte{packets.PubackSuccess, packets.PubackQuotaExceeded}, a.code,
				"round %d: a PUBACK is a success or a definite refusal; anything else closes without one", round)
			if a.code == packets.PubackSuccess {
				succeeded[payload(sent[a.pid-1])]++
			}
		}
		require.True(t, slices.IsSorted(order), "round %d: PUBACKs out of arrival order: %v", round, order)
		require.Equal(t, len(order), len(slices.Compact(slices.Clone(order))), "round %d: a packet acknowledged twice", round)
	}

	// Round 0: the whole batch, pipelined, with the leader stepped down a third of the way in.
	conn := w.connect(t)
	sent := make([]int, n)
	for k := range n {
		sent[k] = k
	}
	writeErr := make(chan error, 1)
	go func() {
		writeErr <- pipeline(conn, sent, func(i int) {
			if i == n/3 {
				_, err := w.nc.Request("$JS.API.STREAM.LEADER.STEPDOWN."+stream, nil, 5*time.Second)
				if err != nil {
					t.Logf("step-down request: %v", err)
				}
			}
		})
	}()
	acks, closed := readAcks(t, conn, n)
	<-writeErr
	t.Logf("round 0: %d PUBACKs, closed=%v", len(acks), closed)
	judge(0, sent, acks)
	require.Eventually(t, func() bool {
		info, err := w.js.StreamInfo(stream)
		return err == nil && info.Cluster != nil && info.Cluster.Leader != "" && info.Cluster.Leader != before.Cluster.Leader
	}, 20*time.Second, 100*time.Millisecond, "the queue changed leader")

	// Every later round resends what the device still holds, as a client would after reconnecting.
	for round := 1; len(succeeded) < n; round++ {
		require.Less(t, round, 30, "the device could not get its records in after the leader change")
		var resend []int
		for k := range n {
			if succeeded[payload(k)] == 0 {
				resend = append(resend, k)
			}
		}
		conn, code, err := w.dial(t, "inst-1:acme:sensor")
		if err != nil || code != 0 {
			time.Sleep(200 * time.Millisecond) // not ready yet: the listener refused, it did not lie
			continue
		}
		go func() { writeErr <- pipeline(conn, resend, nil) }()
		acks, _ := readAcks(t, conn, len(resend))
		<-writeErr
		judge(round, resend, acks)
		_ = conn.Close()
	}

	// The store's verdict: every record the device was told is stored, is.
	var held []string
	require.Eventually(t, func() bool {
		held = queuedOn(w.js, stream)
		return held != nil
	}, 10*time.Second, 100*time.Millisecond)
	for k := range n {
		require.Contains(t, held, payload(k), "a success PUBACK for a record the queue does not hold")
	}
	t.Logf("records held: %d for %d distinct uplinks (the excess is at-least-once replay)", len(held), n)
}

// pipeline writes one QoS 1 PUBLISH per index without waiting for PUBACKs; packet id i+1 carries
// payload k = idx[i]. It is safe to run off the test goroutine.
func pipeline(conn net.Conn, idx []int, between func(i int)) error {
	for i, k := range idx {
		packet := packets.NewControlPacket(packets.PUBLISH)
		publish := packet.Content.(*packets.Publish)
		publish.Topic, publish.QoS, publish.PacketID, publish.Payload =
			"inst-1/acme/devices/sensor/events", 1, uint16(i+1), fmt.Appendf(nil, "m%02d", k)
		if _, err := packet.WriteTo(conn); err != nil {
			return err
		}
		if between != nil {
			between(i)
		}
	}
	return nil
}

// queuedOn is queued for a cluster, where a read can fail during an election: nil means "ask again".
func queuedOn(js nats.JetStreamContext, stream string) []string {
	info, err := js.StreamInfo(stream)
	if err != nil {
		return nil
	}
	out := []string{}
	for seq := info.State.FirstSeq; info.State.Msgs > 0 && seq <= info.State.LastSeq; seq++ {
		m, err := js.GetMsg(stream, seq)
		if err == nats.ErrMsgNotFound {
			continue
		}
		if err != nil {
			return nil
		}
		out = append(out, string(m.Data))
	}
	return out
}
