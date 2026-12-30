// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

const (
	KindPrism3D    = "PRISM_3D"
	KindCorridor3D = "CORRIDOR_3D"
)

// ZoneDocument holds the validated local shape and its frozen placement.
// Geometry is a derived map overlay. Containment and budgets use only Zone.
type ZoneDocument struct {
	Kind     string          `json:"kind"`
	Geometry json.RawMessage `json:"geometry"`
	Zone     localZone       `json:"zone"`

	Frame  Frame            `json:"-"`
	Inside func(Local) bool `json:"-"`
}

// Points are unclosed XY corners or ordered XYZ waypoints in local metres.
type localZone struct {
	Frame  BoxFrameDocument `json:"frame"`
	Points [][]*Decimal     `json:"points"`
	MinZ   *Decimal         `json:"minZ,omitempty"`
	MaxZ   *Decimal         `json:"maxZ,omitempty"`
	Radius *Decimal         `json:"radius,omitempty"`
}

// Positions includes the repeated closing position charged to a prism.
func (d *ZoneDocument) Positions() int {
	n := len(d.Zone.Points)
	if d.Kind == KindPrism3D {
		n++
	}
	return n
}

// DecodeZone reads a snapshot when current is nil. For authoring, supply the
// locked tenant frame. Only its numbers can enter the canonical document.
func DecodeZone(raw []byte, current *BoxFrameDocument) (*ZoneDocument, error) {
	var doc ZoneDocument
	var body, frame json.RawMessage
	if !json.Valid(raw) {
		return nil, errors.New("invalid zone JSON")
	}
	if err := zoneObject(raw, map[string]any{
		"kind": &doc.Kind, "geometry": &doc.Geometry, "zone": &body,
	}); err != nil {
		return nil, err
	}
	d := &doc.Zone
	fields := map[string]any{"frame": &frame, "points": &d.Points}
	switch doc.Kind {
	case KindPrism3D:
		fields["minZ"], fields["maxZ"] = &d.MinZ, &d.MaxZ
	case KindCorridor3D:
		fields["radius"] = &d.Radius
	default:
		return nil, errors.New("unknown zone kind")
	}
	if err := zoneObject(body, fields); err != nil {
		return nil, err
	}
	f := &d.Frame
	if err := zoneObject(frame, map[string]any{
		"token": &f.Token, "revision": &f.Revision,
		"latitude": &f.Latitude, "longitude": &f.Longitude,
		"elevationMeters": &f.ElevationMeters, "yawDegrees": &f.YawDegrees,
	}); err != nil {
		return nil, err
	}
	if f.Token == "" || f.Revision < 1 {
		return nil, errors.New("a zone needs a frozen frame revision")
	}
	if current != nil {
		if f.Token != current.Token || f.Revision != current.Revision {
			return nil, errors.New("the zone names a different frame or revision")
		}
		d.Frame = *current
	}
	placement, err := d.Frame.Placement()
	if err != nil {
		return nil, err
	}
	doc.Frame = placement
	if doc.Kind == KindPrism3D {
		if d.MinZ == nil || d.MaxZ == nil {
			return nil, errors.New("a prism needs both height limits")
		}
		corners := make([][2]float64, len(d.Points))
		for i, p := range d.Points {
			if len(p) != 2 || slices.Contains(p, nil) {
				return nil, errors.New("a prism corner needs X and Y")
			}
			corners[i] = [2]float64{float64(*p[0]), float64(*p[1])}
		}
		base, err := NewPlanarRing(corners)
		if err != nil {
			return nil, err
		}
		prism, err := NewPrism(placement, base, float64(*d.MinZ), float64(*d.MaxZ))
		if err != nil {
			return nil, err
		}
		doc.Inside = prism.ContainsPoint
		return &doc, nil
	}
	if d.Radius == nil {
		return nil, errors.New("a corridor needs a radius")
	}
	line := make([]Local, len(d.Points))
	for i, p := range d.Points {
		if len(p) != 3 || slices.Contains(p, nil) {
			return nil, errors.New("a corridor waypoint needs X, Y and Z")
		}
		line[i] = Local{X: float64(*p[0]), Y: float64(*p[1]), Z: float64(*p[2])}
	}
	corridor, err := NewCorridor(line, float64(*d.Radius))
	if err != nil {
		return nil, err
	}
	doc.Inside = corridor.ContainsPoint
	return &doc, nil
}

// zoneObject consumes one already syntax-checked object. Struct decoding
// accepts case aliases and repeated keys, including a second frame revision.
func zoneObject(raw []byte, fields map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return errors.New("expected a zone object")
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name := key.(string)
		dst, ok := fields[name]
		if !ok {
			return fmt.Errorf("unknown or repeated zone field %q", name)
		}
		delete(fields, name)
		if err := dec.Decode(dst); err != nil {
			return err
		}
	}
	return nil
}
