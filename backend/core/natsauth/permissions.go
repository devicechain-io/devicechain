// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/durability"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
)

// This file GENERATES the broker permissions of every platform login from the declarations the
// services are already held to: core/streams (who writes, reads and administers each stream, and
// under which consumer name), core/kv (who writes and reads each bucket) and the control-subject
// builders in core/messaging. dcctl calls AreaPermissions at render time and hands the broker the
// result verbatim, and every area's permission test configures its embedded broker from the same
// call, so there is no second description of what an area may do to keep in step with the first.
// A declaration drives the in-process refusal (messaging/catalog.go), the test broker and the
// real broker.
//
// 🔴 WHAT A GRANT IS EXACT ABOUT, AND WHAT IT IS NOT. A stream or bucket is named, never
// wildcarded; a durable consumer is named exactly (the name is derived from the same declaration
// that creates it), so one area cannot rewrite, steal from or ack another's. A writer's publish
// subjects are its streams' own subjects. NO AREA CAN CREATE, UPDATE OR DELETE A STREAM OR A
// BUCKET: those verbs, which let a login give a stream any subjects, a RePublish or a subject
// transform, belong to the broker administrator (AdminPermissions) alone. The named exceptions
// are the MQTT gateway's own stores (event-sources) and the retirement of the old shared-account
// sign-in buckets (user-management), each beside its reason in exceptionGrant. NO GRANT NAMES A
// CONSUMER WITH A WILDCARD ON A MESSAGE STREAM either: the reads that once needed one (a replay, a
// live-gap fill, a rule preview) are reads by sequence, which create no consumer. The wildcard
// consumer verbs that remain are on streams an area owns and nobody else trusts: the key-value
// streams it opens (a watch or a key listing is an ordered consumer the client library names) and the
// MQTT gateway's session store. TestNoAreaHoldsAWildcardConsumerNameOnAMessageStream pins it.

// jsAPI is the JetStream API subject prefix every administrative request is published under.
const jsAPI = "$JS.API."

// Rules is one direction's allow and deny lists, in the shape nats-server's configuration reads.
type Rules struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// Permissions is one login's permission block, serialised exactly as nats-server's configuration
// (and the nats chart's config.merge) reads it. The lists are sorted and de-duplicated, so the
// same inputs always produce the same bytes and a diff of two renders is a diff of the grants.
type Permissions struct {
	Publish   *Rules `json:"publish,omitempty"`
	Subscribe *Rules `json:"subscribe,omitempty"`
	// AllowResponses lets the login publish ONE reply to a message it received that carried a
	// reply subject, for a bounded time, with no publish grant on the reply subject itself. It is
	// how a responder (the device callout, the session-kick and tenant-purge handlers, a census)
	// answers a requester's per-area inbox without being allowed to publish into any inbox.
	AllowResponses bool `json:"allow_responses,omitempty"`
}

// grant accumulates one login's lists.
type grant struct {
	pub, sub map[string]struct{}
	// denyPub are publish subjects withheld from an allow that is wider than they are. A deny wins
	// over an allow in nats-server, so it carves an exact name out of a wildcard grant.
	denyPub map[string]struct{}
}

func newGrant() *grant {
	return &grant{pub: map[string]struct{}{}, sub: map[string]struct{}{}, denyPub: map[string]struct{}{}}
}

// apiDeny withholds "$JS.API.<tail>" from the allow-list.
func (g *grant) apiDeny(tails ...string) {
	for _, t := range tails {
		g.denyPub[jsAPI+t] = struct{}{}
	}
}

func (g *grant) publish(subjects ...string) {
	for _, s := range subjects {
		g.pub[s] = struct{}{}
	}
}

func (g *grant) subscribe(subjects ...string) {
	for _, s := range subjects {
		g.sub[s] = struct{}{}
	}
}

