// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package fleetseries calculates historical fleet statistics from a verified roster
// and raw measurements. The caller supplies a single tenant snapshot.
package fleetseries

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/limit"
)

const (
	MaxMembers      = 1_000
	MaxPoints       = 120
	MaxMemberPoints = 120_000
	MaxReadings     = 250_000
	MaxAge          = 15 * time.Minute
	MaxHistory      = 24 * time.Hour
)

// Grid specifies closed UTC endpoints for (From, To]. Both bounds must
// align to Interval from the Unix epoch. The caller verifies retention
// and that To has closed against the snapshot clock.
type Grid struct {
	From, To         time.Time
	Interval, MaxAge time.Duration
	Name, Unit       string
}

// Reading carries the verified registry ID and the payload row's own time.
// Value is nil for a missing numeric value or a text payload.
type Reading struct {
	DeviceID  uint64
	Occurred  time.Time
	PayloadID []byte
	Name      string
	Unit      string
	DataType  string
	Value     *float64
}

type Statistics struct {
	Sum, Average, Min, Max float64
}

// Count is the number of contributing devices. Stats is nil at count zero.
// Expected zero identifies an empty group, distinct from a gap in its history.
type Point struct {
	At                              time.Time
	Expected, Count, Stale, Missing int
	Partial                         bool
	Stats                           *Statistics
}

// Validate checks work bounds before a scan. The scan must cover
// [From + Interval - MaxAge, To], including the first expiry boundary.
func (g Grid) Validate(members int) error {
	if members > MaxMembers {
		return limit.Exceeded("members", members, MaxMembers)
	}
	if members < 0 || strings.TrimSpace(g.Name) == "" || strings.TrimSpace(g.Unit) == "" {
		return errors.New("invalid roster size, measurement name or unit")
	}
	if g.MaxAge <= 0 || g.MaxAge > MaxAge {
		return errors.New("maximum age must be positive and at most 15 minutes")
	}
	from, to := g.From.UTC(), g.To.UTC()
	span := to.Sub(from)
	if span <= 0 || span > MaxHistory || g.Interval <= 0 || g.Interval > span {
		return errors.New("invalid fleet history range or interval")
	}
	// Compare offsets within a tick without converting absolute dates to nanoseconds.
	epoch := time.Unix(0, 0).UTC()
	if from.Sub(from.Truncate(g.Interval)) != epoch.Sub(epoch.Truncate(g.Interval)) || span%g.Interval != 0 {
		return errors.New("unaligned fleet history range")
	}
	points := span / g.Interval
	if points > MaxPoints {
		return limit.Exceeded("points", int(points), MaxPoints)
	}
	if work := members * int(points); work > MaxMemberPoints {
		return limit.Exceeded("member-points", work, MaxMemberPoints)
	}
	return nil
}

// ValidateNumber checks the stored payload before either historical reduction.
func (r Reading) ValidateNumber() error {
	if len(r.PayloadID) == 0 || r.Occurred.IsZero() {
		return errors.New("unverified reading identity")
	}
	if r.DataType != "INT" && r.DataType != "DOUBLE" {
		return errors.New("incompatible measurement type")
	}
	if r.Value == nil || math.IsNaN(*r.Value) || math.IsInf(*r.Value, 0) {
		return errors.New("expected a finite reading")
	}
	return nil
}

// Calculate gives each member one vote at each endpoint, independent of
// sampling frequency. The candidate cap applies before filtering or replay.
func Calculate(members []uint64, readings []Reading, g Grid) ([]Point, error) {
	if err := g.Validate(len(members)); err != nil {
		return nil, err
	}
	if len(readings) > MaxReadings {
		return nil, limit.Exceeded("candidate readings", len(readings), MaxReadings)
	}
	ids := slices.Clone(members)
	slices.Sort(ids)
	byID := make(map[uint64][]*Reading, len(ids))
	for _, id := range ids {
		if err := deviceidentity.ValidateID(id); err != nil {
			return nil, err
		}
		if _, exists := byID[id]; exists {
			return nil, errors.New("duplicate roster member")
		}
		byID[id] = nil
	}

	first, last := g.From.UTC().Add(g.Interval), g.To.UTC()
	start := first.Add(-g.MaxAge)
	for i := range readings {
		r := &readings[i]
		if r.Occurred.UTC().Before(start) || r.Occurred.UTC().After(last) {
			continue
		}
		if _, ok := byID[r.DeviceID]; !ok || r.Name != g.Name || r.Unit != g.Unit {
			return nil, errors.New("unverified device, measurement name or unit")
		}
		if err := r.ValidateNumber(); err != nil {
			return nil, err
		}
		byID[r.DeviceID] = append(byID[r.DeviceID], r)
	}
	for _, rows := range byID {
		slices.SortFunc(rows, compare)
		for i := 1; i < len(rows); i++ {
			if compare(rows[i-1], rows[i]) == 0 && math.Float64bits(*rows[i-1].Value) != math.Float64bits(*rows[i].Value) {
				return nil, errors.New("conflicting values for one stored reading")
			}
		}
	}

	var points []Point
	for at := first; !at.After(last); at = at.Add(g.Interval) {
		p := Point{At: at, Expected: len(ids)}
		cutoff := at.Add(-g.MaxAge)
		// Keep the winner for the next endpoint, even after it expires.
		// Only the sorted registry IDs determine floating-point addition order.
		for _, id := range ids {
			rows := byID[id]
			for len(rows) > 1 && !rows[1].Occurred.After(at) {
				rows = rows[1:]
			}
			byID[id] = rows
			switch {
			case len(rows) == 0 || rows[0].Occurred.After(at):
				p.Missing++
			case !rows[0].Occurred.After(cutoff):
				p.Stale++
			default:
				p.add(*rows[0].Value)
			}
		}
		if p.Count > 0 {
			if math.IsInf(p.Stats.Sum, 0) || math.IsNaN(p.Stats.Sum) {
				return nil, errors.New("non-finite fleet sum")
			}
			p.Stats.Average = p.Stats.Sum / float64(p.Count)
		}
		p.Partial = p.Count < p.Expected
		points = append(points, p)
	}
	return points, nil
}

func compare(a, b *Reading) int {
	if order := a.Occurred.UTC().Compare(b.Occurred.UTC()); order != 0 {
		return order
	}
	return bytes.Compare(a.PayloadID, b.PayloadID)
}

func (p *Point) add(value float64) {
	if p.Count == 0 {
		p.Stats = &Statistics{Min: value, Max: value}
	}
	p.Count++
	p.Stats.Sum += value
	p.Stats.Min = min(p.Stats.Min, value)
	p.Stats.Max = max(p.Stats.Max, value)
}
