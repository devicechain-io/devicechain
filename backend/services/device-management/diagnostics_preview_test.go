// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func TestDiagnosticsPreviewRefusesStartup(t *testing.T) {
	for key, value := range map[string]string{
		"DC_DIAGNOSTICS_CRASH_FILES":    "yes",
		"DC_DIAGNOSTICS_REQUESTED_LOGS": "1",
		"DC_DIAGNOSTICS_UNKNOWN":        "true",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			err := afterMicroserviceInitialized(t.Context())
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("startup with %s=%q returned %v", key, value, err)
			}
		})
	}
}
