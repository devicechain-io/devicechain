// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/preview"
	rules0 "github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// averageProcessor is one owner of the partition, with one rule: the 15 minute mean above 25.
func averageProcessor(t *testing.T, store *model.SnapshotStore, w messaging.MessageWriter) *ResolvedEventsProcessor {
	t.Helper()
	bound := 25.0
	rule, err := rules0.Compile(rules0.Rule{ID: "acme/p@1/warm", Name: "warm", Type: rules0.TypeThreshold,
		When: rules0.Condition{Metric: "mean", Op: rules0.OpGt, Threshold: &bound}}, rules0.Limits{})
	require.NoError(t, err)
	reg := runtime.NewRuleRegistry([]runtime.ScopedRule{{Tenant: "acme", ProfileVersionToken: "p@1", Compiled: rule}})
	rp := &ResolvedEventsProcessor{
		Store: store,
		cfg: Config{PartitionId: "singleton", CheckpointEvents: 1000, CheckpointInterval: time.Hour,
			TickInterval: time.Hour, Clock: detectcore.RealClock{}},
		registry: reg, publisher: runtime.NewPublisher(w, reg, (*DetectMetrics)(nil)),
		clock: detectcore.RealClock{}, procCtx: context.Background(), tenantPurges: make(chan tenantPurgeRequest),
	}
	require.NoError(t, rp.restore(context.Background()))
	return rp
}

func averageMsg(t *testing.T, seq uint64, tenant string, at time.Time, value string) messaging.Message {
	t.Helper()
	b, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source: "http1", SourceDeviceToken: "d1", ProfileVersionToken: "p@1", OccurredTime: at, ProcessedTime: at,
		EventType: eventtype.Measurement,
		Averages: []*resolvedevent.PWindowAverage{{Key: "mean", Expression: `window.avg(temp, "15m")`, DataType: "DOUBLE",
			Inputs: []*resolvedevent.PWindowAverage_Input{{Key: "temp", DataType: "DOUBLE"}}}},
		Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
			OccurredTime: at, Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: "temp", Value: value}}}}},
	})
	require.NoError(t, err)
	ack := &fakeAck{}
	m := messaging.NewConsumedMessage("dc."+tenant+".resolved-events", b, 0, nil, ack)
	m.StreamSeq, m.AppendTime = seq, at
	registerPending(t, ack, seq)
	return m
}

// warmDay is readings whose 15 minute mean crosses 25 once and comes back once, though single
// readings cross it five times.
func warmDay(t *testing.T) (msgs []messaging.Message) {
	for i, v := range []string{"20", "28", "20", "28", "40", "40", "20", "34", "20", "10", "10", "28", "10", "10"} {
		msgs = append(msgs, averageMsg(t, uint64(i+1), "acme", testBase.Add(time.Duration(i)*4*time.Minute), v))
	}
	return msgs
}

// alarms lists the distinct detections published, as "edge time", in order.
func alarms(t *testing.T, w *recordingWriter) (out []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, p := range w.recorded() {
		var de runtime.DerivedEvent
		require.NoError(t, json.Unmarshal([]byte(p), &de))
		if !seen[de.DedupID()] {
			seen[de.DedupID()] = true
			out = append(out, fmt.Sprint(de.Edge, " ", de.OccurredTime.Sub(testBase)))
		}
	}
	return out
}

func savedAverages(t *testing.T, store *model.SnapshotStore) []byte {
	t.Helper()
	snap, ok, err := store.Load(context.Background(), "singleton")
	require.NoError(t, err)
	require.True(t, ok)
	return snap.Averages
}

