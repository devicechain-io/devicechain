// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/affinity/affinitytest"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type discardFirstRelayPubAck struct {
	nats.JetStreamContext
	err error
}

func (j discardFirstRelayPubAck) Publish(subject string, body []byte, opts ...nats.PubOpt) (*nats.PubAck, error) {
	_, err := j.JetStreamContext.Publish(subject, body, opts...)
	if err != nil {
		return nil, err
	}
	return nil, j.err
}

func TestRelaySuccessorRecoversThePostgresWindow(t *testing.T) {
	ctx := t.Context()
	f := affinitytest.New(t)
	plan, err := bootstrapJob(t, f, f.Owner, affinitytest.OwnerPassword, false)
	require.NoError(t, err)
	require.NoError(t, plan.run(ctx))
	topology := affinity.NewRelayTopology(f.Instance, nil)
	source := topology.Sources[0]
	host, port := startEmbeddedNats(t)
	nc, err := nats.Connect(fmt.Sprintf("nats://%s:%d", host, port))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: source.Stream, Subjects: []string{source.Filter}})
	require.NoError(t, err)
	require.NoError(t, messaging.ProvisionProjectionFeeds(ctx, js, topology.Sources, topology.Buckets, 1<<20, 1))
	info, err := js.ConsumerInfo(source.Stream, source.Durable)
	require.NoError(t, err)
	info.Config.AckWait = 100 * time.Millisecond
	_, err = js.UpdateConsumer(source.Stream, &info.Config)
	require.NoError(t, err)

	now := time.Unix(1000, 0).UTC()
	body, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source: "test", SourceDeviceToken: "device", OccurredTime: now, ProcessedTime: now,
		EventType: eventtype.Measurement, Payload: &resolvedevent.ResolvedMeasurementsPayload{},
	})
	require.NoError(t, err)
	subject := strings.Replace(source.Filter, ".*.", ".tenant.", 1)
	_, err = js.Publish(subject, body)
	require.NoError(t, err)
	_, err = js.Publish(subject, []byte{0xff})
	require.NoError(t, err)

	db := f.AsRuntime()
	lost := errors.New("lost destination PubAck")
	first, err := affinity.OpenRelay(ctx, db, f.Instance, f.Legacy, topology,
		discardFirstRelayPubAck{JetStreamContext: js, err: lost}, nil)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	require.ErrorIs(t, first.Step(ctx, 0), lost)

	readWindow := func() []int64 {
		var window struct {
			First     int64
			Last      int64
			Committed int64
		}
		require.NoError(t, db.Raw(`SELECT window_first_seq AS first, window_last_seq AS last, committed_seq AS committed
			FROM "device-state".projection_affinity_relay_progress`).Scan(&window).Error)
		return []int64{window.First, window.Last, window.Committed}
	}
	require.Equal(t, []int64{1, 1, 0}, readWindow())

	successor, err := affinity.OpenRelay(ctx, f.AsRuntime(), f.Instance, f.Legacy, topology, js, nil)
	require.NoError(t, err)
	t.Cleanup(successor.Close)
	require.ErrorIs(t, successor.Step(ctx, 0), affinity.ErrRelayBusy)
	require.NoError(t, db.Exec(`UPDATE "device-state".projection_affinity_relay_leases
		SET expires_at = clock_timestamp() WHERE source_stream = ?`, source.Stream).Error)
	require.NoError(t, successor.Step(ctx, 0))
	require.NoError(t, successor.Step(ctx, 0))
	require.Equal(t, []int64{2, 2, 2}, readWindow())
	require.ErrorIs(t, first.Step(ctx, 0), affinity.ErrRelayBusy)

	id, err := affinity.Bucket("tenant", "device")
	require.NoError(t, err)
	bucket, err := js.StreamInfo(topology.Buckets[id].Stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, bucket.State.Msgs, "replay within the broker dedup window")
	var reasons []string
	require.NoError(t, db.Raw(`SELECT disposition FROM "device-state".projection_affinity_source_dispositions
		WHERE tenant_id = ? AND source_seq = 2 AND member_index = 0`, "tenant").Scan(&reasons).Error)
	require.Equal(t, []string{"invalid-member"}, reasons)
}
