// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"github.com/devicechain-io/dc-device-management/model"
	gql "github.com/devicechain-io/dc-microservice/graphql"
)

type buildingEquipment struct {
	key, label, kind, floor, room string
	base                          *localPoint
	yaw                           float64
	size                          equipmentSize
	binding                       buildingBinding
}

type equipmentSize [3]float64

func (r *buildingPlan) Equipment() []*buildingEquipment { return r.equipment }
func (r *buildingEquipment) Key() string                { return r.key }
func (r *buildingEquipment) Label() string              { return r.label }
func (r *buildingEquipment) Kind() string               { return r.kind }
func (r *buildingEquipment) FloorKey() string           { return r.floor }
func (r *buildingEquipment) RoomKey() string            { return r.room }
func (r *buildingEquipment) Base() *localPoint          { return r.base }
func (r *buildingEquipment) YawDegrees() float64        { return r.yaw }
func (r *buildingEquipment) Size() *equipmentSize       { return &r.size }
func (r *buildingEquipment) Binding() *buildingBinding  { return &r.binding }
func (r *equipmentSize) Width() float64                 { return r[0] }
func (r *equipmentSize) Depth() float64                 { return r[1] }
func (r *equipmentSize) Height() float64                { return r[2] }

type buildingPipe struct {
	key, label, floor string
	diameter          float64
	from, to          *buildingPipeEnd
	bends             *[]*localPoint
	binding           buildingBinding
}

type buildingPipeEnd struct{ key, port string }

func (r *buildingPlan) Pipes() []*buildingPipe    { return r.pipes }
func (r *buildingPipe) Key() string               { return r.key }
func (r *buildingPipe) Label() string             { return r.label }
func (r *buildingPipe) FloorKey() string          { return r.floor }
func (r *buildingPipe) Diameter() float64         { return r.diameter }
func (r *buildingPipe) From() *buildingPipeEnd    { return r.from }
func (r *buildingPipe) To() *buildingPipeEnd      { return r.to }
func (r *buildingPipe) Bends() *[]*localPoint     { return r.bends }
func (r *buildingPipe) Binding() *buildingBinding { return &r.binding }
func (r *buildingPipeEnd) EquipmentKey() string   { return r.key }
func (r *buildingPipeEnd) Port() string           { return r.port }

type buildingBinding struct{ b model.EquipmentBinding }
type bindingDevice struct{ token string }
type buildingThreshold struct {
	value float64
	level string
}

func (r *buildingBinding) Device() *bindingDevice {
	if r.b.Device == nil {
		return nil
	}
	return &bindingDevice{r.b.Device.Token}
}

func (r *bindingDevice) Token() string       { return r.token }
func (r *buildingBinding) MetricKey() string { return r.b.MetricKey }
func (r *buildingBinding) OnAt() *float64    { return r.b.OnAt }
func (r *buildingBinding) Min() *float64     { return r.b.Min }
func (r *buildingBinding) Max() *float64     { return r.b.Max }
func (r *buildingThreshold) Value() float64  { return r.value }
func (r *buildingThreshold) Level() string   { return r.level }

func (r *buildingBinding) StaleAfterSeconds() (int32, error) {
	return gql.StoredInt32("staleAfterSeconds", r.b.StaleAfterSeconds)
}

func (r *buildingBinding) Thresholds() []*buildingThreshold {
	out := make([]*buildingThreshold, len(r.b.Thresholds))
	for i, band := range r.b.Thresholds {
		out[i] = &buildingThreshold{band.Value, band.Level}
	}
	return out
}

// Project once before field selection so aliases share the same position decision.
func (r *buildingPlan) addEquipment(live *model.PublishedBuildingPlan) {
	for _, e := range live.Equipment {
		body := &buildingEquipment{key: e.Key, label: e.Label, kind: e.Kind, floor: e.FloorKey, room: e.RoomKey,
			yaw: e.YawDegrees, size: e.Size, binding: buildingBinding{e.Binding}}
		if !r.withheld {
			body.base = &localPoint{e.Base[0], e.Base[1], e.Base[2]}
		}
		r.equipment = append(r.equipment, body)
	}
	for _, p := range live.Pipes {
		pipe := &buildingPipe{key: p.Key, label: p.Label, floor: p.FloorKey, diameter: p.Diameter,
			binding: buildingBinding{p.Binding}}
		if !r.withheld {
			pipe.from = &buildingPipeEnd{p.From.EquipmentKey, p.From.Port}
			pipe.to = &buildingPipeEnd{p.To.EquipmentKey, p.To.Port}
			bends := make([]*localPoint, len(p.Bends))
			for i, b := range p.Bends {
				bends[i] = &localPoint{b[0], b[1], b[2]}
			}
			pipe.bends = &bends
		}
		r.pipes = append(r.pipes, pipe)
	}
}
