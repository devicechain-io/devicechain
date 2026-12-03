// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"errors"
	"slices"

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

// MQTT5FrontendPermissions grants only enabled device routes, the sealed door,
// and read-only checks of the platform MQTT message store and its durables.
func MQTT5FrontendPermissions(instanceId string, rawUplinks bool) (Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return Permissions{}, err
	}
	g := newGrant()
	i := instanceId
	for _, subject := range messaging.MQTT5PublishSubjects(i, rawUplinks) {
		g.publish(subject, messaging.MqttMsgsSubject(subject))
	}
	g.publish(messaging.MQTT5AuthorizeSubject(i), messaging.MQTT5HealthSubject(i), messaging.MQTT5MemberSubject(i, "*"),
		messaging.MQTT5OwnerSubject(i), messaging.MQTT5ControlReply(i, "*"), messaging.MQTT5PresenceSubject(i))
	locks := messaging.KvStreamName(messaging.LockBucketName(i))
	g.api("STREAM.INFO."+locks, "DIRECT.GET."+locks+"."+messaging.MQTT5OwnerSubject(i))
	g.subscribe(messaging.MQTT5ControlSubject(i, "*"))
	g.subscribe(messaging.MQTT5StoredSubject(i))
	g.api("STREAM.INFO." + messaging.MqttMessageStore)
	for _, durable := range messaging.MqttFailClosedDurables(i) {
		g.api("CONSUMER.INFO." + messaging.MqttMessageStore + "." + durable.Name)
	}
	g.subscribe(messaging.MQTT5SubscribeSubjects(i)...)
	g.subscribe(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + ".>")
	return Permissions{
		Publish:   &Rules{Allow: sortedKeys(g.pub)},
		Subscribe: &Rules{Allow: sortedKeys(g.sub)},
	}, nil
}

