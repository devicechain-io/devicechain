// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
)

// Positive flow runs from From to To. Only the intermediate bends are stored.
type planPipe struct {
	Key      string           `json:"key"`
	Label    string           `json:"label"`
	FloorKey string           `json:"floorKey"`
	Diameter float64          `json:"diameter"`
	From     pipeEnd          `json:"from"`
	To       pipeEnd          `json:"to"`
	Bends    [][3]float64     `json:"bends"`
	Binding  EquipmentBinding `json:"binding"`
}

type pipeEnd struct {
	EquipmentKey string `json:"equipmentKey"`
	Port         string `json:"port"`
}

// Mirror in the editor and both views. Offsets from base centre are fractions
// of width (+x right), depth (+y forward) and height (+z up). At zero yaw
// in and out are the rear and front face centres, except tanks fill at the top.
var equipmentPorts = map[string]map[string][3]float64{
	"pump":  {"in": {0, -0.5, 0.5}, "out": {0, 0.5, 0.5}},
	"fan":   {"in": {0, -0.5, 0.5}, "out": {0, 0.5, 0.5}},
	"valve": {"in": {0, -0.5, 0.5}, "out": {0, 0.5, 0.5}},
	"tank":  {"in": {0, 0, 1}, "out": {0, 0.5, 0.5}},
}

func (end pipeEnd) point(bodies map[string]*planEquipment, floorKey string) ([3]float64, error) {
	e := bodies[end.EquipmentKey]
	if e == nil || e.FloorKey != floorKey {
		return [3]float64{}, errors.New("missing equipment on pipe floor")
	}
	offset, ok := equipmentPorts[e.Kind][end.Port]
	if !ok {
		return [3]float64{}, fmt.Errorf("unknown port on %s", e.Key)
	}
	// Turn converts into body axes. Invert it to rotate back into floor axes.
	x, y := geo.Turn(offset[0]*e.Size[0], offset[1]*e.Size[1], -e.YawDegrees)
	return [3]float64{e.Base[0] + x, e.Base[1] + y, e.Base[2] + offset[2]*e.Size[2]}, nil
}

func (p *buildingPlan) validatePipes(bodies map[string]*planEquipment) error {
	if len(p.Pipes) > 100 {
		return errors.New("more than 100 pipes")
	}
	segments := 0
	for i := range p.Pipes {
		pipe := &p.Pipes[i]
		if core.ValidateToken(pipe.Key) != nil {
			return fmt.Errorf("invalid pipe key at index %d", i)
		}
		if _, exists := bodies[pipe.Key]; exists {
			return fmt.Errorf("duplicate pipe key %s", pipe.Key)
		}
		bodies[pipe.Key] = nil // Reserve the key without making it a valid endpoint.
		segments += len(pipe.Bends) + 1
		if segments > 1000 {
			return errors.New("more than 1000 pipe segments")
		}
		if err := pipe.validate(p.floor(pipe.FloorKey), bodies); err != nil {
			return fmt.Errorf("pipe %s: %w", pipe.Key, err)
		}
	}
	return nil
}

func (p *planPipe) validate(floor *planFloor, bodies map[string]*planEquipment) error {
	p.Diameter = roundToScale(p.Diameter, 3)
	if !planLabel(&p.Label, 128) || p.Diameter < 0.01 || p.Diameter > 1 {
		return errors.New("invalid label or diameter")
	}
	if len(p.Bends) > 14 {
		return errors.New("more than 14 bends")
	}
	if p.From.EquipmentKey == p.To.EquipmentKey {
		return errors.New("pipe requires distinct equipment")
	}
	from, err := p.From.point(bodies, p.FloorKey)
	if err != nil {
		return err
	}
	to, err := p.To.point(bodies, p.FloorKey)
	if err != nil {
		return err
	}
	// Both endpoints resolve to validated equipment, so the floor exists.
	points := make([][3]float64, len(p.Bends)+2)
	points[0], points[len(points)-1] = from, to
	copy(points[1:], p.Bends)
	for i := range points {
		point := &points[i]
		for j := range point {
			point[j] = roundToScale(point[j], 3)
		}
		if point[2] < 0 || point[2] > floor.Height || !floor.Backdrop.containsPoint(planPoint(point[:2])) {
			return errors.New("point outside floor")
		}
		if i > 0 && *point == points[i-1] {
			return errors.New("segment has zero length")
		}
	}
	copy(p.Bends, points[1:])
	return p.Binding.validate("pipe")
}
