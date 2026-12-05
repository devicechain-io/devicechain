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

// MQTT5FrontendPermissions grants only enabled device routes (live, for QoS 0), their images in
// the Preview's QoS 1 work queues, the sealed door, and read-only checks of those queues. It names
// neither the gateway's "$MQTT.msgs." store nor its durables: the Preview no longer appends there.
func MQTT5FrontendPermissions(instanceId string, rawUplinks bool) (Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return Permissions{}, err
	}
	g := newGrant()
	i := instanceId
	g.publish(messaging.MQTT5PublishSubjects(i, rawUplinks)...)
	g.publish(messaging.MQTT5QueuePublishSubjects(i, rawUplinks)...)
	g.publish(messaging.MQTT5HandoffHealthSubject(i))
	g.subscribe(messaging.MQTT5HandoffHealthReply(i, "*"))
	for _, lane := range messaging.MQTT5Lanes() {
		g.api("STREAM.INFO." + messaging.MQTT5QueueStream(i, lane))
	}
	g.publish(messaging.MQTT5AuthorizeSubject(i), messaging.MQTT5HealthSubject(i), messaging.MQTT5MemberSubject(i, "*"),
		messaging.MQTT5OwnerSubject(i), messaging.MQTT5ControlReply(i, "*"), messaging.MQTT5PresenceSubject(i))
	locks := messaging.KvStreamName(messaging.LockBucketName(i))
	g.api("STREAM.INFO."+locks, "DIRECT.GET."+locks+"."+messaging.MQTT5OwnerSubject(i))
	g.subscribe(messaging.MQTT5ControlSubject(i, "*"))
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
	return addMQTT5Preview(instanceId, users, rawUplinks, true)
}

// AddMQTT5PreviewDrainGrants renders a broker for an instance DRAINING the Preview: the listener is
// gone and so is its login, but event-sources keeps its readers on the queues to hand off what they
// still hold, and every other login stays fenced off them exactly as while the Preview ran.
func AddMQTT5PreviewDrainGrants(instanceId string, users map[string]map[string]Permissions, rawUplinks bool) error {
	return addMQTT5Preview(instanceId, users, rawUplinks, false)
}

// AddMQTT5QueueFences protects the reserved Preview queue namespace independently of the listener
// and workers. Disabling either cannot establish that the broker deleted the queues.
func AddMQTT5QueueFences(instance string, users map[string]map[string]Permissions) {
	for user, perms := range users[AppAccount] {
		pub, sub := Rules{}, Rules{}
		if perms.Publish != nil {
			pub = *perms.Publish
		}
		if perms.Subscribe != nil {
			sub = *perms.Subscribe
		}
		queues := messaging.MQTT5QueueAllSubjects(instance)
		pub.Deny = append(slices.Clone(pub.Deny), queues)
		sub.Deny = append(slices.Clone(sub.Deny), queues)
		if user != LoginUser(mqttGatewayArea) {
			pub.Deny = append(pub.Deny, messaging.MQTT5DecisionRoot(instance)+">")
		}
		sub.Deny = append(sub.Deny, messaging.MQTT5DecisionRoot(instance)+">")
		if user == ServiceUser {
			// Stream configuration can attach an internal consumer to a queue regardless
			// of the login's consumer ACL. Deny mutation for every destination name.
			pub.Deny = append(pub.Deny, "$JS.API.STREAM.CREATE.*", "$JS.API.STREAM.UPDATE.*")
			decision := messaging.MQTT5DecisionStream(instance)
			for _, verb := range []string{"DELETE", "PURGE", "SNAPSHOT", "RESTORE", "MSG.DELETE", "MSG.GET"} {
				pub.Deny = append(pub.Deny, "$JS.API.STREAM."+verb+"."+decision)
			}
			for _, lane := range messaging.MQTT5Lanes() {
				q := messaging.MQTT5QueueStream(instance, lane)
				pub.Deny = append(pub.Deny, "$JS.API.STREAM.PURGE."+q, "$JS.API.STREAM.DELETE."+q,
					"$JS.API.STREAM.SNAPSHOT."+q, "$JS.API.STREAM.RESTORE."+q,
					"$JS.API.STREAM.MSG.GET."+q, "$JS.API.DIRECT.GET."+q, "$JS.API.DIRECT.GET."+q+".>",
					"$JS.API.STREAM.MSG.DELETE."+q, "$JS.API.CONSUMER.DELETE."+q+".>",
					"$JS.API.CONSUMER.CREATE."+q, "$JS.API.CONSUMER.CREATE."+q+".>",
					"$JS.API.CONSUMER.DURABLE.CREATE."+q+".>", "$JS.API.CONSUMER.MSG.NEXT."+q+".>", "$JS.ACK."+q+".>")
			}
		}
		slices.Sort(pub.Deny)
		slices.Sort(sub.Deny)
		perms.Publish, perms.Subscribe = &pub, &sub
		users[AppAccount][user] = perms
	}
}

