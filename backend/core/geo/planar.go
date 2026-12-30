// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
)

// At 10 km each difference is at most 20,000,000 mm. A determinant
// is bounded by 8e14 and even 64 of them sum to at most 5.12e16 in int64.
type mmPoint struct{ x, y int64 }

type planPoint [2]float64

// Plans round the shortest decimal spelling to three places, half away
// from zero, before converting to millimetres. Binary scaling alone can
// move a decimal tie just below the halfway mark.
func millimetres(x float64) int64 {
	// Published plans already lie on the grid.
	if mm := math.Round(x * 1000); mm/1000 == x {
		return int64(mm)
	}
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(x, 'f', -1, 64))
	r.Mul(r, big.NewRat(1000, 1))
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Abs(rem).Lsh(rem, 1).Cmp(r.Denom()) >= 0 {
		return q.Int64() + int64(r.Sign())
	}
	return q.Int64()
}

func (p planPoint) mm(round func(float64) int64) (mmPoint, bool) {
	// Bound both inputs before conversion, then check reach on the rounded plan.
	if !(math.Abs(p[0]) <= MaxBoxDistanceM+0.001 && math.Abs(p[1]) <= MaxBoxDistanceM+0.001) {
		return mmPoint{}, false
	}
	q := mmPoint{round(p[0]), round(p[1])}
	return q, q.x*q.x+q.y*q.y <= (MaxBoxDistanceM*1000)*(MaxBoxDistanceM*1000)
}

// PlanarSide returns twice the signed triangle area on the local millimetre
// grid. For points within MaxBoxDistanceM, positive places p left of a→b.
func PlanarSide(a, b, p [2]int64) int64 {
	return side(mmPoint{a[0], a[1]}, mmPoint{b[0], b[1]}, mmPoint{p[0], p[1]})
}

func side(a, b, p mmPoint) int64 {
	return (b.x-a.x)*(p.y-a.y) - (b.y-a.y)*(p.x-a.x)
}

func between(a, b, p mmPoint) bool {
	return min(a.x, b.x) <= p.x && p.x <= max(a.x, b.x) && min(a.y, b.y) <= p.y && p.y <= max(a.y, b.y)
}

func intersects(a, b, c, d mmPoint) bool {
	u, v, w, z := side(a, b, c), side(a, b, d), side(c, d, a), side(c, d, b)
	return u == 0 && between(a, b, c) || v == 0 && between(a, b, d) ||
		w == 0 && between(c, d, a) || z == 0 && between(c, d, b) ||
		cmp.Compare(u, 0)*cmp.Compare(v, 0) < 0 && cmp.Compare(w, 0)*cmp.Compare(z, 0) < 0
}

// PlanarRing is a simple polygon in local metres, stored on the millimetre grid.
type PlanarRing struct {
	corners   []mmPoint
	clockwise bool
}

// NewPlanarRing accepts 3 to 64 XY corners in either winding. The last edge
// returns to the first corner, so callers supply each corner just once.
func NewPlanarRing(corners [][2]float64) (PlanarRing, error) {
	n := len(corners)
	if n < 3 || n > 64 {
		return PlanarRing{}, errors.New("a planar ring needs 3 to 64 corners")
	}
	ring := make([]mmPoint, n)
	for i, p := range corners {
		q, ok := planPoint(p).mm(millimetres)
		if !ok {
			return PlanarRing{}, fmt.Errorf("corner %d must be within %d metres of the frame origin", i, MaxBoxDistanceM)
		}
		ring[i] = q
	}
	var area int64
	for j, a := range ring {
		next := (j + 1) % n
		end := ring[next]
		area += side(mmPoint{}, a, end)
		for k, c := range ring[:j] {
			d := ring[k+1]
			if a == c || (k+1 != j && next != k && intersects(a, end, c, d)) {
				return PlanarRing{}, errors.New("planar ring repeats a corner or crosses itself")
			}
		}
		prev := ring[(j+n-1)%n]
		if side(prev, a, end) == 0 && !between(prev, end, a) {
			return PlanarRing{}, errors.New("planar ring doubles back")
		}
	}
	if area == 0 {
		return PlanarRing{}, errors.New("planar ring has zero area")
	}
	return PlanarRing{corners: ring, clockwise: area < 0}, nil
}

// EdgesMM yields millimetre edges with the interior on the left, so
// a scan can distinguish entry from exit for either winding.
func (r PlanarRing) EdgesMM(yield func(a, b [2]int64) bool) {
	for i, a := range r.corners {
		b := r.corners[(i+1)%len(r.corners)]
		if r.clockwise {
			a, b = b, a
		}
		if !yield([2]int64{a.x, a.y}, [2]int64{b.x, b.y}) {
			return
		}
	}
}

// Contains includes walls and corners. Count a ray through a vertex just
// once by taking the lower end of each edge and omitting the top.
func (r PlanarRing) Contains(x, y float64) bool {
	// Fixes are computed floats. Only authored corners need decimal tie handling.
	p, ok := planPoint{x, y}.mm(func(m float64) int64 { return int64(math.Round(m * 1000)) })
	if !ok || len(r.corners) < 3 {
		return false
	}
	inside := false
	a := r.corners[len(r.corners)-1]
	for _, b := range r.corners {
		s := side(a, b, p)
		if s == 0 && between(a, b, p) {
			return true
		}
		if (a.y > p.y) != (b.y > p.y) && (s > 0) == (b.y > a.y) {
			inside = !inside
		}
		a = b
	}
	return inside
}

// Prism extends one planar ring vertically between two local heights in metres.
type Prism struct {
	frame      Frame
	base       PlanarRing
	minZ, maxZ float64
}

// NewPrism requires a validated footprint and a positive height.
func NewPrism(frame Frame, base PlanarRing, minZ, maxZ float64) (*Prism, error) {
	if err := frame.Validate(); err != nil {
		return nil, err
	}
	if len(base.corners) == 0 {
		return nil, errors.New("a prism needs a planar ring")
	}
	if !(-MaxBoxDistanceM <= minZ && minZ < maxZ && maxZ <= MaxBoxDistanceM) {
		return nil, fmt.Errorf("a prism needs increasing heights within %d metres of the frame origin", MaxBoxDistanceM)
	}
	return &Prism{frame: frame, base: base, minZ: minZ, maxZ: maxZ}, nil
}

// ContainsPoint includes both height limits and the walls in the prism's frame.
func (p *Prism) ContainsPoint(q Local) bool {
	return p.minZ <= q.Z && q.Z <= p.maxZ && p.base.Contains(q.X, q.Y)
}

// Contains places a complete geodetic fix in the prism's frame.
func (p *Prism) Contains(lat, lon, elevation float64) bool {
	return p.ContainsPoint(p.frame.ToLocal(lat, lon, elevation))
}
