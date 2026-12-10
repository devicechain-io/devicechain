// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"slices"

	"github.com/devicechain-io/dc-microservice/messaging"
)

// MQTT5FrontendUser is the broker username of the MQTT 5 Preview listener's own login.
var MQTT5FrontendUser = LoginUser(messaging.MQTT5FrontendPrincipal)

// MQTT5FrontendPermissions is the undeployed listener's APP grant. Queue subjects and
// management APIs belong to the slice 2 logins in the separate Preview and Ops accounts.
func MQTT5FrontendPermissions(instanceId string, rawUplinks bool) (Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return Permissions{}, err
	}
	g := newGrant()
	i := instanceId
	g.publish(messaging.MQTT5PublishSubjects(i, rawUplinks)...)
	g.publish(messaging.MQTT5AuthorizeSubject(i), messaging.MQTT5HealthSubject(i), messaging.MQTT5MemberSubject(i, "*"),
		messaging.MQTT5OwnerSubject(i), messaging.MQTT5ControlReply(i, "*"), messaging.MQTT5PresenceSubject(i))
	locks := messaging.KvStreamName(messaging.LockBucketName(i))
	g.api("STREAM.INFO."+locks, "DIRECT.GET."+locks+"."+messaging.MQTT5OwnerSubject(i))
	g.subscribe(messaging.MQTT5ControlSubject(i, "*"))
	// Every broker session kick, heard outside the responders' queue group and never answered:
	// a device-management pod that predates the Preview revokes through this subject alone.
	g.subscribe(messaging.SessionKickSubject(i))
	g.subscribe(messaging.MQTT5SubscribeSubjects(i)...)
	g.subscribe(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + ".>")
	return Permissions{
		Publish:   &Rules{Allow: sortedKeys(g.pub)},
		Subscribe: &Rules{Allow: sortedKeys(g.sub)},
	}, nil
}

// MQTT5ResponderPermissions is the staged APP grant for device-management when
// running the MQTT 5 responder. The regular area grant works with the Preview off.
// The broker administrator retains ownership of the replay stream.
func MQTT5ResponderPermissions(instance string) (Permissions, error) {
	p, err := AreaPermissions(instance, calloutArea)
	if err != nil {
		return Permissions{}, err
	}
	// The session kicks and evictions reach the listener replicas (messaging.VisitMQTT5Replicas):
	// list the members in the lock bucket, ask each on its control subject, read the replies.
	locks := messaging.KvStreamName(messaging.LockBucketName(instance))
	p.Publish.Allow = append(p.Publish.Allow, messaging.MQTT5NonceSubject(instance, "*"),
		jsAPI+"STREAM.INFO."+messaging.MQTT5ReplayStream(instance),
		messaging.MQTT5ControlSubject(instance, "*"), jsAPI+"STREAM.INFO."+locks)
	p.Subscribe.Allow = append(p.Subscribe.Allow, messaging.MQTT5AuthorizeSubject(instance), messaging.MQTT5HealthSubject(instance),
		messaging.MQTT5ControlReply(instance, "*"))
	slices.Sort(p.Publish.Allow)
	slices.Sort(p.Subscribe.Allow)
	p.Publish.Allow = slices.Compact(p.Publish.Allow)
	p.Subscribe.Allow = slices.Compact(p.Subscribe.Allow)
	return p, nil
}
