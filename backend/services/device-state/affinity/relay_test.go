// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type relayTestEntry struct {
	window       relayProgress
	dispositions []uint32
}

func (t *relayTestEntry) progress(_, identity string) (relayProgress, error) {
	if t.window.Source != "" && t.window.Source != identity {
		return relayProgress{}, ErrRelayGap
	}
	return t.window, nil
}

func (t *relayTestEntry) reserve(identity string, seq uint64) error {
	t.window.Source, t.window.First, t.window.Last = identity, seq, seq
	return nil
}

func (t *relayTestEntry) dispose(member RelayMember, _, _ string) error {
	t.dispositions = append(t.dispositions, member.Index)
	return nil
}

func (t *relayTestEntry) commit(_ string, seq uint64) error {
	t.window.Committed = seq
	return nil
}

type relayTestJournal map[string]relayTestEntry

func (j relayTestJournal) transact(_ context.Context, source string, run func(relayTx) error) error {
	entry := j[source]
	entry.dispositions = append([]uint32(nil), entry.dispositions...)
	if err := run(&entry); err != nil {
		return err
	}
	j[source] = entry
	return nil
}

func relayBroker(t *testing.T, topology RelayTopology) nats.JetStreamContext {
	t.Helper()
	s, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir()})
	require.NoError(t, err)
	go s.Start()
	t.Cleanup(func() { s.Shutdown(); s.WaitForShutdown() })
	require.True(t, s.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(s.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	provisionRelayTestFeeds(t, js, topology, 1)
	return js
}

func provisionRelayTestFeeds(t *testing.T, js nats.JetStreamContext, topology RelayTopology, replicas int) {
	t.Helper()
	for _, source := range topology.Sources {
		_, err := js.AddStream(&nats.StreamConfig{Name: source.Stream, Subjects: []string{source.Filter}, Replicas: replicas})
		require.NoError(t, err)
	}
	require.NoError(t, messaging.ProvisionProjectionFeeds(t.Context(), js, topology.Sources, topology.Buckets, 1<<20, replicas))
	for _, source := range topology.Sources {
		info, err := js.ConsumerInfo(source.Stream, source.Durable)
		require.NoError(t, err)
		info.Config.AckWait = 100 * time.Millisecond
		_, err = js.UpdateConsumer(source.Stream, &info.Config)
		require.NoError(t, err)
	}
}

func relayClusterBroker(t *testing.T, topology RelayTopology) (nats.JetStreamContext, func(string)) {
	t.Helper()
	servers := dctest.StartJetStreamCluster(t, 3)
	var urls []string
	for _, s := range servers {
		urls = append(urls, s.ClientURL())
	}
	nc, err := nats.Connect(strings.Join(urls, ","), nats.ReconnectWait(50*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	provisionRelayTestFeeds(t, js, topology, len(servers))
	return js, func(stream string) {
		t.Helper()
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		require.NotNil(t, info.Cluster)
		leader := info.Cluster.Leader
		require.NotEmpty(t, leader)
		for _, s := range servers {
			if s.Name() == leader {
				s.Shutdown()
				break
			}
		}
		require.Eventually(t, func() bool {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			info, err := js.StreamInfo(stream, nats.Context(ctx))
			if err != nil || info.Cluster == nil || info.Cluster.Leader == "" || info.Cluster.Leader == leader {
				return false
			}
			// Stream and consumer leaders are elected independently.
			return messaging.VerifyProjectionFeeds(ctx, js, topology.Sources, topology.Buckets) == nil
		}, 30*time.Second, 100*time.Millisecond)
	}
}

func relaySubject(feed messaging.ProjectionFeed, tenant string) string {
	return strings.Replace(feed.Filter, ".*.", "."+tenant+".", 1)
}

func relayTestEvent(t *testing.T, device string) []byte {
	t.Helper()
	event, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source:            "source",
		SourceDeviceToken: device,
		OccurredTime:      time.Unix(1000, 0).UTC(),
		ProcessedTime:     time.Unix(1001, 0).UTC(),
		EventType:         eventtype.Measurement,
		Payload:           &resolvedevent.ResolvedMeasurementsPayload{},
	})
	require.NoError(t, err)
	return event
}

type relayLostAck struct {
	nats.JetStreamContext
	left int
}

var errLostRelayAck = errors.New("lost bucket PubAck")

func (j *relayLostAck) Publish(subject string, data []byte, opts ...nats.PubOpt) (*nats.PubAck, error) {
	ack, err := j.JetStreamContext.Publish(subject, data, opts...)
	j.left--
	if err == nil && j.left == 0 {
		return nil, errLostRelayAck
	}
	return ack, err
}

func TestRelayReplaysAnOrderedMixedEnvelopeAfterLostPubAck(t *testing.T) {
	cases := []struct {
		name     string
		sharded  bool
		failover bool
	}{
		{name: "unsharded"},
		{name: "sharded", sharded: true},
		{name: "sharded-with-leader-loss", sharded: true, failover: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var shards *config.NatsShardGroupsConfiguration
			if tc.sharded {
				shards = &config.NatsShardGroupsConfiguration{Count: 2, Suffixes: []string{streams.ResolvedEvents}}
			}
			topology := NewRelayTopology("relay", shards)
			group := len(topology.Sources) - 1
			source := topology.Sources[group]
			var js nats.JetStreamContext
			var failover func(string)
			if tc.failover {
				js, failover = relayClusterBroker(t, topology)
			} else {
				js = relayBroker(t, topology)
			}
			placement := func(string) (int, error) { return group, nil }
			const tenant, hot = "tenant", "hot"
			hotBucket, err := Bucket(tenant, hot)
			require.NoError(t, err)
			var cold string
			var coldBucket int
			for i := range BucketCount {
				cold = fmt.Sprint("cold", i)
				coldBucket, err = Bucket(tenant, cold)
				require.NoError(t, err)
				if coldBucket != hotBucket {
					break
				}
			}
			require.NotEqual(t, hotBucket, coldBucket)
			hotFeed, coldFeed := topology.Buckets[hotBucket], topology.Buckets[coldBucket]
			info, err := js.StreamInfo(hotFeed.Stream)
			require.NoError(t, err)
			info.Config.Duplicates = 100 * time.Millisecond
			_, err = js.UpdateStream(&info.Config)
			require.NoError(t, err)
			envelope, err := eventenvelope.Encode(eventenvelope.Header{Tenant: tenant, Kind: eventenvelope.KindResolved}, []eventenvelope.Event{
				{Index: 0, Bytes: relayTestEvent(t, hot)},
				{Index: 3, Bytes: relayTestEvent(t, "invalid.token")},
				{Index: 7, Bytes: relayTestEvent(t, hot)},
				{Index: 9, Bytes: relayTestEvent(t, cold)},
			})
			require.NoError(t, err)
			msg := nats.NewMsg(relaySubject(source, tenant))
			msg.Header.Set(eventenvelope.HeaderName, eventenvelope.HeaderValue)
			msg.Data = envelope
			_, err = js.PublishMsg(msg)
			require.NoError(t, err)

			journal := relayTestJournal{}
			worker, err := openRelay(t.Context(), topology, &relayLostAck{JetStreamContext: js, left: 2},
				placement, journal.transact)
			require.NoError(t, err)
			require.ErrorIs(t, worker.Step(t.Context(), group), errLostRelayAck)
			worker.Close()
			require.EqualValues(t, 1, journal[source.Stream].window.First)
			require.Zero(t, journal[source.Stream].window.Committed)
			require.Empty(t, journal[source.Stream].dispositions)
			consumer, err := js.ConsumerInfo(source.Stream, source.Durable)
			require.NoError(t, err)
			require.Zero(t, consumer.AckFloor.Stream)

			// A successor starts after the broker's dedup window has expired.
			if failover != nil {
				failover(hotFeed.Stream)
			}
			time.Sleep(250 * time.Millisecond)
			successor, err := openRelay(t.Context(), topology, js, placement, journal.transact)
			require.NoError(t, err)
			t.Cleanup(successor.Close)
			require.NoError(t, successor.Step(t.Context(), group))
			require.EqualValues(t, 1, journal[source.Stream].window.Committed)
			require.Equal(t, []uint32{3}, journal[source.Stream].dispositions)
			consumer, err = js.ConsumerInfo(source.Stream, source.Durable)
			require.NoError(t, err)
			require.EqualValues(t, 1, consumer.AckFloor.Stream)

			var ids []string
			for i, index := range []uint32{0, 7, 0, 7} {
				raw, err := js.GetMsg(hotFeed.Stream, uint64(i+1))
				require.NoError(t, err)
				require.Equal(t, relaySubject(hotFeed, tenant), raw.Subject)
				var record RelayMember
				require.NoError(t, json.Unmarshal(raw.Data, &record))
				require.Equal(t, journal[source.Stream].window.Source, record.Source)
				require.Equal(t, index, record.Index)
				require.EqualValues(t, 1, record.Seq)
				event, err := resolvedevent.UnmarshalResolvedEvent(record.Event)
				require.NoError(t, err)
				require.Equal(t, hot, event.SourceDeviceToken)
				ids = append(ids, raw.Header.Get(nats.MsgIdHdr))
			}
			require.NotEmpty(t, ids[0])
			require.NotEqual(t, ids[0], ids[1])
			require.Equal(t, ids[:2], ids[2:])
			raw, err := js.GetMsg(coldFeed.Stream, 1)
			require.NoError(t, err)
			var record RelayMember
			require.NoError(t, json.Unmarshal(raw.Data, &record))
			require.EqualValues(t, 9, record.Index)
			event, err := resolvedevent.UnmarshalResolvedEvent(record.Event)
			require.NoError(t, err)
			require.Equal(t, cold, event.SourceDeviceToken)
		})
	}
}

