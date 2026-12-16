// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-device-state/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// bucketTestFence supplies lease decisions for the portable transaction tests.
// The integration suite uses the real PostgreSQL fence with two login pools.
type bucketTestFence struct {
	owner string
	open  bool
}

func (f *bucketTestFence) MutateTenant(ctx context.Context, db *gorm.DB, lease affinity.Lease, _ string, run func(*gorm.DB) error) error {
	if lease.Owner != f.owner {
		return affinity.ErrStaleLease
	}
	f.open = true
	defer func() { f.open = false }()
	return db.WithContext(ctx).Transaction(run)
}

func TestAffinityBucketWriterCommitsBeforeAckAndRejectsStaleRetries(t *testing.T) {
	exerciseAffinityWriter(t, false)
}

func TestAffinityWriterDeduplicatesIndividualEnvelopeMembers(t *testing.T) {
	exerciseAffinityWriter(t, true)
}

func exerciseAffinityWriter(t *testing.T, members bool) {
	t.Helper()
	const instance, tenant, device = "buckettest", "tenant", "device"
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	tctx := core.WithTenant(ctx, tenant)
	db := newParitySQLite(t)
	require.NoError(t, db.AutoMigrate(&affinityBucketCheckpoint{}, &affinity.SourceDedupRow{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	topology := affinity.NewRelayTopology(instance, nil)
	broker := permtest.Start(t, instance, permtest.WithProjectionFeeds(nil), permtest.WithOpenUser())
	nc := broker.ConnectOpen(t)
	js, err := nc.JetStream()
	require.NoError(t, err)
	source := topology.Sources[0]
	if _, err := js.StreamInfo(source.Stream); errors.Is(err, nats.ErrStreamNotFound) {
		_, err = js.AddStream(&nats.StreamConfig{Name: source.Stream, Subjects: []string{source.Filter}, MaxAge: time.Hour})
		require.NoError(t, err)
	} else {
		require.NoError(t, err)
	}
	require.NoError(t, messaging.ProvisionProjectionFeeds(ctx, js, topology.Sources, topology.Buckets, 4<<20, 1))
	bucket, err := affinity.Bucket(tenant, device)
	require.NoError(t, err)
	feed := topology.Buckets[bucket]
	info, err := js.StreamInfo(feed.Stream)
	require.NoError(t, err)
	consumer, err := js.ConsumerInfo(feed.Stream, feed.Durable)
	require.NoError(t, err)
	consumer.Config.AckWait = 100 * time.Millisecond
	_, err = js.UpdateConsumer(feed.Stream, &consumer.Config)
	require.NoError(t, err)
	sub, err := js.PullSubscribe(feed.Filter, feed.Durable, nats.Bind(feed.Stream, feed.Durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	event := &resolvedevent.ResolvedEvent{
		DeviceIncarnation: 1, SourceDeviceToken: device, OccurredTime: parityClock, ProcessedTime: parityClock,
		EventType: eventtype.Measurement, Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
			OccurredTime: parityClock,
			Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "battery", Value: "50"}},
			Dropped:      []resolvedevent.DroppedMeasurementEntry{{Name: "temperature", Reason: resolvedevent.DropUndeclaredNonNumeric, Value: "warm"}},
		}}},
	}
	body, err := resolvedevent.MarshalResolvedEvent(event)
	require.NoError(t, err)
	publishMember := func(coordinate, index string) uint64 {
		t.Helper()
		msg := nats.NewMsg(strings.Replace(feed.Filter, ".*.", "."+tenant+".", 1))
		msg.Data = body
		msg.Header.Set("Dc-Relay-Source", source.Stream)
		msg.Header.Set("Dc-Relay-Sequence", coordinate)
		msg.Header.Set("Dc-Relay-Index", index)
		ack, err := js.PublishMsg(msg)
		require.NoError(t, err)
		return ack.Sequence
	}
	publish := func(coordinate string) uint64 { return publishMember(coordinate, "0") }
	fetch := func() *nats.Msg {
		t.Helper()
		msgs, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
		require.NoError(t, err)
		return msgs[0]
	}
	checkpoint := func(sequence uint64) {
		t.Helper()
		var row affinityBucketCheckpoint
		require.NoError(t, db.Where("routing_version = ? AND bucket = ?", affinity.RoutingVersion, bucket).Take(&row).Error)
		require.Equal(t, sequence, row.StreamSeq)
	}
	dropped := func(count uint64) {
		t.Helper()
		rows, err := api.DroppedMeasurementsByDeviceToken(tctx, device)
		require.NoError(t, err)
		if count == 0 {
			require.Empty(t, rows)
		} else {
			require.Len(t, rows, 1)
			require.EqualValues(t, count, rows[0].Count)
		}
	}
	failIfAcked := func(context.Context, *nats.Msg) error {
		t.Fatal("the delivery was acknowledged before it could commit")
		return nil
	}

	fence := &bucketTestFence{owner: "first"}
	writer := affinityBucketWriter{api: api, fence: fence, js: js, feed: feed, created: info.Created}
	first := affinity.Lease{Owner: "first", RoutingVersion: affinity.RoutingVersion, Bucket: bucket}
	if members {
		// Each distinct member contributes its own drop. A replay is a new
		// bucket delivery and advances only the checkpoint.
		original := body
		event.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Dropped[0].Name = "pressure"
		seventh, err := resolvedevent.MarshalResolvedEvent(event)
		require.NoError(t, err)
		for i, index := range []string{"0", "7", "0", "7"} {
			body = original
			if index == "7" {
				body = seventh
			}
			seq := publishMember("42", index)
			require.NoError(t, writer.apply(ctx, first, fetch(), ackAffinityDelivery))
			checkpoint(seq)
			rows, err := api.DroppedMeasurementsByDeviceToken(tctx, device)
			require.NoError(t, err)
			want := min(i+1, 2)
			require.Len(t, rows, want)
			var names []string
			for _, row := range rows {
				require.EqualValues(t, 1, row.Count)
				names = append(names, row.Name)
			}
			require.ElementsMatch(t, []string{"temperature", "pressure"}[:want], names)
			var indices []int
			require.NoError(t, api.RDB.DB(tctx).Model(&affinity.SourceDedupRow{}).
				Where("source_stream = ? AND source_seq = ?", source.Stream, 42).Order("member_index").Pluck("member_index", &indices).Error)
			require.Equal(t, []int{0, 7}[:want], indices)
		}
		return
	}
	second := affinity.Lease{Owner: "second", RoutingVersion: affinity.RoutingVersion, Bucket: bucket}
	publish("1")
	stopped := errors.New("writer stopped before ack")
	require.ErrorIs(t, writer.apply(ctx, first, fetch(), func(context.Context, *nats.Msg) error {
		require.False(t, fence.open, "ack must happen after commit")
		checkpoint(1)
		dropped(1)
		var count int64
		require.NoError(t, api.RDB.DB(tctx).Model(&affinity.SourceDedupRow{}).Count(&count).Error)
		require.EqualValues(t, 1, count)
		return stopped
	}), stopped)
	fence.owner = second.Owner
	retry := fetch()
	require.ErrorIs(t, writer.apply(ctx, first, retry, failIfAcked), affinity.ErrStaleLease)
	require.NoError(t, writer.apply(ctx, second, retry, ackAffinityDelivery))
	publish("1")
	require.NoError(t, writer.apply(ctx, second, fetch(), ackAffinityDelivery))
	checkpoint(2)
	dropped(1)

	oracleDB := newParitySQLite(t)
	oracle := model.NewApi(&rdb.RdbManager{Database: oracleDB})
	foldSerial := func(event *resolvedevent.ResolvedEvent) {
		t.Helper()
		update, err := processor.ProjectionUpdateForEvent(tenant, event)
		require.NoError(t, err)
		require.NoError(t, oracle.MergeProjectionBatch(ctx, []model.ProjectionUpdate{update}))
	}
	foldSerial(event)
	originalBody := body
	var coordinate uint64 = 10
	replay := func(event *resolvedevent.ResolvedEvent) {
		t.Helper()
		payload, err := resolvedevent.MarshalResolvedEvent(event)
		require.NoError(t, err)
		body = payload
		coordinate++
		publish(strconv.FormatUint(coordinate, 10))
		require.NoError(t, writer.apply(ctx, second, fetch(), ackAffinityDelivery))
		foldSerial(event)
	}
	snapshot := func(db *gorm.DB) []any {
		t.Helper()
		rows := []any{&[]model.DeviceState{}, &[]model.LatestMeasurement{}, &[]model.LatestMeasurementText{},
			&[]model.LatestLocation{}, &[]model.DroppedMeasurement{}}
		for _, table := range rows {
			require.NoError(t, db.WithContext(tctx).Order("device_token ASC").Find(table).Error)
		}
		return rows
	}
	for _, value := range []string{"10", "90"} {
		reading, err := resolvedevent.UnmarshalResolvedEvent(parityMeasurement(t, value))
		require.NoError(t, err)
		reading.SourceDeviceToken = device
		reading.DeviceIncarnation = 1
		replay(reading)
	}
	replay(&resolvedevent.ResolvedEvent{
		SourceDeviceToken: device, DeviceIncarnation: 1, EventType: eventtype.StateChange,
		OccurredTime: parityClock.Add(time.Second), ProcessedTime: parityClock.Add(time.Second),
		Payload: &resolvedevent.ResolvedStateChangePayload{State: "CONNECTED", SessionId: 7},
	})
	api.SetAffinityMutation(func(ctx context.Context, _ string, run func(*gorm.DB) error) error {
		return fence.MutateTenant(ctx, api.RDB.DB(ctx), second, tenant, run)
	})
	for _, target := range []*model.Api{api, oracle} {
		applied, err := target.ApplyDeviceOwnership(tctx, device, []string{"customer:owner"}, parityClock.Add(time.Minute), 1)
		require.NoError(t, err)
		require.True(t, applied)
	}
	require.Equal(t, snapshot(oracleDB), snapshot(db))
	replacement := *event
	replacement.DeviceIncarnation = 2
	replacement.OccurredTime = parityClock.Add(-time.Minute)
	replay(&replacement)
	require.Equal(t, snapshot(oracleDB), snapshot(db))
	for _, target := range []*model.Api{api, oracle} {
		deleted, err := target.ApplyDeviceDeleted(tctx, device, 2, parityClock.Add(2*time.Minute))
		require.NoError(t, err)
		require.True(t, deleted)
	}
	replacement.DeviceIncarnation = 3
	replay(&replacement)
	for _, target := range []*model.Api{api, oracle} {
		count, err := target.SweepInactive(tctx, parityClock.Add(2*time.Hour))
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
	}
	require.Equal(t, snapshot(oracleDB), snapshot(db))

	body = originalBody
	beforeSweep := publish("2")
	fetched := fetch()
	stamp := rdb.PurgedTenant{Token: tenant, Epoch: parityClock, PlantedAt: parityClock}
	require.NoError(t, db.Create(&stamp).Error)
	_, err = api.ApplyDeviceDeleted(tctx, device, 3, parityClock)
	require.NoError(t, err)
	require.NoError(t, writer.apply(ctx, second, fetched, ackAffinityDelivery))
	checkpoint(beforeSweep)
	dropped(0)
	var parents int64
	require.NoError(t, api.RDB.DB(tctx).Model(&model.DeviceState{}).Count(&parents).Error)
	require.Zero(t, parents, "a delivery fetched before the sweep cannot recreate the device")

	beforePurge := publish("3")
	fetched = fetch()
	_, err = messaging.PurgeTenant(ctx, nc, instance, tenant, nil)
	require.NoError(t, err)
	require.NoError(t, db.Model(&rdb.PurgedTenant{}).Where("token = ?", tenant).Update("completed_at", parityClock).Error)
	require.NoError(t, writer.apply(ctx, second, fetched, func(context.Context, *nats.Msg) error {
		require.False(t, fence.open)
		return nil
	}))
	checkpoint(beforePurge)
	dropped(0)

	fresh := publish("4")
	require.NoError(t, writer.apply(ctx, second, fetch(), ackAffinityDelivery))
	checkpoint(fresh)
	dropped(1)
	unknown := publish("5")
	require.NoError(t, js.DeleteMsg(feed.Stream, unknown))
	publish("6")
	require.ErrorIs(t, writer.apply(ctx, second, fetch(), failIfAcked), errAffinityBucketGap)
	checkpoint(fresh)
}
