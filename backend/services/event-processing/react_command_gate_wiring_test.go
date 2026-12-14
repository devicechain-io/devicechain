// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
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
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
)

// wireReactCommandPeer serves the token mint and passes createCommand mutations to respond.
// Other GraphQL queries are refused so REACT uses the configured default ceiling.
func wireReactCommandPeer(t *testing.T, respond func(http.ResponseWriter, []byte)) {
	t.Helper()
	const secret = "react-wiring-secret"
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
			respond(w, body)
		default:
			http.Error(w, "not served", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	h, p, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(p)
	require.NoError(t, err)
	port := uint32(n)
	infra := &Microservice.InstanceConfiguration.Infrastructure
	infra.ServiceAuth.Secret = secret
	infra.UserManagement.Hostname, infra.UserManagement.Port, infra.UserManagement.InternalPort = h, port, port
	infra.CommandDelivery.Hostname, infra.CommandDelivery.Port = h, port
}

// 🔴 THE COMMAND RATE GATE IS WIRED. The gate type is proved in internal/react; what only main can
// get wrong is handing it to the dispatcher. A tenant whose outbound burst is one sees a sendCommand
// rule fire for three devices: through the dispatcher main wires, command-delivery must be asked
// for exactly one command and the other two detections must still be acked (shed, not retried).
// With the gate not passed to the dispatcher, all three go out.
func TestWiredReactDispatcherChargesTheCommandRateGate(t *testing.T) {
	f := startReactFixture(t)
	var commands atomic.Int64
	wireReactCommandPeer(t, func(w http.ResponseWriter, _ []byte) {
		commands.Add(1)
		_, _ = w.Write([]byte(`{"data":{"createCommand":{"command":{"token":"enqueued"},"rejection":null}}}`))
	})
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

func TestWiredReactDispatcherDeadLettersExhaustedCommand(t *testing.T) {
	f := startReactFixture(t)
	// The peer runs concurrently with the test. A buffered channel records each token
	// without holding a failed request open or blocking on an unexpected extra call.
	tokens := make(chan string, messaging.MaxDeliver+1)
	wireReactCommandPeer(t, func(w http.ResponseWriter, body []byte) {
		var query struct {
			Variables struct {
				Request struct{ Token string }
			}
		}
		if err := json.Unmarshal(body, &query); err != nil {
			t.Errorf("decode command request: %v", err)
		}
		select {
		case tokens <- query.Variables.Request.Token:
		default:
			t.Error("too many command attempts")
		}
		http.Error(w, "command peer unavailable", http.StatusServiceUnavailable)
	})
	reads := newRuleReads(0, time.Millisecond)
	reads.open()
	installRuleStoreWith(t, reads, rules.Action{Type: rules.ActionSendCommand, SendCommand: &rules.SendCommandAction{Command: "reboot"}})
	nmgr := f.newManager(t)
	nmgr.SetAckWaitForTesting(t, time.Second)
	gate := processor.NewTermGate()
	gate.Enter(func() bool { return true })
	rd := f.wire(t, nmgr, gate)
	require.NoError(t, rd.Start(context.Background()))
	defer stopDispatcher(t, rd)

	f.publishEvents(t, nmgr, "device-1")

	stream := messaging.StreamName(f.area, streams.DeadLetters)
	require.Eventually(t, func() bool {
		info, err := f.js.StreamInfo(stream)
		return err == nil && info.State.Msgs > 0
	}, 12*time.Second, 20*time.Millisecond, "the production-wired REACT dispatcher never stored an exhaustion letter")
	subject, letter := msgtest.OnlyDeadLetter(t, nmgr.Conn(), f.area)
	require.Equal(t, messaging.ScopedSubject(f.area, "acme", streams.DeadLetters), subject)
	require.Equal(t, deadletter.KindDetectionAction, letter.Kind)
	require.Equal(t, deadletter.ReasonExhausted, letter.Reason)
	require.Equal(t, lanesRuleID, letter.Reference)
	require.EqualValues(t, messaging.MaxDeliver, letter.Attempts)
	require.Len(t, tokens, messaging.MaxDeliver)
	token := <-tokens
	require.NotEmpty(t, token)
	for len(tokens) > 0 {
		require.Equal(t, token, <-tokens, "redelivery must reuse the command token")
	}
	require.Equal(t, "sendCommand/failed/"+token, letter.Detail)
	require.Eventually(t, func() bool {
		info := f.consumer(t)
		return info.AckFloor.Stream == 1 && info.NumAckPending == 0
	}, 5*time.Second, 20*time.Millisecond, "the exhausted derived event was not acked")
}
