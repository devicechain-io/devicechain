// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ---- get_device_status ----

// Bounds of the parts of one answer. The totals say what was left out.
const (
	maxStatusMeasurements = 50
	maxStatusAlarms       = 5
)

type GetDeviceStatusInput struct {
	DeviceToken string `json:"deviceToken" jsonschema:"the device token whose status to read"`
}

// StatusSection names a part of the answer that can be unavailable on its own.
type StatusSection string

const (
	StatusState        StatusSection = "state"
	StatusMeasurements StatusSection = "measurements"
	StatusAlarms       StatusSection = "alarms"
)

type GetDeviceStatusOutput struct {
	Device DeviceStatusDevice `json:"device"`
	ReadAt string             `json:"readAt" prov:"platform" jsonschema:"when this answer was put together"`
	// State is nil when the device never reported, or when Unavailable names it.
	State                  *DeviceStateSummary `json:"state,omitempty" jsonschema:"absent when the device has never reported"`
	Measurements           []LatestMeasurement `json:"measurements" jsonschema:"the latest value of up to 50 metrics"`
	MeasurementsTotal      int                 `json:"measurementsTotal"`
	TextUnavailable        bool                `json:"textUnavailable,omitempty" jsonschema:"true when text readings could not be read; a reading with no value then has unknown text"`
	OpenAlarms             []AlarmSummary      `json:"openAlarms" jsonschema:"up to 5 ACTIVE alarms of the device; use list_alarms for all"`
	OpenAlarmsTotal        int                 `json:"openAlarmsTotal"`
	SuppressionUnavailable bool                `json:"suppressionUnavailable,omitempty" jsonschema:"true when maintenance holds could not be checked; an alarm with no suppression may then still be held"`
	Unavailable            []StatusSection     `json:"unavailable" prov:"platform" jsonschema:"parts that could not be read: state, measurements or alarms. Such a part is unknown, not empty"`
}

// DeviceStatusDevice is the device itself.
type DeviceStatusDevice struct {
	Token      string           `json:"token" prov:"id"`
	DeviceType string           `json:"deviceType,omitempty" prov:"id"`
	Untrusted  *DeviceUntrusted `json:"untrusted,omitempty"`
}

// GetDeviceStatus puts together what a person asks first about one device. Every part is the
// answer of the tool that owns it, called with the same request: the caller's token, that area's
// permission check and that tool's handling of an older server all apply unchanged. A part that
// fails is named, because a card that shows "no alarms" for a refused read would be wrong.
func (t *Tools) GetDeviceStatus(ctx context.Context, req *mcp.CallToolRequest, in GetDeviceStatusInput) (*mcp.CallToolResult, GetDeviceStatusOutput, error) {
	out := GetDeviceStatusOutput{Measurements: []LatestMeasurement{}, OpenAlarms: []AlarmSummary{}, Unavailable: []StatusSection{}}
	_, devices, err := t.GetDevice(ctx, req, GetDeviceInput{Tokens: []string{in.DeviceToken}})
	if err != nil {
		return nil, out, err
	}
	if len(devices.Devices) == 0 {
		return nil, out, fmt.Errorf("device %q not found", in.DeviceToken)
	}
	d := devices.Devices[0]
	out.Device = DeviceStatusDevice{Token: d.Token, DeviceType: d.DeviceType, Untrusted: d.Untrusted}

	if _, states, err := t.GetDeviceState(ctx, req, GetDeviceStateInput{DeviceTokens: []string{d.Token}}); err != nil {
		out.Unavailable = append(out.Unavailable, StatusState)
	} else if len(states.States) > 0 {
		out.State = &states.States[0]
	}
	if _, latest, err := t.GetLatestMeasurements(ctx, req, GetLatestMeasurementsInput{DeviceToken: d.Token}); err != nil {
		out.Unavailable = append(out.Unavailable, StatusMeasurements)
	} else {
		out.MeasurementsTotal, out.TextUnavailable = len(latest.Measurements), latest.TextUnavailable
		out.Measurements = latest.Measurements[:min(len(latest.Measurements), maxStatusMeasurements)]
	}
	if _, alarms, err := t.ListAlarms(ctx, req, ListAlarmsInput{OriginatorToken: d.Token, State: "ACTIVE", PageSize: maxStatusAlarms}); err != nil {
		out.Unavailable = append(out.Unavailable, StatusAlarms)
	} else {
		out.OpenAlarms, out.OpenAlarmsTotal = alarms.Alarms, alarms.TotalRecords
		out.SuppressionUnavailable = alarms.SuppressionUnavailable
	}
	out.ReadAt = time.Now().UTC().Format(time.RFC3339)
	return provenanceResult(out), out, nil
}