// api grants publish on "$JS.API.<tail>" for each tail.
func (g *grant) api(tails ...string) {
	for _, t := range tails {
		g.pub[jsAPI+t] = struct{}{}
	}
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// permissions finishes the grant. The device-events deny rides on every login, as it did on the
// shared one: nothing the platform writes is in that namespace, and an allow-list that one day
// grew a wildcard over it must not become a way to forge a device.
func (g *grant) permissions(responses bool) Permissions {
	deny := append(ServicePublishDeny(), sortedKeys(g.denyPub)...)
	return Permissions{
		Publish:        &Rules{Allow: sortedKeys(g.pub), Deny: deny},
		Subscribe:      &Rules{Allow: sortedKeys(g.sub)},
		AllowResponses: responses,
	}
}

// Areas that hold a role no catalog can express because the subject is not a stream's. Each one
// is named here, next to its reason, and the grant follows from the NAME of the area, so an area
// that is renamed breaks the build of the test that pins it rather than the broker.
const (
	// calloutArea answers the broker's device authorization requests.
	calloutArea = "device-management"
	// detectPurgeResponderArea evaluates tenant eviction requests for the DETECT engine; the
	// requester is detectPurgeRequesterArea.
	detectPurgeResponderArea = "event-processing"
	detectPurgeRequesterArea = "user-management"
	// sessionKickResponderArea owns the system-account login that ends a device's session; the
	// requester, which asks it to when a credential is revoked, is sessionKickRequesterArea.
	sessionKickResponderArea = "event-sources"
	sessionKickRequesterArea = "device-management"
	// mqttGatewayArea administers the MQTT gateway's message store (the fail-closed loop).
	mqttGatewayArea = "event-sources"
	// mqttBackoffArea answers device connects and backs them off while the gateway's message
	// store is deep: it reads the store's depth.
	mqttBackoffArea = "device-management"
	// gatewayNoticeArea tells a gateway that a publish it made for a child was refused (the
	// resolver's NotGatewayChild verdict): a core publish on the gateway's own notices subject.
	gatewayNoticeArea = "device-management"
	// gatewayAcceptArea tells a gateway which of its events the platform has durably accepted
	// (the capture reader's settle), or shed at the tenant's ceiling: a core publish on the
	// gateway's own accepts and notices subjects.
	gatewayAcceptArea = "event-sources"
	// gatewayCommandArea sends the commands of devices behind a gateway on the gateway's own
	// subjects, reads the answers the gateway sends for them, and hears when its agent connects.
	gatewayCommandArea = "command-delivery"
	// tenantPurgeArea erases a deleted tenant's data across every stream and bucket.
	tenantPurgeArea = "user-management"
)

// AuthCalloutRequestSubject is the subject nats-server publishes a device authorization request
// on, in the callout's account.
const AuthCalloutRequestSubject = "$SYS.REQ.USER.AUTH"

// AreaPermissions is the broker permission block of one area's login in the platform account.
//
// It fails for an area that holds no login (mcp, ai-inference, automation: none opens a broker
// connection) and for an instance id that is not a single subject token, because the instance id
// is spliced into every subject and stream name below.
func AreaPermissions(instanceId, area string) (Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return Permissions{}, err
	}
	if !config.NeedsNatsLogin(area) {
		return Permissions{}, fmt.Errorf("natsauth: area %q holds no broker login, so it has no permissions to generate", area)
	}
	g := newGrant()

	// Replies. The area's connections use "_INBOX_<area>" (messaging.InboxPrefix); pull fetches,
	// request replies, KV reads and push deliveries all arrive there, and nowhere else is readable.
	g.subscribe(messaging.InboxPrefix(area) + ".>")

	for _, st := range streams.All {
		streamGrant(g, instanceId, area, st)
	}
	for _, b := range kv.All {
		bucketGrant(g, instanceId, area, b)
	}
	controlGrant(g, instanceId, area)
	exceptionGrant(g, instanceId, area)
	if messaging.RequestsIngestReadingAdmission(area) {
		g.publish(messaging.IngestReadingAdmissionSubject(instanceId))
	}
	if area == "event-management" {
		g.subscribe(messaging.IngestReadingAdmissionSubject(instanceId))
	}

	// Every area may answer a request it received (a census, a purge, a kick, an authorization):
	// the reply goes to the requester's own inbox through allow_responses, not through a grant on
	// any inbox.
	return g.permissions(true), nil
}

// checkInstanceToken refuses an instance id that would not be one token of a subject.
func checkInstanceToken(instanceId string) error {
	if instanceId == "" || strings.ContainsAny(instanceId, ".*> \t\r\n") {
		return fmt.Errorf("natsauth: instance id %q is not a single subject token", instanceId)
	}
	return nil
}

