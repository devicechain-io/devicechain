// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"net"
	"strings"
	"testing"
)

func TestVerifiedConnectivityLogsStructuredRedactedURL(t *testing.T) {
	for _, userinfo := range []string{"", "broker-user:broker-password@", "broker-token@", "broker%27user:encoded%40password@"} {
		t.Run(userinfo, func(t *testing.T) {
			logs := captureLogs(t)
			srv := startBroker(t)
			t.Cleanup(srv.Shutdown)
			port := srv.Addr().(*net.TCPAddr).Port
			nmgr := managerFor(t, srv)
			wantURL := nmgr.NatsUrl()
			nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.Hostname = userinfo + "127.0.0.1"
			if err := nmgr.ExecuteInitialize(t.Context()); err != nil {
				t.Fatalf("initialize: %v", err)
			}
			t.Cleanup(nmgr.closeConn)
			rec := findLog(logs, "Verified connectivity to NATS")
			if rec == nil {
				t.Fatal("missing connectivity log")
			}
			if got := rec["message"]; got != "Verified connectivity to NATS" {
				t.Errorf("message = %q, want fixed message", got)
			}
			if got := rec["url"]; got != wantURL {
				t.Errorf("url = %q, want %q without userinfo", got, wantURL)
			}
			waitFor(t, "a connected log", func() bool {
				return ownLog(logs, nmgr, "Connected to NATS") != nil
			})
			srv.Shutdown()
			waitFor(t, "a disconnected log", func() bool {
				return ownLog(logs, nmgr, "Disconnected from NATS") != nil
			})
			revived := startBrokerOnPort(t, port)
			t.Cleanup(revived.Shutdown)
			waitFor(t, "a reconnected log", func() bool {
				return ownLog(logs, nmgr, "Reconnected to NATS") != nil
			})
			for _, message := range []string{"Connected to NATS", "Disconnected from NATS", "Reconnected to NATS"} {
				if got := ownLog(logs, nmgr, message)["server"]; got != wantURL {
					t.Errorf("%s: server = %q, want %q without userinfo", message, got, wantURL)
				}
			}
			if userinfo != "" && strings.Contains(logs.String(), userinfo) {
				t.Error("broker credentials appeared in captured logs")
			}
		})
	}
}
