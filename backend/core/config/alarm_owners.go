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

import "fmt"

// AlarmOwnersPreviewEnabled reads the same default-off switch in both services.
func AlarmOwnersPreviewEnabled(getenv func(string) string) (bool, error) {
	const name = "DC_ALARM_OWNERS_PREVIEW"
	value := getenv(name)
	if value == "" {
		return false, nil
	}
	return previewBool(name, value)
}

func previewBool(name, value string) (bool, error) {
	switch value {
	case "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false", name)
	}
}