// streamGrant adds what area may do to one declared stream.
func streamGrant(g *grant, instance, area string, st streams.Stream) {
	var mine []streams.Reader
	for _, r := range streams.ReadersOf(st.Suffix) {
		if r.Area == area {
			mine = append(mine, r)
		}
	}
	writes := streams.Writes(st.Suffix, area)
	opens := streams.Administers(st.Suffix, area)
	if !writes && !opens && len(mine) == 0 {
		return
	}
	name := messaging.StreamName(instance, st.Suffix)

	// Looking at the stream: the start-time verification reads its configuration, the sampler and
	// the writers' backpressure read its state. Looking is all an area does to a stream's
	// configuration; the broker administrator creates and changes it.
	g.api("STREAM.INFO." + name)
	if st.Suffix == streams.MaxDeliveries && len(mine) != 0 {
		g.publish(messaging.RecorderRetrySubject(instance, area))
	}

	if writes || (st.Suffix == streams.DeviceEventsCapture && area == mqttGatewayArea) {
		// Writers follow stream leaders; event-sources also samples capture elections.
		g.subscribe(messaging.StreamLeaderElectedSubject(name))
	}
	if writes {
		g.publish(messaging.StreamSubjects(instance, st.Suffix)...)
		// A stream that refuses its writers when a reader falls behind is gated by that reader's
		// backlog, which the writer reads off the reader's durable: state only, the writer cannot
		// fetch from or change it.
		// A writer that settles envelope rounds reads the stored message a duplicate PubAck names
		// back by sequence, from the stream it writes (messaging.RoundPublisher.Get). Only that
		// read: no consumer, no delete.
		if streams.ReadsBack(st.Suffix, area) {
			g.api("STREAM.MSG.GET."+name, "DIRECT.GET."+name, "DIRECT.GET."+name+".>")
		}
		// Desired-publish recovery reads individual records from this stream.
		if st.Suffix == streams.DeviceDesired && area == "device-management" {
			g.api("STREAM.MSG.GET."+name, "DIRECT.GET."+name)
		}
		if streams.AppliesBackpressure(st.Suffix) {
			for _, reader := range streams.BackpressureReadersFor(st.Suffix) {
				g.api("CONSUMER.INFO." + name + "." + messaging.DurableName(instance, reader, st.Suffix))
			}
		}
	}

	for _, r := range mine {
		switch r.Mode {
		case streams.ReadDurable, streams.ReadAckFloor:
			for _, d := range messaging.DeclaredDurables(instance, st.Suffix, r) {
				durableVerbs(g, name, d)
			}
			if streams.MaxDeliveriesCaptured(st.Suffix) {
				// The max-delivery recorder fetches the original of a message whose deliveries
				// ran out, from the stream the area reads, and removes it from a work-queue stream
				// once its letter is written.
				// Keep failed-events reads during the v1.12 rolling upgrade. Contract
				// the grant in a later release once all supported predecessors count
				// failed-events give-ups without fetching the original payload.
				g.api("STREAM.MSG.GET."+name, "DIRECT.GET."+name, "DIRECT.GET."+name+".>")
				if st.Retention == streams.RetentionWorkQueue {
					g.api("STREAM.MSG.DELETE." + name)
				}
			}
		case streams.ReadEphemeral:
			// A replay, a live-gap fill and a preview read the stream's past by SEQUENCE: a single get,
			// or a batched direct get, which the stream answers without any consumer (the stream
			// declares AllowDirect for it). The client library names an ephemeral consumer, so its name
			// could not be granted exactly and the grant would reach every other area's durable on the
			// stream; a read by sequence needs only the stream's name.
			g.api("STREAM.MSG.GET."+name, "DIRECT.GET."+name)
		case streams.ReadLive:
			g.subscribe(messaging.StreamSubject(instance, st.Suffix))
		}
	}
}

// durableVerbs grants exactly the verbs a named pull consumer needs on its stream: create or
// update it (with or without the filter subject in the request, and by the legacy durable verb),
// read its state, fetch from it, acknowledge on it, delete it (the ack-floor recreate), and ask
// its leader to move.
func durableVerbs(g *grant, stream, durable string) {
	g.api(
		"CONSUMER.CREATE."+stream+"."+durable,
		"CONSUMER.CREATE."+stream+"."+durable+".>",
		"CONSUMER.DURABLE.CREATE."+stream+"."+durable,
		"CONSUMER.INFO."+stream+"."+durable,
		"CONSUMER.DELETE."+stream+"."+durable,
		"CONSUMER.MSG.NEXT."+stream+"."+durable,
		"CONSUMER.LEADER.STEPDOWN."+stream+"."+durable,
	)
	g.publish("$JS.ACK." + stream + "." + durable + ".>")
}

// bucketGrant adds what area may do to one declared KV bucket in the platform account.
//
// A bucket is a stream (KV_<name>) and a key write is a publish into its subjects, so the writers
// list is a publish grant: whoever may put into device-by-token decides which device an event
// resolves as.
func bucketGrant(g *grant, instance, area string, b kv.Bucket) {
	for _, bucket := range messaging.KvBucketNames(instance, b, area) {
		stream := messaging.KvStreamName(bucket)
		// The client library's bucket lookup reads the account's JetStream limits first.
		g.api("INFO")
		g.api("STREAM.INFO." + stream)
		if b.Name == kv.BucketMqttCaptureGap {
			// KV Get uses direct last-by-subject. The sampler writes this key by
			// revision with KV Create/Update. NATS permissions match subjects.
			subject := "$KV." + bucket + "." + messaging.MqttCaptureGapCheckpointKey(instance)
			g.api("DIRECT.GET." + stream + "." + subject)
			g.publish(subject)
			continue
		}
		if kv.Writes(b.Name, area) {
			g.publish("$KV." + bucket + ".>")
		}
		if kv.Reads(b.Name, area) {
			// A read is a direct get; a watch, a key listing and a history are an ordered
			// consumer the client creates, names and deletes itself.
			g.api(
				"STREAM.MSG.GET."+stream,
				"DIRECT.GET."+stream,
				"DIRECT.GET."+stream+".>",
				"CONSUMER.CREATE."+stream+".>",
				"CONSUMER.INFO."+stream+".*",
				"CONSUMER.DELETE."+stream+".*",
			)
		}
	}
}

