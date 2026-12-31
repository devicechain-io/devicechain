// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/core"
)

// Base is the floor-local bottom centre in metres. Size is width, depth,
// height before rotation clockwise from +y. Only the anchor must be in-room.
type planEquipment struct {
	Key        string           `json:"key"`
	Label      string           `json:"label"`
	Kind       string           `json:"kind"`
	FloorKey   string           `json:"floorKey"`
	RoomKey    string           `json:"roomKey"`
	Base       [3]float64       `json:"base"`
	YawDegrees float64          `json:"yawDegrees"`
	Size       [3]float64       `json:"size"`
	Binding    EquipmentBinding `json:"binding"`
}

// EquipmentBinding holds the shared reading settings for equipment and pipes.
type EquipmentBinding struct {
	Device            *planReference       `json:"device,omitempty"`
	MetricKey         string               `json:"metricKey"`
	OnAt              *float64             `json:"onAt,omitempty"`
	Thresholds        []equipmentThreshold `json:"thresholds"`
	StaleAfterSeconds int                  `json:"staleAfterSeconds"`
	Min               *float64             `json:"min,omitempty"`
	Max               *float64             `json:"max,omitempty"`
}

type equipmentThreshold struct {
	Value float64 `json:"value"`
	Level string  `json:"level"`
}

func (p *buildingPlan) validateEquipment() error {
	if len(p.Equipment) > 200 {
		return errors.New("more than 200 equipment bodies")
	}
	bodies := make(map[string]*planEquipment)
	for i := range p.Equipment {
		e := &p.Equipment[i]
		if core.ValidateToken(e.Key) != nil {
			return fmt.Errorf("invalid equipment key at index %d", i)
		}
		if bodies[e.Key] != nil {
			return fmt.Errorf("duplicate equipment key %s", e.Key)
		}
		bodies[e.Key] = e
		if err := e.validate(p.floor(e.FloorKey)); err != nil {
			return fmt.Errorf("equipment %s: %w", e.Key, err)
		}
	}
	return p.validatePipes(bodies)
}

func (e *planEquipment) validate(floor *planFloor) error {
	if equipmentPorts[e.Kind] == nil {
		return errors.New("unknown kind")
	}
	if !planLabel(&e.Label, 128) || e.YawDegrees < 0 || e.YawDegrees >= 360 {
		return errors.New("invalid label or yaw")
	}
	for i := range e.Size {
		e.Base[i] = roundToScale(e.Base[i], 3)
		e.Size[i] = roundToScale(e.Size[i], 3)
		if e.Size[i] < 0.1 || e.Size[i] > 10 {
			return errors.New("size outside 0.1 to 10 metres")
		}
	}
	if floor == nil || e.Base[2] < 0 || roundToScale(e.Base[2]+e.Size[2], 3) > floor.Height {
		return errors.New("invalid floor or height")
	}
	for _, room := range floor.Rooms {
		if room.Key == e.RoomKey && room.contains(e.Base[0], e.Base[1]) {
			return e.Binding.validate(e.Kind)
		}
	}
	return errors.New("base outside named room")
}

// JSON decoding into float64 rejects non-finite numbers. Preserve metric
// spelling for exact lookup. Identity and numeric type need the device store.
// Equipment placed before its device is chosen has no metric key or tank scale yet.
func (b *EquipmentBinding) validate(kind string) error {
	if b.Device != nil && (!validPlanID(b.Device.ID) || core.ValidateToken(b.Device.Token) != nil) ||
		b.Device != nil && strings.TrimSpace(b.MetricKey) == "" || strings.ContainsRune(b.MetricKey, 0) || utf8.RuneCountInString(b.MetricKey) > 128 {
		return errors.New("invalid device or metric key")
	}
	if b.StaleAfterSeconds < 60 || b.StaleAfterSeconds > 86400 {
		return errors.New("invalid staleAfterSeconds")
	}
	if b.OnAt == nil {
		b.OnAt = new(1.0)
	}
	if kind == "tank" {
		unscaled := b.Device == nil && b.Min == nil && b.Max == nil
		if !unscaled && (b.Min == nil || b.Max == nil || *b.Min >= *b.Max) {
			return errors.New("tank requires min < max")
		}
	} else if b.Min != nil || b.Max != nil {
		return errors.New("only tanks support min and max")
	}
	if len(b.Thresholds) > 8 {
		return errors.New("more than eight thresholds")
	}
	for i, band := range b.Thresholds {
		if i > 0 && band.Value <= b.Thresholds[i-1].Value {
			return errors.New("thresholds must strictly increase")
		}
		switch band.Level {
		case "normal", "warning", "minor", "major", "critical":
		default:
			return errors.New("unknown threshold level")
		}
	}
	return nil
}
