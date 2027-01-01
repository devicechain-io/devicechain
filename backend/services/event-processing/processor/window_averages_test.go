// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	dmmodel "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-event-processing/internal/averages"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/preview"
	rules0 "github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
)

// averageProcessor is one owner of the partition, with one rule: the 15 minute mean above 25.
func averageProcessor(t *testing.T, store *model.SnapshotStore, w messaging.MessageWriter) *ResolvedEventsProcessor {
	t.Helper()
	bound := 25.0
	rule, err := rules0.Compile(rules0.Rule{ID: "acme/p@1/warm", Name: "warm", Type: rules0.TypeThreshold,
		When: rules0.Condition{Metric: "mean", Op: rules0.OpGt, Threshold: &bound}}, rules0.Limits{})
	require.NoError(t, err)
	reg := runtime.NewRuleRegistry([]runtime.ScopedRule{{Tenant: "acme", ProfileVersionToken: "p@1", Compiled: rule}})
	return windowProcessor(t, store, w, reg)
}

func windowProcessor(t *testing.T, store *model.SnapshotStore, w messaging.MessageWriter, reg *runtime.RuleRegistry) *ResolvedEventsProcessor {
	t.Helper()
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
	return temperatureMsg(t, seq, tenant, at, value, nil)
}

func temperatureMsg(t *testing.T, seq uint64, tenant string, at time.Time, value string, profile *dmmodel.ProfileResolution) messaging.Message {
	t.Helper()
	payload := &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
		OccurredTime: at, Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: "temp", Value: value}}}}}
	defs := []*resolvedevent.PWindowAverage{{Key: "mean", Expression: `window.avg(temp, "15m")`, DataType: "DOUBLE",
		Inputs: []*resolvedevent.PWindowAverage_Input{{Key: "temp", DataType: "DOUBLE"}}}}
	if profile != nil {
		defs = profile.WindowAverages(payload)
		require.Len(t, defs, 1)
	}
	b, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source: "http1", SourceDeviceToken: "d1", ProfileVersionToken: "p@1", OccurredTime: at, ProcessedTime: at,
		EventType: eventtype.Measurement, Averages: defs, Payload: payload,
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
	// Another owner starts before this one saves again. It must know as much.
	rp = averageProcessor(t, store, w)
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

// A tenant that never got a window is in the row too, by its name and its counts.
func TestAPurgeRemovesATenantWithoutWindows(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	rp := averageProcessor(t, store, &recordingWriter{})
	rp.averages = *averages.New(averages.Limits{TenantReadings: 1, PartitionReadings: 1, TenantWindows: 1, PartitionWindows: 1}, false)
	rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	rp.handle(averageMsg(t, 2, "gone", testBase, "10"))
	require.True(t, rp.checkpoint(ctx))
	require.Contains(t, string(savedAverages(t, store)), "gone")
	require.NoError(t, rp.applyTenantPurge("gone").err)
	require.NotContains(t, string(savedAverages(t, store)), "gone")
}

// Messages that the stream discarded before they were applied took readings with them, so their
// averages are held back. A message a purge took from between others leaves the averages alone.
func TestAnEvictedGapHoldsAveragesBack(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		evicted bool
		alarms  int
	}{{"purged", false, 1}, {"evicted", true, 0}} {
		for _, live := range []bool{false, true} {
			t.Run(fmt.Sprint(tc.name, " live=", live), func(t *testing.T) {
				b := startDetectBroker(t)
				nmgr, _, _ := b.brokerManager(t, func(*messaging.NatsManager) error { return nil })
				out, err := nmgr.NewWriter(streams.ResolvedEvents)
				require.NoError(t, err)
				js, err := b.nc.JetStream()
				require.NoError(t, err)
				stream := messaging.StreamName(b.instance, streams.ResolvedEvents)
				start := time.Now().UTC().Add(-2 * time.Minute) // the broker stamps the messages with now
				msg := func(seq uint64, value string) messaging.Message {
					return averageMsg(t, seq, "acme", start.Add(time.Duration(seq-1)*time.Minute), value)
				}
				store, w := newTestStore(t), &recordingWriter{}
				rp := averageProcessor(t, store, w)
				rp.cfg.Suffix, rp.Replay = streams.ResolvedEvents, nmgr
				rp.handle(msg(1, "20"))
				require.True(t, rp.checkpoint(ctx))
				for seq, value := range []string{"20", "0", "40"} {
					m := msg(uint64(seq+1), value)
					require.NoError(t, out.WriteMessages(core.WithTenant(ctx, "acme"), messaging.Message{Value: m.Value}))
				}
				if tc.evicted {
					require.NoError(t, js.PurgeStream(stream, &nats.StreamPurgeRequest{Sequence: 3}))
				} else {
					require.NoError(t, js.DeleteMsg(stream, 2))
				}
				if live {
					rp.handle(msg(3, "40"))
				} else {
					require.NoError(t, rp.replayToHead())
				}
				require.EqualValues(t, 3, rp.engine.LastSeq())
				require.True(t, rp.checkpoint(ctx))
				require.Len(t, alarms(t, w), tc.alarms)
			})
		}
	}
}

