// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"strings"
	"testing"
)

func TestDiagnosticsPreviewPodSettings(t *testing.T) {
	const crash = "DC_DIAGNOSTICS_CRASH_FILES"
	const logs = "DC_DIAGNOSTICS_REQUESTED_LOGS"
	for _, key := range []string{crash, logs} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want DiagnosticsPreview) {
		t.Helper()
		got, err := ReadDiagnosticsPreview()
		if err != nil || got != want {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
	}
	check(DiagnosticsPreview{})
	t.Setenv(crash, "true")
	check(DiagnosticsPreview{CrashFiles: true})
	t.Setenv(logs, "true")
	check(DiagnosticsPreview{CrashFiles: true, RequestedLogs: true})
	t.Setenv(crash, "false")
	check(DiagnosticsPreview{RequestedLogs: true})
	t.Setenv(logs, "false")
	check(DiagnosticsPreview{})
}

func TestDiagnosticsPreviewRejectsInvalidSettings(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		const key = "DC_DIAGNOSTICS_UNKNOWN"
		t.Setenv(key, "true")
		if _, err := ReadDiagnosticsPreview(); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("unknown switch with a valid boolean: %v", err)
		}
	})
	for _, key := range []string{"DC_DIAGNOSTICS_CRASH_FILES", "DC_DIAGNOSTICS_REQUESTED_LOGS"} {
		t.Run(key, func(t *testing.T) {
			for _, value := range []string{"", "TRUE", " true", "1", "yes", "off"} {
				t.Setenv(key, value)
				got, err := ReadDiagnosticsPreview()
				if err == nil || !strings.Contains(err.Error(), key) || got != (DiagnosticsPreview{}) {
					t.Errorf("%s=%q: got %+v, %v", key, value, got, err)
				}
			}
		})
	}
}
