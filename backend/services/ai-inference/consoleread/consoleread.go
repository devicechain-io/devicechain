// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package consoleread is how the Console assistant reads the tenant's own data: as the person
// asking, with the token of their request. What it returns is for that person's screen. None of
// it may reach an AI provider.
package consoleread

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread"
)

// MaxRows bounds one read: the devices named in it, and the rows of a page.
const MaxRows = 25

// ErrTokens refuses a read that names nothing, a blank token, or more than MaxRows.
var ErrTokens = errors.New("name between 1 and 25 tokens")

// Reader makes the assistant's reads. It holds no token and keeps no answer: each call takes the
// caller's token from its own request context, so nothing outlives the request.
type Reader struct {
	client *http.Client
	url    func(area string) string
}

// New builds a Reader over the in-cluster areas.
func New() *Reader { return NewAt(callerread.AreaURL) }

// NewAt builds a Reader over areas at other addresses, for a test.
func NewAt(url func(area string) string) *Reader {
	return &Reader{client: callerread.NewHTTPClient(), url: url}
}

func (r *Reader) post(ctx context.Context, area, document string, variables map[string]any, out any) error {
	bearer, ok := auth.BearerFromContext(ctx)
	if !ok {
		return auth.ErrUnauthenticated
	}
	return callerread.Post(ctx, r.client, area, r.url(area), bearer, document, variables, out)
}

func checkTokens(tokens []string) error {
	if len(tokens) == 0 || len(tokens) > MaxRows || slices.Contains(tokens, "") {
		return ErrTokens
	}
	return nil
}

// Devices reads devices by token. One the caller may not see is left out, as one that does not
// exist is.
func (r *Reader) Devices(ctx context.Context, tokens []string) ([]callerread.Device, error) {
	if err := checkTokens(tokens); err != nil {
		return nil, err
	}
	var data callerread.DevicesData[callerread.Device]
	err := r.post(ctx, "device-management", callerread.Devices, map[string]any{"tokens": tokens}, &data)
	return data.DevicesByToken, err
}

// DevicePage is one page of the caller's devices and how many there are in all.
type DevicePage struct {
	Devices []callerread.Device
	Total   int
}

// DeviceFilter narrows a device list. An empty field does not filter.
type DeviceFilter struct {
	NameContains string // part of a name or token, ignoring case
	DeviceType   string // a device type's token
}

// ListDevices reads one page of MaxRows devices.
func (r *Reader) ListDevices(ctx context.Context, page int, filter DeviceFilter) (DevicePage, error) {
	criteria := map[string]any{"pageNumber": max(page, 1), "pageSize": MaxRows}
	if filter.DeviceType != "" {
		criteria["deviceType"] = filter.DeviceType
	}
	if filter.NameContains != "" {
		criteria["nameContains"] = filter.NameContains
	}
	var data callerread.DeviceListData[callerread.Device]
	err := r.post(ctx, "device-management", callerread.DeviceList, map[string]any{"criteria": criteria}, &data)
	return DevicePage{Devices: data.Devices.Results, Total: data.Devices.Pagination.TotalRecords}, err
}

// DeviceStates reads live state by device token. A device that never reported is left out.
func (r *Reader) DeviceStates(ctx context.Context, tokens []string) ([]callerread.DeviceState, error) {
	if err := checkTokens(tokens); err != nil {
		return nil, err
	}
	var data callerread.DeviceStatesData[callerread.DeviceState]
	err := r.post(ctx, "device-state", callerread.DeviceStates, map[string]any{"deviceTokens": tokens}, &data)
	return data.DeviceStatesByDeviceToken, err
}

// Measurements reads the last value of each metric of one device.
func (r *Reader) Measurements(ctx context.Context, device string) ([]callerread.Measurement, error) {
	if device == "" {
		return nil, ErrTokens
	}
	var data callerread.LatestMeasurementsData
	err := r.post(ctx, "device-state", callerread.LatestMeasurements, map[string]any{"deviceToken": device}, &data)
	return data.LatestMeasurements, err
}

// AlarmPage is one page of alarms and how many there are in all.
type AlarmPage struct {
	Alarms []callerread.Alarm
	Total  int
}

// ActiveAlarms reads one page of MaxRows active alarms, the latest raised first, of one device
// when device is not empty.
func (r *Reader) ActiveAlarms(ctx context.Context, page int, device string) (AlarmPage, error) {
	criteria := map[string]any{"pageNumber": max(page, 1), "pageSize": MaxRows, "state": "ACTIVE"}
	if device != "" {
		criteria["originatorType"], criteria["originatorToken"] = "device", device
	}
	var data callerread.AlarmListData
	err := r.post(ctx, "device-management", callerread.AlarmList, map[string]any{"criteria": criteria}, &data)
	return AlarmPage{Alarms: data.Alarms.Results, Total: data.Alarms.Pagination.TotalRecords}, err
}
