// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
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

// The listener's login may do what any device grant may (it enforces the grant itself), and the
// gateway's internal delivery subject is the one device permission it must NOT hold.
func TestMQTT5FrontendLoginCoversEveryDeviceGrant(t *testing.T) {
	p, err := MQTT5FrontendPermissions("inst-1")
	if err != nil {
		t.Fatal(err)
	}
	dev, err := DevicePermissions("inst-1", "acme", "sensor-1", WithDeviceUplink(true))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range dev.Pub.Allow {
		if !coveredBy(p.Publish.Allow, s) {
			t.Errorf("device publish %q is outside the listener's login", s)
		}
	}
	for _, s := range dev.Sub.Allow {
		if s == MqttDeliverySubject {
			if coveredBy(p.Subscribe.Allow, s) {
				t.Errorf("the listener's login reaches the gateway's internal %q", s)
			}
			continue
		}
		if !coveredBy(p.Subscribe.Allow, s) {
			t.Errorf("device subscribe %q is outside the listener's login", s)
		}
	}
}

// 🔴 LEAST PRIVILEGE: nothing outside its instance's device plane, its door and its own inbox.
func TestMQTT5FrontendLoginHoldsNothingElse(t *testing.T) {
	p, err := MQTT5FrontendPermissions("inst-1")
	if err != nil {
		t.Fatal(err)
	}
	if p.AllowResponses || p.Publish.Deny != nil || p.Subscribe.Deny != nil {
		t.Fatalf("unexpected extras in %+v", p)
	}
	for _, s := range append(slices.Clone(p.Publish.Allow), p.Subscribe.Allow...) {
		inbox := strings.HasPrefix(s, messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)+".")
		door := s == messaging.MQTT5AuthorizeSubject("inst-1")
		if !inbox && !door && !strings.HasPrefix(s, "inst-1.*.") {
			t.Errorf("%q is outside the instance's device plane", s)
		}
		if s == ">" || strings.HasPrefix(s, "$JS") || strings.HasPrefix(s, "$SYS") || strings.HasPrefix(s, "$MQTT") ||
			strings.HasPrefix(s, "_INBOX.") || strings.HasPrefix(s, "inst-1.>") {
			t.Errorf("%q is wider than the listener needs", s)
		}
	}
	for _, forbidden := range []string{"$JS.API.STREAM.CREATE.x", "inst-1.acme.device-commands.sensor-1",
		"inst-2.acme.devices.sensor-1.events", "$DC.inst-1.session-kick", AuthCalloutRequestSubject} {
		if coveredBy(p.Publish.Allow, forbidden) {
			t.Errorf("the listener's login may publish %q", forbidden)
		}
	}
	if !coveredBy(p.Publish.Allow, "inst-1.acme.devices.sensor-1.events") {
		t.Error("the listener's login cannot publish device events, which is the one thing it exists to do")
	}
}

// Only the listener may knock on its door, and only device-management answers it.
func TestOnlyTheListenerPublishesOnTheMQTT5Door(t *testing.T) {
	door := messaging.MQTT5AuthorizeSubject("inst-1")
	users, err := ServiceUsers("inst-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := AddMQTT5FrontendLogin("inst-1", users); err != nil {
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
	if slices.Contains(config.NatsLoginPrincipals(), messaging.MQTT5FrontendPrincipal) {
		t.Fatal("the MQTT 5 listener became a default login principal")
	}
}
