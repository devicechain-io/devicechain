// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"bytes"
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
	"github.com/prometheus/client_golang/prometheus"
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

func (t *relayTestEntry) reserve(identity string, first, last uint64) error {
	if t.window.Source == "" {
		t.window.Committed = first - 1
	}
	t.window.Source, t.window.First, t.window.Last = identity, first, last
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

func openTestRelay(t *testing.T, topology RelayTopology, js nats.JetStreamContext, placement func(string) (int, error),
	journal relayTestJournal) (*Relay, error) {
	t.Helper()
	pinned, err := topology.captureSources(t.Context(), js)
	require.NoError(t, err)
	return openRelay(t.Context(), topology, js, pinned, placement, journal.transact)
}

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
	_, js := relayBrokerWithConn(t, topology)
	return js
}

func relayBrokerWithConn(t *testing.T, topology RelayTopology) (*nats.Conn, nats.JetStreamContext) {
	t.Helper()
	nc := relayBrokerConn(t)
	js, err := nc.JetStream()
	require.NoError(t, err)
	provisionRelayTestFeeds(t, js, topology, 1)
	return nc, js
}

func relayBrokerConn(t *testing.T) *nats.Conn {
	t.Helper()
	s, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: relayStoreDir(t),
		JetStreamMaxStore: dctest.JetStreamMaxStore,
		MaxPayload:        config.DefaultStreamMaxMsgSize + messaging.ProjectionHeaderRoom,
	})
	require.NoError(t, err)
	go s.Start()
	t.Cleanup(func() { s.Shutdown(); s.WaitForShutdown() })
	require.True(t, s.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(s.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	return nc
}

// Apply the replay windows at creation. Updating live streams and consumers
// would require extra file-store writes and, on R3, metadata proposals.
type relayFeedSetup struct {
	nats.JetStreamContext
	topology RelayTopology
}

func (js relayFeedSetup) AddStream(cfg *nats.StreamConfig, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	for _, bucket := range js.topology.Buckets {
		if cfg.Name == bucket.Stream {
			cfg.Duplicates = 100 * time.Millisecond
			break
		}
	}
	return js.JetStreamContext.AddStream(cfg, opts...)
}

func (js relayFeedSetup) AddConsumer(stream string, cfg *nats.ConsumerConfig, opts ...nats.JSOpt) (*nats.ConsumerInfo, error) {
	for _, source := range js.topology.Sources {
		if stream == source.Stream {
			cfg.AckWait = 100 * time.Millisecond
			break
		}
	}
	return js.JetStreamContext.AddConsumer(stream, cfg, opts...)
}

func provisionRelayTestFeeds(t *testing.T, js nats.JetStreamContext, topology RelayTopology, replicas int) {
	t.Helper()
	// Without a deadline nats.go gives each admin request its own short
	// timeout. Share one budget across the entire topology, including R3.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, source := range topology.Sources {
		_, err := js.AddStream(&nats.StreamConfig{
			Name: source.Stream, Subjects: []string{source.Filter}, Replicas: replicas, MaxAge: time.Hour,
		}, nats.Context(ctx))
		require.NoError(t, err)
	}
	require.NoError(t, messaging.ProvisionProjectionFeeds(ctx, relayFeedSetup{js, topology}, topology.Sources, topology.Buckets, 2<<20, replicas))
}

func TestRelayFeedSetupUsesOneDeadline(t *testing.T) {
	nc := relayBrokerConn(t)
	// Any admin request without an explicit deadline inherits this unusable
	// default. Exercise creation, not just verification of existing feeds.
	js, err := nc.JetStream(nats.MaxWait(time.Nanosecond))
	require.NoError(t, err)
	topology := NewRelayTopology("fresh", nil)
	provisionRelayTestFeeds(t, js, topology, 1)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	source := topology.Sources[0]
	consumer, err := js.ConsumerInfo(source.Stream, source.Durable, nats.Context(ctx))
	require.NoError(t, err)
	require.Equal(t, 100*time.Millisecond, consumer.Config.AckWait)
	for _, bucket := range topology.Buckets {
		info, err := js.StreamInfo(bucket.Stream, nats.Context(ctx))
		require.NoError(t, err)
		require.Equal(t, 100*time.Millisecond, info.Config.Duplicates)
	}
}

