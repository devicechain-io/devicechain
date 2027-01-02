// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Pattern: read the device diagnostics Preview switches in either service
// Use: ReadDiagnosticsPreview
// Replaces: separate parsing of pod settings for device access and role grants
// Example: backend/services/user-management/main.go mscfg.ReadDiagnosticsPreview()
// Not for: deciding storage readiness, authorization or cleanup
package config

import (
	"fmt"
	"os"
	"strings"
)

// DiagnosticsPreview records operator intent only. Cleanup runs independently.
type DiagnosticsPreview struct {
	CrashFiles    bool
	RequestedLogs bool
}

// ReadDiagnosticsPreview keeps opt-ins out of the documents older pods decode.
// An absent setting is off. Reject misspellings and explicitly empty values.
func ReadDiagnosticsPreview() (DiagnosticsPreview, error) {
	var settings DiagnosticsPreview
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "DC_DIAGNOSTICS_") {
			continue
		}
		on, err := previewBool(name, value)
		if err != nil {
			return DiagnosticsPreview{}, err
		}
		switch name {
		case "DC_DIAGNOSTICS_CRASH_FILES":
			settings.CrashFiles = on
		case "DC_DIAGNOSTICS_REQUESTED_LOGS":
			settings.RequestedLogs = on
		default:
			return DiagnosticsPreview{}, fmt.Errorf("unknown diagnostics setting %s", name)
		}
	}
	return settings, nil
}
