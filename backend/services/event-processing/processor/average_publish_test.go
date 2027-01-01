// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventidentity/eventid"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
)

// averageRig is a partition's owner on a real broker, which starts without the averages stream.
type averageRig struct {
	*testing.T
	store  *model.SnapshotStore
	alarms *recordingWriter
	nmgr   *messaging.NatsManager
	js     nats.JetStreamContext
	stream string
	rp     *ResolvedEventsProcessor
}

func newAverageRig(t *testing.T, withStream bool) *averageRig {
	b := startDetectBroker(t)
	nmgr, _, _ := b.brokerManager(t, func(*messaging.NatsManager) error { return nil })
	js, err := b.nc.JetStream()
	require.NoError(t, err)
	r := &averageRig{T: t, store: newTestStore(t), alarms: &recordingWriter{}, nmgr: nmgr, js: js,
		stream: messaging.StreamName(b.instance, streams.CalculatedAverages)}
	if withStream {
		r.createStream()
	}
	r.takeOver()
	return r
}

func (r *averageRig) createStream() {
	_, err := r.nmgr.NewWriter(streams.CalculatedAverages)
	require.NoError(r, err)
}

// takeOver starts the next owner from the saved row.
func (r *averageRig) takeOver() {
	r.rp = averageProcessor(r.T, r.store, r.alarms)
	r.rp.metrics = NewDetectMetrics(&core.Microservice{InstanceId: "t", FunctionalArea: "event-processing"})
	r.rp.AverageStream = NewAverageStream(r.nmgr)
}

// stored is the averages stream's messages in order.
func (r *averageRig) stored() (out []*nats.RawStreamMsg) {
	info, err := r.js.StreamInfo(r.stream)
	require.NoError(r, err)
	for seq := uint64(1); seq <= info.State.LastSeq; seq++ {
		m, err := r.js.GetMsg(r.stream, seq)
		require.NoError(r, err)
		out = append(out, m)
	}
	return out
}

// refuse makes the stream refuse every message, or take them again.
func (r *averageRig) refuse(on bool) {
	_, err := r.rp.AverageStream.open(context.Background()) // a test's manager puts the limit right when it opens
	require.NoError(r, err)
	info, err := r.js.StreamInfo(r.stream)
	require.NoError(r, err)
	info.Config.MaxMsgSize = -1
	if on {
		info.Config.MaxMsgSize = 1
	}
	_, err = r.js.UpdateStream(&info.Config)
	require.NoError(r, err)
}

func (r *averageRig) outcome(name string) float64 {
	return testutil.ToFloat64(r.rp.metrics.averagesTotal.WithLabelValues(name))
}

// One event gives one message, with its averages only, under the id the event is stored by. It is
// on the stream before the row moves, and a crash in between brings the same message again.
func TestAveragesArePublishedBeforeTheCheckpoint(t *testing.T) {
	ctx := context.Background()
	r := newAverageRig(t, true)
	parent := averageMsg(t, 1, "acme", testBase, "10")
	ev, err := resolvedevent.UnmarshalResolvedEvent(parent.Value)
	require.NoError(t, err)
	id, err := eventid.OfResolved("acme", ev)
	require.NoError(t, err)

	r.rp.handle(parent)
	require.Empty(t, r.stored())
	r.rp.snapshotRetryAfter = time.Now().Add(time.Hour) // the save does not happen
	require.False(t, r.rp.checkpoint(ctx))
	_, saved, err := r.store.Load(ctx, "singleton")
	require.NoError(t, err)
	require.False(t, saved)

	got := r.stored()
	require.Len(t, got, 1)
	require.Equal(t, hex.EncodeToString(id), got[0].Header.Get(nats.MsgIdHdr))
	require.Contains(t, got[0].Subject, ".acme.")
	out, err := resolvedevent.UnmarshalResolvedEvent(got[0].Data)
	require.NoError(t, err)
	require.Equal(t, id, out.AverageOf.EventId)
	require.EqualValues(t, 1, out.AverageOf.StreamSeq)
	require.Empty(t, out.Averages)
	require.Equal(t, "d1", out.SourceDeviceToken)
	entries := out.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries
	require.Len(t, entries, 1)
	require.Len(t, entries[0].Entries, 1, "the reading itself is not repeated")
	require.Equal(t, "mean", entries[0].Entries[0].Name)

	r.takeOver()
	r.rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	require.Len(t, r.rp.waiting.msgs, 1)
	require.Equal(t, got[0].Data, r.rp.waiting.msgs[0].msg.Value)
	require.True(t, r.rp.checkpoint(ctx))
	require.Len(t, r.stored(), 1, "the broker drops the repeat by its id")
}