func relayClusterBroker(t *testing.T, topology RelayTopology) (nats.JetStreamContext, func(string)) {
	t.Helper()
	servers, _ := dctest.StartJetStreamClusterConfigured(t, 3, func(_ int, opts *server.Options) {
		opts.StoreDir = relayStoreDir(t)
		opts.JetStreamMaxStore = dctest.JetStreamMaxStore
	})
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
	ctx  context.Context // bounds the wait between publishes
	left int             // acknowledged publishes until one ack is lost
}

var errLostRelayAck = errors.New("lost bucket PubAck")

// A replicated stream can acknowledge an append before it has finished with it, and until then
// refuses the next publish that expects the same subject's sequence with this code and no
// number. The same publish is accepted a moment later.
const relayExpectedSequenceBusy = nats.ErrorCode(server.JSStreamWrongLastSequenceConstantErr)

const relayBusyRetries = 8

func (j *relayLostAck) PublishMsg(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
	ack, err := j.JetStreamContext.PublishMsg(msg, opts...)
	delay := 5 * time.Millisecond
	for range relayBusyRetries {
		var refusal *nats.APIError
		if !errors.As(err, &refusal) || refusal.ErrorCode != relayExpectedSequenceBusy || j.ctx.Err() != nil {
			break
		}
		select {
		case <-j.ctx.Done():
			return ack, err
		case <-time.After(delay):
		}
		delay = min(2*delay, 100*time.Millisecond)
		ack, err = j.JetStreamContext.PublishMsg(msg, opts...)
	}
	if err != nil {
		return ack, err
	}
	if j.left--; j.left == 0 {
		return nil, errLostRelayAck
	}
	return ack, nil
}

// relayScriptedPublish answers each publish with the next scripted error, nil for an ack.
type relayScriptedPublish struct {
	nats.JetStreamContext
	answers []error
	sent    []*nats.Msg
}

func (j *relayScriptedPublish) PublishMsg(msg *nats.Msg, _ ...nats.PubOpt) (*nats.PubAck, error) {
	err := j.answers[len(j.sent)]
	j.sent = append(j.sent, msg)
	if err != nil {
		return nil, err
	}
	return &nats.PubAck{Sequence: 1}, nil
}