type previewHistory struct {
	msgs  []messaging.Message
	first time.Time
}

func (h previewHistory) NewReplayReaderFromTime(_ string, _ time.Time) (messaging.ReplayReader, time.Time, error) {
	return &h, h.first, nil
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
	res, err := preview.Run(context.Background(), previewHistory{msgs: msgs}, "resolved-events", live.registry,
		"acme", "p@1", preview.TimeRange{Start: testBase, End: testBase.Add(time.Hour)}, 0, 0, 0, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Degraded)
	require.Len(t, res.Firings, 2)
	require.Equal(t, alarms(t, w), previewEdges(res))
}

func previewEdges(res preview.Result) []string {
	var edges []string
	for _, f := range res.Firings {
		edge := "resolved"
		if f.Raise {
			edge = "raised"
		}
		edges = append(edges, fmt.Sprint(edge, " ", f.OccurredAt.Sub(testBase)))
	}
	return edges
}

const distanceExpression = `math.abs(temp - window.avg(temp, "15m"))`

func distanceRegistry(t *testing.T) *runtime.RuleRegistry {
	t.Helper()
	bound := 5.0
	var scoped []runtime.ScopedRule
	for _, tenant := range []string{"acme", "other"} {
		rule, err := rules0.Compile(rules0.Rule{
			ID: tenant + "/p@1/unusual", Name: "unusual", Type: rules0.TypeThreshold, Severity: rules0.SeverityWarning,
			When:    rules0.Condition{Metric: "temp_gap", Op: rules0.OpGt, Threshold: &bound},
			Actions: []rules0.Action{{Type: rules0.ActionRaiseAlarm, RaiseAlarm: &rules0.RaiseAlarmAction{AlarmKey: "unusual-temp"}}},
		}, rules0.Limits{})
		require.NoError(t, err)
		scoped = append(scoped, runtime.ScopedRule{Tenant: tenant, ProfileVersionToken: "p@1", Compiled: rule})
	}
	return runtime.NewRuleRegistry(scoped)
}

type temperature struct {
	minute int
	value  string
}

func distanceReadings(t *testing.T, readings []temperature) (*dmmodel.ProfileResolution, []messaging.Message) {
	t.Helper()
	profile := dmmodel.NewProfileResolution(dmmodel.ProfileScope{ProfileVersionToken: "p@1"}, []*dmmodel.MetricDefinition{
		{MetricKey: "temp", DataType: "DOUBLE"},
		{MetricKey: "temp_gap", DataType: "DOUBLE", Expression: sql.NullString{String: distanceExpression, Valid: true}},
	})
	var msgs []messaging.Message
	var appended time.Time
	for _, r := range readings {
		at := testBase.Add(time.Duration(r.minute) * time.Minute)
		if at.After(appended) {
			appended = at
		}
		// Both tenants use the same device and profile. The second signal stays flat.
		for _, tenant := range []string{"acme", "other"} {
			value := r.value
			if tenant == "other" {
				value = "1000"
			}
			m := temperatureMsg(t, uint64(len(msgs)+1), tenant, at, value, &profile)
			m.AppendTime = appended
			msgs = append(msgs, m)
		}
	}
	return &profile, msgs
}