// A stream that exists and refuses holds the row and the messages where they are. Alarms go out,
// and the averages follow when the stream takes them again.
func TestARefusedAverageStopsTheCheckpoint(t *testing.T) {
	ctx := context.Background()
	r := newAverageRig(t, true)
	r.rp.handle(averageMsg(t, 1, "acme", testBase, "40"))
	r.refuse(true)
	require.False(t, r.rp.checkpoint(ctx))
	require.Equal(t, []string{"raised 0s"}, alarms(t, r.alarms))
	_, saved, err := r.store.Load(ctx, "singleton")
	require.NoError(t, err)
	require.False(t, saved)
	require.Len(t, r.rp.pendingAcks, 1)
	require.Len(t, r.rp.waiting.msgs, 1)
	require.NotZero(t, r.rp.waiting.bytes)

	r.refuse(false)
	require.True(t, r.rp.checkpoint(ctx))
	require.Len(t, r.stored(), 1)
	require.Zero(t, r.rp.waiting.bytes)
	require.EqualValues(t, 1, r.outcome(averagesPublished))
}

// Without the stream nothing waits: alarms and the checkpoint go on, the loss is counted, and the
// averages are published once the stream is there, without a restart.
func TestAMissingAveragesStreamHoldsNothingBack(t *testing.T) {
	ctx := context.Background()
	r := newAverageRig(t, false)
	step := func(seq uint64) {
		r.rp.handle(averageMsg(t, seq, "acme", testBase.Add(time.Duration(seq)*time.Minute), "40"))
		require.True(t, r.rp.checkpoint(ctx))
		require.Empty(t, r.rp.waiting.msgs)
	}
	step(1)
	require.Equal(t, []string{"raised 1m0s"}, alarms(t, r.alarms))
	require.EqualValues(t, 1, r.outcome(averagesNoStream))
	r.createStream()
	step(2)
	require.Empty(t, r.stored(), "looked for again at most once a minute")
	r.rp.waiting.missingAt = time.Now().Add(-missingStreamRetry)
	step(3)
	require.Len(t, r.stored(), 1)

	require.NoError(t, r.js.DeleteStream(r.stream))
	step(4)
	require.EqualValues(t, 3, r.outcome(averagesNoStream))
}

// Too much waiting makes a checkpoint due at once, but not on every message while it is refused.
func TestWaitingAveragesForceACheckpoint(t *testing.T) {
	ctx := context.Background()
	r := newAverageRig(t, true)
	r.rp.lastCheckpoint = time.Now()
	r.rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	require.False(t, r.rp.checkpointDue())
	one := r.rp.waiting.bytes
	require.Greater(t, one, averageOverhead)
	r.rp.waiting.bytes = maxWaitingAverages
	require.True(t, r.rp.checkpointDue())
	r.refuse(true)
	require.False(t, r.rp.checkpoint(ctx))
	require.Equal(t, one, r.rp.waiting.bytes, "counted again from what is left")
	r.rp.waiting.bytes = maxWaitingAverages
	require.False(t, r.rp.checkpointDue())
	r.rp.waiting.refusedAt = time.Now().Add(-refusedRetry)
	require.True(t, r.rp.checkpointDue())
	require.EqualValues(t, 1, testutil.ToFloat64(r.rp.metrics.averageCheckpoints))
}

// Averages that wait belong to their tenant, and to the term that calculated them.
func TestWaitingAveragesGoWithTheirOwner(t *testing.T) {
	r := newAverageRig(t, true)
	r.rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	one := r.rp.waiting.bytes
	r.rp.handle(averageMsg(t, 2, "gone", testBase, "10"))
	require.NoError(t, r.rp.applyTenantPurge("gone").err)
	for _, m := range r.stored() {
		require.NotContains(t, m.Subject, ".gone.")
	}
	require.Len(t, r.stored(), 1, "the purge's checkpoint published the other tenant's")

	r.rp.handle(averageMsg(t, 3, "acme", testBase.Add(time.Minute), "10"))
	require.InDelta(t, one, r.rp.waiting.bytes, 20)
	r.rp.resetForTerm()
	require.Equal(t, waitingAverages{}, r.rp.waiting)
}

// A replay is not held back by the broker, so it stops rather than fill the memory.
func TestAReplayStopsWhenAveragesAreRefused(t *testing.T) {
	r := newAverageRig(t, true)
	r.refuse(true)
	r.rp.waiting.msgs = []waitingAverage{{"acme", messaging.Message{Value: make([]byte, maxWaitingAverages), DedupID: "x"}}}
	r.rp.waiting.bytes = maxWaitingAverages
	r.rp.Replay = &fakeReplayOpener{head: 2, msgs: []messaging.Message{
		averageMsg(t, 1, "acme", testBase, "10"), averageMsg(t, 2, "acme", testBase, "11")}}
	require.ErrorContains(t, r.rp.replayToHead(), "does not take new averages")
	require.EqualValues(t, 1, r.rp.engine.LastSeq())
}