// controlGrant adds the core-NATS subjects outside every stream, each built by the code that uses
// it.
func controlGrant(g *grant, instance, area string) {
	// Cross-replica cache eviction: an area that keeps a cache bucket broadcasts evictions for it
	// on its own subject and listens there.
	for _, b := range kv.All {
		if b.Tier == kv.Cache && b.Account == kv.App && slices.Contains(b.Admins(), area) {
			s := messaging.CacheEvictSubjects(instance, area)
			g.publish(s)
			g.subscribe(s)
			break
		}
	}
	// The consumer-leader census: every area with a durable reader asks its own replicas which
	// server they are attached to, and answers.
	if slices.Contains(streams.RecorderAreas(), area) {
		s := messaging.CensusSubject(instance, area)
		g.publish(s)
		g.subscribe(s)
	}
	if area == calloutArea {
		g.subscribe(AuthCalloutRequestSubject)
	}
	if area == gatewayNoticeArea {
		g.publish(messaging.GatewayNoticesWildcard(instance))
	}
	if area == gatewayAcceptArea {
		g.publish(messaging.GatewayAcceptsWildcard(instance))
		g.publish(messaging.GatewayNoticesWildcard(instance))
	}
	if area == gatewayCommandArea {
		g.publish(messaging.GatewayCommandsWildcard(instance))
		g.subscribe(messaging.GatewayResponsesWildcard(instance))
		g.subscribe(messaging.DeviceReportsWildcard(instance))
	}
	if area == detectPurgeResponderArea {
		g.subscribe(messaging.DetectPurgeSubject(instance))
	}
	if area == detectPurgeRequesterArea {
		g.publish(messaging.DetectPurgeSubject(instance))
	}
	if area == sessionKickResponderArea {
		g.subscribe(messaging.SessionKickSubject(instance))
	}
	if area == sessionKickRequesterArea {
		g.publish(messaging.SessionKickSubject(instance))
	}
}

