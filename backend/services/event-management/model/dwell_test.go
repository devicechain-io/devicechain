// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/geo"
)

var dwellStart = time.Unix(1000, 0).UTC()

func dwellGrid() DwellGrid {
	return DwellGrid{
		Frame:    geo.Frame{OriginLat: 47, OriginLon: 8, OriginElevation: 400, YawDegrees: 90},
		MinX:     -5,
		MaxX:     25,
		MinY:     -5,
		MaxY:     15,
		CellSize: 10,
	}
}

func dwellFix(at time.Duration, x, y, z float64) LocationEvent {
	lat, lon, h := dwellGrid().Frame.ToGeodetic(geo.Local{X: x, Y: y, Z: z})
	return LocationEvent{
		OccurredTime: dwellStart.Add(at),
		Latitude:     sql.NullFloat64{Float64: lat, Valid: true},
		Longitude:    sql.NullFloat64{Float64: lon, Valid: true},
		Elevation:    sql.NullFloat64{Float64: h, Valid: true},
	}
}

func checkDwell(t *testing.T, g DwellGrid, span time.Duration, want map[DwellCell]time.Duration, excluded DwellExcluded, fixes ...LocationEvent) {
	t.Helper()
	got, err := g.Calculate(fixes, dwellStart, dwellStart.Add(span))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Cells, want) || got.Excluded != excluded {
		t.Fatalf("cells %v, excluded %+v, want %v, %+v", got.Cells, got.Excluded, want, excluded)
	}
	var credited time.Duration
	for _, d := range got.Cells {
		credited += d
	}
	if credited != got.Credited || credited+got.Excluded.Total() != span {
		t.Fatalf("credited %v, excluded %v, span %v", got.Credited, got.Excluded.Total(), span)
	}
	var coverage float64
	if span > 0 {
		coverage = float64(credited) / float64(span)
	}
	if got.Coverage != coverage {
		t.Fatalf("coverage %v, want %v", got.Coverage, coverage)
	}
}

func TestDwellMissingFixBreaksBothIntervals(t *testing.T) {
	for _, field := range []string{"latitude", "longitude"} {
		t.Run(field, func(t *testing.T) {
			missing := dwellFix(3*time.Second, 0, 0, 0)
			if field == "latitude" {
				missing.Latitude.Valid = false
			} else {
				missing.Longitude.Valid = false
			}
			checkDwell(t, dwellGrid(), 10*time.Second, map[DwellCell]time.Duration{{1, 0}: time.Second},
				DwellExcluded{InvalidFix: 9 * time.Second},
				dwellFix(0, 0, 0, 0), missing, dwellFix(9*time.Second, 10, 0, 0), dwellFix(10*time.Second, 0, 0, 0))
		})
	}
}

func TestDwellEarlierCell(t *testing.T) {
	checkDwell(t, dwellGrid(), 34*time.Second, map[DwellCell]time.Duration{
		{0, 0}: 32 * time.Second, {1, 1}: 1500 * time.Millisecond,
	}, DwellExcluded{Unsupported: 500 * time.Millisecond},
		dwellFix(0, 0, 0, 0), dwellFix(30*time.Second, 10, 10, 0),
		dwellFix(31500*time.Millisecond, 0, 0, 0), dwellFix(33500*time.Millisecond, 20, 10, 0))
}

func TestDwellRejects31SecondGap(t *testing.T) {
	checkDwell(t, dwellGrid(), 31*time.Second, map[DwellCell]time.Duration{},
		DwellExcluded{LongGap: 31 * time.Second}, dwellFix(0, 0, 0, 0), dwellFix(31*time.Second, 0, 0, 0))
}

func TestDwellConservesWindow(t *testing.T) {
	checkDwell(t, dwellGrid(), 60*time.Second, map[DwellCell]time.Duration{{0, 0}: 5 * time.Second},
		DwellExcluded{Unsupported: 11 * time.Second, LongGap: 40 * time.Second, OutsideXY: 4 * time.Second},
		dwellFix(4*time.Second, 0, 0, 0), dwellFix(9*time.Second, 35, 0, 0),
		dwellFix(13*time.Second, 0, 0, 0), dwellFix(53*time.Second, 0, 0, 0))
}

