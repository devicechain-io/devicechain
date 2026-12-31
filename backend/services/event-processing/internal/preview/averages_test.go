// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package preview

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dmmodel "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

const meanHeat = `window.avg(temp, "15m")`

func averageDraft(expr string) *dmmodel.ProfileResolution {
	r := dmmodel.NewProfileResolution(dmmodel.ProfileScope{ProfileVersionToken: "p@1"}, []*dmmodel.MetricDefinition{
		{MetricKey: "temp", DataType: "DOUBLE"},
		{MetricKey: "heat", DataType: "DOUBLE", Expression: sql.NullString{String: expr, Valid: expr != ""}},
	})
	return &r
}

func heatReading(t *testing.T, seq uint64, at time.Time, value, expression string) messaging.Message {
	t.Helper()
	m := storedMsg(t, seq, "acme", value, "", at)
	m.AppendTime = at
	if expression != "" {
		ev, err := resolvedevent.UnmarshalResolvedEvent(m.Value)
		require.NoError(t, err)
		ev.Averages = averageDraft(expression).WindowAverages(ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload))
		m.Value, err = resolvedevent.MarshalResolvedEvent(ev)
		require.NoError(t, err)
	}
	return m
}

func previewHeat(t *testing.T, op *fakeOpener, draft *dmmodel.ProfileResolution, limit int, opts ...Option) Result {
	t.Helper()
	res, err := Run(context.Background(), op, "resolved-events", heatReg(t, "acme"), "acme", "p@1",
		TimeRange{Start: base, End: base.Add(time.Hour)}, 0, 0, limit, nil, draft, opts...)
	require.NoError(t, err)
	return res
}

func TestAverageLeadInStart(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{heatReading(t, 1, base, "120", meanHeat)}}
	previewHeat(t, op, nil, 0)
	require.Equal(t, base.Add(-20*time.Minute), op.gotStart)
	previewHeat(t, op, averageDraft(`window.avg(temp, "1h")`), 0)
	require.Equal(t, base.Add(-65*time.Minute), op.gotStart)
	previewHeat(t, op, averageDraft(""), 0)
	require.Equal(t, base, op.gotStart)
}

func TestAverageLeadInNeverReachesRule(t *testing.T) {
	// Both averages exceed 100. A rule warmed by the first would already be raised.
	op := &fakeOpener{msgs: []messaging.Message{
		heatReading(t, 1, base.Add(-time.Minute), "180", ""),
		heatReading(t, 2, base, "60", ""),
	}}
	res := previewHeat(t, op, averageDraft(meanHeat), 0)
	require.Equal(t, 1, res.Stats.EventsScanned)
	require.Equal(t, 1, res.Stats.RecalculatedSamples)
	require.Len(t, res.Firings, 1)
	require.True(t, res.Firings[0].Raise)
	require.Equal(t, 120.0, res.Firings[0].Value)
}

func TestAverageBeforePlan(t *testing.T) {
	m := heatReading(t, 1, base, "150", meanHeat)
	res := previewHeat(t, &fakeOpener{msgs: []messaging.Message{m}}, nil, 0)
	require.Equal(t, 1, raises(res))
	m.AppendTime = base.Add(15 * time.Minute)
	require.Empty(t, previewHeat(t, &fakeOpener{msgs: []messaging.Message{m}}, nil, 0).Firings)
}

func TestAverageRunsAreIsolated(t *testing.T) {
	first := &fakeOpener{msgs: []messaging.Message{heatReading(t, 1, base, "190", "")}}
	second := &fakeOpener{msgs: []messaging.Message{heatReading(t, 2, base.Add(time.Minute), "30", "")}}
	draft := averageDraft(meanHeat)
	previewHeat(t, first, draft, 0)
	require.Empty(t, previewHeat(t, second, draft, 0).Firings)
}

func TestAverageMissingHistory(t *testing.T) {
	op := &fakeOpener{firstTime: base.Add(-10 * time.Minute), msgs: []messaging.Message{
		heatReading(t, 1, base, "150", ""),
		heatReading(t, 2, base.Add(10*time.Minute), "110", ""),
	}}
	res := previewHeat(t, op, averageDraft(meanHeat), 0)
	require.Contains(t, res.Degraded, "average")
	require.Len(t, res.Firings, 1)
	require.Equal(t, base.Add(10*time.Minute), res.Firings[0].OccurredAt)
	require.Equal(t, 130.0, res.Firings[0].Value)
}