// exceptionGrant adds the two named exceptions to "an area touches what the catalog declares for
// it". Each is something an area does to the broker that no catalog entry describes, kept here,
// next to its reason, so that widening one is a visible edit to this function.
func exceptionGrant(g *grant, instance, area string) {
	switch area {
	case mqttGatewayArea:
		// EVENT-SOURCES OWNS THE MQTT GATEWAY'S STORES. The gateway's streams are created and named
		// by nats-server, so no catalog lists them; event-sources bounds them (ReconcileMqttStores)
		// and runs the fail-closed loop on the message store, which is a runtime state machine
		// rather than a reconcile: it marks and unmarks the stream (UPDATE), creates the stream when
		// the gateway has not yet (CREATE), and creates, moves, drains and deletes its three
		// durables there, reading the messages it holds to forward them. That is stream UPDATE and
		// consumer verbs on streams that carry device traffic, and it is no wider than what the
		// area already does as the authenticated transport that writes inbound-events.
		for _, s := range messaging.MqttStoreNames() {
			g.api("STREAM.INFO."+s, "STREAM.UPDATE."+s)
		}
		g.api("STREAM.CREATE."+messaging.MqttMessageStore,
			"STREAM.MSG.GET."+messaging.MqttMessageStore,
			"DIRECT.GET."+messaging.MqttMessageStore,
			"STREAM.NAMES")
		for _, d := range messaging.MqttFailClosedConsumerNames(instance) {
			durableVerbs(g, messaging.MqttMessageStore, d)
		}
	case mqttBackoffArea:
		// Reading the depth of the MQTT message store (the connect back-off). State only.
		g.api("STREAM.INFO." + messaging.MqttMessageStore)
		// Token reuse needs live capture retention and proof that the store leader
		// has nothing left for the deleted token through its sequence barrier.
		g.api("STREAM.INFO."+messaging.StreamName(instance, streams.DeviceEventsCapture),
			"STREAM.MSG.GET."+messaging.MqttMessageStore)
		for _, d := range messaging.MqttFailClosedConsumerNames(instance) {
			g.api("CONSUMER.INFO." + messaging.MqttMessageStore + "." + d)
		}
		// EVICTING ONE DEVICE'S LEAST RECENTLY USED SESSION (messaging.MqttSessionEvictor), which is
		// how the auth callout bounds the persistent sessions one device holds: read one session
		// record by its subject, delete the consumers it names and then the record, as the gateway's
		// own session clear does. The consumer names are the gateway's own ("{digest}_{nuid}"), so
		// the grant cannot name them; the fail-closed durables are carved out as for the purge.
		// It is no wider than what this login already is: the callout that mints every device's
		// connect grant.
		g.api("STREAM.INFO."+messaging.MqttSessionStore,
			"STREAM.MSG.GET."+messaging.MqttSessionStore,
			"STREAM.MSG.DELETE."+messaging.MqttSessionStore,
			"CONSUMER.DELETE."+messaging.MqttMessageStore+".*",
			"CONSUMER.DELETE."+messaging.MqttPubRelStore+".*")
		for _, d := range messaging.MqttFailClosedConsumerNames(instance) {
			g.apiDeny("CONSUMER.DELETE." + messaging.MqttMessageStore + "." + d)
		}
	case tenantPurgeArea:
		// USER-MANAGEMENT ERASES A DELETED TENANT. It purges the tenant's subjects from every
		// stream the platform declares (and the gateway's subject-carrying stores), deletes the
		// gateway consumers that name the tenant, reads and deletes its session records, and
		// removes its keys from the cache buckets of the areas that keep them. PURGE is the
		// destructive verb the design reserves for this one area: it can delete data, not forge it.
		// A tenant's keys are removed by purging their subjects (never by a KV write), so the area
		// holds no publish grant on any bucket it does not own.
		ledger, _ := messaging.ProjectionPurgeLedger(instance)
		g.api("STREAM.INFO." + ledger)
		// Even without an affinity ledger the eraser must prove all the
		// bucket feeds are absent before choosing its ordinary sweep.
		_, buckets := messaging.ProjectionFeeds(instance, nil)
		for _, bucket := range buckets {
			g.api("STREAM.INFO." + bucket.Stream)
		}
		for _, st := range streams.All {
			if st.Shape == streams.ShapeAdvisory {
				continue
			}
			g.api("STREAM.PURGE." + messaging.StreamName(instance, st.Suffix))
		}
		for _, stream := range messaging.TenantScopedBucketStreams(instance) {
			g.api("STREAM.INFO."+stream, "STREAM.PURGE."+stream)
		}
		// ...and tells the replicas that cache them to let go of the tenant's entries.
		g.publish(messaging.TenantCacheEvictionSubjects(instance))
		for _, s := range []string{messaging.MqttMessageStore, messaging.MqttRetainedStore, messaging.MqttPubRelStore, messaging.MqttQoS2InStore} {
			g.api("STREAM.INFO."+s, "STREAM.PURGE."+s)
		}
		for _, s := range []string{messaging.MqttMessageStore, messaging.MqttPubRelStore} {
			g.api("CONSUMER.LIST."+s, "CONSUMER.DELETE."+s+".*")
		}
		// ...but not event-sources' fail-closed durables. The gateway names its own consumers, so the
		// purge cannot be granted by name, and a wildcard over the message store would let it delete
		// the durables that hold a PUBACKed message until the platform has it: a loss, with no
		// forgery to show for it. The three names are declared (MqttFailClosedConsumerNames), so
		// they are carved out of the wildcard.
		for _, d := range messaging.MqttFailClosedConsumerNames(instance) {
			g.apiDeny("CONSUMER.DELETE." + messaging.MqttMessageStore + "." + d)
		}
		g.api("STREAM.INFO."+messaging.MqttSessionStore,
			"STREAM.MSG.DELETE."+messaging.MqttSessionStore,
			"CONSUMER.CREATE."+messaging.MqttSessionStore+".>",
			"CONSUMER.INFO."+messaging.MqttSessionStore+".*",
			"CONSUMER.DELETE."+messaging.MqttSessionStore+".*")
		// An earlier release kept the sign-in buckets in the shared account; retiring those copies
		// reads and deletes them.
		for _, bucket := range messaging.IdentityBucketNames(instance) {
			stream := messaging.KvStreamName(bucket)
			g.api("STREAM.INFO."+stream, "STREAM.DELETE."+stream)
		}
	}
}

// ServicePermissions is the block of the shared `dc_service` login, retained on an upgraded
// instance so pods that have not yet rolled onto their own login stay connected: no allow-list, a
// publish deny on the device-events namespace. The upgrade after the one that introduced the
// per-area logins retires it; ServiceUsersWithSharedLogin is the only writer of it.
func ServicePermissions() Permissions {
	return Permissions{Publish: &Rules{Deny: ServicePublishDeny()}}
}

