// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package config provides shared service configuration.
//
// Pattern: read the alarm owners Preview switch in either service
// Use: AlarmOwnersPreviewEnabled
// Replaces: independent parsing of DC_ALARM_OWNERS_PREVIEW during startup
// Example: backend/services/user-management/main.go mscfg.AlarmOwnersPreviewEnabled(os.Getenv)
// Not for: switches with different defaults or accepted values
package config

import "errors"

// AlarmOwnersPreviewEnabled reads the same default-off switch in both services.
func AlarmOwnersPreviewEnabled(getenv func(string) string) (bool, error) {
	return alarmPreviewEnabled(getenv, "DC_ALARM_OWNERS_PREVIEW")
}

// AlarmRuleReportPreviewEnabled controls the alarm label buttons.
func AlarmRuleReportPreviewEnabled(getenv func(string) string) (bool, error) {
	return alarmPreviewEnabled(getenv, "DC_ALARM_RULE_REPORT_PREVIEW")
}

func alarmPreviewEnabled(getenv func(string) string, name string) (bool, error) {
	switch getenv(name) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New(name + " must be true or false")
	}
}