func TestDwellMissingHeight(t *testing.T) {
	a, b, c := dwellFix(0, 0, 0, 0), dwellFix(time.Second, 0, 0, 0), dwellFix(2*time.Second, 0, 0, 0)
	b.Elevation = sql.NullFloat64{}
	g := dwellGrid()
	g.Band = &DwellBand{MinZ: -1, MaxZ: 1}
	checkDwell(t, g, 2*time.Second, map[DwellCell]time.Duration{}, DwellExcluded{InvalidFix: 2 * time.Second}, a, b, c)
	g.Band = nil
	checkDwell(t, g, 2*time.Second, map[DwellCell]time.Duration{{0, 0}: 2 * time.Second}, DwellExcluded{}, a, b, c)
}

func TestDwellHeightAndBounds(t *testing.T) {
	g := DwellGrid{MaxX: 11, MaxY: 11, CellSize: 10, Band: &DwellBand{MinZ: 0, MaxZ: 4}}
	at := func(second int, height float64) LocationEvent {
		return LocationEvent{
			OccurredTime: dwellStart.Add(time.Duration(second) * time.Second),
			Latitude:     sql.NullFloat64{Valid: true},
			Longitude:    sql.NullFloat64{Valid: true},
			Elevation:    sql.NullFloat64{Float64: height, Valid: true},
		}
	}
	checkDwell(t, g, 3*time.Second, map[DwellCell]time.Duration{{0, 0}: 2 * time.Second},
		DwellExcluded{OutsideZ: time.Second}, at(0, 0), at(1, 4), at(2, 5), at(3, 1))
	g.MinX, g.MaxX = -10, 0
	checkDwell(t, g, time.Second, map[DwellCell]time.Duration{}, DwellExcluded{OutsideXY: time.Second}, at(0, 0), at(1, 0))
}

func TestDwellInvalidCoordinateAndPartialCell(t *testing.T) {
	g := dwellGrid()
	g.MaxX = 22
	a, b, c := dwellFix(0, 20, 0, 0), dwellFix(time.Second, 20, 0, 0), dwellFix(2*time.Second, 20, 0, 0)
	c.Latitude.Float64 = 91
	checkDwell(t, g, 2*time.Second, map[DwellCell]time.Duration{{2, 0}: time.Second},
		DwellExcluded{InvalidFix: time.Second}, a, b, c)
}

func TestDwellTiesAndUnsupportedTime(t *testing.T) {
	a, b := dwellFix(0, 0, 0, 0), dwellFix(0, 10, 0, 0)
	checkDwell(t, dwellGrid(), time.Second, map[DwellCell]time.Duration{{1, 0}: time.Second},
		DwellExcluded{}, a, b, dwellFix(time.Second, 0, 0, 0))
	checkDwell(t, dwellGrid(), time.Second, map[DwellCell]time.Duration{}, DwellExcluded{Unsupported: time.Second}, a)
	checkDwell(t, dwellGrid(), time.Second, map[DwellCell]time.Duration{}, DwellExcluded{Unsupported: time.Second})
	checkDwell(t, dwellGrid(), 0, map[DwellCell]time.Duration{}, DwellExcluded{}, a, b)
}

func TestDwellGridLimits(t *testing.T) {
	g := DwellGrid{MaxX: 128, MaxY: 128, CellSize: 1}
	checkDwell(t, g, 0, map[DwellCell]time.Duration{}, DwellExcluded{})
	for _, change := range []func(*DwellGrid){
		func(g *DwellGrid) { g.MaxX = 128.01 },
		func(g *DwellGrid) { g.MaxY = 129 },
		func(g *DwellGrid) { g.CellSize = 0 },
		func(g *DwellGrid) { g.CellSize = math.SmallestNonzeroFloat64 },
		func(g *DwellGrid) { g.CellSize = math.Inf(1) },
		func(g *DwellGrid) { g.MinY = math.NaN() },
		func(g *DwellGrid) { g.MinX = g.MaxX },
		func(g *DwellGrid) { g.Frame.OriginLat = 91 },
		func(g *DwellGrid) { g.Band = &DwellBand{MinZ: 1, MaxZ: 1} },
	} {
		bad := g
		change(&bad)
		if _, err := bad.Calculate(nil, dwellStart, dwellStart); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestDwellRejectsDisorderedOrOutOfWindow(t *testing.T) {
	a, b := dwellFix(0, 0, 0, 0), dwellFix(time.Second, 0, 0, 0)
	for _, fixes := range [][]LocationEvent{{a, b, a}, {b, dwellFix(3*time.Second, 0, 0, 0)}, {dwellFix(-1, 0, 0, 0)}} {
		got, err := dwellGrid().Calculate(fixes, dwellStart, dwellStart.Add(2*time.Second))
		if err == nil || got.Cells != nil {
			t.Fatalf("expected refusal without partial results, got %+v, %v", got, err)
		}
	}
}