// AdminPermissions is the block of the broker-administration login: the right to create, update
// and (for the one declared retention migration) delete the platform account's streams and
// buckets, and to read the one durable the migration waits on. It holds NO publish right on any
// data subject and no subscription beyond its own reply inbox, so the login that can shape the
// broker cannot put anything into it. Its Secret is mounted only by the chart's pre-install and
// pre-upgrade hook Job.
//
// The streams and buckets are every one the catalogs declare, not those of the areas an
// installation deploys: the broker's configuration is rendered once, by dcctl, before anyone has
// said which areas an upgrade adds next, and a stream the administrator is not asked to create is
// a stream nothing here lets it.
func AdminPermissions(instanceId string) (Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return Permissions{}, err
	}
	g := newGrant()
	g.subscribe(messaging.InboxPrefix(config.NatsAdminPrincipal) + ".>")
	// The client library reads the account's JetStream limits before it opens a bucket.
	g.api("INFO")
	// Read-only enumeration, for the operator's own diagnostics (`dcctl ha verify` lists every stream
	// and its consumers). These list names and configuration; they change nothing and carry no
	// message. This is the operator plane's login: the one the instance's Secrets hand to a person
	// who holds them, and the one dcctl presents now that no shared login exists to borrow.
	g.api("STREAM.LIST", "STREAM.NAMES", "CONSUMER.LIST.>", "CONSUMER.NAMES.>")
	// Each stream the administrator shapes it may also ask to hand its leader over (`dcctl upgrade`
	// evens leadership out after the broker rolls), and its consumers' leaders. Named per stream,
	// never as a wildcard: the account is shared, and one instance's administrator must not be
	// able to force an election on another instance's streams, nor on the broker's own MQTT streams.
	// It changes who coordinates a group, never what it holds, and adds no right to read, write
	// or remove a message.
	//
	// The executor READS a group before it moves it (the group's leader and whether its replicas are
	// current), and again afterwards to see it settle: STREAM.INFO for a stream, CONSUMER.INFO for a
	// consumer. A broker drops a publish its login may not make without answering, so a step-down
	// grant without the matching read does not fail visibly: the move times out. CONSUMER.INFO is
	// granted on exactly the consumers the step-down already covers, and returns state only.
	shape := func(stream string) {
		g.api("STREAM.INFO."+stream, "STREAM.CREATE."+stream, "STREAM.UPDATE."+stream,
			"STREAM.LEADER.STEPDOWN."+stream, "CONSUMER.LEADER.STEPDOWN."+stream+".>",
			"CONSUMER.INFO."+stream+".>")
	}
	for _, st := range streams.All {
		name := messaging.StreamName(instanceId, st.Suffix)
		shape(name)
		if st.BackupClass == durability.BackupRequired || st.BackupClass == durability.BackupCheckpoint {
			g.api("STREAM.SNAPSHOT." + name)
			g.publish("$JS.SNAPSHOT.ACK." + name + ".>")
		}
		if st.RecreateOnRetentionChange {
			// The migration waits for the reader's durable to drain, deletes the stream and adds it
			// again with the declared retention.
			g.api("STREAM.DELETE." + name)
			for _, r := range streams.ReadersOf(st.Suffix) {
				for _, d := range messaging.DeclaredDurables(instanceId, st.Suffix, r) {
					g.api("CONSUMER.INFO." + name + "." + d)
				}
			}
		}
	}
	// dcctl's downgrade guard and its off-marks read the envelope-carrying streams' oldest and
	// newest messages (a STREAM.MSG.GET by sequence, or a DIRECT.GET) as this login. A broker drops
	// a publish its login may not make without answering, so a missing grant does not fail visibly:
	// the read times out. Granted on exactly the streams that carry envelopes, derived from the
	// table, never on every stream: the rest of the broker's messages stay unreadable here.
	for _, suffix := range streams.EnvelopeCarriers() {
		name := messaging.StreamName(instanceId, suffix)
		g.api("STREAM.MSG.GET."+name, "DIRECT.GET."+name)
	}
	// `dcctl broker facts` reads the platform's own announcements (the deletion facts) the same
	// way, one stored message at a time. The same two READ verbs, on exactly the streams the table
	// declares OperatorReadable: never a purge, a message delete or a consumer, so this grant adds
	// no way to remove what the platform announced.
	for _, suffix := range streams.OperatorReadable() {
		name := messaging.StreamName(instanceId, suffix)
		g.api("STREAM.MSG.GET."+name, "DIRECT.GET."+name)
	}
	for _, b := range kv.All {
		if b.Account != kv.App {
			// The identity account is entered by its own login; the administrator never is.
			// (Where the account does not exist the sign-in buckets are created in this one, below.)
			continue
		}
		for _, area := range b.Admins() {
			for _, bucket := range messaging.KvBucketNames(instanceId, b, area) {
				shape(messaging.KvStreamName(bucket))
			}
		}
	}
	// A broker built before the identity account keeps the sign-in buckets in this account, and the
	// administrator creates them there.
	for _, bucket := range messaging.IdentityBucketNames(instanceId) {
		shape(messaging.KvStreamName(bucket))
	}
	// The fail-closed gateway store can hold the only accepted copy.
	g.api("STREAM.INFO.$MQTT_msgs", "STREAM.SNAPSHOT.$MQTT_msgs")
	g.publish("$JS.SNAPSHOT.ACK.$MQTT_msgs.>")
	return g.permissions(false), nil
}