func TestRelayLostAckRetriesOnlyABusyExpectedSequence(t *testing.T) {
	busy := &nats.APIError{ErrorCode: relayExpectedSequenceBusy, Description: "wrong last sequence"}
	moved := &nats.APIError{ErrorCode: nats.JSErrCodeStreamWrongLastSequence, Description: "wrong last sequence: 1"}
	stillBusy := make([]error, relayBusyRetries+1)
	for i := range stillBusy {
		stillBusy[i] = busy
	}
	for _, tc := range []struct {
		name    string
		answers []error
		want    error
	}{
		{"busy once, then acknowledged", []error{busy, nil}, errLostRelayAck},
		{"a moved sequence is not retried", []error{moved}, moved},
		{"another error is not retried", []error{nats.ErrTimeout}, nats.ErrTimeout},
		{"busy for every retry", stillBusy, busy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker := &relayScriptedPublish{answers: tc.answers}
			wrapper := &relayLostAck{JetStreamContext: broker, ctx: t.Context(), left: 1}
			msg := nats.NewMsg("subject")
			ack, err := wrapper.PublishMsg(msg)
			require.Nil(t, ack)
			require.Equal(t, tc.want, err)
			require.Len(t, broker.sent, len(tc.answers))
			for _, sent := range broker.sent {
				require.Same(t, msg, sent)
			}
			// Only an acknowledged publish counts towards the lost one.
			want := 1
			if errors.Is(tc.want, errLostRelayAck) {
				want = 0
			}
			require.Equal(t, want, wrapper.left)
		})
	}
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
			worker, err := openTestRelay(t, topology, &relayLostAck{JetStreamContext: js, ctx: t.Context(), left: 2}, placement, journal)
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
			successor, err := openTestRelay(t, topology, js, placement, journal)
			require.NoError(t, err)
			t.Cleanup(successor.Close)
			require.NoError(t, successor.Step(t.Context(), group))
			require.EqualValues(t, 1, journal[source.Stream].window.Committed)
			require.Equal(t, []uint32{3}, journal[source.Stream].dispositions)
			consumer, err = js.ConsumerInfo(source.Stream, source.Durable)
			require.NoError(t, err)
			require.EqualValues(t, 1, consumer.AckFloor.Stream)

			var ids []string
			for i, index := range []uint32{0, 7} {
				raw, err := js.GetMsg(hotFeed.Stream, uint64(i+1))
				require.NoError(t, err)
				require.Equal(t, relaySubject(hotFeed, tenant), raw.Subject)
				record, err := RelayPosition(raw.Header)
				require.NoError(t, err)
				require.Equal(t, journal[source.Stream].window.Source, record.Source)
				require.Equal(t, index, record.Index)
				require.EqualValues(t, 1, record.Seq)
				event, err := resolvedevent.UnmarshalResolvedEvent(raw.Data)
				require.NoError(t, err)
				require.Equal(t, hot, event.SourceDeviceToken)
				ids = append(ids, raw.Header.Get(nats.MsgIdHdr))
			}
			require.NotEmpty(t, ids[0])
			require.NotEqual(t, ids[0], ids[1])
			_, err = js.GetMsg(hotFeed.Stream, 3)
			require.ErrorIs(t, err, nats.ErrMsgNotFound)
			raw, err := js.GetMsg(coldFeed.Stream, 1)
			require.NoError(t, err)
			record, err := RelayPosition(raw.Header)
			require.NoError(t, err)
			require.EqualValues(t, 9, record.Index)
			event, err := resolvedevent.UnmarshalResolvedEvent(raw.Data)
			require.NoError(t, err)
			require.Equal(t, cold, event.SourceDeviceToken)
		})
	}
}

func TestRelayOnlySkipsRecordedTenantErasure(t *testing.T) {
	for _, removal := range []string{"message-delete", "tenant-erasure", "prefix-purge"} {
		t.Run(removal, func(t *testing.T) {
			topology := NewRelayTopology("relay", nil)
			source := topology.Sources[0]
			nc, js := relayBrokerWithConn(t, topology)
			for i, tenant := range []string{"first", "victim", "bystander"} {
				_, err := js.Publish(relaySubject(source, tenant), relayTestEvent(t, fmt.Sprint("device", i)))
				require.NoError(t, err)
			}
			journal := relayTestJournal{}
			worker, err := openTestRelay(t, topology, js, nil, journal)
			require.NoError(t, err)
			t.Cleanup(worker.Close)
			if removal != "prefix-purge" {
				require.NoError(t, worker.Step(t.Context(), 0))
			}
			switch removal {
			case "message-delete":
				require.NoError(t, js.DeleteMsg(source.Stream, 2))
			case "tenant-erasure":
				t.Setenv(messaging.EnvProjectionFeeds, "true")
				result, err := messaging.PurgeTenant(t.Context(), nc, "relay", "victim", nil)
				require.NoError(t, err)
				require.EqualValues(t, 1, result.PerStream[source.Stream])
			case "prefix-purge":
				require.NoError(t, js.PurgeStream(source.Stream, &nats.StreamPurgeRequest{Sequence: 3}))
			}
			err = worker.Step(t.Context(), 0)
			if removal != "tenant-erasure" {
				require.ErrorContains(t, err, "ProjectionRelaySourceDataLoss")
				require.Less(t, journal[source.Stream].window.Committed, uint64(2))
				return
			}
			require.NoError(t, err)
			require.EqualValues(t, 3, journal[source.Stream].window.Last)
			require.EqualValues(t, 3, journal[source.Stream].window.Committed)
		})
	}
}

