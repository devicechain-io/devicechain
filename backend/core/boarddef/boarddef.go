// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package boarddef reads a stored dashboard definition on the server, for a consumer that shows
// a board without the console's own runtime: a public share link today, a report by email next.
//
// The definition is the author's JSON, whose format belongs to the @devicechain/dashboards
// package. Only the fields named here are read; a consumer that builds its output from these
// types cannot pass on anything else.
//
// It does not decide what may be shown. A consumer keeps its own list of widget types and its
// own limits, and turns a Problem into its own words.
//
// Pattern: read a stored dashboard definition in Go
// Use: Parse, Widget.Device, Present
// Replaces: a second set of structs for the board JSON, or a second rule for which device a widget reads
// Example: backend/services/dashboard-management/model/share_payload.go compileSharePayload parses the pinned version, and shareSelector turns a Problem into its own refusal
// Not for: storing or versioning a definition, which stays opaque JSON
// Tags: dashboard, widget, definition, share link, report
package boarddef

import (
	"encoding/json"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

// Definition is a stored board.
type Definition struct {
	Title  string `json:"title"`
	Canvas struct {
		Grid struct {
			Columns int `json:"columns"`
		} `json:"grid"`
		Breakpoints map[string]json.RawMessage `json:"breakpoints"`
		Depth       json.RawMessage            `json:"depth"`
		FullPage    json.RawMessage            `json:"fullPage"`
	} `json:"canvas"`
	TimeRange json.RawMessage `json:"timeRange"`
	States    []State         `json:"states"`
	Slots     map[string]Slot `json:"slots"`
	Widgets   []Widget        `json:"widgets"`
}

// State is a detail view of a board.
type State struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	DeviceSlot string   `json:"deviceSlot"`
	Widgets    []Widget `json:"widgets"`
}

// Slot is a named input of a board.
type Slot struct {
	Type           string          `json:"type"`
	Scope          json.RawMessage `json:"scope"`
	DefaultBinding *struct {
		Kind        string `json:"kind"`
		DeviceToken string `json:"deviceToken"`
	} `json:"defaultBinding"`
}

// Widget is one placed widget.
type Widget struct {
	ID         string                     `json:"id"`
	PushState  string                     `json:"pushState"`
	Type       string                     `json:"type"`
	Layout     map[string]json.RawMessage `json:"layout"`
	Options    map[string]json.RawMessage `json:"options"`
	Datasource *struct {
		Kind         string          `json:"kind"`
		DeviceToken  string          `json:"deviceToken"`
		Slot         string          `json:"slot"`
		Measurements []string        `json:"measurements"`
		Location     json.RawMessage `json:"location"`
	} `json:"datasource"`
}

// Parse reads a stored definition.
func Parse(raw []byte) (*Definition, error) {
	var def Definition
	if err := json.Unmarshal(raw, &def); err != nil {
		return nil, err
	}
	return &def, nil
}

// Present reports whether an optional field holds a value.
func Present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// Problem is why a widget does not read one explicit device. Empty means it does.
type Problem string

const (
	ProblemNoSource    Problem = "no-source"   // it reads nothing
	ProblemLocation    Problem = "location"    // it reads a location
	ProblemSlot        Problem = "slot"        // its slot has no fixed device
	ProblemFleet       Problem = "fleet"       // it totals the devices its viewer may see
	ProblemKind        Problem = "kind"        // a group, anchor or other source with no fixed device
	ProblemDevice      Problem = "device"      // the device token is not valid
	ProblemCount       Problem = "count"       // no measurement, or more than the limit
	ProblemMeasurement Problem = "measurement" // an invalid or repeated measurement
)

// Device resolves a widget's data to ONE explicit device and its measurements, at most limit of
// them. Only a device selector, or a device slot whose default binding is a device, resolves that
// way: an anchor, a group, a relationship walk, a scoped slot or a location series has no fixed
// answer. In a detail view opened for a device, deviceSlot is the slot that view binds and
// deviceToken the device; both are empty on the overview.
func (w Widget) Device(slots map[string]Slot, deviceSlot, deviceToken string, limit int) (string, []string, Problem) {
	ds := w.Datasource
	if ds == nil {
		return "", nil, ProblemNoSource
	}
	if Present(ds.Location) {
		return "", nil, ProblemLocation
	}
	device := ""
	switch ds.Kind {
	case "device":
		device = ds.DeviceToken
	case "slot":
		if deviceSlot != "" && ds.Slot == deviceSlot {
			device = deviceToken
			break
		}
		slot, ok := slots[ds.Slot]
		if !ok || slot.Type != "device" || Present(slot.Scope) || slot.DefaultBinding == nil ||
			slot.DefaultBinding.Kind != "device" {
			return "", nil, ProblemSlot
		}
		device = slot.DefaultBinding.DeviceToken
	case "fleet":
		return "", nil, ProblemFleet
	default:
		return "", nil, ProblemKind
	}
	if core.ValidateToken(device) != nil {
		return "", nil, ProblemDevice
	}
	if n := len(ds.Measurements); n == 0 || n > limit {
		return "", nil, ProblemCount
	}
	seen := map[string]bool{}
	for _, m := range ds.Measurements {
		if !sharelink.ValidMeasurement(m) || seen[m] {
			return "", nil, ProblemMeasurement
		}
		seen[m] = true
	}
	return device, ds.Measurements, ""
}