// AddMQTT5FrontendLogin adds the MQTT 5 Preview listener's login block to a ServiceUsers map, for
// a broker rendered with the listener turned on. It is NOT part of ServiceUsers: a broker for an
// instance that has not turned the Preview on must not carry a dormant login able to assert device
// identity.
func AddMQTT5FrontendLogin(instanceId string, users map[string]map[string]Permissions, rawUplinks bool) error {
	p, err := MQTT5FrontendPermissions(instanceId, rawUplinks)
	if err != nil {
		return err
	}
	if users[AppAccount] == nil {
		users[AppAccount] = map[string]Permissions{}
	}
	door := messaging.MQTT5AuthorizeSubject(instanceId)
	health := messaging.MQTT5HealthSubject(instanceId)
	legacyDoors := messaging.MQTT5LegacyDoorSubjects(instanceId)
	stored := messaging.MQTT5StoredSubject(instanceId)
	presence := messaging.MQTT5PresenceSubject(instanceId)
	inbox := messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + ".>"
	for user, perms := range users[AppAccount] {
		pub, sub := Rules{}, Rules{}
		if perms.Publish != nil {
			pub = *perms.Publish
		}
		if perms.Subscribe != nil {
			sub = *perms.Subscribe
		}
		pub.Deny = append(slices.Clone(pub.Deny), door, health, stored, presence, messaging.SessionKickSubject(instanceId),
			messaging.MQTT5MemberSubject(instanceId, "*"), messaging.MQTT5OwnerSubject(instanceId), messaging.MQTT5ControlReply(instanceId, "*"))
		pub.Deny = append(pub.Deny, legacyDoors...)
		if user == LoginUser(sessionKickResponderArea) || user == LoginUser(calloutArea) {
			pub.Allow = append(slices.Clone(pub.Allow), messaging.MQTT5ControlSubject(instanceId, "*"))
			sub.Allow = append(slices.Clone(sub.Allow), messaging.MQTT5ControlReply(instanceId, "*"))
			if user == LoginUser(sessionKickResponderArea) {
				sub.Allow = append(sub.Allow, messaging.MQTT5SessionKickSubject(instanceId), presence)
			}
			slices.Sort(pub.Allow)
			slices.Sort(sub.Allow)
		} else {
			pub.Deny = append(pub.Deny, messaging.MQTT5ControlSubject(instanceId, "*"))
			sub.Deny = append(slices.Clone(sub.Deny), messaging.MQTT5ControlReply(instanceId, "*"), messaging.MQTT5SessionKickSubject(instanceId), presence)
		}
		kickInbox := messaging.MQTT5SessionKickInbox(instanceId, "*")
		if user == LoginUser(sessionKickResponderArea) {
			pub.Allow = append(pub.Allow, kickInbox)
			slices.Sort(pub.Allow)
		} else {
			pub.Deny = append(pub.Deny, kickInbox)
		}
		if user == LoginUser(sessionKickRequesterArea) {
			sub.Allow = append(sub.Allow, kickInbox)
			slices.Sort(sub.Allow)
		} else {
			pub.Deny = append(pub.Deny, messaging.MQTT5SessionKickSubject(instanceId))
			sub.Deny = append(slices.Clone(sub.Deny), kickInbox)
		}
		sub.Deny = append(slices.Clone(sub.Deny), inbox, stored, messaging.MqttMsgsSubject(">"), messaging.MQTT5ControlSubject(instanceId, "*"))
		if user == ServiceUser {
			// This broad transitional login could otherwise change the store behind
			// the Preview writer or create a stream that captures a protected inbox.
			pub.Deny = append(pub.Deny, "$JS.API.STREAM.CREATE.>", "$JS.API.STREAM.UPDATE.>",
				"$JS.API.STREAM.PURGE."+messaging.MqttMessageStore, "$JS.API.STREAM.DELETE."+messaging.MqttMessageStore,
				"$JS.API.STREAM.MSG.DELETE."+messaging.MqttMessageStore,
				"$JS.API.CONSUMER.DELETE."+messaging.MqttMessageStore+".>",
				"$JS.API.STREAM.PURGE."+messaging.KvStreamName(messaging.LockBucketName(instanceId)),
				"$JS.API.STREAM.DELETE."+messaging.KvStreamName(messaging.LockBucketName(instanceId)),
				"$JS.API.STREAM.MSG.DELETE."+messaging.KvStreamName(messaging.LockBucketName(instanceId)))
			for _, subject := range messaging.MQTT5PublishSubjects(instanceId, true) {
				stored := messaging.MqttMsgsSubject(subject)
				if !slices.Contains(pub.Deny, stored) {
					pub.Deny = append(pub.Deny, stored)
				}
			}
		}
		nonce := messaging.MQTT5NonceSubject(instanceId, "*")
		replay := messaging.MQTT5ReplayStream(instanceId)
		legacyNonce := "$KV." + messaging.LockBucketName(instanceId) + ".mqtt5-auth.*"
		if user == LoginUser(calloutArea) {
			pub.Allow = append(slices.Clone(pub.Allow), nonce, jsAPI+"STREAM.INFO."+messaging.KvStreamName(messaging.LockBucketName(instanceId)),
				jsAPI+"STREAM.INFO."+replay, jsAPI+"STREAM.CREATE."+replay, messaging.MQTT5SessionKickSubject(instanceId))
			sub.Allow = append(slices.Clone(sub.Allow), health)
			slices.Sort(sub.Allow)
			slices.Sort(pub.Allow)
		} else {
			pub.Deny = append(pub.Deny, nonce)
			pub.Deny = append(pub.Deny, "$JS.API.STREAM.DELETE."+replay, "$JS.API.STREAM.PURGE."+replay,
				"$JS.API.STREAM.MSG.DELETE."+replay)
			pub.Deny = append(pub.Deny, inbox)
			sub.Deny = append(sub.Deny, door, health)
			sub.Deny = append(sub.Deny, legacyDoors...)
		}
		pub.Deny = append(pub.Deny, legacyNonce)
		slices.Sort(pub.Deny)
		slices.Sort(sub.Deny)
		perms.Publish, perms.Subscribe = &pub, &sub
		users[AppAccount][user] = perms
	}
	p.Publish.Deny = []string{inbox, stored}
	p.Subscribe.Deny = []string{door, health}
	users[AppAccount][MQTT5FrontendUser] = p
	return nil
}
