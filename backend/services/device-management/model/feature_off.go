// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// ErrFeatureOff answers an operation of a Preview that is switched off on this installation.
// It is given only after the rights check: a caller without the rights is refused for that, and
// learns nothing about the switch.
var ErrFeatureOff = &featureOffError{}

type featureOffError struct{}

func (*featureOffError) Error() string {
	return "this feature is switched off on this installation"
}

func (*featureOffError) Extensions() map[string]any {
	return map[string]any{"code": "FEATURE_SWITCHED_OFF"}
}
