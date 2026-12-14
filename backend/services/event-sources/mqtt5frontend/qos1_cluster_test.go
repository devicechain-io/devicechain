// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package frontend

import (
	"io"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/eclipse/paho.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQoS1BrokerLossBeforeAndAfterPUBACK(t *testing.T) {
	_, app := qos1Broker(t, false)
	servers := dctest.StartJetStreamCluster(t, 3)
	admin, err := nats.Connect(servers[0].ClientURL(), nats.Timeout(2*time.Second))
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	js := qos1Topology(t, admin, 100, 3)
	target := qos1Target(t, qos1Subject)
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.NotNil(t, info.Cluster)
	var leader, survivor *natsserver.Server
	for _, server := range servers {
		if server.Name() == info.Cluster.Leader {
			leader = server
		} else {
			survivor = server
		}
	}
	require.NotNil(t, leader)
	require.NotNil(t, survivor)
	nc, err := nats.Connect(leader.ClientURL(), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	writer, err := nc.JetStream()
	require.NoError(t, err)

	// Hold the second broker reply at the listener boundary until the connected leader dies.
	// This leaves one certainly committed PUBACK and one committed record with no MQTT PUBACK.
	stored, lostReply := make(chan struct{}), make(chan struct{})
	script := &observedQueueJS{JetStreamContext: writer}
	script.publish = func(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
		ack, err := writer.PublishMsg(msg, opts...)
		if string(msg.Data) == "ambiguous" && err == nil {
			close(stored)
			select {
			case <-lostReply:
				return nil, nats.ErrTimeout
			case <-t.Context().Done():
				return nil, t.Context().Err()
			}
		}
		return ack, err
	}
	queue := &qos1Queue{js: script, generation: qos1Generation, handoffReady: func() bool { return true }}
	srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Publish(t, socket, 1, qos1Subject, "confirmed")
	qos1Ack(t, socket, 1, packets.PubackSuccess)
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
	qos1Publish(t, socket, 2, qos1Subject, "ambiguous")
	select {
	case <-stored:
	case <-time.After(5 * time.Second):
		t.Fatal("second append never reached quorum")
	}
	leader.Shutdown()
	close(lostReply)
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = packets.ReadPacket(socket)
	require.ErrorIs(t, err, io.EOF, "a lost broker reply must leave the second MQTT packet unacknowledged")

	survivingConn, err := nats.Connect(survivor.ClientURL(), nats.Timeout(2*time.Second))
	require.NoError(t, err)
	t.Cleanup(survivingConn.Close)
	reader, err := survivingConn.JetStream(nats.MaxWait(time.Second))
	require.NoError(t, err)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		for i, body := range []string{"confirmed", "ambiguous"} {
			record, err := reader.GetMsg(target.Stream, uint64(i+1))
			require.NoError(c, err)
			require.Equal(c, []byte(body), record.Data)
		}
	}, 20*time.Second, 100*time.Millisecond)
}
