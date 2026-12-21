// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
)

// MQTT5FrontendUser is the broker username of the MQTT 5 Preview listener's own login.
var MQTT5FrontendUser = LoginUser(messaging.MQTT5FrontendPrincipal)

// Stamped grants use distinct subjects so a v1.15 responder cannot claim a request.
func MQTT5StampedAuthorizeSubject(instance string) string {
	return messaging.MQTT5AuthorizeSubject(instance) + ".stamped"
}

func MQTT5StampedHealthSubject(instance string) string {
	return messaging.MQTT5HealthSubject(instance) + ".stamped"
}

const tenantIncarnationTag = "dc-tenant-incarnation-"

func WithMQTT5TenantIncarnation(incarnation time.Time) GrantOption {
	return func(g *grantOptions) { g.tenantIncarnation = incarnation }
}

// WithMQTT5TenantIncarnationFrom reads the incarnation when the grant is signed, so a check
// that runs after the options are built can still withdraw the stamp (zero signs none).
func WithMQTT5TenantIncarnationFrom(incarnation *time.Time) GrantOption {
	return func(g *grantOptions) { g.tenantIncarnation = *incarnation }
}

func MQTT5TenantIncarnation(tags []string) time.Time {
	var incarnation time.Time
	for _, tag := range tags {
		value, found := strings.CutPrefix(tag, tenantIncarnationTag)
		if !found {
			continue
		}
		ns, err := strconv.ParseInt(value, 10, 64)
		if err != nil || ns <= 0 || !incarnation.IsZero() {
			return time.Time{}
		}
		incarnation = time.Unix(0, ns).UTC()
	}
	return incarnation
}

const MQTT5HandoffAPPPrincipal = "mqtt5-handoff"

var MQTT5HandoffAPPUser = LoginUser(MQTT5HandoffAPPPrincipal)

// MQTT5HandoffAPPPermissions authorizes the handoff to republish device routes
// on its dedicated APP login. Ordinary service logins retain their device
// subject denies, even when the Preview account exists.
func MQTT5HandoffAPPPermissions(instance string, rawUplinks bool) (Permissions, error) {
	if err := checkInstanceToken(instance); err != nil {
		return Permissions{}, err
	}
	g := newGrant()
	g.publish(messaging.MQTT5PublishSubjects(instance, rawUplinks)...)
	for _, suffix := range []string{streams.DeviceEventsCapture, streams.CommandResponses, streams.DeviceReports} {
		g.api("STREAM.INFO." + messaging.StreamName(instance, suffix))
	}
	g.subscribe(messaging.InboxPrefix(MQTT5HandoffAPPPrincipal) + ".>")
	return Permissions{Publish: &Rules{Allow: sortedKeys(g.pub)}, Subscribe: &Rules{Allow: sortedKeys(g.sub)}}, nil
}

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
	g.publish(MQTT5StampedAuthorizeSubject(i), MQTT5StampedHealthSubject(i))
	g.publish(messaging.MQTT5PolicySubject(i))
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
	return mqtt5ResponderPermissions(instance, p), nil
}

func mqtt5ResponderPermissions(instance string, p Permissions) Permissions {
	publish, subscribe := *p.Publish, *p.Subscribe
	publish.Allow, subscribe.Allow = slices.Clone(publish.Allow), slices.Clone(subscribe.Allow)
	p.Publish, p.Subscribe = &publish, &subscribe
	// The session kicks and evictions reach the listener replicas (messaging.VisitMQTT5Replicas):
	// list the members in the lock bucket, ask each on its control subject, read the replies.
	locks := messaging.KvStreamName(messaging.LockBucketName(instance))
	p.Publish.Allow = append(p.Publish.Allow, messaging.MQTT5NonceSubject(instance, "*"),
		jsAPI+"STREAM.INFO."+messaging.MQTT5ReplayStream(instance),
		messaging.MQTT5ControlSubject(instance, "*"), jsAPI+"STREAM.INFO."+locks)
	p.Subscribe.Allow = append(p.Subscribe.Allow, messaging.MQTT5AuthorizeSubject(instance), messaging.MQTT5HealthSubject(instance),
		MQTT5StampedAuthorizeSubject(instance), MQTT5StampedHealthSubject(instance), messaging.MQTT5PolicySubject(instance),
		messaging.MQTT5ControlReply(instance, "*"))
	slices.Sort(p.Publish.Allow)
	slices.Sort(p.Subscribe.Allow)
	p.Publish.Allow = slices.Compact(p.Publish.Allow)
	p.Subscribe.Allow = slices.Compact(p.Subscribe.Allow)
	return p
}
