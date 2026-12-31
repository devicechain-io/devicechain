// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package roomindex freezes the millimetre projection used by publication
// and migration 20270701000003. Inputs are published, millimetre-rounded rings.
package roomindex

import (
	"encoding/json"
	"errors"
	"math"
)

func Millimetres(p [2]float64) [2]int64 {
	return [2]int64{int64(math.Round(p[0] * 1000)), int64(math.Round(p[1] * 1000))}
}

// Local preserves vertex order. Subtract the private origin from a placement
// in millimetres to put it in the same coordinate system as the outline.
func Local[P ~[2]float64](polygon []P) (origin [2]int64, outline []byte, err error) {
	if len(polygon) < 3 {
		return origin, nil, errors.New("missing room polygon")
	}
	origin = Millimetres(polygon[0])
	ring := make([][2]int64, len(polygon))
	for i, p := range polygon {
		ring[i] = Millimetres(p)
		origin[0] = min(origin[0], ring[i][0])
		origin[1] = min(origin[1], ring[i][1])
	}
	for i := range ring {
		ring[i][0] -= origin[0]
		ring[i][1] -= origin[1]
	}
	outline, err = json.Marshal(ring)
	return origin, outline, err
}
