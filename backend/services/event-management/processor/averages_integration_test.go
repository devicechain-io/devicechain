// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/writerbatch"
	"github.com/stretchr/testify/require"
)

func TestAverageOnPostgres(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "avgl6it", true)
	ep := &EventPersistenceWorker{Api: model.NewApi(mgr)}
	tenant := fmt.Sprintf("avg%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	parent, avg := averagePair(t, ep, ctx)
	w := averageWriter{api: ep.Api, group: oneGroup, reached: passed(49)}
	held := requireHeld(t, &w, avg, tenant)
	_, err := ep.PersistEvent(ctx, parent)
	require.NoError(t, err)
	require.Empty(t, w.handle(t.Context(), held))
	for delivery := 2; delivery <= 3; delivery++ {
		require.Equal(t, 1, deliverAverage(t, &w, avg, tenant, delivery))
	}
	plantOn(t, mgr, tenant)
	avg.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Name = "fenced"
	require.Equal(t, 1, deliverAverage(t, &w, avg, tenant, 1))
	var rows []model.MeasurementEvent
	require.NoError(t, mgr.DB(ctx).Where("name IN ?", []string{"mean", "fenced"}).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "mean", rows[0].Name)
	require.Equal(t, avg.AverageOf.EventId, rows[0].EventId)
}

// BenchmarkAverageWrites writes one average reading per message under its stored parent, for one tenant
// and for as many tenants as a batch has messages.
func BenchmarkAverageWrites(b *testing.B) {
	mgr, _ := newFenceBenchManager(b, "avgl6bench", true)
	ep := &EventPersistenceWorker{Api: model.NewApi(mgr)}
	w := averageWriter{api: ep.Api, group: oneGroup, reached: passed(49)}
	for _, tenants := range []int{1, writerbatch.MaxSize} {
		for _, size := range []int{1, writerbatch.MaxSize} {
			b.Run(fmt.Sprintf("tenants=%d/batch=%d", tenants, size), func(b *testing.B) {
				run, at := time.Now().UnixNano(), time.Now().UTC().Truncate(time.Microsecond)
				ack := &stubAck{}
				var msgs []messaging.Message
				for i := range b.N {
					tenant := fmt.Sprintf("avg%d-%d", run, i%tenants)
					ctx := core.WithTenant(b.Context(), tenant)
					parent := fenceCostMeasurement(fmt.Sprint(i), at.Add(time.Duration(i)*time.Millisecond), 1)
					base, err := ep.baseEvent(ctx, parent)
					require.NoError(b, err)
					_, err = ep.PersistEvent(ctx, parent)
					require.NoError(b, err)
					parent.AverageOf = &resolvedevent.PAverageOf{EventId: base.EventId, StreamSeq: 50}
					parent.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
						OccurredTime: parent.OccurredTime,
						Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "mean", Value: "22.5", Derived: true}},
					}}}
					msgs = append(msgs, averageMessage(b, parent, tenant, ack))
				}
				b.ResetTimer()
				for batch := range slices.Chunk(msgs, size) {
					require.Empty(b, w.handle(b.Context(), batch))
				}
				b.StopTimer()
				require.Equal(b, b.N, ack.acked)
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "rows/s")
			})
		}
	}
}
