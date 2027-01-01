// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-processing/internal/react"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
)

func TestLeaseLostOnFinalPublishRefusesSnapshot(t *testing.T) {
	for _, window := range []int{1, 4} {
		t.Run(fmt.Sprintf("window=%d", window), func(t *testing.T) {
			ctx := context.Background()
			var held atomic.Bool
			held.Store(true)
			w := &faultWriter{inner: newSyncDerived(), stored: func(attempt) { held.Store(false) }}
			rp := newTestProcessor(newTestStore(t), nil, 100)
			rp.cfg.Output = runtime.DefaultOutputConfig()
			rp.cfg.Output.MaxInFlight = window
			rp.registry = thresholdReg(t)
			rp.publisher = runtime.NewPublisher(w, rp.registry, (*DetectMetrics)(nil))
			require.NoError(t, rp.restore(ctx))
			rp.Lease = &messaging.DistributedLease{}
			rp.Gate = NewTermGate()
			rp.Gate.Enter(held.Load)

			ack := &fakeAck{}
			rp.handle(measuredMsg(t, 1, "acme", "dev-1", "p@1", "temperature", "90", ack))
			require.Len(t, rp.pendingDets, 1)
			require.Len(t, rp.pendingAcks, 1)
			committed := rp.checkpoint(ctx)
			require.Len(t, w.snapshot(), 1)
			require.False(t, held.Load(), "the broker must accept the last publish and revoke ownership")
			_, found, err := rp.Store.Load(ctx, rp.partitionID())
			require.NoError(t, err)
			require.False(t, found, "the former leader saved a snapshot")
			require.False(t, committed)
			require.Zero(t, ack.floorAcks)
			require.Zero(t, ack.acks)
		})
	}
}

type failedRecreation struct {
	messaging.MessageReader
	err error
}

func (r failedRecreation) RecreateAtFloor() error { return r.err }

func TestResetRetriesFailedDurableRecreationAcrossTerms(t *testing.T) {
	ctx := context.Background()
	b := startDetectBroker(t)
	store := brokerStore(t)
	seed := newTestProcessor(store, nil, 1000)
	require.NoError(t, seed.restore(ctx))
	for seq := uint64(1); seq <= 100; seq++ {
		seed.handle(msgAt(t, seq, &fakeAck{}))
	}
	require.True(t, seed.checkpoint(ctx))

	// A fresh stream under the old checkpoint. Fail the delete before it touches JetStream.
	nmgr, reader := b.detectManager(t, store)
	require.EqualValues(t, 101, b.resolvedInfo(t).Config.OptStartSeq)
	require.EqualValues(t, 1, b.publishHot(t, 11))
	deleteErr := errors.New("consumer delete failed")
	first := newTestProcessor(store, nil, 100)
	first.cfg.Suffix = streams.ResolvedEvents
	first.Replay = nmgr
	first.ResolvedEventsReader = failedRecreation{reader, deleteErr}
	require.NoError(t, first.restore(ctx))
	require.ErrorIs(t, first.replayToHead(), deleteErr)
	row, found, err := store.Load(ctx, "singleton")
	require.NoError(t, err)
	require.True(t, found && row.StreamSeq == 0, "the reset must have committed before the failure")
	nmgr.Conn().Close()

	// Only the first event can be recovered by startup replay. The rest need live delivery.
	next, rebound := b.detectManager(t, store)
	require.EqualValues(t, 101, b.resolvedInfo(t).Config.OptStartSeq)
	_, w := b.hotProcessor(t, rebound, next, store, 1)
	require.EqualValues(t, 2, b.publishHot(t, 12))
	require.EqualValues(t, 3, b.publishHot(t, 13))
	waitForCheckpoint(t, store, 3, 10*time.Second)
	b.waitForAck(t, 3)
	require.EqualValues(t, 3, b.resolvedInfo(t).AckFloor.Stream)
	require.Equal(t, map[string]int{"dev-11": 1, "dev-12": 1, "dev-13": 1}, w.counts())

	w.mu.Lock()
	firstEvent := w.events[0]
	w.mu.Unlock()
	require.Equal(t, "dev-11", firstEvent.Series)
	assert.False(t, firstEvent.Replayed, "the recreated durable never delivered this event")

	sink := &reactFakeSink{}
	gate := &meterGate{admit: false}
	rd, _ := reactWithConnectors(t, governedCommandRule(), sink, nil, nil, &deadRecorder{}, testShedBudget, react.WithCommandRateGate(gate))
	rd.handle(derivedMsg(t, "acme", firstEvent, 1, &fakeAck{}))
	assert.Len(t, gate.at, 1)
	assert.Empty(t, sink.sent)
}

type aheadDurable struct {
	*fakeReader
	onProbe   func()
	recreated int
}

func (r *aheadDurable) DeliveredThrough(context.Context) (uint64, error) {
	r.onProbe()
	return 100, nil
}

func (r *aheadDurable) RecreateAtFloor() error {
	r.recreated++
	return nil
}

func TestLostOwnerCannotRecreateAheadDurable(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	rp := newTestProcessor(store, nil, 100)
	rp.cfg.Suffix = streams.ResolvedEvents
	rp.Lease = &messaging.DistributedLease{}
	rp.Gate = NewTermGate()
	rp.Gate.Enter(func() bool { return true })
	ack := &fakeAck{}
	rp.Replay = &fakeReplayOpener{head: 1, msgs: []messaging.Message{msgAt(t, 1, ack)}}
	reader := &aheadDurable{fakeReader: &fakeReader{}, onProbe: rp.Gate.Exit}
	rp.ResolvedEventsReader = reader
	require.NoError(t, rp.restore(ctx))

	err := rp.replayToHead()
	assert.ErrorContains(t, err, "ownership lost")
	require.False(t, rp.Gate.Held())
	assert.Zero(t, reader.recreated, "former owner recreated the durable")
	_, found, err := store.Load(ctx, rp.partitionID())
	require.NoError(t, err)
	assert.False(t, found)
	assert.Zero(t, ack.acks)
	assert.Zero(t, ack.floorAcks)

	reader.onProbe = func() {}
	rp.Gate.Enter(func() bool { return true })
	require.NoError(t, rp.replayToHead())
	require.Equal(t, 1, reader.recreated)
	require.EqualValues(t, 1, rp.engine.LastSeq())
}