func TestUnusualReadingLiveAndPreview(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readings []temperature
		want     []string
	}{
		{"up", []temperature{{0, "20"}, {1, "20"}, {2, "32"}, {3, "20"}}, []string{"raised 2m0s", "resolved 3m0s"}},
		// 88 is six below 94. The next mean is 91.5, exactly five above 86.5.
		{"down", []temperature{{0, "100"}, {1, "88"}, {2, "86.5"}}, []string{"raised 1m0s", "resolved 2m0s"}},
		{"quiet window", []temperature{{0, "20"}, {1, "32"}, {16, "100"}}, []string{"raised 1m0s", "resolved 16m0s"}},
		// The repeat adds nothing. The late 44 emits nothing but moves the next
		// mean to 26. Counting the repeat would leave the gap at only 4.8.
		{"duplicate and late", []temperature{{0, "20"}, {2, "20"}, {2, "20"}, {1, "44"}, {3, "20"}, {4, "26"}},
			[]string{"raised 3m0s", "resolved 4m0s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft, msgs := distanceReadings(t, tc.readings)
			w := &recordingWriter{}
			live := windowProcessor(t, newTestStore(t), w, distanceRegistry(t))
			for _, m := range msgs {
				live.handle(m)
			}
			require.True(t, live.checkpoint(context.Background()))
			require.Equal(t, tc.want, alarms(t, w))
			for _, tenant := range []string{"acme", "other"} {
				res, err := preview.Run(context.Background(), previewHistory{msgs: msgs}, "resolved-events", live.registry,
					tenant, "p@1", preview.TimeRange{Start: testBase, End: testBase.Add(time.Hour)}, 0, 0, 0, nil, draft)
				require.NoError(t, err)
				require.Empty(t, res.Degraded)
				if tenant == "other" {
					require.Empty(t, res.Firings)
					continue
				}
				require.Equal(t, tc.want, previewEdges(res))
			}
		})
	}
}

func TestUnusualReadingMissingLeadIn(t *testing.T) {
	draft, msgs := distanceReadings(t, []temperature{{0, "20"}, {1, "32"}, {16, "100"}, {17, "88"}})
	// Only ten minutes of lead-in survive. Omit the early spike until a full window is available.
	res, err := preview.Run(context.Background(), previewHistory{msgs: msgs, first: testBase.Add(-10 * time.Minute)},
		"resolved-events", distanceRegistry(t), "acme", "p@1",
		preview.TimeRange{Start: testBase, End: testBase.Add(time.Hour)}, 0, 0, 0, nil, draft)
	require.NoError(t, err)
	require.Contains(t, res.Degraded, "average lead-in")
	require.Equal(t, []string{"raised 17m0s"}, previewEdges(res))
	require.Equal(t, 6.0, res.Firings[0].Value)
}

func TestUnusualReadingTakeover(t *testing.T) {
	ctx := context.Background()
	readings := []temperature{
		{0, "20"}, {1, "20"}, {2, "32"}, {3, "20"}, {4, "8"}, {5, "20"},
		{20, "20"}, {22, "20"}, {22, "20"}, {21, "44"}, {23, "20"}, {24, "26"},
	}
	run := func(cut int) ([]string, *model.DetectSnapshot) {
		_, msgs := distanceReadings(t, readings)
		store, w := newTestStore(t), &recordingWriter{}
		reg := distanceRegistry(t)
		rp := windowProcessor(t, store, w, reg)
		for i, m := range msgs {
			rp.handle(m)
			if i+1 == cut {
				require.True(t, rp.checkpoint(ctx))
				rp = windowProcessor(t, store, w, reg)
			}
		}
		require.True(t, rp.checkpoint(ctx))
		snap, ok, err := store.Load(ctx, "singleton")
		require.NoError(t, err)
		require.True(t, ok)
		return alarms(t, w), snap
	}
	want, saved := run(0)
	require.Equal(t, []string{"raised 2m0s", "resolved 3m0s", "raised 4m0s", "resolved 5m0s", "raised 23m0s", "resolved 24m0s"}, want)
	require.NotEmpty(t, saved.Averages)
	require.EqualValues(t, 2*len(readings), saved.StreamSeq)
	for cut := 1; cut <= int(saved.StreamSeq); cut++ {
		got, snap := run(cut)
		require.Equal(t, want, got, "restart after %d", cut)
		require.Equal(t, saved.Averages, snap.Averages, "restart after %d", cut)
		require.Equal(t, saved.Payload, snap.Payload, "restart after %d", cut)
	}
}
