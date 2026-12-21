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
		MQTT5StampedAuthorizeSubject(instance), MQTT5StampedHealthSubject(instance), messaging.MQTT5PolicySubject(instance),
		messaging.MQTT5MemberSubject(instance, "*"), messaging.MQTT5OwnerSubject(instance),
		messaging.MQTT5ControlReply(instance, "*"), messaging.MQTT5PresenceSubject(instance),
		"$JS.API.STREAM.INFO."+locks, "$JS.API.DIRECT.GET."+locks+"."+messaging.MQTT5OwnerSubject(instance))
	require.ElementsMatch(t, expectedPublish, grant.Publish.Allow)
	require.ElementsMatch(t, append(messaging.MQTT5SubscribeSubjects(instance),
		messaging.MQTT5ControlSubject(instance, "*"), messaging.SessionKickSubject(instance),
		messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)+".>"),
		grant.Subscribe.Allow)
	require.NotContains(t, grant.Publish.Allow, messaging.DeviceUplinkWildcard(instance))
	withRaw, err := MQTT5FrontendPermissions(instance, true)
	require.NoError(t, err)
	require.ElementsMatch(t, append(expectedPublish, messaging.DeviceUplinkWildcard(instance)), withRaw.Publish.Allow)
}

func TestMQTT5ResponderPermissionsAreOptIn(t *testing.T) {
	const instance = "inst-1"
	regular, err := AreaPermissions(instance, "device-management")
	require.NoError(t, err)
	staged, err := MQTT5ResponderPermissions(instance)
	require.NoError(t, err)
	for _, subject := range []string{messaging.MQTT5AuthorizeSubject(instance), messaging.MQTT5HealthSubject(instance),
		MQTT5StampedAuthorizeSubject(instance), MQTT5StampedHealthSubject(instance), messaging.MQTT5PolicySubject(instance)} {
		require.False(t, regular.subscribes(subject))
		require.True(t, staged.subscribes(subject))
		require.False(t, staged.publishes(subject))
	}
	replay := messaging.MQTT5ReplayStream(instance)
	for _, subject := range []string{messaging.MQTT5NonceSubject(instance, "nonce"), jsAPI + "STREAM.INFO." + replay} {
		require.False(t, regular.publishes(subject))
		require.True(t, staged.publishes(subject))
	}
	for _, verb := range []string{"CREATE", "UPDATE", "DELETE", "PURGE"} {
		require.False(t, staged.publishes(jsAPI+"STREAM."+verb+"."+replay))
	}
	// The Preview session kicks and evictions: ask each listener replica, read its answer.
	require.False(t, regular.publishes(messaging.MQTT5ControlSubject(instance, "member")))
	require.True(t, staged.publishes(messaging.MQTT5ControlSubject(instance, "member")))
	require.True(t, staged.subscribes(messaging.MQTT5ControlReply(instance, "reply")))
	require.False(t, staged.publishes(messaging.MQTT5ControlReply(instance, "reply")))
	require.False(t, staged.subscribes(messaging.MQTT5ControlSubject(instance, "member")))
	require.True(t, staged.publishes(jsAPI+"STREAM.INFO."+messaging.KvStreamName(messaging.LockBucketName(instance))))
	require.False(t, staged.publishes(messaging.MQTT5ControlSubject("other", "member")))
	require.False(t, staged.publishes(messaging.MQTT5NonceSubject("other", "nonce")))
	require.True(t, staged.AllowResponses)
}

// 🔴 THE POLICY QUESTION HAS A ROUTE NO CONNECT DOOR SHARES. A responder that predates the question
// subscribes only to the CONNECT doors, so a question sent on one of them can land on it and be
// dropped; one on its own versioned subject reaches only a responder that answers it.
func TestMQTT5PolicySubjectIsItsOwnVersionedRoute(t *testing.T) {
	const instance = "inst-1"
	policy := messaging.MQTT5PolicySubject(instance)
	for _, door := range []string{messaging.MQTT5AuthorizeSubject(instance), messaging.MQTT5HealthSubject(instance),
		MQTT5StampedAuthorizeSubject(instance), MQTT5StampedHealthSubject(instance)} {
		require.NotEqual(t, door, policy)
		require.False(t, subjectMatches(door, policy), "%s would also receive policy questions", door)
	}
	require.Equal(t, "$DC.inst-1.mqtt5-policy.v1", policy, "a renamed route strands every listener of the other version")
	listener, err := MQTT5FrontendPermissions(instance, false)
	require.NoError(t, err)
	require.True(t, listener.publishes(policy))
	require.False(t, listener.subscribes(policy), "the listener must not answer its own questions")
	require.False(t, listener.publishes(messaging.MQTT5PolicySubject("other")))
	responder, err := MQTT5ResponderPermissions(instance)
	require.NoError(t, err)
	require.True(t, responder.subscribes(policy))
	require.False(t, responder.publishes(policy))
}