func TestAverageDraftOverridesPublished(t *testing.T) {
	m := heatReading(t, 1, base, "70", meanHeat)
	op := &fakeOpener{msgs: []messaging.Message{m}}
	res := previewHeat(t, op, averageDraft(meanHeat+" * 2.0"), 0)
	require.Len(t, res.Firings, 1)
	require.Equal(t, 140.0, res.Firings[0].Value)
	require.Empty(t, previewHeat(t, op, nil, 0).Firings)
}

func TestAverageLeadInSharesReadBudget(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{
		heatReading(t, 1, base.Add(-time.Minute), "40", ""),
		heatReading(t, 2, base, "190", ""),
	}}
	res := previewHeat(t, op, averageDraft(meanHeat), 1)
	require.Contains(t, res.Degraded, "average")
	require.Zero(t, res.Stats.EventsScanned)
	require.Empty(t, res.Firings)
	require.Equal(t, 1, op.reader.idx)
}

func TestAveragePublishedDiscoverySharesReadBudget(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{heatReading(t, 1, base, "150", meanHeat)}}
	res := previewHeat(t, op, nil, 1)
	require.Contains(t, res.Degraded, "average")
	require.Zero(t, res.Stats.EventsScanned)
	require.Empty(t, res.Firings)
}

func TestAverageMissingDefinition(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{
		heatReading(t, 1, base.Add(-time.Minute), "10", ""),
		heatReading(t, 2, base, "150", meanHeat),
	}}
	res := previewHeat(t, op, nil, 0)
	require.Contains(t, res.Degraded, "average")
	require.Empty(t, res.Firings)
}

func TestAveragePublishedFallback(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{
		heatReading(t, 1, base.Add(-time.Minute), "180", ""),
		heatReading(t, 2, base, "60", meanHeat),
	}}
	res := previewHeat(t, op, nil, 0, WithPublishedProfile(averageDraft(meanHeat)))
	require.Empty(t, res.Degraded)
	require.Len(t, res.Firings, 1)
	require.Equal(t, 120.0, res.Firings[0].Value)
}

// edited is m with its event changed.
func edited(t *testing.T, m messaging.Message, change func(*resolvedevent.ResolvedEvent)) messaging.Message {
	t.Helper()
	ev, err := resolvedevent.UnmarshalResolvedEvent(m.Value)
	require.NoError(t, err)
	change(ev)
	m.Value, err = resolvedevent.MarshalResolvedEvent(ev)
	require.NoError(t, err)
	return m
}

func underVersion(v string) func(*resolvedevent.ResolvedEvent) {
	return func(ev *resolvedevent.ResolvedEvent) { ev.ProfileVersionToken = v }
}

// Publish, then preview: the average goes on from the readings of the version before, as live does,
// and the rule sees only its own version's.
func TestAverageGoesOnAcrossAPublish(t *testing.T) {
	for name, draft := range map[string]*dmmodel.ProfileResolution{"recorded": nil, "draft": averageDraft(meanHeat)} {
		t.Run(name, func(t *testing.T) {
			op := &fakeOpener{msgs: []messaging.Message{
				edited(t, heatReading(t, 1, base.Add(time.Minute), "180", meanHeat), underVersion("p@0")),
				edited(t, heatReading(t, 2, base.Add(time.Minute), "990", `window.avg(temp, "1h")`), underVersion("q@1")),
				heatReading(t, 3, base.Add(2*time.Minute), "60", meanHeat),
			}}
			res := previewHeat(t, op, draft, 0)
			require.Equal(t, 1, res.Stats.EventsScanned)
			require.Len(t, res.Firings, 1)
			require.Equal(t, 120.0, res.Firings[0].Value)
			require.Equal(t, base.Add(-20*time.Minute), op.gotStart, "another version's window needs no history")
		})
	}
}