func TestRelayStartsAtTheFirstRetainedSequenceInItsBootstrapMarker(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	js := relayBroker(t, topology)
	for range 3 {
		_, err := js.Publish(relaySubject(source, "tenant"), relayTestEvent(t, "device"))
		require.NoError(t, err)
	}
	require.NoError(t, js.PurgeStream(source.Stream, &nats.StreamPurgeRequest{Sequence: 3}))
	marker, err := topology.FreshMarker(t.Context(), "relay", js)
	require.NoError(t, err)
	var pinned map[string]relaySourcePosition
	require.NoError(t, json.Unmarshal(marker.SourcePositions, &pinned))
	require.EqualValues(t, 2, pinned[source.Stream].Committed)
	journal := relayTestJournal{}
	worker, err := openRelay(t.Context(), topology, js, pinned, nil, journal.transact)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.NoError(t, worker.Step(t.Context(), 0))
	require.EqualValues(t, 3, journal[source.Stream].window.Committed)
}

func TestRelayDoesNotRepublishADeliveryReservedBeforeTenantErasure(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	nc, js := relayBrokerWithConn(t, topology)
	const tenant, device = "victim", "device"
	_, err := js.Publish(relaySubject(source, tenant), relayTestEvent(t, device))
	require.NoError(t, err)
	journal := relayTestJournal{}
	pinned, err := topology.captureSources(t.Context(), js)
	require.NoError(t, err)
	transactions := 0
	tenantErased := false
	placement := func(string) (int, error) {
		if tenantErased {
			return 0, errors.New("tenant placement was erased")
		}
		return 0, nil
	}
	transact := func(ctx context.Context, stream string, run func(relayTx) error) error {
		transactions++
		if transactions == 2 {
			_, err := messaging.PurgeTenant(ctx, nc, "relay", tenant, nil)
			require.NoError(t, err)
			tenantErased = true
		}
		return journal.transact(ctx, stream, run)
	}
	worker, err := openRelay(t.Context(), topology, js, pinned, placement, transact)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	t.Setenv(messaging.EnvProjectionFeeds, "true")
	require.NoError(t, worker.Step(t.Context(), 0))
	require.EqualValues(t, 1, journal[source.Stream].window.Committed)
	bucket, err := Bucket(tenant, device)
	require.NoError(t, err)
	feed := topology.Buckets[bucket]
	_, err = js.GetLastMsg(feed.Stream, relaySubject(feed, tenant))
	require.ErrorIs(t, err, nats.ErrMsgNotFound)
}

type relayBeforePublish struct {
	nats.JetStreamContext
	before func()
}

func (j *relayBeforePublish) PublishMsg(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
	j.before()
	return j.JetStreamContext.PublishMsg(msg, opts...)
}

func TestRelayBucketPublishRejectsAFenceAdvancedAfterTheSourceCheck(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	nc, js := relayBrokerWithConn(t, topology)
	const tenant, device = "victim", "device"
	_, err := js.Publish(relaySubject(source, tenant), relayTestEvent(t, device))
	require.NoError(t, err)
	t.Setenv(messaging.EnvProjectionFeeds, "true")
	broker := &relayBeforePublish{JetStreamContext: js, before: func() {
		_, err := messaging.PurgeTenant(t.Context(), nc, "relay", tenant, nil)
		require.NoError(t, err)
	}}
	journal := relayTestJournal{}
	worker, err := openTestRelay(t, topology, broker, nil, journal)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.Error(t, worker.Step(t.Context(), 0))
	require.Zero(t, journal[source.Stream].window.Committed)
	bucket, err := Bucket(tenant, device)
	require.NoError(t, err)
	feed := topology.Buckets[bucket]
	_, err = js.GetLastMsg(feed.Stream, relaySubject(feed, tenant))
	require.ErrorIs(t, err, nats.ErrMsgNotFound)
	require.NoError(t, worker.Step(t.Context(), 0))
	require.EqualValues(t, 1, journal[source.Stream].window.Committed)
}

