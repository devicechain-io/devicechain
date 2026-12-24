// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package test holds test helpers shared across the platform's modules.
//
// 🔑 IT IMPORTS NOTHING FROM core, AND THAT CONSTRAINT IS LOAD-BEARING RATHER THAN
// tidiness. A helper here has to be usable from core's OWN package tests, and Go
// forbids the cycle that appears the moment this package imports one of them — so a
// fixture that depends on core lives in a subpackage (msgtest) instead. The messaging
// mocks were moved out for exactly this reason: they made helpers such as MQTTPort unreachable from
// core/messaging's tests, which is one of the places that most needs it.
//
// Pattern: stop a shared test resource after m.Run without a silent hang
// Use: BoundedTeardown, GuardTeardown
// Replaces: a hand-rolled time.AfterFunc(30*time.Second, func() { debug.SetTraceback("all"); panic(...) }) around a TestMain's shutdown, which go test's own -timeout cannot cover because it is disarmed once m.Run returns
// Example: backend/services/event-processing/processor/logsink_test.go dctest.BoundedTeardown("shared JetStream broker shutdown", 30*time.Second, stopSharedBroker)
// Not for: work inside a test (go test's -timeout covers it), a teardown that may legitimately take minutes (raise the limit instead), or abandoning a hung call: expiry only panics with every goroutine stack
// Tags: TestMain, teardown, shutdown, watchdog, goroutine dump, hang, embedded server
//
// Pattern: connect a test MQTT client and report whether the broker resumed its session
// Use: ConnectPersistentMQTT
// Replaces: repeating the persistent-session setup, bounded CONNECT and CONNACK checks in broker tests
// Example: backend/core/messaging/tenant_purge_mqtt_test.go connectDevice opens a session for a device to leave behind
// Not for: tests of rejected CONNECTs or clean sessions
package test

import (
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"
)

// ConnectPersistentMQTT connects once and returns the client and CONNACK's Session Present bit.
func ConnectPersistentMQTT(t testing.TB, opts *mqtt.ClientOptions) (mqtt.Client, bool) {
	t.Helper()
	const timeout = 10 * time.Second
	c := mqtt.NewClient(opts.SetCleanSession(false).SetAutoReconnect(false).SetConnectTimeout(timeout))
	tok := c.Connect().(*mqtt.ConnectToken)
	require.NoError(t, mqtt.WaitTokenTimeout(tok, timeout), "connecting %q", opts.ClientID)
	t.Cleanup(func() { c.Disconnect(250) })
	return c, tok.SessionPresent()
}

// MQTTPort returns the port srv's MQTT listener bound. Configure the listener with
// Port -1 and call this after ReadyForConnections: the server binds the port itself,
// so nothing can take it between a probe and the bind.
//
// 🔴 THIS REPLACED A FreeTCPPort HELPER (bind a probe listener, close it, hand the number
// to the server), which was inherently racy: anything on the machine could take the port
// between the close and the server's bind, and the failure was a flaky test. Do not
// reintroduce one. A test that must restart a broker on the SAME port reads the port back
// from the first start (see TestExternalMqttSourceResubscribesAfterBrokerRestart).
func MQTTPort(t testing.TB, srv *natsserver.Server) int {
	t.Helper()
	vz, err := srv.Varz(nil)
	if err != nil {
		t.Fatalf("read the broker's varz: %v", err)
	}
	// <= 0, not == 0: 0 means MQTT is not configured, and -1 is the UNRESOLVED request
	// (the server rewrites it to the bound port only once the listener is up). Either one
	// handed back would have the test dial a port nothing listens on, and a test asserting
	// a refusal would then pass against the wrong thing.
	if vz.MQTT.Port <= 0 {
		t.Fatalf("the broker reports no bound MQTT port (%d): is MQTT configured, and was this called after ReadyForConnections?", vz.MQTT.Port)
	}
	return vz.MQTT.Port
}
