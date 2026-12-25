// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"
)

// The HTTPS device address is absent until the overlay names its Secret, which an operator can,
// and then reaches event-sources alone. The environment variable's name is event-sources'
// DeviceHTTPSDirEnv.
func TestDeviceHTTPSIsOffUntilItsSecretIsNamed(t *testing.T) {
	t.Parallel()
	const env, service = "EVENT_SOURCES_DEVICE_HTTPS_DIR", "name: event-sources-device-https"
	overlay, err := LoadValuesOverlay([]string{writeOverlayFile(t, "https.yaml",
		"eventSources:\n  deviceHttps:\n    secretName: device-https-tls\n    loadBalancer:\n      sourceRanges: [203.0.113.0/24]\n")})
	if err != nil {
		t.Fatalf("eventSources.deviceHttps was refused: %v", err)
	}
	off, err := renderChart(t, map[string]interface{}{"eventSources": nil})
	if err != nil {
		t.Fatal(err)
	}
	on, err := renderChart(t, overlay)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(off, env) || strings.Contains(off, service) || strings.Contains(off, "device-https") {
		t.Error("the HTTPS device address rendered without being asked for")
	}
	for _, want := range []string{service, "type: LoadBalancer", "- 203.0.113.0/24", "secretName: device-https-tls", "containerPort: 8443"} {
		if !strings.Contains(on, want) {
			t.Errorf("the HTTPS device address renders no %q", want)
		}
	}
	for area, p := range podsOf(t, on) {
		if _, ok := p.env[env]; ok != (area == "event-sources") {
			t.Errorf("%s: carries %s = %v", area, env, ok)
		}
	}
}
