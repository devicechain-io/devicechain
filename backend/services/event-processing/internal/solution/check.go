// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"math"

	"github.com/devicechain-io/dc-microservice/calcfield"
)

// sides returns the closest useful value on each side of the alarm's limit: one that must stay
// quiet and one that must raise.
func sides(a Alarm, dataType string) (quiet, alarm float64) {
	limit := *a.Threshold
	if a.Op == "eq" {
		return 1 - limit, limit
	}
	step, tidy := 0.1, round
	switch size := math.Abs(limit); {
	case dataType == "INT":
		step, tidy = 1, func(v float64) float64 { return v } // Whole numbers have no noise, and every digit counts.
	case size >= 1e4:
		step = size / 1e4
	case size > 0 && size < 1:
		step = size / 10
	}
	beside := func(v float64) float64 {
		if v = tidy(v); dataType != "INT" && math.Abs(v) >= calcfield.StoredMagnitude {
			v = (limit + math.Copysign(calcfield.StoredMagnitude, v)) / 2 // Still a value a device can send.
		}
		return v
	}
	switch a.Op {
	case "gt":
		return limit, beside(limit + step)
	case "ge":
		return beside(limit - step), limit
	case "lt":
		return limit, beside(limit - step)
	default: // le
		return beside(limit + step), limit
	}
}

// round drops binary noise from a displayed value: 5 + 0.1, not 5.1000000000000005.
func round(v float64) float64 {
	if v == 0 {
		return 0
	}
	scale := math.Pow(10, 9-math.Ceil(math.Log10(math.Abs(v))))
	if r := math.Round(v*scale) / scale; !math.IsInf(r, 0) && !math.IsNaN(r) {
		return r
	}
	return v
}
