// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCrossing(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	type fix struct {
		ms    int
		point GatePoint
	}
	at := func(ms int, depth, side, up float64) fix { return fix{ms, GatePoint{"g", depth, side, up}} }
	type found struct {
		ms        int
		direction Direction
	}
	for name, tc := range map[string]struct {
		direction Direction
		fixes     []fix
		want      []found
	}{
		"forward":                       {0, []fix{at(0, -1, 0, 0), at(100, 3, 0, 0)}, []found{{25, DirectionForward}}},
		"reverse":                       {0, []fix{at(0, 3, 0, 0), at(100, -1, 0, 0)}, []found{{75, DirectionReverse}}},
		"beside the opening":            {0, []fix{at(0, -1, 1.1, 0), at(100, 1, 1.1, 0)}, nil},
		"over the opening":              {0, []fix{at(0, -1, 0, 1.1), at(100, 1, 0, 1.1)}, nil},
		"through the edge":              {0, []fix{at(0, -1, 2, 0), at(100, 1, 0, 0)}, []found{{50, DirectionForward}}},
		"stops on the plane, goes on":   {0, []fix{at(0, -1, 0, 0), at(100, 0, 0, 0), at(200, 1, 0, 0)}, []found{{100, DirectionForward}}},
		"stops on the plane, goes back": {0, []fix{at(0, -1, 0, 0), at(100, 0, 0, 0), at(200, -1, 0, 0)}, []found{{100, DirectionForward}, {100, DirectionReverse}}},
		"there and back":                {0, []fix{at(0, -1, 0, 0), at(100, 1, 0, 0), at(200, -1, 0, 0), at(300, 1, 0, 0)}, []found{{50, DirectionForward}, {150, DirectionReverse}, {250, DirectionForward}}},
		"only one way counts":           {DirectionForward, []fix{at(0, -1, 0, 0), at(100, 1, 0, 0), at(200, -1, 0, 0)}, []found{{50, DirectionForward}}},
		"too far apart":                 {0, []fix{at(0, -1, 0, 0), at(301, 1, 0, 0)}, nil},
		"the gate moved":                {0, []fix{at(0, -1, 0, 0), {100, GatePoint{"h", 1, 0, 0}}, {200, GatePoint{"h", -1, 0, 0}}}, []found{{150, DirectionReverse}}},
		"out of order":                  {0, []fix{at(100, 1, 0, 0), at(0, -1, 0, 0)}, []found{{50, DirectionForward}}},
	} {
		t.Run(name, func(t *testing.T) {
			rule := Rule{ID: "r", Kind: Crossing, Gap: 300 * time.Millisecond, Direction: tc.direction}
			e := NewEngine([]Rule{rule}, time.Second)
			for i, f := range tc.fixes {
				when := base.Add(time.Duration(f.ms) * time.Millisecond)
				e.ProcessResolved(uint64(i+1), when, []Event{{Key: SeriesKey{"r", "d"}, Time: when, Match: true, Gate: &f.point}})
			}
			require.Empty(t, e.Drain(), "nothing is final yet")
			e.Advance(base.Add(time.Minute))
			var got []found
			raised := false
			var last time.Time
			for _, d := range e.Drain() {
				if d.Edge == EdgeResolved {
					require.True(t, raised)
					raised = false
					continue
				}
				require.False(t, raised, "every passage has a raised edge of its own")
				require.True(t, d.At.After(last), "every passage has an identity of its own")
				raised, last = true, d.At
				got = append(got, found{int(d.Crossing.At.Sub(base).Milliseconds()), d.Crossing.Direction})
			}
			require.Equal(t, tc.want, got)
		})
	}
}