// Stop at any message and let another owner take over from the last checkpoint: the alarm goes
// up once and down once, at the same times, and the saved windows end the same.
func TestATakeoverMidWindowKeepsTheAverage(t *testing.T) {
	ctx := context.Background()
	run := func(checkpointed, crashed int) ([]string, []byte) {
		store, w := newTestStore(t), &recordingWriter{}
		msgs := warmDay(t)
		rp := averageProcessor(t, store, w)
		if crashed > 0 {
			for i, m := range msgs[:crashed] {
				rp.handle(m)
				if i+1 == checkpointed {
					require.True(t, rp.checkpoint(ctx))
				}
			}
			rp = averageProcessor(t, store, w) // the messages after the checkpoint come again
			msgs = msgs[checkpointed:]
		}
		for _, m := range msgs {
			rp.handle(m)
		}
		require.True(t, rp.checkpoint(ctx))
		return alarms(t, w), savedAverages(t, store)
	}
	wantAlarms, wantSaved := run(0, 0)
	require.Equal(t, []string{"raised 16m0s", "resolved 36m0s"}, wantAlarms)
	for crashed := 1; crashed < 14; crashed++ {
		for _, checkpointed := range []int{0, crashed / 2, crashed} {
			gotAlarms, gotSaved := run(checkpointed, crashed)
			require.Equal(t, wantAlarms, gotAlarms, "checkpoint after %d, crash after %d", checkpointed, crashed)
			require.Equal(t, wantSaved, gotSaved, "checkpoint after %d, crash after %d", checkpointed, crashed)
		}
	}
}

// A pod that does not know the column moved the row on, or the bytes are damaged: the windows
// start again, no average is given from a part of one, and the first checkpoint replaces them.
func TestUnusableAveragesAreHeldBackAndReplaced(t *testing.T) {
	ctx := context.Background()
	for name, spoil := range map[string]func(*model.DetectSnapshot){
		"an older pod moved the row": func(s *model.DetectSnapshot) {
			s.StreamSeq++
			s.Payload = []byte(strings.Replace(string(s.Payload), `"lastSeq":2`, `"lastSeq":3`, 1))
		},
		"damaged": func(s *model.DetectSnapshot) { s.Averages = s.Averages[:len(s.Averages)-1] },
	} {
		t.Run(name, func(t *testing.T) {
			store, w := newTestStore(t), &recordingWriter{}
			rp := averageProcessor(t, store, w)
			rp.handle(averageMsg(t, 1, "acme", testBase, "0"))
			rp.handle(averageMsg(t, 2, "gone", testBase, "0"))
			require.True(t, rp.checkpoint(ctx))
			require.Contains(t, string(savedAverages(t, store)), "gone")
			snap, _, err := store.Load(ctx, "singleton")
			require.NoError(t, err)
			spoil(snap)
			require.NoError(t, store.Save(ctx, snap))

			rp = averageProcessor(t, store, w)
			require.EqualValues(t, snap.StreamSeq, rp.engine.LastSeq(), "the engine itself is kept")
			require.True(t, rp.dirty)
			require.True(t, rp.checkpoint(ctx))
			require.NotContains(t, string(savedAverages(t, store)), "gone")
			// 40 alone is above 25. With the lost 0 the mean is 20.
			rp.handle(averageMsg(t, rp.engine.LastSeq()+1, "acme", testBase.Add(5*time.Minute), "40"))
			require.True(t, rp.checkpoint(ctx))
			require.Empty(t, alarms(t, w))
			rp.handle(averageMsg(t, rp.engine.LastSeq()+1, "acme", testBase.Add(26*time.Minute), "40"))
			require.True(t, rp.checkpoint(ctx))
			require.Equal(t, []string{"raised 26m0s"}, alarms(t, w))
		})
	}
}

// The first start of a release that keeps averages finds a row without them, and holds nothing
// back: no reading was ever averaged before it.
func TestARowWithoutAveragesHoldsNothingBack(t *testing.T) {
	ctx := context.Background()
	store, w := newTestStore(t), &recordingWriter{}
	rp := averageProcessor(t, store, w)
	rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	require.True(t, rp.checkpoint(ctx))
	snap, _, err := store.Load(ctx, "singleton")
	require.NoError(t, err)
	snap.Averages = nil
	require.NoError(t, store.Save(ctx, snap))
	rp = averageProcessor(t, store, w)
	rp.handle(averageMsg(t, 2, "acme", testBase.Add(time.Minute), "40"))
	require.True(t, rp.checkpoint(ctx))
	require.Equal(t, []string{"raised 1m0s"}, alarms(t, w))
}

