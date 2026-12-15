// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
)

// 🔴 THE DOWNLINK'S DURABLE STARTS IN THE PAST, THE DISPATCH DURABLE AT THE TAIL. Commands issued
// while the adapter was being switched on are already SENT and never re-published, so a tail-only
// device-commands durable would skip them and each would time out undelivered. Ordinary connector
// dispatches keep the tail-only policy. This reads each durable's delivery policy at the broker
// after the real service wiring created it, so applying one reader's policy to the other fails here.
func TestLpwanDurableStartsInTheLookbackWindowAndDispatchAtTheTail(t *testing.T) {
	start := time.Now()
	broker := startUnderCatalog(t, `{"lpwanDownlink":{"enabled":true}}`, func(ms *core.Microservice) {
		infra := &ms.InstanceConfiguration.Infrastructure
		infra.ServiceAuth.Secret = "catalog-boot-secret"
		infra.UserManagement.Hostname, infra.UserManagement.Port = "user-management", 8080
		infra.CommandDelivery.Hostname, infra.CommandDelivery.Port = "command-delivery", 8080
		infra.DeviceManagement.Hostname, infra.DeviceManagement.Port = "device-management", 8080
	}, permtest.WithOpenUser())
	js, err := broker.ConnectOpen(t).JetStream()
	require.NoError(t, err)

	var commands, dispatch *nats.ConsumerInfo
	for si := range js.Streams() {
		for ci := range js.Consumers(si.Config.Name) {
			switch {
			case strings.HasSuffix(si.Config.Name, "_device-commands") && strings.HasSuffix(ci.Name, "_outbound-connectors_device-commands"):
				commands = ci
			case strings.HasSuffix(si.Config.Name, "_connector-dispatch") && strings.HasSuffix(ci.Name, "_outbound-connectors_connector-dispatch"):
				dispatch = ci
			}
		}
	}
	require.NotNil(t, commands, "no durable on the device-commands stream")
	require.NotNil(t, dispatch, "no durable on the connector-dispatch stream")

	require.Equal(t, nats.DeliverByStartTimePolicy, commands.Config.DeliverPolicy)
	require.NotNil(t, commands.Config.OptStartTime)
	lookback := start.Sub(*commands.Config.OptStartTime)
	require.InDelta(t, downlinkLookback.Seconds(), lookback.Seconds(), 60, "the window is the configured lookback")
	require.Equal(t, nats.DeliverNewPolicy, dispatch.Config.DeliverPolicy, "ordinary dispatches stay tail-only")
}
