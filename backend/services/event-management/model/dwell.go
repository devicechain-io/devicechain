// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/geo"
)

// DwellGrid uses local metres. XY bounds include the minimum and exclude the
// maximum. The last row or column can be narrower than CellSize.
type DwellGrid struct {
	Frame      geo.Frame
	MinX, MaxX float64
	MinY, MaxY float64
	CellSize   float64
	Band       *DwellBand
}

// DwellBand includes both limits in local metres above the frame origin.
type DwellBand struct{ MinZ, MaxZ float64 }

// DwellCell is indexed from zero at (MinX, MinY).
type DwellCell struct{ X, Y int }

// DwellExcluded counts each excluded interval once, in order of precedence.
type DwellExcluded struct {
	Unsupported time.Duration // before the first or after the last fix
	LongGap     time.Duration
	InvalidFix  time.Duration // either endpoint incomplete, invalid or in two places at once
	OutsideXY   time.Duration // earlier fix outside the grid
	OutsideZ    time.Duration // earlier fix outside the band
}

func (e DwellExcluded) Total() time.Duration {
	return e.Unsupported + e.LongGap + e.InvalidFix + e.OutsideXY + e.OutsideZ
}

// DwellResult retains fractional seconds until the caller converts to device-seconds.
type DwellResult struct {
	Cells    map[DwellCell]time.Duration
	Credited time.Duration
	Excluded DwellExcluded
	Coverage float64 // fraction of the window credited, zero for an empty window
}

const (
	maxDwellAxis = 128
	maxDwellGap  = 30 * time.Second
)

func (g DwellGrid) validate() error {
	if err := g.Frame.Validate(); err != nil {
		return err
	}
	if !(g.CellSize > 0 && g.CellSize <= math.MaxFloat64) {
		return errors.New("dwell cell size must be positive and finite")
	}
	width, height := g.MaxX-g.MinX, g.MaxY-g.MinY
	if !(width > 0 && width <= math.MaxFloat64 && height > 0 && height <= math.MaxFloat64) {
		return errors.New("dwell bounds must have positive finite spans")
	}
	if cellQuotient(width, g.CellSize) > maxDwellAxis || cellQuotient(height, g.CellSize) > maxDwellAxis {
		return errors.New("dwell grid exceeds 128 cells on an axis")
	}
	if b := g.Band; b != nil && !(b.MinZ < b.MaxZ && b.MinZ >= -math.MaxFloat64 && b.MaxZ <= math.MaxFloat64) {
		return errors.New("dwell height band needs finite increasing bounds")
	}
	return nil
}

// cellQuotient is a distance in cells. A result next to a whole number is that number: with cells
// of 0.1 m, 0.3 m is 2.9999999999999996 cells in binary fractions. The Console's cellOf does the same.
func cellQuotient(distance, size float64) float64 {
	q := distance / size
	if whole := math.Round(q); math.Abs(q-whole) <= 1e-9*math.Max(1, math.Abs(whole)) {
		return whole
	}
	return q
}

// cellIndex is the row or column of a value inside [lower, upper). A value just below the upper
// bound stays in the last one.
func cellIndex(value, lower, upper, size float64) int {
	last := math.Ceil(cellQuotient(upper-lower, size)) - 1
	return int(math.Min(math.Floor(cellQuotient(value-lower, size)), last))
}

// fixAt resolves the rows of one instant. They have a place only when each is usable
// and all name the same one: payload IDs say nothing about which of two places is right.
func (g DwellGrid) fixAt(fixes []LocationEvent) (geo.Local, bool) {
	place, ok := g.project(&fixes[0])
	for i := 1; ok && i < len(fixes); i++ {
		a, b := &fixes[0], &fixes[i]
		_, ok = g.project(b)
		ok = ok && a.Latitude == b.Latitude && a.Longitude == b.Longitude && (g.Band == nil || a.Elevation == b.Elevation)
	}
	return place, ok
}

func (g DwellGrid) project(f *LocationEvent) (geo.Local, bool) {
	if !f.Latitude.Valid || !f.Longitude.Valid || (g.Band != nil && !f.Elevation.Valid) {
		return geo.Local{}, false
	}
	p := geo.Position{Lat: f.Latitude.Float64, Lon: f.Longitude.Float64}
	if p.Validate() != nil {
		return geo.Local{}, false
	}
	h := g.Frame.OriginElevation
	if f.Elevation.Valid {
		h = f.Elevation.Float64
		if math.IsNaN(h) || math.IsInf(h, 0) {
			return geo.Local{}, false
		}
	}
	return g.Frame.ToLocal(p.Lat, p.Lon, h), true
}

// Calculate measures one device over [start, end]. Supply every row in the
// window, ordered by occurred time then payload ID, including incomplete fixes.
// A pair needs two usable fixes. Only the earlier one determines membership.
// Rows of one instant count as one fix, unusable when they name different places.
func (g DwellGrid) Calculate(fixes []LocationEvent, start, end time.Time) (DwellResult, error) {
	if err := g.validate(); err != nil {
		return DwellResult{}, err
	}
	start, end = start.UTC(), end.UTC()
	span := end.Sub(start)
	if span < 0 || !start.Add(span).Equal(end) {
		return DwellResult{}, errors.New("invalid dwell window")
	}
	result := DwellResult{Cells: make(map[DwellCell]time.Duration)}
	result.Excluded.Unsupported = span
	previous := start
	var earlier geo.Local
	var valid bool
	for i, next := 0, 0; i < len(fixes); i = next {
		at := fixes[i].OccurredTime.UTC()
		if at.Before(previous) || at.After(end) {
			return DwellResult{}, errors.New("dwell fixes must be ordered within the window")
		}
		for next = i + 1; next < len(fixes) && fixes[next].OccurredTime.Equal(at); next++ {
		}
		point, ok := g.fixAt(fixes[i:next])
		if i > 0 {
			dt := at.Sub(previous)
			result.Excluded.Unsupported -= dt
			switch {
			case dt > maxDwellGap:
				result.Excluded.LongGap += dt
			case !valid || !ok:
				result.Excluded.InvalidFix += dt
			case !(earlier.X >= g.MinX && earlier.X < g.MaxX && earlier.Y >= g.MinY && earlier.Y < g.MaxY): // NaN is outside
				result.Excluded.OutsideXY += dt
			case g.Band != nil && !(earlier.Z >= g.Band.MinZ && earlier.Z <= g.Band.MaxZ):
				result.Excluded.OutsideZ += dt
			default:
				cell := DwellCell{
					cellIndex(earlier.X, g.MinX, g.MaxX, g.CellSize),
					cellIndex(earlier.Y, g.MinY, g.MaxY, g.CellSize),
				}
				result.Cells[cell] += dt
				result.Credited += dt
			}
		}
		previous, earlier, valid = at, point, ok
	}
	if span > 0 {
		result.Coverage = float64(result.Credited) / float64(span)
	}
	return result, nil
}
