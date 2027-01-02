// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package effect defines the expectedEffect of a command or commissioning check.
//
// Pattern-exempt: the expectedEffect schema and its profile qualification.
package effect

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/intent"
)

// Code is a stable refusal independent of the submitted text.
type Code string

func (c Code) Error() string { return string(c) }

const (
	ErrSize       Code = "EFFECT_TOO_LARGE"
	ErrJSON       Code = "INVALID_EFFECT_JSON"
	ErrMetric     Code = "UNKNOWN_METRIC"
	ErrCalculated Code = "CALCULATED_METRIC"
	ErrType       Code = "NON_NUMERIC_METRIC"
	ErrUnit       Code = "INVALID_UNIT"
	ErrTarget     Code = "INVALID_TARGET"
	ErrChange     Code = "INVALID_CHANGE"
	ErrBand       Code = "INVALID_BAND"
	ErrBaseline   Code = "INVALID_BASELINE_AGE"
	ErrInterval   Code = "INVALID_REPORTING_INTERVAL"
	ErrDeadline   Code = "INVALID_DEADLINE"
	ErrSensor     Code = "INVALID_SENSOR"
	ErrNeighbours Code = "INVALID_NEIGHBOURS"
	ErrUse        Code = "INVALID_EFFECT_USE"
)

// Use comes from the operation being validated, never from the definition.
type Use string

const (
	Command       Use = "COMMAND"
	Commissioning Use = "COMMISSIONING"
	Self              = "SELF"
	MaxSeconds        = 15 * 60
)

// Metric projects a single profile version's declaration. Calculated records
// expression presence, even if the formula text happens to be empty.
type Metric struct {
	DataType   string
	Unit       string
	Calculated bool
}

// Definition names one measured quantity. Sensor is SELF or one decimal device
// ID. Admission must resolve identities and pin the versions of all witnesses.
type Definition struct {
	Metric             string      `json:"metric"`
	Unit               string      `json:"unit"`
	Sensor             string      `json:"sensor"`
	Change             *Change     `json:"change,omitempty"`
	Band               *Band       `json:"band,omitempty"`
	BaselineAgeSeconds int         `json:"baselineAgeSeconds"`
	IntervalSeconds    int         `json:"intervalSeconds"`
	DeadlineSeconds    int         `json:"deadlineSeconds"`
	Neighbours         []Neighbour `json:"neighbours,omitzero"`
}

type Change struct {
	Direction string  `json:"direction"`
	Minimum   float64 `json:"minimum"`
}

type Band struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// Neighbour limits absolute movement in the same metric and unit.
type Neighbour struct {
	Sensor    string  `json:"sensor"`
	MaxChange float64 `json:"maxChange"`
}

// Decode checks the submitted byte count before parsing. Validate separately
// against the selected profile version, including after a version edit.
func Decode(raw []byte) (Definition, error) {
	if len(raw) > intent.MaxSpecBytes {
		return Definition{}, ErrSize
	}
	var d Definition
	if json.Unmarshal(raw, &d) != nil {
		return Definition{}, ErrJSON
	}
	return d, nil
}

// UnmarshalJSON also enforces strict decoding inside a containing document.
// DecodeFields requires every listed key, so include optional keys only when
// present. It checks duplicate keys, Unicode and nulls throughout the tree.
func (d *Definition) UnmarshalJSON(raw []byte) error {
	var keys map[string]json.RawMessage
	if len(raw) > intent.MaxSpecBytes || json.Unmarshal(raw, &keys) != nil {
		return ErrJSON
	}
	fields := []string{"metric", "unit", "sensor", "baselineAgeSeconds", "intervalSeconds", "deadlineSeconds"}
	for _, key := range []string{"change", "band", "neighbours"} {
		if _, present := keys[key]; present {
			fields = append(fields, key)
		}
	}
	type wire Definition
	var next wire
	if intent.DecodeFields(raw, &next, fields...) != nil {
		return ErrJSON
	}
	*d = Definition(next)
	return nil
}

func (c *Change) UnmarshalJSON(raw []byte) error {
	type wire Change
	return intent.DecodeFields(raw, (*wire)(c), "direction", "minimum")
}

func (b *Band) UnmarshalJSON(raw []byte) error {
	type wire Band
	return intent.DecodeFields(raw, (*wire)(b), "low", "high")
}

func (n *Neighbour) UnmarshalJSON(raw []byte) error {
	type wire Neighbour
	return intent.DecodeFields(raw, (*wire)(n), "sensor", "maxChange")
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func sensorID(s string) bool {
	_, err := deviceidentity.ParseID(s)
	return err == nil && s[0] != '0'
}

// Validate takes the reporting profile's metrics keyed by their exact metric
// keys. A new version must qualify on its own, even for a previously valid draft.
func (d Definition) Validate(metrics map[string]Metric, use Use) error {
	m, found := metrics[d.Metric]
	switch {
	case use != Command && use != Commissioning:
		return ErrUse
	case !found || strings.TrimSpace(d.Metric) == "":
		return ErrMetric
	case m.Calculated:
		return ErrCalculated
	case m.DataType != "INT" && m.DataType != "DOUBLE":
		return ErrType
	case d.Unit == "" || strings.TrimSpace(d.Unit) != d.Unit || d.Unit != m.Unit:
		return ErrUnit
	case (d.Change != nil) == (d.Band != nil):
		return ErrTarget
	case d.BaselineAgeSeconds < 1 || d.BaselineAgeSeconds > MaxSeconds:
		return ErrBaseline
	case d.DeadlineSeconds < 1 || d.DeadlineSeconds > MaxSeconds:
		return ErrDeadline
	case d.IntervalSeconds < 1 || d.IntervalSeconds > d.DeadlineSeconds/2:
		// Two distinct post-action readings must fit, even at the declared cadence.
		return ErrInterval
	case d.Sensor != Self && !sensorID(d.Sensor):
		return ErrSensor
	case len(d.Neighbours) > 2 || len(d.Neighbours) > 0 && use != Commissioning:
		return ErrNeighbours
	}
	if c := d.Change; c != nil {
		if c.Direction != "UP" && c.Direction != "DOWN" || !finite(c.Minimum) || c.Minimum <= 0 {
			return ErrChange
		}
	} else if !finite(d.Band.Low) || !finite(d.Band.High) || d.Band.Low >= d.Band.High {
		return ErrBand
	}
	seen := map[string]bool{d.Sensor: true}
	for _, n := range d.Neighbours {
		if !sensorID(n.Sensor) || seen[n.Sensor] || !finite(n.MaxChange) || n.MaxChange < 0 {
			return ErrNeighbours
		}
		seen[n.Sensor] = true
	}
	return nil
}
