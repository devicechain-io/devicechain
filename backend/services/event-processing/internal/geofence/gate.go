// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	"github.com/devicechain-io/dc-microservice/geo"
)

// ErrNotAGate is returned when a gate crossing names a fence that is not a box.
var ErrNotAGate = errors.New("a gate must be a geofence that is a box in a local frame")

// GateView is one position as a gate sees it.
type GateView struct {
	// Gate identifies the box's exact placement and size: two boxes that differ in either differ here.
	Gate string
	// Depth is the metres past the centre plane, along the box's heading.
	Depth float64
	// Side and Up are the offsets from the centre, 1 being the edge of the opening.
	Side, Up float64
}

// Gate gives the position as the named gate sees it. The errors are those of Contains, plus
// ErrNotAGate. A position with no height has no view: there is no telling it from one overhead.
func (fs *FenceSet) Gate(token string, p Position) (GateView, error) {
	f, err := fs.usable(token)
	if err != nil {
		return GateView{}, err
	}
	b, ok := f.geom.(*box)
	if !ok {
		return GateView{}, fmt.Errorf("%w: %q is a %s", ErrNotAGate, token, f.kind)
	}
	if !p.valid() {
		return GateView{}, errNotFinite
	}
	if !p.hasHeight() {
		return GateView{}, ErrNoHeight
	}
	ahead, right, up := b.Relative(p.Lat, p.Lon, p.Elevation)
	// The conversion leaves noise of up to 1.5e-9 m on a position that climbs on the centre plane. Any other
	// depth stays as it is: rounding it would move where a path almost along the plane goes through.
	if math.Abs(ahead) < 1e-8 {
		ahead = 0
	}
	return GateView{Gate: b.id, Depth: ahead, Side: right / (b.Width / 2), Up: up / (b.Height / 2)}, nil
}

func boxID(b geo.Box) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%v", b))
	return hex.EncodeToString(sum[:8])
}
