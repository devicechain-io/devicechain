// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-device-state/config"
	"github.com/devicechain-io/dc-device-state/internal/coalesce"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestProjectionCoalescesAcrossBatchBoundaries(t *testing.T) {
	var cfg config.DeviceStateConfiguration
	require.NoError(t, core.LoadConfiguration([]byte(`{"projection":{"maxBatch":1,"coalesceWindowMillis":100}}`), &cfg))
	sp, _, _ := newFencedStateProcessor(t)
	sp.projection = cfg.Projection
	reg := stateRegistry(sp)
	t0 := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	acks := drainQueue(sp, []messaging.Message{threeMetrics(t, "repeated", t0), threeMetrics(t, "repeated", t0.Add(time.Second))})
	require.Equal(t, []int32{1, 1}, ackCounts(acks))
	assertProjectedAt(t, sp, "repeated", t0.Add(time.Second))
	_, commits, members, _ := gathered(t, reg, "state_batch_size", "")
	require.EqualValues(t, 1, commits)
	require.EqualValues(t, 2, members)
}

func TestProjectionParentWritesPerAdmittedEvent(t *testing.T) {
	t0 := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		msgs    []messaging.Message
		off, on float64
	}{
		{"repeat", []messaging.Message{
			threeMetrics(t, "same", t0),
			threeMetrics(t, "same", t0.Add(time.Second)),
		}, 1, 0.5},
		// A claim in a separate legacy batch takes the locked path. Putting an
		// unrelated first-sight heartbeat in that transaction adds a parent write.
		{"unique", []messaging.Message{
			threeMetrics(t, "heartbeat", t0),
			stateChangeMessage(t, "claim", t0, "CONNECTED", 1),
		}, 1.5, 1.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, enabled := range []bool{false, true} {
				sp, _, _ := newFencedStateProcessor(t)
				sp.projection.Writers, sp.projection.MaxBatch = 1, 1
				reg := stateRegistry(sp)
				sp.Api.(*model.Api).OnProjectionParentWrites = sp.metrics.RecordParentWrites
				want := tc.off
				if enabled {
					sp.projection.CoalesceWindowMillis = 500
					want = tc.on
				}
				require.Equal(t, []int32{1, 1}, ackCounts(drainQueue(sp, tc.msgs)))
				writes, _, _, _ := gathered(t, reg, "state_parent_writes_total", "")
				admitted, _, _, _ := gathered(t, reg, "state_admitted_events_total", "")
				require.EqualValues(t, 2, admitted)
				require.Equal(t, want, writes/admitted, "coalescing enabled: %t", enabled)
				if enabled {
					_, folds, members, _ := gathered(t, reg, "state_coalesce_events_per_write", "")
					require.EqualValues(t, 2, members)
					if tc.name == "repeat" {
						require.EqualValues(t, 1, folds)
					} else {
						require.EqualValues(t, 2, folds)
					}
				}
			}
		})
	}
}

type cancelBeforeCommit struct {
	model.DeviceStateApi
	beforeCommit chan []model.ProjectionUpdate
}

func (a cancelBeforeCommit) MergeProjectionBatch(ctx context.Context, updates []model.ProjectionUpdate) error {
	a.beforeCommit <- updates
	<-ctx.Done()
	return ctx.Err()
}

func TestCoalescedDeliveryWaitsForCommitAndSurvivesCancellation(t *testing.T) {
	sp, _, _ := newFencedStateProcessor(t)
	api := sp.Api
	sp.projection.Writers, sp.projection.MaxBatch, sp.projection.CoalesceWindowMillis = 1, 1, 500
	blocked := cancelBeforeCommit{DeviceStateApi: api, beforeCommit: make(chan []model.ProjectionUpdate, 1)}
	sp.Api = blocked
	t0 := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	a, b, c := threeMetrics(t, "hot", t0), threeMetrics(t, "cold", t0), threeMetrics(t, "hot", t0.Add(time.Second))
	run := func(ctx context.Context, delivery int, acks []*recordingAck) <-chan struct{} {
		ch := make(chan messaging.Message, 2)
		ch <- messaging.NewConsumedMessage(a.Subject, a.Value, delivery, nil, acks[0])
		// An earlier legacy delivery shares one device with the envelope. The
		// other member must stay in that same transaction, even on cancellation.
		ch <- envelopeFrom(t, delivery, acks[1], b, c)
		close(ch)
		sp.messages = ch
		done := make(chan struct{})
		go func() {
			defer close(done)
			sp.processMessages(ctx)
		}()
		return done
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	acks := []*recordingAck{{}, {}}
	done := run(ctx, 1, acks)
	select {
	case got := <-blocked.beforeCommit:
		require.Len(t, got, 3)
	case <-time.After(5 * time.Second):
		t.Fatal("the coalesced write never reached the transaction")
	}
	require.Equal(t, []int32{0, 0}, ackCounts(acks), "before commit")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("projection did not stop after cancellation")
	}
	require.Equal(t, []int32{0, 0}, ackCounts(acks), "after rollback")
	sp.Api = api
	replayAcks := []*recordingAck{{}, {}}
	<-run(context.Background(), 2, replayAcks)
	require.Equal(t, []int32{1, 1}, ackCounts(replayAcks))
	assertProjectedAt(t, sp, "hot", t0.Add(time.Second))
	assertProjectedAt(t, sp, "cold", t0)
}

