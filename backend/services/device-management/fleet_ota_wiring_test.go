// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/config"
)

func wiringLog(t *testing.T, peerURL string) (*model.Api, string) {
	t.Helper()
	var out bytes.Buffer
	api := &model.Api{}
	env := map[string]string{"DC_FLEET_OTA_PEER_URL": peerURL}
	warn := func(what, msg string) { out.WriteString(what + ": " + msg + "\n") }
	if err := wireFleetOTAWarning(api, config.InfrastructureConfiguration{}, func(k string) string { return env[k] }, warn); err != nil {
		t.Fatal(err)
	}
	return api, out.String()
}

// An operator must be able to see why firmware rollouts are unavailable, and the log must never carry
// the address or a credential.
func TestWireFleetOTASaysWhatIsMissing(t *testing.T) {
	for _, tc := range []struct{ name, url, want string }{
		{"malformed address", "http://%zz-secret-host", "DC_FLEET_OTA_PEER_URL"},
		{"address with credentials", "http://user:hunter2@um:8080", "DC_FLEET_OTA_PEER_URL"},
		{"https address", "https://um:8080", "DC_FLEET_OTA_PEER_URL"},
		{"credential not mounted", "http://um:8080", "fleet-ota"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, logged := wiringLog(t, tc.url)
			if api.OTAHandoff != nil || api.OTAEligibility != nil {
				t.Fatal("peer wired despite a missing precondition")
			}
			if !strings.Contains(logged, "firmware rollouts are unavailable") || !strings.Contains(logged, tc.want) {
				t.Fatalf("warning = %q, want it to name %q", logged, tc.want)
			}
			for _, secret := range []string{"hunter2", "secret-host", "um:8080"} {
				if strings.Contains(logged, secret) {
					t.Fatalf("warning leaks %q: %s", secret, logged)
				}
			}
		})
	}
	t.Run("no update-management is silent", func(t *testing.T) {
		if _, logged := wiringLog(t, ""); logged != "" {
			t.Fatalf("unset address warned: %s", logged)
		}
	})
}
