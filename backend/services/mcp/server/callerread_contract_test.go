// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/callerread"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
)

func text(m *Marked) string {
	if m == nil {
		return ""
	}
	return m.Value
}

func plainDevices(summaries []DeviceSummary) []callerread.Device {
	var out []callerread.Device
	for _, s := range summaries {
		d := callerread.Device{Token: s.Token}
		d.DeviceType.Token = s.DeviceType
		if s.Untrusted != nil {
			d.Name, d.Description, d.ExternalID = text(s.Untrusted.Name), text(s.Untrusted.Description), text(s.Untrusted.ExternalId)
		}
		out = append(out, d)
	}
	return out
}

// Each person gets from the device tools exactly what they get by asking the areas themselves,
// across two tenants and members limited to one customer. The Console assistant's reader is held
// to the same contract.
func TestDeviceToolsAnswerAsADirectReadDoes(t *testing.T) {
	world := callerreadtest.New(t)
	client := NewGraphQLClient()
	client.baseURL = world.URL
	tools := NewTools(client)
	world.Check(t, callerreadtest.Reads{
		Devices: func(c callerreadtest.Caller, tokens []string) ([]callerread.Device, error) {
			_, out, err := tools.GetDevice(t.Context(), authedReq(c.Token), GetDeviceInput{Tokens: tokens})
			return plainDevices(out.Devices), err
		},
		ListDevices: func(c callerreadtest.Caller) ([]callerread.Device, int, error) {
			_, out, err := tools.ListDevices(t.Context(), authedReq(c.Token), ListDevicesInput{})
			return plainDevices(out.Devices), out.TotalRecords, err
		},
		DeviceStates: func(c callerreadtest.Caller, tokens []string) ([]callerread.DeviceState, error) {
			_, out, err := tools.GetDeviceState(t.Context(), authedReq(c.Token), GetDeviceStateInput{DeviceTokens: tokens})
			var states []callerread.DeviceState
			for _, s := range out.States {
				states = append(states, callerread.DeviceState(s))
			}
			return states, err
		},
		Measurements: func(c callerreadtest.Caller, token string) ([]callerread.Measurement, error) {
			_, out, err := tools.GetLatestMeasurements(t.Context(), authedReq(c.Token), GetLatestMeasurementsInput{DeviceToken: token})
			var readings []callerread.Measurement
			for _, m := range out.Measurements {
				r := callerread.Measurement{Name: text(m.Untrusted.Name), Value: m.Value, Unit: text(m.Untrusted.Unit), DataType: m.DataType, OccurredTime: m.OccurredTime}
				if m.Untrusted.Text != nil {
					r.TextValue = &m.Untrusted.Text.Value
				}
				readings = append(readings, r)
			}
			return readings, err
		},
		Alarms: func(c callerreadtest.Caller) ([]callerread.Alarm, int, error) {
			_, out, err := tools.ListAlarms(t.Context(), authedReq(c.Token), ListAlarmsInput{State: "ACTIVE"})
			var alarms []callerread.Alarm
			for _, a := range out.Alarms {
				alarms = append(alarms, callerread.Alarm{Token: a.Token, OriginatorToken: a.OriginatorToken, OriginatorID: a.OriginatorID,
					AlarmKey: text(a.Untrusted.AlarmKey), MetricKey: text(a.Untrusted.MetricKey), State: a.State, Severity: a.Severity,
					Acknowledged: a.Acknowledged, RaisedTime: a.RaisedTime, LastValue: a.LastValue})
			}
			return alarms, out.TotalRecords, err
		},
	})
}