// The stream was made again, so the snapshot is ahead of its head: the readings of the old
// stream are gone, and an average must not pretend to have them.
func TestAStreamResetHoldsAveragesBack(t *testing.T) {
	ctx := context.Background()
	store, w := newTestStore(t), &recordingWriter{}
	rp := averageProcessor(t, store, w)
	rp.handle(averageMsg(t, 1, "acme", testBase, "0"))
	require.EqualValues(t, 1, rp.engine.LastSeq())
	require.True(t, rp.checkpoint(ctx))
	rp = averageProcessor(t, store, w)
	rp.Replay = &fakeReplayOpener{head: 0}
	require.NoError(t, rp.replayToHead())
	require.Zero(t, rp.engine.LastSeq())
	rp.handle(averageMsg(t, 1, "acme", testBase.Add(5*time.Minute), "40"))
	require.True(t, rp.checkpoint(ctx))
	require.Empty(t, alarms(t, w))
	require.Equal(t, averages.Usage{Readings: 1, Windows: 1}, rp.averages.Usage("acme"))
}

// A purge removes the tenant's readings from memory and from the saved row, and leaves another
// tenant's average whole.
func TestAPurgeLeavesNoReadingInTheRow(t *testing.T) {
	ctx := context.Background()
	store, w := newTestStore(t), &recordingWriter{}
	rp := averageProcessor(t, store, w)
	rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	rp.handle(averageMsg(t, 2, "gone", testBase, "10"))
	require.True(t, rp.checkpoint(ctx))
	require.Contains(t, string(savedAverages(t, store)), "gone")
	require.False(t, rp.dirty)

	res := rp.applyTenantPurge("gone")
	require.NoError(t, res.err)
	require.NotZero(t, res.evicted)
	require.NotContains(t, string(savedAverages(t, store)), "gone")
	res = rp.applyTenantPurge("gone")
	require.NoError(t, res.err)
	require.Zero(t, res.evicted)

	rp = averageProcessor(t, store, w)
	rp.handle(averageMsg(t, 3, "acme", testBase.Add(time.Minute), "20"))
	require.Equal(t, averages.Usage{Readings: 2, Windows: 1}, rp.averages.Usage("acme"))
}

type previewHistory struct{ msgs []messaging.Message }

func (h previewHistory) NewReplayReaderFromTime(_ string, _ time.Time) (messaging.ReplayReader, time.Time, error) {
	return &h, time.Time{}, nil
}

func (h *previewHistory) Read(context.Context) (messaging.Message, error) {
	if len(h.msgs) == 0 {
		return messaging.Message{}, io.EOF
	}
	m := h.msgs[0]
	h.msgs = h.msgs[1:]
	return m, nil
}

func (h *previewHistory) Close() error { return nil }

func TestPreviewRaisesAtLiveAverageCrossing(t *testing.T) {
	msgs := warmDay(t)
	w := &recordingWriter{}
	live := averageProcessor(t, newTestStore(t), w)
	for _, m := range msgs {
		live.handle(m)
	}
	require.True(t, live.checkpoint(context.Background()))
	require.Equal(t, []string{"raised 16m0s", "resolved 36m0s"}, alarms(t, w))
	res, err := preview.Run(context.Background(), previewHistory{msgs}, "resolved-events", live.registry,
		"acme", "p@1", preview.TimeRange{Start: testBase, End: testBase.Add(time.Hour)}, 0, 0, 0, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Degraded)
	require.Len(t, res.Firings, 2)
	var edges []string
	for _, f := range res.Firings {
		edge := "resolved"
		if f.Raise {
			edge = "raised"
		}
		edges = append(edges, fmt.Sprint(edge, " ", f.OccurredAt.Sub(testBase)))
	}
	require.Equal(t, alarms(t, w), edges)
}
