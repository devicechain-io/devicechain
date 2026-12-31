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
