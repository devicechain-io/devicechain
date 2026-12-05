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
		create := "$JS.API.STREAM.CREATE." + stream
		pull := "$JS.API.CONSUMER.MSG.NEXT." + stream + ".*"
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

// Draining keeps event-sources' readers and the fence around the queues, and drops the listener's
// login: nothing may append to a queue that only exists to be emptied.
func TestMQTT5DrainKeepsTheReadersAndDropsTheListener(t *testing.T) {
	const instance = "inst-1"
	users, err := ServiceUsers(instance)
	require.NoError(t, err)
	require.NoError(t, AddMQTT5PreviewDrainGrants(instance, users, false))
	_, listener := users[AppAccount][MQTT5FrontendUser]
	require.False(t, listener, "a draining broker carries no listener login")
	worker := users[AppAccount][LoginUser(mqttGatewayArea)]
	other := users[AppAccount][LoginUser("event-management")]
	for _, lane := range messaging.MQTT5Lanes() {
		stream := messaging.MQTT5QueueStream(instance, lane)
		require.Contains(t, worker.Publish.Allow, "$JS.API.CONSUMER.MSG.NEXT."+stream+".*")
		require.Contains(t, worker.Publish.Allow, "$JS.ACK."+stream+".*.>")
	}
	require.Contains(t, other.Publish.Deny, messaging.MQTT5QueueAllSubjects(instance))
	require.Contains(t, other.Subscribe.Deny, messaging.MQTT5QueueAllSubjects(instance))
}

func TestPreviewQueuesDenySnapshotAndRestoreToTheSharedLogin(t *testing.T) {
	const instance = "inst-1"
	users := map[string]map[string]Permissions{AppAccount: {ServiceUser: {}}}
	require.NoError(t, AddMQTT5FrontendLogin(instance, users, false))
	denied := users[AppAccount][ServiceUser].Publish.Deny
	for _, lane := range messaging.MQTT5Lanes() {
		stream := messaging.MQTT5QueueStream(instance, lane)
		require.Contains(t, denied, "$JS.API.STREAM.SNAPSHOT."+stream)
		require.Contains(t, denied, "$JS.API.STREAM.RESTORE."+stream)
	}
}
