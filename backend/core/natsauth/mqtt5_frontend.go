// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/messaging"
)

// MQTT5FrontendUser is the broker username of the MQTT 5 Preview listener's own login.
var MQTT5FrontendUser = LoginUser(messaging.MQTT5FrontendPrincipal)

// MQTT5FrontendLogin mints or reuses the opt-in listener's dedicated broker credential.
func MQTT5FrontendLogin(password, deployedHash string) (Login, error) {
	var hash string
	var err error
	if password == "" {
		password, hash, err = generateSysPassword()
	} else {
		hash, err = reuseOrRehash(password, deployedHash)
	}
	if err != nil {
		return Login{}, errors.New("could not prepare the MQTT 5 Preview broker login")
	}
	return Login{User: MQTT5FrontendUser, Password: password, PasswordBcrypt: hash}, nil
}

// MQTT5FrontendPermissions is the broker permission block of the MQTT 5 Preview listener's login.
//
// 🔴 THIS LOGIN ASSERTS DEVICE IDENTITY. Every other platform login carries ServicePublishDeny, so
// none can put a message on a device's events, raw-uplink or gateway-child subject: that is what
// lets the capture readers trust the subject a message arrived on. The broker's MQTT gateway is
// the one publisher that may, because it enforces each device's signed grant before publishing.
// The MQTT 5 listener does the same in its own process (it verifies the grant device-management
// signs and holds every PUBLISH and SUBSCRIBE to it), so its login is the SECOND such publisher,
// and its password is worth as much as the callout's issuer seed. It is held in a Secret of its
// own that only the listener's pods mount.
//
// What it may do is therefore the union of every device grant (DevicePermissions with the tenant
// and the device as wildcards, raw uplinks included because a device's own grant gates them),
// plus two things a device cannot:
//   - publish on the authorization door (messaging.MQTT5AuthorizeSubject), which no other login
//     may;
//   - read its own reply inbox, where JetStream publish acknowledgements and the door's answers
//     arrive.
//
// It holds nothing else: no JetStream API (a publish needs none), no allow_responses, no subject
// outside its instance, and none of the gateway's internal $MQTT subjects.
func MQTT5FrontendPermissions(instanceId string) (Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return Permissions{}, err
	}
	g := newGrant()
	const w = "*"
	i := instanceId
	g.publish(
		messaging.DeviceEventsSubject(i, w, w),
		messaging.DeviceUplinkSubject(i, w, w),
		messaging.DeviceScopedSubject(i, w, messaging.SubjectCommandResponses, w),
		messaging.DeviceScopedSubject(i, w, messaging.SubjectDeviceReports, w),
		messaging.GatewayLeafWildcard(i, w, w, messaging.SegmentEvents),
		messaging.GatewayLeafWildcard(i, w, w, messaging.SegmentResponses),
		messaging.GatewayLeafWildcard(i, w, w, messaging.SegmentReports),
		messaging.MQTT5AuthorizeSubject(i),
	)
	g.subscribe(
		messaging.DeviceScopedSubject(i, w, messaging.SubjectDeviceCommands, w),
		messaging.DeviceScopedSubject(i, w, messaging.SubjectDeviceDesired, w),
		messaging.GatewayLeafWildcard(i, w, w, messaging.SegmentCommands),
		messaging.GatewayLeafWildcard(i, w, w, messaging.SegmentDesired),
		messaging.GatewayNoticesSubject(i, w, w),
		messaging.GatewayAcceptsSubject(i, w, w),
		messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)+".>",
	)
	return Permissions{
		Publish:   &Rules{Allow: sortedKeys(g.pub)},
		Subscribe: &Rules{Allow: sortedKeys(g.sub)},
	}, nil
}

// AddMQTT5FrontendLogin adds the MQTT 5 Preview listener's login block to a ServiceUsers map, for
// a broker rendered with the listener turned on. It is NOT part of ServiceUsers: a broker for an
// instance that has not turned the Preview on must not carry a dormant login able to assert device
// identity.
func AddMQTT5FrontendLogin(instanceId string, users map[string]map[string]Permissions) error {
	p, err := MQTT5FrontendPermissions(instanceId)
	if err != nil {
		return err
	}
	if users[AppAccount] == nil {
		users[AppAccount] = map[string]Permissions{}
	}
	users[AppAccount][MQTT5FrontendUser] = p
	return nil
}
