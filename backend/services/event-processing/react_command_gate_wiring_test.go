// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/processor"
	"github.com/devicechain-io/dc-microservice/auth"
)

// peerStandIn answers as user-management's mint endpoint and as command-delivery's GraphQL
// endpoint at once, and counts the createCommand mutations it is sent. Any other GraphQL query
// (the per-tenant ceiling lookup) is refused, which leaves every tenant at the configured default.
func peerStandIn(t *testing.T, secret string) (host string, port uint32, commands *atomic.Int64) {
	t.Helper()
	commands = &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == auth.ServiceTokenPath:
			if r.Header.Get(auth.ServiceSecretHeader) != secret {
				http.Error(w, "bad secret", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"token":"minted","expiresAt":1099511627776}`))
		case strings.Contains(string(body), "createCommand"):
			commands.Add(1)
			_, _ = w.Write([]byte(`{"data":{"createCommand":{"command":{"token":"enqueued"},"rejection":null}}}`))
		default:
			http.Error(w, "not served", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	h, p, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(p)
	require.NoError(t, err)
	return h, uint32(n), commands
}

// 🔴 THE COMMAND RATE GATE IS WIRED. The gate type is proved in internal/react; what only main can
// get wrong is handing it to the dispatcher. A tenant whose outbound burst is one sees a sendCommand
// rule fire for three devices: through the dispatcher main wires, command-delivery must be asked
// for exactly one command and the other two detections must still be acked (shed, not retried).
// With the gate not passed to the dispatcher, all three go out.
func TestWiredReactDispatcherChargesTheCommandRateGate(t *testing.T) {
	f := startReactFixture(t)
	const secret = "gate-wiring-secret"
	host, port, commands := peerStandIn(t, secret)
	infra := &Microservice.InstanceConfiguration.Infrastructure
	infra.ServiceAuth.Secret = secret
	infra.UserManagement.Hostname, infra.UserManagement.Port, infra.UserManagement.InternalPort = host, port, port
	infra.CommandDelivery.Hostname, infra.CommandDelivery.Port = host, port
	// A burst of one and a refill too slow to matter inside the test.
	Configuration.OutboundCallsPerSecond = 0.0001
	Configuration.OutboundBurst = 1

	reads := newRuleReads(0, time.Millisecond)
	installRuleStoreWith(t, reads, rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "reboot"}})
	nmgr := f.newManager(t)
	gate := processor.NewTermGate()
	gate.Enter(func() bool { return true })
	rd := f.wire(t, nmgr, gate)
	require.NoError(t, rd.Start(context.Background()))
	defer stopDispatcher(t, rd)

	f.publishEvents(t, nmgr, "device-0", "device-1", "device-2")

	require.Eventually(t, func() bool { return f.consumer(t).AckFloor.Consumer == 3 },
		20*time.Second, 20*time.Millisecond, "the three detections were not all dispatched and acked")
	require.Equal(t, int64(1), commands.Load(),
		"command-delivery was asked for a different number of commands than the tenant's burst allows: the command rate gate is not wired")
}