func TestRelayStallsOnExpiredPartiallyPublishedEnvelope(t *testing.T) {
	for _, next := range []bool{false, true} {
		t.Run(fmt.Sprintf("next=%t", next), func(t *testing.T) {
			topology := NewRelayTopology("relay", nil)
			source := topology.Sources[0]
			js := relayBroker(t, topology)
			const tenant = "tenant"
			envelope, err := eventenvelope.Encode(eventenvelope.Header{Tenant: tenant, Kind: eventenvelope.KindResolved}, []eventenvelope.Event{
				{Index: 0, Bytes: relayTestEvent(t, "first")},
				{Index: 1, Bytes: relayTestEvent(t, "second")},
			})
			require.NoError(t, err)
			msg := nats.NewMsg(relaySubject(source, tenant))
			msg.Header.Set(eventenvelope.HeaderName, eventenvelope.HeaderValue)
			msg.Data = envelope
			_, err = js.PublishMsg(msg)
			require.NoError(t, err)
			journal := relayTestJournal{}
			worker, err := openTestRelay(t, topology, &relayLostAck{JetStreamContext: js, ctx: t.Context(), left: 1}, nil, journal)
			require.NoError(t, err)
			require.ErrorIs(t, worker.Step(t.Context(), 0), errLostRelayAck)
			worker.Close()
			require.EqualValues(t, 1, journal[source.Stream].window.Last)
			info, err := js.StreamInfo(source.Stream)
			require.NoError(t, err)
			info.Config.MaxAge = 100 * time.Millisecond
			info.Config.Duplicates = 100 * time.Millisecond
			_, err = js.UpdateStream(&info.Config)
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				_, err := js.GetMsg(source.Stream, 1)
				return errors.Is(err, nats.ErrMsgNotFound)
			}, 3*time.Second, 20*time.Millisecond)
			if next {
				info.Config.MaxAge = time.Hour
				_, err = js.UpdateStream(&info.Config)
				require.NoError(t, err)
				_, err = js.Publish(relaySubject(source, tenant), relayTestEvent(t, "later"))
				require.NoError(t, err)
			}
			successor, err := openTestRelay(t, topology, js, nil, journal)
			require.NoError(t, err)
			t.Cleanup(successor.Close)
			before := relayDataLossCount(t, source.Stream)
			require.ErrorContains(t, successor.Step(t.Context(), 0), "ProjectionRelaySourceDataLoss")
			require.Equal(t, before+1, relayDataLossCount(t, source.Stream))
			require.Zero(t, journal[source.Stream].window.Committed)
			require.EqualValues(t, 1, journal[source.Stream].window.Last)
		})
	}
}

func relayDataLossCount(t *testing.T, stream string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "devicechain_devicestate_projection_relay_source_data_loss_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "stream" && label.GetValue() == stream {
					return metric.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}

func TestRelayDoesNotReappendAfterBucketAckAndLostCheckpoint(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	js := relayBroker(t, topology)
	const tenant, device = "tenant", "device"
	bucket, err := Bucket(tenant, device)
	require.NoError(t, err)
	feed := topology.Buckets[bucket]
	_, err = js.Publish(relaySubject(source, tenant), relayTestEvent(t, device))
	require.NoError(t, err)
	journal := relayTestJournal{}
	worker, err := openTestRelay(t, topology, &relayLostAck{JetStreamContext: js, ctx: t.Context(), left: 1}, nil, journal)
	require.NoError(t, err)
	require.ErrorIs(t, worker.Step(t.Context(), 0), errLostRelayAck)
	worker.Close()
	require.Zero(t, journal[source.Stream].window.Committed)

	consumer, err := js.PullSubscribe(feed.Filter, feed.Durable, nats.Bind(feed.Stream, feed.Durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = consumer.Unsubscribe() })
	messages, err := consumer.Fetch(1, nats.MaxWait(time.Second))
	require.NoError(t, err)
	require.NoError(t, messages[0].AckSync())
	floor, err := js.ConsumerInfo(feed.Stream, feed.Durable)
	require.NoError(t, err)
	require.EqualValues(t, 1, floor.AckFloor.Stream)
	time.Sleep(250 * time.Millisecond) // Past both deduplication and source AckWait.

	successor, err := openTestRelay(t, topology, js, nil, journal)
	require.NoError(t, err)
	t.Cleanup(successor.Close)
	require.NoError(t, successor.Step(t.Context(), 0))
	require.EqualValues(t, 1, journal[source.Stream].window.Committed)
	info, err := js.StreamInfo(feed.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.LastSeq)
}

