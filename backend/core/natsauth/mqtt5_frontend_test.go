// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestMQTT5FrontendPermissionsAreScopedToTransport(t *testing.T) {
	const instance = "inst-1"
	grant, err := MQTT5FrontendPermissions(instance, false)
	require.NoError(t, err)
	locks := messaging.KvStreamName(messaging.LockBucketName(instance))
	expectedPublish := append(messaging.MQTT5PublishSubjects(instance, false),
		messaging.MQTT5AuthorizeSubject(instance), messaging.MQTT5HealthSubject(instance),
		messaging.MQTT5MemberSubject(instance, "*"), messaging.MQTT5OwnerSubject(instance),
		messaging.MQTT5ControlReply(instance, "*"), messaging.MQTT5PresenceSubject(instance),
		"$JS.API.STREAM.INFO."+locks, "$JS.API.DIRECT.GET."+locks+"."+messaging.MQTT5OwnerSubject(instance))
	require.ElementsMatch(t, expectedPublish, grant.Publish.Allow)
	require.ElementsMatch(t, append(messaging.MQTT5SubscribeSubjects(instance),
		messaging.MQTT5ControlSubject(instance, "*"), messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)+".>"),
		grant.Subscribe.Allow)
	require.NotContains(t, grant.Publish.Allow, messaging.DeviceUplinkWildcard(instance))
	withRaw, err := MQTT5FrontendPermissions(instance, true)
	require.NoError(t, err)
	require.ElementsMatch(t, append(expectedPublish, messaging.DeviceUplinkWildcard(instance)), withRaw.Publish.Allow)
}
