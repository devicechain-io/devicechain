// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func readingUpdates(devices, readings int) ([]string, map[string][]int, []ProjectionUpdate) {
	at := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	tokens, byDevice, updates := []string{}, map[string][]int{}, []ProjectionUpdate{}
	for d := range devices {
		tok := fmt.Sprintf("dev-%03d", d)
		u := ProjectionUpdate{Tenant: "acme", DeviceToken: tok, OccurredAt: at}
		for r := range readings {
			u.Measurements = append(u.Measurements, LatestMeasurementInput{Name: fmt.Sprintf("m%02d", readings-r),
				Value: sql.NullFloat64{Float64: float64(r), Valid: true}, OccurredTime: at})
		}
		tokens, byDevice[tok], updates = append(tokens, tok), []int{d}, append(updates, u)
	}
	return tokens, byDevice, updates
}

// Folding a batch reads the updates and never changes them: a batch that does not commit is
// folded again from the same ones, in the order they arrived.
func TestLatestRowsLeavesTheUpdatesAlone(t *testing.T) {
	tokens, devices, updates := readingUpdates(2, 5)
	_, _, want := readingUpdates(2, 5)
	rows, _ := latestRows(tokens, devices, updates)
	if len(rows) != 10 || rows[0].Name != "m01" || rows[5].DeviceToken != "dev-001" {
		t.Fatalf("folded %d rows starting %q", len(rows), rows[0].Name)
	}
	if !reflect.DeepEqual(updates, want) {
		t.Error("folding the batch changed its updates")
	}
}

// A device with one update costs its row fold and nothing for gathering its readings.
func TestLatestRowsDoesNotCopyASingleUpdate(t *testing.T) {
	tokens, devices, updates := readingUpdates(64, 10)
	folds := testing.AllocsPerRun(50, func() {
		for i, tok := range tokens {
			coalesceMeasurements(tok, updates[i].Measurements)
		}
	})
	if got := testing.AllocsPerRun(50, func() { latestRows(tokens, devices, updates) }); got != folds+1 {
		t.Errorf("a batch of 64 devices costs %v allocations, want its %v folds and one slice of rows", got, folds)
	}
}

// BenchmarkLatestRows is the in-process cost of folding a batch of 64 devices, one event each,
// to its latest-value rows. allocs/op is per batch.
func BenchmarkLatestRows(b *testing.B) {
	for _, readings := range []int{1, 10} {
		tokens, devices, updates := readingUpdates(64, readings)
		b.Run(fmt.Sprintf("readings=%d", readings), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				latestRows(tokens, devices, updates)
			}
		})
	}
}
