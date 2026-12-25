// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// allocEvent is one resolved event with readings declared readings in one sample: numbers, and
// every fifth one a STRING.
func allocEvent(readings int) *resolvedevent.ResolvedEvent {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	entry := resolvedevent.ResolvedMeasurementsEntry{OccurredTime: at}
	for i := range readings {
		classifier, unit, dataType, value := uint64(i+1), fmt.Sprintf("u%02d", i), "DOUBLE", fmt.Sprintf("%d.5", i)
		if i%5 == 4 {
			dataType, value = model.DataTypeString, fmt.Sprintf("text-%02d", i)
		}
		entry.Entries = append(entry.Entries, resolvedevent.ResolvedMeasurementEntry{Name: fmt.Sprintf("m%02d", i),
			Value: value, Classifier: &classifier, Unit: &unit, DataType: &dataType})
	}
	return &resolvedevent.ResolvedEvent{Source: "http", SourceDeviceToken: "dev", OccurredTime: at, ProcessedTime: at,
		EventType: eventtype.Measurement,
		Anchors:   []resolvedevent.ResolvedAnchor{{AnchorType: "area", AnchorToken: "a"}},
		Payload:   &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{entry}}}
}

// Building an event's rows allocates, per reading, its payload id and nothing else, and every
// row still carries its own reading, in the event's order. The race detector allocates too, so
// only the rows are checked under it.
func TestBuildingRowsAllocatesOnlyThePayloadIdPerReading(t *testing.T) {
	ep := &EventPersistenceWorker{}
	ctx := core.WithTenant(context.Background(), "acme")
	build := func(readings int) (float64, model.EventRows) {
		event := allocEvent(readings)
		base, err := ep.baseEvent(ctx, *event)
		if err != nil {
			t.Fatal(err)
		}
		var rows model.EventRows
		allocs := testing.AllocsPerRun(100, func() {
			rows = model.EventRows{}
			if err := buildRows(base, *event, &rows); err != nil {
				t.Fatal(err)
			}
		})
		return allocs, rows
	}
	few, _ := build(5)
	many, rows := build(40)
	if got := many - few; !raceEnabled && got != 35 {
		t.Errorf("35 more readings cost %v more allocations (%v against %v), want 35", got, many, few)
	}
	if len(rows.Measurements) != 40 || len(rows.Parents) != 40 {
		t.Fatalf("built %d rows and %d parents, want 40 and 40", len(rows.Measurements), len(rows.Parents))
	}
	for i, m := range rows.Measurements {
		if m.Name != fmt.Sprintf("m%02d", i) || *m.Classifier != uint(i+1) || *m.Unit != fmt.Sprintf("u%02d", i) {
			t.Errorf("row %d is %q with classifier %d and unit %q", i, m.Name, *m.Classifier, *m.Unit)
		}
		if i%5 == 4 {
			if m.Value.Valid || m.TextValue == nil || *m.TextValue != fmt.Sprintf("text-%02d", i) {
				t.Errorf("row %d: value %v, text %v; want its own text alone", i, m.Value, m.TextValue)
			}
		} else if !m.Value.Valid || m.Value.Float64 != float64(i)+0.5 || m.TextValue != nil {
			t.Errorf("row %d: value %v, text %v; want its own number alone", i, m.Value, m.TextValue)
		}
	}
}

// BenchmarkGroupBatch is the in-process cost of turning a batch of 64 measurement events into
// rows, before any SQL. allocs/op is per batch.
func BenchmarkGroupBatch(b *testing.B) {
	for _, readings := range []int{1, 10} {
		b.Run(fmt.Sprintf("readings=%d", readings), func(b *testing.B) {
			ctx := core.WithTenant(context.Background(), "acme")
			batch := make([]pendingEvent, 64)
			for i := range batch {
				batch[i] = pendingEvent{ctx: ctx, tenant: "acme", event: allocEvent(readings)}
			}
			ep := &EventPersistenceWorker{}
			b.ReportAllocs()
			for b.Loop() {
				if _, _, _, err := ep.groupBatch(batch, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
