// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"bytes"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestProjectionFeedRefusesAnEvictingSubjectLimit(t *testing.T) {
	_, js := purgeRig(t)
	feed := ProjectionFeed{Stream: "projection-b00", Filter: "inst.*.state-projection-v1-b00", Durable: "projection-b00"}
	require.NoError(t, ProvisionProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}, 6<<10, 1))
	info, err := js.StreamInfo(feed.Stream)
	require.NoError(t, err)
	info.Config.MaxMsgsPerSubject = 1
	_, err = js.UpdateStream(&info.Config)
	require.NoError(t, err)
	require.ErrorContains(t, VerifyProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}), feed.Stream)
}

func TestProjectionFeedReservesHeaderRoomAboveSourceLimit(t *testing.T) {
	_, js := purgeRig(t)
	source := ProjectionFeed{Stream: "source", Filter: "inst.*.resolved-events", Durable: "relay"}
	feed := ProjectionFeed{Stream: "projection-b00", Filter: "inst.*.state-projection-v1-b00", Durable: "projection-b00"}
	const sourceLimit = 128 << 10
	_, err := js.AddStream(&nats.StreamConfig{Name: source.Stream, Subjects: []string{source.Filter}, MaxMsgSize: sourceLimit, MaxAge: time.Hour})
	require.NoError(t, err)
	require.NoError(t, ProvisionProjectionFeeds(t.Context(), js, []ProjectionFeed{source}, []ProjectionFeed{feed}, 1<<20, 1))
	info, err := js.StreamInfo(feed.Stream)
	require.NoError(t, err)
	require.Greater(t, info.Config.MaxMsgSize, int32(sourceLimit))
	info.Config.MaxMsgSize = sourceLimit
	_, err = js.UpdateStream(&info.Config)
	require.NoError(t, err)
	require.ErrorContains(t, VerifyProjectionFeeds(t.Context(), js, []ProjectionFeed{source}, []ProjectionFeed{feed}), feed.Stream)
}

func TestProjectionFeedBackpressuresBeforeEvictingUnreadWork(t *testing.T) {
	_, js := purgeRig(t)
	feed := ProjectionFeed{Stream: "projection-b00", Filter: "inst.*.state-projection-v1-b00", Durable: "projection-b00"}
	require.NoError(t, ProvisionProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}, 6<<10, 1))
	require.NoError(t, VerifyProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}))
	first := bytes.Repeat([]byte("a"), 4<<10)
	second := bytes.Repeat([]byte("b"), 4<<10)
	_, err := js.Publish("inst.tenant.state-projection-v1-b00", first)
	require.NoError(t, err)
	_, err = js.Publish("inst.tenant.state-projection-v1-b00", second)
	require.Error(t, err)
	raw, err := js.GetMsg(feed.Stream, 1)
	require.NoError(t, err)
	require.Equal(t, first, raw.Data)
}

func TestProjectionBucketAckRetainsTheStoredPosition(t *testing.T) {
	_, js := purgeRig(t)
	feed := ProjectionFeed{Stream: "projection-b00", Filter: "inst.*.state-projection-v1-b00", Durable: "projection-b00"}
	require.NoError(t, ProvisionProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}, 6<<10, 1))
	sub, err := js.PullSubscribe(feed.Filter, feed.Durable, nats.Bind(feed.Stream, feed.Durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	const subject = "inst.tenant.state-projection-v1-b00"
	ack, err := js.Publish(subject, []byte("position"))
	require.NoError(t, err)
	msgs, err := sub.Fetch(1, nats.MaxWait(time.Second))
	require.NoError(t, err)
	require.NoError(t, msgs[0].AckSync())
	consumer, err := js.ConsumerInfo(feed.Stream, feed.Durable)
	require.NoError(t, err)
	require.Equal(t, ack.Sequence, consumer.AckFloor.Stream)
	stored, err := js.GetLastMsg(feed.Stream, subject)
	require.NoError(t, err)
	require.Equal(t, ack.Sequence, stored.Sequence)
}

func TestProjectionBucketRefusesAWorkQueueWithoutDroppingRecords(t *testing.T) {
	_, js := purgeRig(t)
	feed := ProjectionFeed{Stream: "projection-b00", Filter: "inst.*.state-projection-v1-b00", Durable: "projection-b00"}
	legacy, err := js.AddStream(&nats.StreamConfig{
		Name: feed.Stream, Subjects: []string{feed.Filter}, Retention: nats.WorkQueuePolicy,
		Storage: nats.FileStorage, Discard: nats.DiscardNew, MaxBytes: 6 << 10,
	})
	require.NoError(t, err)
	consumer, err := js.AddConsumer(feed.Stream, &nats.ConsumerConfig{
		Durable: feed.Durable, FilterSubject: feed.Filter, AckPolicy: nats.AckExplicitPolicy,
		DeliverPolicy: nats.DeliverAllPolicy, MaxAckPending: 1, MaxDeliver: -1,
	})
	require.NoError(t, err)
	const subject = "inst.tenant.state-projection-v1-b00"
	ack, err := js.Publish(subject, []byte("queued"))
	require.NoError(t, err)

	require.ErrorContains(t, ProvisionProjectionFeeds(t.Context(), js, nil, []ProjectionFeed{feed}, 6<<10, 1), "cannot convert in place")
	current, err := js.StreamInfo(feed.Stream)
	require.NoError(t, err)
	require.Equal(t, legacy.Created, current.Created)
	require.Equal(t, nats.WorkQueuePolicy, current.Config.Retention)
	durable, err := js.ConsumerInfo(feed.Stream, feed.Durable)
	require.NoError(t, err)
	require.Equal(t, consumer.Created, durable.Created)
	stored, err := js.GetLastMsg(feed.Stream, subject)
	require.NoError(t, err)
	require.Equal(t, ack.Sequence, stored.Sequence)
}
