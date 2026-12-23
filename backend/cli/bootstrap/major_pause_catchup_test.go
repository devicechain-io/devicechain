// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestMajorCatchUp(t *testing.T) {
	for _, scenario := range []string{"caught_up", "filtered", "ack_pending", "missing", "growing", "two_shards", "timeout_text", "rerun", "replaced"} {
		t.Run(scenario, func(t *testing.T) {
			nc, err := nats.Connect(dctest.StartJetStream(t).ClientURL())
			require.NoError(t, err)
			t.Cleanup(nc.Close)
			js, err := nc.JetStream()
			require.NoError(t, err)
			topology := majorCatchUpTopology{instance: "pause", capture: 1, inbound: 1, resolved: 1, state: true, detect: true}
			if scenario == "two_shards" {
				topology.resolved = 2
			}
			add := func(suffix string, names ...string) string {
				name := messaging.StreamName(topology.instance, suffix)
				_, err := js.AddStream(&nats.StreamConfig{Name: name, Subjects: []string{name + ".>"}, Storage: nats.MemoryStorage})
				require.NoError(t, err)
				for _, durable := range names {
					_, err := js.AddConsumer(name, &nats.ConsumerConfig{Durable: durable, FilterSubject: name + ".work",
						AckPolicy: nats.AckExplicitPolicy})
					require.NoError(t, err)
				}
				return name
			}
			capture := messaging.ReaderDurableName(topology.instance, "event-sources", streams.DeviceEventsCapture)
			captureStream := add(streams.DeviceEventsCapture, capture)
			inbound := messaging.ReaderDurableName(topology.instance, "device-management", streams.InboundEvents)
			inboundStream := add(streams.InboundEvents, inbound)
			suffix := messaging.GroupSuffix(streams.ResolvedEvents, topology.resolved-1)
			persist := messaging.ReaderDurableName(topology.instance, "event-management", suffix)
			state := messaging.ReaderDurableName(topology.instance, "device-state", suffix)
			detect := messaging.AckFloorDurableName(topology.instance, "event-processing", suffix)
			resolved := add(suffix, persist, state, detect)
			if topology.resolved == 2 {
				add(streams.ResolvedEvents,
					messaging.ReaderDurableName(topology.instance, "event-management", streams.ResolvedEvents),
					messaging.ReaderDurableName(topology.instance, "device-state", streams.ResolvedEvents),
					messaging.AckFloorDurableName(topology.instance, "event-processing", streams.ResolvedEvents))
			}
			publish := func(subject string) {
				_, err := js.Publish(subject, nil)
				require.NoError(t, err)
			}
			fetch := func(stream, durable string) *nats.Msg {
				sub, err := js.PullSubscribe(stream+".work", durable, nats.Bind(stream, durable))
				require.NoError(t, err)
				msgs, err := sub.Fetch(1, nats.MaxWait(time.Second))
				require.NoError(t, err)
				return msgs[0]
			}
			publish(resolved + ".work")
			msg := fetch(resolved, persist)
			require.NoError(t, fetch(resolved, state).AckSync())
			require.NoError(t, fetch(resolved, detect).AckSync())
			base, polls, bound := time.Now(), 0, 5*time.Second
			var betweenPolls func()
			wait := func() error {
				polls = 0
				return waitMajorCatchUp(t.Context(), js, topology, func() time.Time {
					polls++
					if polls > 1 && betweenPolls != nil {
						betweenPolls()
					}
					if polls > 4 {
						return base.Add(bound)
					}
					return base
				}, bound, time.Millisecond)
			}
			switch scenario {
			case "caught_up", "filtered":
				require.NoError(t, msg.AckSync())
				if scenario == "filtered" {
					publish(resolved + ".other")
				}
				require.NoError(t, wait())
				require.Equal(t, map[string]int{"caught_up": 1, "filtered": 2}[scenario], polls)
			case "growing":
				publish(captureStream + ".work")
				upstream := fetch(captureStream, capture)
				betweenPolls = func() {
					publish(captureStream + ".work")
					switch polls {
					case 2:
						publish(inboundStream + ".work")
						require.NoError(t, upstream.AckSync())
						require.NoError(t, msg.AckSync())
					case 3:
						require.NoError(t, fetch(inboundStream, inbound).AckSync())
					}
				}
				require.NoError(t, wait())
				require.Equal(t, 3, polls)
			default:
				switch scenario {
				case "missing":
					require.NoError(t, js.DeleteConsumer(resolved, persist))
				case "replaced":
					betweenPolls = func() {
						if polls == 2 {
							require.NoError(t, js.DeleteStream(resolved))
							add(suffix, persist, state, detect)
						}
					}
				}
				var incomplete *catchUpIncomplete
				err := wait()
				require.ErrorAs(t, err, &incomplete)
				if scenario == "replaced" {
					require.ErrorContains(t, err, "stream was replaced")
					return
				}
				require.Len(t, incomplete.Blockers, 1)
				b := incomplete.Blockers[0]
				require.Equal(t, [2]string{resolved, persist}, [2]string{b.Stream, b.Durable})
				switch scenario {
				case "missing":
					require.ErrorIs(t, b.LastError, nats.ErrConsumerNotFound)
				case "two_shards":
					require.Equal(t, 1, b.Shard)
				case "timeout_text":
					require.ErrorContains(t, err, "v2.0 is serving. Catch-up is incomplete. Rerun the same dcctl upgrade command to continue.")
				case "rerun":
					require.NoError(t, msg.AckSync())
					require.NoError(t, wait())
					require.Equal(t, 1, polls)
				case "ack_pending":
					require.Equal(t, uint64(0), b.Pending)
					require.Equal(t, 1, b.AwaitingAck)
				}
			}
		})
	}
}