func addMQTT5Preview(instanceId string, users map[string]map[string]Permissions, rawUplinks, listener bool) error {
	p, err := MQTT5FrontendPermissions(instanceId, rawUplinks)
	if err != nil {
		return err
	}
	if users[AppAccount] == nil {
		users[AppAccount] = map[string]Permissions{}
	}
	AddMQTT5QueueFences(instanceId, users)
	door := messaging.MQTT5AuthorizeSubject(instanceId)
	health := messaging.MQTT5HealthSubject(instanceId)
	handoff := messaging.MQTT5HandoffHealthSubject(instanceId)
	handoffReply := messaging.MQTT5HandoffHealthReply(instanceId, "*")
	legacyDoors := messaging.MQTT5LegacyDoorSubjects(instanceId)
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
		pub.Deny = append(slices.Clone(pub.Deny), door, health, presence,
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
		// Older device-management pods still use the legacy subject during rollout.
		if user == LoginUser(sessionKickRequesterArea) {
			sub.Allow = append(sub.Allow, kickInbox)
			slices.Sort(sub.Allow)
		} else {
			pub.Deny = append(pub.Deny, messaging.MQTT5SessionKickSubject(instanceId))
			if user != ServiceUser {
				pub.Deny = append(pub.Deny, messaging.SessionKickSubject(instanceId))
			}
			sub.Deny = append(slices.Clone(sub.Deny), kickInbox)
		}
		sub.Deny = append(slices.Clone(sub.Deny), inbox, messaging.MqttMsgsSubject(">"), messaging.MQTT5ControlSubject(instanceId, "*"))
		// 🔴 Only the listener appends to the Preview's QoS 1 queues: a record there is a device
		// uplink the platform will hand off as the device's own. No other login may forge one or
		// read the cross-tenant stream of them.
		pub.Deny = append(pub.Deny, handoff)
		sub.Deny = append(sub.Deny, handoffReply)
		if user == LoginUser(mqttGatewayArea) {
			g := newGrant()
			g.publish(handoffReply)
			g.subscribe(handoff)
			decision := messaging.MQTT5DecisionStream(instanceId)
			g.publish(messaging.MQTT5DecisionRoot(instanceId) + "*")
			g.api("STREAM.INFO."+decision, "STREAM.CREATE."+decision, "STREAM.UPDATE."+decision, "STREAM.MSG.GET."+decision, "STREAM.MSG.DELETE."+decision,
				"STREAM.PURGE."+decision)
			for _, lane := range messaging.MQTT5Lanes() {
				q := messaging.MQTT5QueueStream(instanceId, lane)
				d := messaging.MQTT5QueueDurable(instanceId, lane)
				// STREAM.UPDATE only ever raises a queue's caps (messaging.EnsureMQTT5Queue).
				g.api("STREAM.INFO."+q, "STREAM.CREATE."+q, "STREAM.UPDATE."+q, "STREAM.MSG.GET."+q,
					"CONSUMER.INFO."+q+".*", "CONSUMER.DELETE."+q+".*",
					"CONSUMER.CREATE."+q+".*", "CONSUMER.DURABLE.CREATE."+q+".*",
					"CONSUMER.MSG.NEXT."+q+".*")
				g.publish("$JS.ACK." + q + ".*.>")
				pub.Deny = append(pub.Deny, "$JS.API.CONSUMER.CREATE."+q+"."+d, "$JS.API.CONSUMER.DURABLE.CREATE."+q+"."+d)
			}
			pub.Allow = append(slices.Clone(pub.Allow), sortedKeys(g.pub)...)
			sub.Allow = append(slices.Clone(sub.Allow), sortedKeys(g.sub)...)
			slices.Sort(pub.Allow)
			slices.Sort(sub.Allow)
		} else {
			pub.Deny = append(pub.Deny, handoffReply)
			sub.Deny = append(sub.Deny, handoff)
		}
		if user == ServiceUser {
			// The shared login may still serve legacy kick requests, while the Preview
			// lease bucket is reserved for the serving listener and its control plane.
			locks := messaging.KvStreamName(messaging.LockBucketName(instanceId))
			pub.Deny = append(pub.Deny, "$JS.API.STREAM.PURGE."+locks, "$JS.API.STREAM.DELETE."+locks, "$JS.API.STREAM.MSG.DELETE."+locks)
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
	if !listener {
		return nil
	}
	p.Publish.Deny = []string{inbox, handoffReply}
	p.Subscribe.Deny = []string{door, health, handoff}
	users[AppAccount][MQTT5FrontendUser] = p
	return nil
}
