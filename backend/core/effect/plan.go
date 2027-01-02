// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package effect

import (
	"bytes"
	"encoding/json"
	"reflect"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/intent"
)

const PlanVersion = 1
const ErrPlan Code = "INVALID_EFFECT_PLAN"

// Binding pins a logical device and its publication. A nil generation is
// unknown. Only a proven original unit may carry an explicit zero.
type Binding struct {
	DeviceID   uint64  `json:"deviceId"`
	Generation *uint64 `json:"generation"`
	ProfileID  uint64  `json:"profileId"`
	Version    int32   `json:"version"`
}

func (b Binding) valid() bool {
	return deviceidentity.ValidateID(b.DeviceID) == nil && deviceidentity.ValidateID(b.ProfileID) == nil &&
		b.Version > 0 && (b.Generation == nil || *b.Generation == 0 || deviceidentity.ValidateID(*b.Generation) == nil)
}

// Plan is the command admission record. Epoch zero means the first known
// tenant incarnation. The metric belongs to the sensor's frozen publication.
type Plan struct {
	Format     int        `json:"format"`
	Tenant     string     `json:"tenant"`
	Epoch      time.Time  `json:"epoch"`
	Definition Definition `json:"definition"`
	Target     Binding    `json:"target"`
	Sensor     Binding    `json:"sensor"`
	MetricID   uint64     `json:"metricId"`
	DataType   string     `json:"dataType"`
}

// Encode returns canonical bytes suitable for carrying unchanged across retries.
func (p Plan) Encode() ([]byte, error) {
	d := p.Definition
	if p.Format != PlanVersion || core.ValidateToken(p.Tenant) != nil || !p.Target.valid() || !p.Sensor.valid() ||
		deviceidentity.ValidateID(p.MetricID) != nil || !utf8.ValidString(d.Metric) || !utf8.ValidString(d.Unit) {
		return nil, ErrPlan
	}
	if err := d.Validate(map[string]Metric{d.Metric: {DataType: p.DataType, Unit: d.Unit}}, Command); err != nil {
		return nil, err
	}
	if d.Sensor != Self {
		id, err := deviceidentity.ParseID(d.Sensor)
		if err != nil || id != p.Sensor.DeviceID {
			return nil, ErrSensor
		}
	}
	if (d.Sensor == Self || p.Target.DeviceID == p.Sensor.DeviceID) && !reflect.DeepEqual(p.Target, p.Sensor) {
		return nil, ErrSensor
	}
	p.Epoch = p.Epoch.UTC()
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, ErrJSON
	}
	if len(raw) > intent.MaxSpecBytes {
		return nil, ErrSize
	}
	return raw, nil
}

// DecodePlan accepts only the exact canonical encoding. Round-tripping also
// rejects aliases, duplicate or missing fields, unknown fields and null IDs.
func DecodePlan(raw []byte) (Plan, error) {
	if len(raw) > intent.MaxSpecBytes {
		return Plan{}, ErrSize
	}
	var p Plan
	if json.Unmarshal(raw, &p) != nil {
		return Plan{}, ErrJSON
	}
	canonical, err := p.Encode()
	if err != nil || !bytes.Equal(raw, canonical) {
		return Plan{}, ErrPlan
	}
	return p, nil
}
