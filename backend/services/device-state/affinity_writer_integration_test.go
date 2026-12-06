// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/affinity/affinitytest"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestAffinityWriterCommitBeforeAckAndLeaseHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	f := affinitytest.New(t)
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword, false)
	require.NoError(t, err)
	b := permtest.Start(t, f.Instance, permtest.WithProjectionFeeds(nil), permtest.WithOpenUser())
	plan.broker.Infrastructure.Nats = b.AdminNatsConfiguration()
	require.NoError(t, plan.run(ctx))

	firstDB, err := f.Serve(ctx)
	require.NoError(t, err)
	secondDB, err := f.Serve(ctx)
	require.NoError(t, err)
	firstApi, secondApi := model.NewApi(firstDB), model.NewApi(secondDB)
	nc := b.ConnectOpen(t)
	js, err := nc.JetStream()
	require.NoError(t, err)
	topology := affinity.NewRelayTopology(f.Instance, nil)
	const tenant, device = "tenant", "device"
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

	fence, err := affinity.NewFence(f.Instance)
	require.NoError(t, err)
	require.NoError(t, fence.RequireExclusion(f.Legacy))
	firstLease, err := fence.Claim(ctx, firstDB.DB(ctx), "first", affinity.RoutingVersion, bucket, time.Minute)
	require.NoError(t, err)
	_, err = fence.Claim(ctx, secondDB.DB(ctx), "second", affinity.RoutingVersion, bucket, time.Minute)
	require.ErrorIs(t, err, affinity.ErrBucketHeld)

	at := time.Unix(1000, 0).UTC()
	body, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		SourceDeviceToken: device, DeviceIncarnation: 1, OccurredTime: at, ProcessedTime: at,
		EventType: eventtype.Measurement, Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
			OccurredTime: at,
			Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "battery", Value: "50"}},
			Dropped:      []resolvedevent.DroppedMeasurementEntry{{Name: "temperature", Reason: resolvedevent.DropUndeclaredNonNumeric, Value: "warm"}},
		}}},
	})
	require.NoError(t, err)
	publish := func(sourceSequence string) uint64 {
		t.Helper()
		msg := nats.NewMsg(strings.Replace(feed.Filter, ".*.", "."+tenant+".", 1))
		msg.Data = body
		msg.Header.Set("Dc-Relay-Source", topology.Sources[0].Stream)
		msg.Header.Set("Dc-Relay-Sequence", sourceSequence)
		msg.Header.Set("Dc-Relay-Index", "0")
		ack, err := js.PublishMsg(msg)
		require.NoError(t, err)
		return ack.Sequence
	}
	fetch := func() *nats.Msg {
		t.Helper()
		msgs, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		return msgs[0]
	}
	drops := func() {
		t.Helper()
		rows, err := secondApi.DroppedMeasurementsByDeviceToken(core.WithTenant(ctx, tenant), device)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.EqualValues(t, 1, rows[0].Count)
	}
	checkpoint := func(sequence uint64) {
		t.Helper()
		var row affinityBucketCheckpoint
		require.NoError(t, secondDB.DB(ctx).Where("routing_version = ? AND bucket = ?", affinity.RoutingVersion, bucket).Take(&row).Error)
		require.Equal(t, sequence, row.StreamSeq)
	}

	first := affinityBucketWriter{api: firstApi, fence: fence, js: js, feed: feed, created: info.Created}
	second := affinityBucketWriter{api: secondApi, fence: fence, js: js, feed: feed, created: info.Created}
	publish("1")
	lost := errors.New("simulated process loss before sending the ack")
	require.ErrorIs(t, first.apply(ctx, firstLease, fetch(), func(context.Context, *nats.Msg) error {
		checkpoint(1)
		drops()
		var applied int64
		require.NoError(t, secondDB.DB(core.WithTenant(ctx, tenant)).Model(&affinity.SourceDedupRow{}).Count(&applied).Error)
		require.EqualValues(t, 1, applied, "commit includes the source-coordinate record")
		return lost
	}), lost)

	require.NoError(t, fence.Release(ctx, firstDB.DB(ctx), firstLease))
	secondLease, err := fence.Claim(ctx, secondDB.DB(ctx), "second", affinity.RoutingVersion, bucket, time.Minute)
	require.NoError(t, err)
	redelivered := fetch()
	metadata, err := redelivered.Metadata()
	require.NoError(t, err)
	require.Greater(t, metadata.NumDelivered, uint64(1))
	require.ErrorIs(t, first.apply(ctx, firstLease, redelivered, func(context.Context, *nats.Msg) error {
		t.Fatal("a stale writer acknowledged the retry")
		return nil
	}), affinity.ErrStaleLease)
	require.NoError(t, second.apply(ctx, secondLease, redelivered, ackAffinityDelivery))

	// A relay can publish the same coordinate as a fresh bucket sequence.
	publish("1")
	require.NoError(t, second.apply(ctx, secondLease, fetch(), ackAffinityDelivery))
	checkpoint(2)
	drops()

	publish("2")
	beforeSweep := fetch()
	legacy := f.AsLegacy()
	purge, err := tenantpurge.Classify(ctx, legacy)
	require.NoError(t, err)
	epoch := time.Now().UTC()
	_, err = tenantpurge.PlantFence(ctx, legacy, purge, tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, legacy, purge, tenant, epoch, nil)
	require.NoError(t, err)
	requireNoProjection := func() {
		t.Helper()
		tctx := core.WithTenant(ctx, tenant)
		rows, err := secondApi.DeviceStatesByDeviceToken(tctx, []string{device})
		require.NoError(t, err)
		require.Empty(t, rows)
		records, err := secondApi.DroppedMeasurementsByDeviceToken(tctx, device)
		require.NoError(t, err)
		require.Empty(t, records)
	}
	require.NoError(t, second.apply(ctx, secondLease, beforeSweep, ackAffinityDelivery))
	checkpoint(3)
	requireNoProjection()

	publish("3")
	beforeLift := fetch()
	_, err = messaging.PurgeTenant(ctx, nc, f.Instance, tenant, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(ctx, legacy, purge, tenant, time.Now().UTC(), nil))
	require.NoError(t, second.apply(ctx, secondLease, beforeLift, func(context.Context, *nats.Msg) error { return nil }))
	checkpoint(4)
	requireNoProjection()

	newSequence := publish("4")
	require.NoError(t, second.apply(ctx, secondLease, fetch(), ackAffinityDelivery))
	checkpoint(newSequence)
	drops()

	unknownGap := publish("5")
	require.NoError(t, js.DeleteMsg(feed.Stream, unknownGap))
	publish("6")
	require.ErrorIs(t, second.apply(ctx, secondLease, fetch(), func(context.Context, *nats.Msg) error {
		t.Fatal("a delivery beyond an unexplained gap was acknowledged")
		return nil
	}), errAffinityBucketGap)
	checkpoint(newSequence)
}