func TestRelayGapLeavesLaterDeliveryOutsideTheWindow(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	js := relayBroker(t, topology)
	for i := range 3 {
		_, err := js.Publish(relaySubject(source, "tenant"), relayTestEvent(t, fmt.Sprint("device", i)))
		require.NoError(t, err)
	}
	journal := relayTestJournal{}
	worker, err := openRelay(t.Context(), topology, js, nil, journal.transact)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.NoError(t, worker.Step(t.Context(), 0))
	require.NoError(t, js.DeleteMsg(source.Stream, 2))
	require.ErrorIs(t, worker.Step(t.Context(), 0), ErrRelayGap)
	require.EqualValues(t, 1, journal[source.Stream].window.Last)
	require.EqualValues(t, 1, journal[source.Stream].window.Committed)
}

func TestRelayRefusesAPlacementMismatch(t *testing.T) {
	topology := NewRelayTopology("relay", &config.NatsShardGroupsConfiguration{
		Count: 2, Suffixes: []string{streams.ResolvedEvents},
	})
	js := relayBroker(t, topology)
	source := topology.Sources[1]
	_, err := js.Publish(relaySubject(source, "tenant"), relayTestEvent(t, "device"))
	require.NoError(t, err)
	journal := relayTestJournal{}
	worker, err := openRelay(t.Context(), topology, js, func(string) (int, error) { return 0, nil }, journal.transact)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.ErrorContains(t, worker.Step(t.Context(), 1), "pinned to source group 0")
	require.Zero(t, journal[source.Stream].window.Committed)
}

func TestFreshRelayMarkerBindsEveryPhysicalSourcePosition(t *testing.T) {
	topology := NewRelayTopology("relay", &config.NatsShardGroupsConfiguration{
		Count: 3, Suffixes: []string{streams.ResolvedEvents},
	})
	marker := topology.FreshMarker("relay")
	var positions map[string]uint64
	require.NoError(t, json.Unmarshal(marker.SourcePositions, &positions))
	require.Equal(t, map[string]uint64{
		"relay_resolved-events":    0,
		"relay_resolved-events-g1": 0,
		"relay_resolved-events-g2": 0,
	}, positions)
	var declared RelayTopology
	require.NoError(t, json.Unmarshal(marker.Topology, &declared))
	require.Equal(t, topology, declared)
	require.Len(t, declared.Buckets, BucketCount)
}
