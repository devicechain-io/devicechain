// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"strings"
	"testing"

	nats "github.com/nats-io/nats.go"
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

func TestRedactedNatsURLUsesFixedMessageForAmbiguousURLs(t *testing.T) {
	for _, raw := range []string{"nats://tenant:s3cr%zzet@broker.internal:4222", "nats://secret/token@broker.internal:4222"} {
		if got := redactedNatsURL(raw); got != invalidNatsURL || natsBrokerAddresses(raw) != invalidNatsURL {
			t.Errorf("expected the fixed invalid URL message, got %q", got)
		}
	}
}

func TestSanitizeNATSErrorDistinguishesCertificateFailures(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{x509.CertificateInvalidError{Reason: x509.Expired, Detail: "secret"}, "NATS broker TLS certificate expired or not yet valid"},
		{x509.UnknownAuthorityError{}, "NATS broker TLS certificate signed by unknown authority"},
		{x509.HostnameError{Host: "secret"}, "NATS broker TLS certificate hostname mismatch"},
	} {
		err := fmt.Errorf("%w: %w", nats.ErrTLS, &tls.CertificateVerificationError{Err: tc.err})
		if got := SanitizeNATSError(err).Error(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