// The measured metric has a unit, which a draft does not say: the reading's own unit counts, so the
// readings before the publish stay in the same average, and another unit starts one of its own.
func TestAverageDraftKeepsTheReadingsUnit(t *testing.T) {
	inUnit := func(unit string) func(*resolvedevent.ResolvedEvent) {
		return func(ev *resolvedevent.ResolvedEvent) {
			payload := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
			payload.Entries[0].Entries[0].Unit = &unit
			ev.Averages = averageDraft(meanHeat).WindowAverages(payload)
			ev.Averages[0].MetricUnit = &unit // as published
		}
	}
	for before, firings := range map[string]int{"Cel": 1, "[degF]": 0} {
		op := &fakeOpener{msgs: []messaging.Message{
			edited(t, edited(t, heatReading(t, 1, base.Add(time.Minute), "180", ""), inUnit(before)), underVersion("p@0")),
			edited(t, heatReading(t, 2, base.Add(2*time.Minute), "60", ""), inUnit("Cel")),
		}}
		require.Len(t, previewHeat(t, op, averageDraft(meanHeat), 0).Firings, firings, before)
	}
}

// Version 0 had only the shorter window, and is read before the longer one is known: finding the
// second window of the same version must not lose what was passed over.
func TestAverageWindowFoundLaterReadsAgain(t *testing.T) {
	const half = `window.avg(temp, "30m")`
	op := &fakeOpener{msgs: []messaging.Message{
		heatReading(t, 1, base, "1", half),
		edited(t, heatReading(t, 2, base.Add(time.Minute), "180", meanHeat), underVersion("p@0")),
		heatReading(t, 3, base.Add(20*time.Minute-time.Second), "60", meanHeat),
		heatReading(t, 4, base.Add(16*time.Minute-time.Second), "60", meanHeat),
	}}
	res := previewHeat(t, op, nil, 0)
	require.Len(t, res.Firings, 0, "both readings of version 1 came after the first left the window")

	op.msgs[2] = heatReading(t, 3, base.Add(2*time.Minute), "60", meanHeat)
	res = previewHeat(t, op, nil, 0)
	require.NotEmpty(t, res.Firings)
}

// A reading sent again after a publish was applied once, under the version before.
func TestAverageRepeatedAcrossAPublishIsAppliedOnce(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{
		edited(t, heatReading(t, 1, base, "150", meanHeat), underVersion("p@0")),
		heatReading(t, 2, base, "150", meanHeat),
	}}
	require.Zero(t, previewHeat(t, op, nil, 0, WithAppliedGuard(true)).Stats.EventsScanned)
	require.Equal(t, 1, previewHeat(t, op, nil, 0).Stats.EventsScanned, "without the guard live applies it again")
}

// Working out averages for readings the rule never sees is bounded too, over all passes.
func TestAverageLeadInIsBounded(t *testing.T) {
	var msgs []messaging.Message
	for i := range 5 {
		msgs = append(msgs, heatReading(t, uint64(i+1), base.Add(time.Duration(i-5)*time.Minute), "1", ""))
	}
	op := &fakeOpener{msgs: append(msgs, heatReading(t, 9, base, "900", ""))}
	run := func(limit int) Result {
		res, err := Run(context.Background(), op, "resolved-events", heatReg(t, "acme"), "acme", "p@1",
			TimeRange{Start: base, End: base.Add(time.Hour)}, 0, limit, 0, nil, averageDraft(meanHeat))
		require.NoError(t, err)
		return res
	}
	require.Empty(t, run(3).Degraded) // six readings
	res := run(2)
	require.Contains(t, res.Degraded, "average lead-in")
	require.Empty(t, res.Firings)
}

// A draft's definitions do not say how far ahead a reading may be dated; the readings do.
func TestAverageDraftUsesTheReadingsSkew(t *testing.T) {
	op := &fakeOpener{msgs: []messaging.Message{edited(t, heatReading(t, 1, base, "150", meanHeat), func(ev *resolvedevent.ResolvedEvent) {
		ev.Averages[0].FutureSkewSeconds = new(uint64(600))
	})}}
	require.Len(t, previewHeat(t, op, averageDraft(meanHeat), 0).Firings, 1)
	require.Equal(t, base.Add(-25*time.Minute), op.gotStart)
}
