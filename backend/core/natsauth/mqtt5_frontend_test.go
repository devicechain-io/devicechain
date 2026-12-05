// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

// covers reports whether the NATS subject pattern p matches every subject pattern s matches.
func covers(p, s string) bool {
	pt, st := strings.Split(p, "."), strings.Split(s, ".")
	for i, tok := range pt {
		if tok == ">" {
			return i < len(st)
		}
		if i >= len(st) {
			return false
		}
		if tok == "*" {
			if st[i] == ">" {
				return false
			}
			continue
		}
		if tok != st[i] {
			return false
		}
	}
	return len(pt) == len(st)
}

func coveredBy(allow []string, s string) bool {
	return slices.ContainsFunc(allow, func(p string) bool { return covers(p, s) })
}

func TestMQTT5FrontendPermissionsFollowEnabledRoutes(t *testing.T) {
	const instance = "inst-1"
	for _, raw := range []bool{false, true} {
		p, err := MQTT5FrontendPermissions(instance, raw)
		if err != nil {
			t.Fatal(err)
		}
		uplink := messaging.DeviceUplinkSubject(instance, "acme", "sensor-1")
		queued, _ := messaging.MQTT5QueueFor(instance, uplink, true)
		for _, s := range []string{uplink, queued.Subject} {
			if allowed := coveredBy(p.Publish.Allow, s); allowed != raw {
				t.Errorf("raw enabled=%v: %q allowed=%v", raw, s, allowed)
			}
		}
		for _, s := range []string{
			"inst-1.acme.gateways.gateway.devices.child.responses",
			"inst-1.acme.gateways.gateway.devices.child.reports",
			"inst-2.acme.devices.sensor-1.events", "$JS.API.STREAM.CREATE.x",
			"$JS.API.STREAM.UPDATE." + messaging.MqttMessageStore, AuthCalloutRequestSubject,
			// The Preview no longer appends to the gateway store, so its login must not either.
			messaging.MqttMsgsSubject(messaging.DeviceEventsSubject(instance, "acme", "sensor-1")),
			"$JS.API.STREAM.INFO." + messaging.MqttMessageStore,
			// A queue subject that is not the image of an enabled route, and a queue's admin API.
			"$DC.inst-1.mqtt5q.events.acme.devices.sensor-1.commands",
			"$DC.inst-1.mqtt5q.reports.acme.devices.sensor-1.events",
			"$JS.API.STREAM.PURGE." + messaging.MQTT5QueueStream(instance, messaging.MQTT5LaneEvents),
			"$JS.API.CONSUMER.CREATE." + messaging.MQTT5QueueStream(instance, messaging.MQTT5LaneEvents) + ".x",
		} {
			if coveredBy(p.Publish.Allow, s) {
				t.Errorf("listener may publish on %q", s)
			}
		}
		if coveredBy(p.Subscribe.Allow, MqttDeliverySubject) || p.AllowResponses {
			t.Fatal("listener has broker delivery or unrestricted reply permissions")
		}
		for _, s := range messaging.MQTT5PublishSubjects(instance, raw) {
			concrete := strings.ReplaceAll(s, "*", "x")
			queued, ok := messaging.MQTT5QueueFor(instance, concrete, raw)
			if !coveredBy(p.Publish.Allow, s) || !ok || !coveredBy(p.Publish.Allow, queued.Subject) {
				t.Errorf("listener cannot use enabled route %q", s)
			}
		}
		for _, lane := range messaging.MQTT5Lanes() {
			if !coveredBy(p.Publish.Allow, "$JS.API.STREAM.INFO."+messaging.MQTT5QueueStream(instance, lane)) {
				t.Errorf("listener cannot check the %s queue", lane)
			}
		}
	}
}

// Only the listener may knock on its door, and only device-management answers it.
func TestOnlyTheListenerPublishesOnTheMQTT5Door(t *testing.T) {
	door := messaging.MQTT5AuthorizeSubject("inst-1")
	users, err := ServiceUsers("inst-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := AddMQTT5FrontendLogin("inst-1", users, false); err != nil {
		t.Fatal(err)
	}
	for acct, logins := range users {
		for user, p := range logins {
			pub := p.Publish != nil && coveredBy(p.Publish.Allow, door)
			if pub != (user == MQTT5FrontendUser) {
				t.Errorf("%s/%s publish on the door = %v", acct, user, pub)
			}
			sub := p.Subscribe != nil && coveredBy(p.Subscribe.Allow, door)
			if sub != (user == LoginUser("device-management")) {
				t.Errorf("%s/%s subscribe on the door = %v", acct, user, sub)
			}
		}
	}
}

// The default broker carries no dormant identity-asserting login.
func TestServiceUsersHaveNoMQTT5FrontendLogin(t *testing.T) {
	users, err := ServiceUsers("inst-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := users[AppAccount][MQTT5FrontendUser]; ok {
		t.Fatal("ServiceUsers grew the MQTT 5 listener's login")
	}
	if !users[AppAccount][LoginUser(calloutArea)].subscribes(messaging.MQTT5AuthorizeSubject("inst-1")) {
		t.Fatal("the default broker changed device-management's existing permission block")
	}
	if slices.Contains(config.NatsLoginPrincipals(), messaging.MQTT5FrontendPrincipal) {
		t.Fatal("the MQTT 5 listener became a default login principal")
	}
}

func TestPreviewACLsFenceLegacyAndFreshLogins(t *testing.T) {
	const instance = "acme"
	door := messaging.MQTT5AuthorizeSubject(instance)
	inbox := messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + ".>"
	for _, retained := range []bool{false, true} {
		users, err := ServiceUsers(instance)
		if retained {
			users, err = ServiceUsersWithSharedLogin(instance, config.NatsLoginAreas())
		}
		require.NoError(t, err)
		require.NoError(t, AddMQTT5FrontendLogin(instance, users, false))
		for user, p := range users[AppAccount] {
			if user != MQTT5FrontendUser {
				require.Contains(t, p.Publish.Deny, door, user)
				require.Contains(t, p.Subscribe.Deny, inbox, user)
				for _, legacyDoor := range messaging.MQTT5LegacyDoorSubjects(instance) {
					require.Contains(t, p.Publish.Deny, legacyDoor, user)
				}
			}
			if user != LoginUser(calloutArea) {
				require.Contains(t, p.Publish.Deny, inbox, user)
			}
			if user != MQTT5FrontendUser {
				queues := messaging.MQTT5QueueAllSubjects(instance)
				require.Contains(t, p.Publish.Deny, queues, user, "only the listener appends an accepted uplink")
				require.Contains(t, p.Subscribe.Deny, queues, user)
			}
			if user == ServiceUser {
				for _, lane := range messaging.MQTT5Lanes() {
					q := messaging.MQTT5QueueStream(instance, lane)
					require.Contains(t, p.Publish.Deny, "$JS.API.STREAM.MSG.GET."+q)
					require.Contains(t, p.Publish.Deny, "$JS.API.DIRECT.GET."+q)
					require.Contains(t, p.Publish.Deny, "$JS.API.DIRECT.GET."+q+".>")
					for _, op := range []string{"STREAM.PURGE.", "STREAM.DELETE.", "STREAM.MSG.DELETE."} {
						require.Contains(t, p.Publish.Deny, "$JS.API."+op+q, "the shared login may not discard an acknowledged uplink")
					}
				}
			}
		}
	}
}