// SysPermissions is the block of the system-account login the broker-presence tap holds.
func SysPermissions() Permissions {
	return Permissions{
		Publish:   &Rules{Allow: sortedCopy(SysPublishAllow())},
		Subscribe: &Rules{Allow: sortedCopy(SysSubscribeAllow())},
	}
}

// ObserverUser belongs only to device-management's publisher census.
const ObserverUser = "dc_observer"

// PublisherCensusPermissions grants the scan its reports and reply inboxes.
// It cannot kick connections or consume the presence tap's advisories.
func PublisherCensusPermissions() Permissions {
	return Permissions{
		Publish: &Rules{Allow: sortedCopy([]string{
			"$SYS.REQ.SERVER.PING", "$SYS.REQ.SERVER.*.CONNZ",
			"$SYS.REQ.SERVER.*.LEAFZ", "$SYS.REQ.SERVER.*.GATEWAYZ", "$SYS.REQ.SERVER.*.ROUTEZ",
		})},
		// Keep dc_sys on the default inbox for v1.18 issuer pins. The
		// observer's prefix must be a sibling, never a child of _INBOX.
		Subscribe: &Rules{Allow: []string{messaging.InboxPrefix(ObserverUser) + ".>"}},
	}
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// ServiceUsers is every static login's permissions for one instance, by account then username:
// the broker administrator's, each area's own login, and the system-account login. It is the one
// value dcctl hands the broker's renderer (as JSON) and the one value a test broker is configured
// from. The identity account's login has no entry: the account is its own boundary and the login
// is held to nothing inside it.
//
// 🔴 THE SHARED `dc_service` LOGIN IS NOT IN IT. It exists only on an instance that has not yet
// been through the upgrade that retires it, and only ServiceUsersWithSharedLogin writes it, so a
// fresh install, a retired instance and a test broker cannot grow it by default.
func ServiceUsers(instanceId string) (map[string]map[string]Permissions, error) {
	return ServiceUsersFor(instanceId, config.NatsLoginAreas())
}

// ServiceUsersFor is ServiceUsers restricted to the given areas' logins, for an installation that
// deploys only some areas (`dcctl broker permissions --profile`). An area that holds no login
// (mcp, ai-inference, automation) is named in the answer by its absence, not refused: a profile lists them.
func ServiceUsersFor(instanceId string, areas []string) (map[string]map[string]Permissions, error) {
	if err := checkInstanceToken(instanceId); err != nil {
		return nil, err
	}
	admin, err := AdminPermissions(instanceId)
	if err != nil {
		return nil, err
	}
	app := map[string]Permissions{
		AdminUser: admin,
	}
	for _, area := range areas {
		if !config.NeedsNatsLogin(area) {
			continue
		}
		p, err := AreaPermissions(instanceId, area)
		if err != nil {
			return nil, err
		}
		app[LoginUser(area)] = p
	}
	return map[string]map[string]Permissions{
		AppAccount:    app,
		SystemAccount: {SysUser: SysPermissions()},
	}, nil
}

// ServiceUsersWithSharedLogin is ServiceUsersFor plus the transitional shared login's block, for
// the one broker configuration that still has that login: an upgraded instance during the upgrade
// that introduces the per-area logins, so pods that have not rolled onto their own stay connected.
// The upgrade after it renders ServiceUsersFor instead, and the login is gone.
func ServiceUsersWithSharedLogin(instanceId string, areas []string) (map[string]map[string]Permissions, error) {
	users, err := ServiceUsersFor(instanceId, areas)
	if err != nil {
		return nil, err
	}
	shared := ServicePermissions()
	shared.Publish.Deny = append(shared.Publish.Deny, messaging.ReplayResolveSubject(instanceId),
		messaging.IngestReadingAdmissionSubject(instanceId),
		messaging.InboxPrefix(config.NatsReplayRequester)+".>", messaging.InboxPrefix(config.NatsReplayResolver)+".>")
	shared.Subscribe = &Rules{Deny: []string{messaging.InboxPrefix(config.NatsReplayRequester) + ".>", messaging.ReplayResolveSubject(instanceId),
		messaging.IngestReadingAdmissionSubject(instanceId)}}
	users[AppAccount][ServiceUser] = shared
	return users, nil
}

// AddReplayPermissions installs only the dedicated replay logins. A disabled
// instance has neither archive-read nor resolver permissions on these logins.
func AddReplayPermissions(instance string, users map[string]map[string]Permissions, enabled bool) {
	app := users[AppAccount]
	for _, principal := range []string{config.NatsReplayRequester, config.NatsReplayResolver} {
		if !enabled {
			app[LoginUser(principal)] = Permissions{Publish: &Rules{Deny: []string{">"}}, Subscribe: &Rules{Deny: []string{">"}}}
			continue
		}
		g := newGrant()
		g.subscribe(messaging.InboxPrefix(principal) + ".>")
		g.api("STREAM.MSG.GET." + messaging.StreamName(instance, streams.FailedEvents))
		if principal == config.NatsReplayRequester {
			g.publish(messaging.ReplayResolveSubject(instance))
			for _, route := range []string{streams.InboundEvents, streams.IntegrationUplinks} {
				g.api("STREAM.INFO." + messaging.StreamName(instance, route))
			}
		} else {
			g.subscribe(messaging.ReplayResolveSubject(instance))
			g.publish(messaging.InboxPrefix(config.NatsReplayRequester) + ".>")
		}
		app[LoginUser(principal)] = g.permissions(false)
	}
}

// AddProjectionFeedPermissions supplies only the broker operations needed by
// an affinity installation's bootstrap, relay and tenant erasure.
func AddProjectionFeedPermissions(instance string, users map[string]map[string]Permissions, shards *config.NatsShardGroupsConfiguration, enabled bool) {
	if !enabled {
		return
	}
	sources, buckets := messaging.ProjectionFeeds(instance, shards)
	admin, relay, purge := newGrant(), newGrant(), newGrant()
	ledgerStream, ledgerFilter := messaging.ProjectionPurgeLedger(instance)
	admin.api("STREAM.INFO."+ledgerStream, "STREAM.CREATE."+ledgerStream)
	relay.api("STREAM.INFO."+ledgerStream, "STREAM.MSG.GET."+ledgerStream)
	purge.api("STREAM.MSG.GET." + ledgerStream)
	purge.publish(ledgerFilter)
	for _, feed := range slices.Concat(sources, buckets) {
		consumer := feed.Stream + "." + feed.Durable
		admin.api("STREAM.INFO."+feed.Stream, "CONSUMER.INFO."+consumer,
			"CONSUMER.CREATE."+consumer, "CONSUMER.CREATE."+consumer+".>", "CONSUMER.DURABLE.CREATE."+consumer)
		relay.api("STREAM.INFO."+feed.Stream, "CONSUMER.INFO."+consumer)
		purge.api("STREAM.INFO."+feed.Stream, "STREAM.MSG.GET."+feed.Stream)
		scan := feed.Stream + "." + messaging.ProjectionPurgeScanConsumer
		purge.api("CONSUMER.INFO."+scan, "CONSUMER.CREATE."+scan+".>",
			"CONSUMER.MSG.NEXT."+scan, "CONSUMER.DELETE."+scan)
	}
	for _, source := range sources {
		consumer := source.Stream + "." + source.Durable
		relay.api("CONSUMER.MSG.NEXT."+consumer, "STREAM.MSG.GET."+source.Stream)
		relay.publish("$JS.ACK." + consumer + ".>")
	}
	for _, bucket := range buckets {
		consumer := bucket.Stream + "." + bucket.Durable
		admin.api("STREAM.CREATE." + bucket.Stream)
		relay.api("STREAM.MSG.GET."+bucket.Stream, "CONSUMER.MSG.NEXT."+consumer)
		relay.publish(bucket.Filter, "$JS.ACK."+consumer+".>")
		purge.api("STREAM.PURGE." + bucket.Stream)
		purge.publish(messaging.ProjectionBucketFenceFilter(bucket))
	}
	app := users[AppAccount]
	if shared, present := app[ServiceUser]; present {
		// The transitional login has a deny list and otherwise publishes
		// anywhere. Only dedicated logins may write relay positions or erasure evidence.
		shared.Publish.Deny = append(shared.Publish.Deny, ledgerFilter)
		for _, bucket := range buckets {
			shared.Publish.Deny = append(shared.Publish.Deny, bucket.Filter, messaging.ProjectionBucketFenceFilter(bucket))
		}
	}
	for user, g := range map[string]*grant{AdminUser: admin, LoginUser("device-state"): relay, LoginUser(tenantPurgeArea): purge} {
		p, present := app[user]
		if !present {
			continue
		}
		g.publish(p.Publish.Allow...)
		p.Publish = &Rules{Allow: sortedKeys(g.pub), Deny: p.Publish.Deny}
		app[user] = p
	}
}
