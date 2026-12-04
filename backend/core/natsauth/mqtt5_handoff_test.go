// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestMQTT5HandoffProvisioningBelongsToEventSources(t *testing.T) {
	const instance = "inst-1"
	users, err := ServiceUsers(instance)
	require.NoError(t, err)
	worker := LoginUser(mqttGatewayArea)
	off := users[AppAccount][worker].Publish.Allow
	require.NoError(t, AddMQTT5FrontendLogin(instance, users, false))
	for _, lane := range messaging.MQTT5Lanes() {
		stream := messaging.MQTT5QueueStream(instance, lane)
		durable := messaging.MQTT5QueueDurable(instance, lane)
		create := "$JS.API.STREAM.CREATE." + stream
		pull := "$JS.API.CONSUMER.MSG.NEXT." + stream + "." + durable
		purge := "$JS.API.STREAM.PURGE." + stream
		require.NotContains(t, off, create)
		require.NotContains(t, off, pull)
		active := users[AppAccount][worker].Publish.Allow
		require.Contains(t, active, create)
		require.Contains(t, active, pull)
		require.NotContains(t, active, purge)
		require.Contains(t, users[AppAccount][LoginUser(tenantPurgeArea)].Publish.Allow, purge)
		listener := users[AppAccount][MQTT5FrontendUser].Publish.Allow
		require.NotContains(t, listener, create)
		require.NotContains(t, listener, pull)
		require.NotContains(t, listener, purge)
	}
}