func TestRelayRefusesAnUnexplainedGap(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	js := relayBroker(t, topology)
	for i := range 2 {
		_, err := js.Publish(relaySubject(source, "tenant"), relayTestEvent(t, fmt.Sprint("device", i)))
		require.NoError(t, err)
	}
	sub, err := js.PullSubscribe(source.Filter, source.Durable, nats.Bind(source.Stream, source.Durable))
	require.NoError(t, err)
	msgs, err := sub.Fetch(1, nats.Context(t.Context()))
	require.NoError(t, err)
	require.NoError(t, msgs[0].AckSync())
	require.NoError(t, sub.Unsubscribe())

	journal := relayTestJournal{}
	worker, err := openTestRelay(t, topology, js, nil, journal)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.ErrorIs(t, worker.Step(t.Context(), 0), ErrRelayGap)
	require.Empty(t, journal)
}

func TestRelayPublishesLargeSourceEventVerbatim(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	js := relayBroker(t, topology)
	info, err := js.StreamInfo(source.Stream)
	require.NoError(t, err)
	info.Config.MaxMsgSize = config.DefaultStreamMaxMsgSize
	_, err = js.UpdateStream(&info.Config)
	require.NoError(t, err)
	event := relayTestEvent(t, "device")
	event = append(event, bytes.Repeat([]byte(" "), int(info.Config.MaxMsgSize)-len(event))...)
	_, err = js.Publish(relaySubject(source, "tenant"), event)
	require.NoError(t, err)
	journal := relayTestJournal{}
	worker, err := openTestRelay(t, topology, js, nil, journal)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.NoError(t, worker.Step(t.Context(), 0))
	bucket, err := Bucket("tenant", "device")
	require.NoError(t, err)
	raw, err := js.GetMsg(topology.Buckets[bucket].Stream, 1)
	require.NoError(t, err)
	require.True(t, bytes.Equal(event, raw.Data))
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
	worker, err := openTestRelay(t, topology, js, func(string) (int, error) { return 0, nil }, journal)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	require.ErrorContains(t, worker.Step(t.Context(), 1), "pinned to source group 0")
	require.Zero(t, journal[source.Stream].window.Committed)
}

func TestFreshRelayMarkerBindsEveryPhysicalSourcePosition(t *testing.T) {
	topology := NewRelayTopology("relay", &config.NatsShardGroupsConfiguration{
		Count: 3, Suffixes: []string{streams.ResolvedEvents},
	})
	js := relayBroker(t, topology)
	marker, err := topology.FreshMarker(t.Context(), "relay", js)
	require.NoError(t, err)
	var positions map[string]struct {
		Created   time.Time
		Committed uint64
	}
	require.NoError(t, json.Unmarshal(marker.SourcePositions, &positions))
	require.Len(t, positions, 3)
	for _, source := range topology.Sources {
		info, err := js.StreamInfo(source.Stream)
		require.NoError(t, err)
		require.True(t, info.Created.Equal(positions[source.Stream].Created))
		require.Zero(t, positions[source.Stream].Committed)
	}
	var declared RelayTopology
	require.NoError(t, json.Unmarshal(marker.Topology, &declared))
	require.Equal(t, topology, declared)
	require.Len(t, declared.Buckets, BucketCount)
}

func TestRelayMarkerRefusesSourceRecreatedBeforeFirstReservation(t *testing.T) {
	topology := NewRelayTopology("relay", nil)
	source := topology.Sources[0]
	js := relayBroker(t, topology)
	pinned, err := topology.FreshMarker(t.Context(), "relay", js)
	require.NoError(t, err)
	require.NoError(t, js.DeleteStream(source.Stream))
	provisionRelayTestFeeds(t, js, topology, 1)
	live, err := topology.FreshMarker(t.Context(), "relay", js)
	require.NoError(t, err)
	require.ErrorIs(t, verifyRelaySourcePositions(string(pinned.SourcePositions), live.SourcePositions), ErrRelaySourceRecreated)
}
