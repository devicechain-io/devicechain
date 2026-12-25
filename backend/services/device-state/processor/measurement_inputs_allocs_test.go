// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

func readingsEvent(readings int) *resolvedevent.ResolvedEvent {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	entry := resolvedevent.ResolvedMeasurementsEntry{OccurredTime: at}
	for i := range readings {
		classifier, unit, dataType := uint64(i+1), "Cel", "DOUBLE"
		entry.Entries = append(entry.Entries, resolvedevent.ResolvedMeasurementEntry{Name: fmt.Sprintf("m%02d", i),
			Value: fmt.Sprintf("%d.5", i), Classifier: &classifier, Unit: &unit, DataType: &dataType})
	}
	return &resolvedevent.ResolvedEvent{Source: "http", SourceDeviceToken: "dev", OccurredTime: at, ProcessedTime: at,
		EventType: eventtype.Measurement,
		Anchors:   []resolvedevent.ResolvedAnchor{{AnchorType: "area", AnchorToken: "a"}},
		Payload:   &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{entry}}}
}

// Mapping an event costs the same number of allocations whatever its number of readings, and
// each input keeps its own reading's classifier and value.
func TestMappingAReadingAllocatesPerEventNotPerReading(t *testing.T) {
	allocs := func(readings int) float64 {
		event := readingsEvent(readings)
		return testing.AllocsPerRun(100, func() {
			if _, err := ProjectionUpdateForEvent("acme", event); err != nil {
				t.Fatal(err)
			}
		})
	}
	if few, many := allocs(2), allocs(40); many != few {
		t.Errorf("an event of 40 readings costs %v allocations and one of 2 costs %v; want the same", many, few)
	}
	inputs := measurementInputs(readingsEvent(40))
	if len(inputs) != 40 {
		t.Fatalf("mapped %d readings, want 40", len(inputs))
	}
	for i, in := range inputs {
		if in.Name != fmt.Sprintf("m%02d", i) || *in.Classifier != uint(i+1) || in.Value.Float64 != float64(i)+0.5 {
			t.Errorf("input %d is %q with classifier %d and value %v", i, in.Name, *in.Classifier, in.Value)
		}
	}
}

// BenchmarkProjectionUpdateForEvent is the in-process cost of mapping one decoded event.
func BenchmarkProjectionUpdateForEvent(b *testing.B) {
	for _, readings := range []int{1, 10} {
		event := readingsEvent(readings)
		b.Run(fmt.Sprintf("readings=%d", readings), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := ProjectionUpdateForEvent("acme", event); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
