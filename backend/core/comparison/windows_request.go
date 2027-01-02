// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

// WindowsRequest is the owner snapshot sent as JSON in the comparisonWindows
// variable. The answer is a JSON array of Observation in the same order.
// The owner attests product, shift and provenance for the requested window.
// Coverage and seal are determined by event-management.
type WindowsRequest struct {
	Devices []WindowDevice
	Window  Window
	Metric  Metric
}

type WindowDevice struct {
	Pin
	Product, Shift string
}