func TestProjectionWindowFlushesAtEachBound(t *testing.T) {
	for _, tc := range []struct {
		reason string
		send   int
	}{
		{flushWindow, 1},
		{flushDevices, coalesceMaxDevices},
		{flushBytes, 2},
		{flushMembers, coalesceMaxMembers},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			sp := &StateProcessor{projection: config.ProjectionConfiguration{MaxBatch: 1, CoalesceWindowMillis: 500}}
			if tc.reason == flushWindow {
				sp.projection.CoalesceWindowMillis = 15
			}
			stateRegistry(sp)
			sp.messages = make(chan messaging.Message, tc.send)
			at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
			for i := range tc.send {
				token := "repeat"
				if tc.reason == flushDevices {
					token = fmt.Sprintf("device-%d", i)
				}
				msg := threeMetrics(t, token, at)
				if tc.reason == flushBytes {
					msg.Headers = map[string]string{"charged-bytes": string(make([]byte, coalesceMaxBytes/2))}
				}
				sp.messages <- msg
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			written := make(chan int, tc.send)
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				sp.collectWindows(ctx, func(batch []pendingMerge) {
					if len(batch) > 0 {
						written <- len(batch)
					}
				})
			}()
			total := 0
			var batches []int
			timeout := time.After(5 * time.Second)
			for total < tc.send {
				select {
				case n := <-written:
					total += n
					batches = append(batches, n)
				case <-timeout:
					t.Fatalf("submitted %d of %d events", total, tc.send)
				}
			}
			cancel()
			<-stopped
			require.EqualValues(t, 1, testutil.ToFloat64(sp.metrics.coalescing.reasons.WithLabelValues(tc.reason)))
			require.Zero(t, testutil.ToFloat64(sp.metrics.coalescing.devices))
			require.Zero(t, testutil.ToFloat64(sp.metrics.coalescing.bytes))
			if tc.reason == flushBytes {
				require.Equal(t, []int{1, 1}, batches, "overflow delivery takes the normal write path")
			}
		})
	}
}

func TestProjectionShutdownLeavesBufferedDeliveryUnacked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		api := &sizingApi{}
		sp := &StateProcessor{Api: api, projection: config.ProjectionConfiguration{
			Writers: 2, MaxBatch: 1, CoalesceWindowMillis: 500,
		}}
		stateRegistry(sp)
		require.NoError(t, sp.ExecuteInitialize(ctx))
		ack := &recordingAck{}
		msg := consumed(threeMetrics(t, "buffered", time.Now()), ack)
		require.True(t, sp.handOff(ctx, msg))
		synctest.Wait()
		require.EqualValues(t, 1, testutil.ToFloat64(sp.metrics.coalescing.devices))
		require.NoError(t, sp.ExecuteStop(ctx))
		require.Zero(t, ack.n.Load())
		require.Empty(t, api.sizes)
		require.Zero(t, testutil.ToFloat64(sp.metrics.coalescing.devices))
		require.EqualValues(t, 1, testutil.ToFloat64(sp.metrics.coalescing.reasons.WithLabelValues(flushCanceled)))
	})
}

type orderedCommitApi struct {
	model.DeviceStateApi
	started chan model.ProjectionUpdate
	first   chan struct{}
}

func (a orderedCommitApi) MergeProjectionBatch(_ context.Context, updates []model.ProjectionUpdate) error {
	u := updates[0]
	a.started <- u
	if u.Identity.ExternalId == "first" {
		<-a.first
	}
	return nil
}

func TestProjectionWindowsSerializeOverlappingDevicesOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := orderedCommitApi{started: make(chan model.ProjectionUpdate, 3), first: make(chan struct{})}
		sp := &StateProcessor{Api: api}
		order := &projectionWriteOrder{last: make(map[coalesce.Key]chan struct{})}
		reserve := func(device, tag string) projectionWrite {
			ctx := context.Background()
			u := model.ProjectionUpdate{Tenant: "a", DeviceToken: device, Identity: model.DeviceIdentity{ExternalId: tag}}
			return order.reserve([]pendingMerge{{ctx: ctx, update: u, done: func(string) {}}})
		}
		one, two, other := reserve("hot", "first"), reserve("hot", "second"), reserve("cold", "other")
		go sp.writeCoalesced(context.Background(), one, order)
		require.Equal(t, "first", (<-api.started).Identity.ExternalId)
		go sp.writeCoalesced(context.Background(), two, order)
		go sp.writeCoalesced(context.Background(), other, order)
		synctest.Wait()
		startedWhileHeld := len(api.started)
		close(api.first)
		require.Equal(t, 1, startedWhileHeld, "only the unrelated device can start")
		require.Equal(t, "other", (<-api.started).Identity.ExternalId)
		require.Equal(t, "second", (<-api.started).Identity.ExternalId)
		synctest.Wait()
		require.Empty(t, order.last)
	})
}
