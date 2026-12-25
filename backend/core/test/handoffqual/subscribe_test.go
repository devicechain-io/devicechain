// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/stretchr/testify/require"
)

// refusingBroker grants every subscription except one to refused. It speaks MQTT
// on the wire because paho completes a refused SUBSCRIBE without an error.
func refusingBroker(t *testing.T, refused string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			packet, err := packets.ReadPacket(conn)
			if err != nil {
				return
			}
			var reply packets.ControlPacket
			switch p := packet.(type) {
			case *packets.ConnectPacket:
				reply = packets.NewControlPacket(packets.Connack)
			case *packets.SubscribePacket:
				ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
				ack.MessageID = p.MessageID
				for _, topic := range p.Topics {
					code := byte(1)
					if topic == refused {
						code = 0x80
					}
					ack.ReturnCodes = append(ack.ReturnCodes, code)
				}
				reply = ack
			default:
				continue
			}
			if reply.Write(conn) != nil {
				return
			}
		}
	}()
	return "tcp://" + listener.Addr().String()
}

func TestSparkplugSubscriptionRefused(t *testing.T) {
	const command, fence = "spBv1.0/plant/NCMD/edge", "qualification/fence"
	for _, refused := range []string{"", command, fence} {
		t.Run("refused="+refused, func(t *testing.T) {
			peer, err := NewPeer(SparkplugLive)
			require.NoError(t, err)
			options := mqtt.NewClientOptions().AddBroker(refusingBroker(t, refused)).
				SetClientID("observer").SetConnectTimeout(5 * time.Second)
			capture, err := peer.SubscribeSparkplug(t.Context(), *options, command, fence)
			if refused == "" {
				require.NoError(t, err)
				capture.Close()
				return
			}
			require.ErrorIs(t, err, messaging.ErrSubscriptionRefused)
			require.ErrorContains(t, err, refused)
			require.Nil(t, capture)
		})
	}
}
