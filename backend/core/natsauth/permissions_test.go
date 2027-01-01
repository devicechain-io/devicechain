// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/durability"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
)

const permInstance = "inst1"

func TestProjectionFeedPermissionsAreOptIn(t *testing.T) {
	shards := &config.NatsShardGroupsConfiguration{Count: 2, Suffixes: []string{streams.ResolvedEvents}}
	users, err := ServiceUsers(permInstance)
	require.NoError(t, err)
	before, err := json.Marshal(users)
	require.NoError(t, err)
	AddProjectionFeedPermissions(permInstance, users, shards, false)
	off, err := json.Marshal(users)
	require.NoError(t, err)
	require.Equal(t, before, off)

	AddProjectionFeedPermissions(permInstance, users, shards, true)
	app := users[AppAccount]
	sources, buckets := messaging.ProjectionFeeds(permInstance, shards)
	require.Len(t, sources, 2)
	require.Len(t, buckets, 16)
	for _, source := range sources {
		consumer := source.Stream + "." + source.Durable
		require.Contains(t, app[AdminUser].Publish.Allow, "$JS.API.CONSUMER.DURABLE.CREATE."+consumer)
		require.Contains(t, app[LoginUser("device-state")].Publish.Allow, "$JS.API.CONSUMER.MSG.NEXT."+consumer)
		require.Contains(t, app[LoginUser("device-state")].Publish.Allow, "$JS.ACK."+consumer+".>")
	}
	for _, bucket := range buckets {
		require.Contains(t, app[AdminUser].Publish.Allow, "$JS.API.STREAM.CREATE."+bucket.Stream)
		require.Contains(t, app[LoginUser("device-state")].Publish.Allow, bucket.Filter)
		require.Contains(t, app[LoginUser(tenantPurgeArea)].Publish.Allow, "$JS.API.STREAM.PURGE."+bucket.Stream)
		require.NotContains(t, app[LoginUser("device-state")].Publish.Allow, "$JS.API.STREAM.CREATE."+bucket.Stream)
	}
}

func TestOnlyTheTenantPurgeLoginCanPublishProjectionPurgeProof(t *testing.T) {
	users, err := ServiceUsersWithSharedLogin(permInstance, config.NatsLoginAreas())
	require.NoError(t, err)
	AddProjectionFeedPermissions(permInstance, users, nil, true)
	_, filter := messaging.ProjectionPurgeLedger(permInstance)
	// The shared login has no allow list, so its protection is the explicit deny.
	require.Contains(t, users[AppAccount][ServiceUser].Publish.Deny, filter)
	subject := strings.TrimSuffix(filter, ">") + "source.123.1"
	for login, permissions := range users[AppAccount] {
		require.Equal(t, login == LoginUser(tenantPurgeArea), permissions.publishes(subject), login)
	}
}

func TestOnlyTheRelayCanPublishOnProjectionBucketSubjects(t *testing.T) {
	users, err := ServiceUsersWithSharedLogin(permInstance, config.NatsLoginAreas())
	require.NoError(t, err)
	AddProjectionFeedPermissions(permInstance, users, nil, true)
	_, buckets := messaging.ProjectionFeeds(permInstance, nil)
	app := users[AppAccount]
	shared := app[ServiceUser].Publish
	require.Empty(t, shared.Allow)
	for _, bucket := range buckets {
		// The transitional login can publish outside its deny list.
		require.Contains(t, shared.Deny, bucket.Filter)
		require.Contains(t, shared.Deny, messaging.ProjectionBucketFenceFilter(bucket))
		subject := strings.Replace(bucket.Filter, ".*.", ".victim.", 1)
		for login, permissions := range app {
			if login == ServiceUser {
				continue
			}
			require.Equal(t, login == LoginUser("device-state"), permissions.publishes(subject), "%s: %s", login, subject)
		}
	}
}

func TestMqttCaptureGapSamplerGrants(t *testing.T) {
	capture := messaging.StreamName(permInstance, streams.DeviceEventsCapture)
	otherCapture := messaging.StreamName("inst2", streams.DeviceEventsCapture)
	bucket := messaging.MqttCaptureGapBucketName(permInstance)
	stream := messaging.KvStreamName(bucket)
	key := base64.RawURLEncoding.EncodeToString([]byte(capture))
	subject := "$KV." + bucket + "." + key
	for area, p := range allAreaPermissions(t) {
		require.Equal(t, area == "event-sources", p.subscribes(messaging.StreamLeaderElectedSubject(capture)), area)
		require.Equal(t, area == "event-sources", p.publishes(subject), area)
		require.Equal(t, area == "event-sources", p.publishes("$JS.API.DIRECT.GET."+stream+"."+subject), area)
		require.False(t, p.subscribes(messaging.StreamLeaderElectedSubject(otherCapture)), area)
		for _, forbidden := range []string{
			"$KV." + bucket + ".other",
			"$JS.API.DIRECT.GET." + stream,
			"$JS.API.DIRECT.GET." + stream + ".$KV." + bucket + ".other",
			"$JS.API.STREAM.MSG.GET." + stream,
			"$JS.API.CONSUMER.CREATE." + stream + ".watch",
			"$JS.API.CONSUMER.INFO." + stream + ".watch",
			"$JS.API.CONSUMER.DELETE." + stream + ".watch",
		} {
			require.False(t, p.publishes(forbidden), "%s: %s", area, forbidden)
		}
	}
}

func TestMqttCaptureGapCheckpointRoundTripWithSamplerGrant(t *testing.T) {
	permissions, err := AreaPermissions(permInstance, "event-sources")
	require.NoError(t, err)
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(permissions))
	broker := accountsBroker(t, fmt.Sprintf(
		"APP: { jetstream: enabled, users: [{user: admin, password: admin}, {user: sampler, password: sampler, permissions: %s}] }",
		strings.TrimSpace(encoded.String()),
	))
	_, admin := connectAs(t, broker, "admin", "admin")
	bucket := messaging.MqttCaptureGapBucketName(permInstance)
	_, err = admin.CreateKeyValue(&nats.KeyValueConfig{Bucket: bucket})
	require.NoError(t, err)
	conn, err := nats.Connect(broker.ClientURL(), nats.UserInfo("sampler", "sampler"),
		nats.CustomInboxPrefix(messaging.InboxPrefix("event-sources")))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	client, err := conn.JetStream()
	require.NoError(t, err)
	store, err := client.KeyValue(bucket)
	require.NoError(t, err)
	key := messaging.MqttCaptureGapCheckpointKey(permInstance)
	revision, err := store.Create(key, []byte("first"))
	require.NoError(t, err)
	entry, err := store.Get(key)
	require.NoError(t, err)
	require.Equal(t, revision, entry.Revision())
	_, err = store.Update(key, []byte("second"), revision)
	require.NoError(t, err)
	_, err = store.Update(key, []byte("stale"), revision)
	require.ErrorIs(t, err, nats.ErrKeyRevisionMismatch)
	entry, err = store.Get(key)
	require.NoError(t, err)
	require.Equal(t, "second", string(entry.Value()))
}

func TestOrdinaryAreaLoginsCannotInvokeReplay(t *testing.T) {
	for area, p := range allAreaPermissions(t) {
		require.False(t, p.publishes(messaging.ReplayResolveSubject(permInstance)), area)
	}
}

func TestV111FailedEventsRecorderCanStillFetchWithReplayOff(t *testing.T) {
	p, err := AreaPermissions(permInstance, "event-management")
	require.NoError(t, err)
	get := "$JS.API.STREAM.MSG.GET." + messaging.StreamName(permInstance, streams.FailedEvents)
	require.True(t, p.publishes(get))
	users, err := ServiceUsersWithSharedLogin(permInstance, []string{"event-management"})
	require.NoError(t, err)
	shared := users[AppAccount][ServiceUser].Publish
	require.Empty(t, shared.Allow, "the transitional login only has a deny list")
	for _, deny := range shared.Deny {
		require.False(t, subjectMatches(deny, get), deny)
	}
}

func TestInboundAdaptersHaveReadOnlyPlacementGrants(t *testing.T) {
	for _, area := range []string{"device-state", "sparkplug-ingest", "lwm2m-ingest"} {
		t.Run(area, func(t *testing.T) {
			p, err := AreaPermissions(permInstance, area)
			require.NoError(t, err)
			bucket := permInstance + "_" + kv.BucketPartitionPlacement
			stream := messaging.KvStreamName(bucket)
			for _, api := range []string{
				"STREAM.INFO." + stream,
				"STREAM.MSG.GET." + stream,
				"DIRECT.GET." + stream,
				"CONSUMER.CREATE." + stream + ".watch",
				"CONSUMER.INFO." + stream + ".watch",
				"CONSUMER.DELETE." + stream + ".watch",
			} {
				require.True(t, p.publishes("$JS.API."+api), api)
			}
			require.False(t, p.publishes("$KV."+bucket+".table"))
			for _, verb := range []string{"CREATE", "UPDATE", "DELETE", "PURGE"} {
				require.False(t, p.publishes("$JS.API.STREAM."+verb+"."+stream), verb)
			}
		})
	}
}

// subjectMatches is NATS subject matching for a literal subject against a permission pattern:
// tokens equal, "*" for one token, ">" for the rest.
func subjectMatches(pattern, subject string) bool {
	p, s := strings.Split(pattern, "."), strings.Split(subject, ".")
	for i, tok := range p {
		if tok == ">" {
			return len(s) > i
		}
		if i >= len(s) {
			return false
		}
		if tok != "*" && tok != s[i] {
			return false
		}
	}
	return len(p) == len(s)
}

// allows reports whether the permissions let the login publish to the literal subject: matched
// by an allow entry and by no deny entry.
func (p Permissions) publishes(subject string) bool {
	if p.Publish == nil {
		return false
	}
	for _, d := range p.Publish.Deny {
		if subjectMatches(d, subject) {
			return false
		}
	}
	for _, a := range p.Publish.Allow {
		if subjectMatches(a, subject) {
			return true
		}
	}
	return false
}

func (p Permissions) subscribes(subject string) bool {
	if p.Subscribe == nil {
		return false
	}
	for _, a := range p.Subscribe.Allow {
		if subjectMatches(a, subject) {
			return true
		}
	}
	return false
}

func allAreaPermissions(t *testing.T) map[string]Permissions {
	t.Helper()
	out := map[string]Permissions{}
	for _, area := range config.NatsLoginAreas() {
		p, err := AreaPermissions(permInstance, area)
		require.NoError(t, err, area)
		out[area] = p
	}
	return out
}

func TestEveryLoginAreaHasGeneratedPermissionsAndNoOtherDoes(t *testing.T) {
	all := allAreaPermissions(t)
	require.Len(t, all, len(config.NatsLoginAreas()))
	for _, exempt := range []string{"mcp", "ai-inference", "automation", "not-an-area"} {
		_, err := AreaPermissions(permInstance, exempt)
		require.Error(t, err, "an area with no login must not be given a grant: %s", exempt)
	}
}

func TestAnInstanceIdThatIsNotOneTokenIsRefused(t *testing.T) {
	for _, bad := range []string{"", "a.b", "a*", "a>", "a b"} {
		_, err := AreaPermissions(bad, "event-management")
		require.Error(t, err, bad)
	}
}

func TestPermissionsAreDeterministicAndSorted(t *testing.T) {
	a, err := ServiceUsers(permInstance)
	require.NoError(t, err)
	b, err := ServiceUsers(permInstance)
	require.NoError(t, err)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	require.Equal(t, string(ja), string(jb), "the same inputs must render the same bytes")
	for area, p := range allAreaPermissions(t) {
		require.True(t, slices.IsSorted(p.Publish.Allow), area)
		require.True(t, slices.IsSorted(p.Subscribe.Allow), area)
	}
}

// The grants name no other instance: two instances on one broker must not reach each other.
func TestNoGrantNamesAnotherInstance(t *testing.T) {
	other, err := AreaPermissions("inst2", "device-management")
	require.NoError(t, err)
	mine, err := AreaPermissions(permInstance, "device-management")
	require.NoError(t, err)
	for _, s := range append(slices.Clone(other.Publish.Allow), other.Subscribe.Allow...) {
		if strings.Contains(s, "inst2") {
			require.False(t, mine.publishes(s) || mine.subscribes(s), "%s leaks across instances", s)
		}
	}
}

func TestRecorderRetryPublishIsScopedToItsArea(t *testing.T) {
	all := allAreaPermissions(t)
	for _, recorder := range streams.RecorderAreas() {
		subject := messaging.RecorderRetrySubject(permInstance, recorder)
		brokerAdvisory := messaging.AdvisorySubject(messaging.StreamName(permInstance, streams.DeadLetters),
			messaging.DurableName(permInstance, recorder, streams.DeadLetters))
		for area, p := range all {
			require.Equal(t, area == recorder, p.publishes(subject), "%s publishing to %s", area, subject)
			require.False(t, p.publishes(brokerAdvisory))
		}
	}
}

// 🔑 Only a stream's declared writers can publish into it. This is the forgery property: a
// subject a platform reader consumes can be written only by an area the catalog names.
func TestOnlyDeclaredWritersCanPublishIntoAStream(t *testing.T) {
	all := allAreaPermissions(t)
	for _, st := range streams.All {
		if st.Shape == streams.ShapeAdvisory {
			continue
		}
		subject := messaging.ConcreteSubjectFor(permInstance, "acme", st.Suffix, "dev1")
		for area, p := range all {
			if streams.Writes(st.Suffix, area) {
				require.True(t, p.publishes(subject), "%s is a declared writer of %s but cannot publish %s", area, st.Suffix, subject)
			} else {
				require.False(t, p.publishes(subject), "%s is NOT a declared writer of %s yet can publish %s", area, st.Suffix, subject)
			}
		}
	}
}

func TestCalculatedAveragesGrants(t *testing.T) {
	const suffix = "calculated-averages"
	name := messaging.StreamName(permInstance, suffix)
	subject := permInstance + ".acme." + suffix
	for area, p := range allAreaPermissions(t) {
		require.Equal(t, area == "event-processing", p.publishes(subject), "%s publish", area)
		require.Equal(t, area == "event-management", p.subscribes(subject), "%s live", area)
		durable := messaging.DurableName(permInstance, area, suffix)
		next := "$JS.API.CONSUMER.MSG.NEXT." + name + "." + durable
		require.Equal(t, area == "device-state" || area == "event-management", p.publishes(next), "%s pull", area)
	}
}

// Nobody publishes where a device does: a subject in the device-events namespace is what makes an
// event the broker's statement of which device it came from.
func TestNoAreaCanPublishIntoTheDeviceEventsNamespace(t *testing.T) {
	// Both shapes the capture stream stores: a device's own telemetry and a gateway's for a child.
	for _, events := range []string{
		messaging.DeviceEventsSubject(permInstance, "acme", "dev1"),
		messaging.GatewayEventsSubject(permInstance, "acme", "gw1", "dev1"),
	} {
		for area, p := range allAreaPermissions(t) {
			require.False(t, p.publishes(events), "%s on %s", area, events)
			require.False(t, p.publishes(messaging.MqttMsgsSubject(events)), "%s on %s", area, events)
		}
		require.False(t, ServicePermissions().publishes(events), events)
	}
}

// 🔑 EVERY SUBJECT THE CAPTURE STREAM STORES IS DENIED TO EVERY SERVICE LOGIN. The capture
// stream's subject list is the declaration; the deny is derived from the same shapes. If a new
// subject is added to the capture stream (DeviceEventsSubjects) and not to the deny, a service
// could forge into it, and this fails. The negative control is the loop's own premise: the list
// has the gateway shape and the raw-payload (uplink) shape in it, so a deny that only knew the
// device events shape is caught.
func TestEveryCaptureSubjectIsDeniedToEveryServiceLogin(t *testing.T) {
	subjects := messaging.DeviceEventsSubjectsWith("*", true)
	require.Len(t, subjects, 3, "the capture stream stores a device's own subject, a gateway's and a device's raw payload")
	require.Contains(t, subjects, messaging.DeviceUplinkWildcard("*"))
	deny := ServicePublishDeny()
	for _, subject := range subjects {
		for _, form := range []string{subject, messaging.MqttMsgsSubject(subject)} {
			require.Contains(t, deny, form, "the service deny must cover capture subject %s", form)
		}
	}
}

// The gateway grant is the device's, confined to ITS OWN token, and constant-size.
func TestDeviceGrantCoversOnlyItsOwnGatewayNamespace(t *testing.T) {
	grant := func(device string) jwt.Permissions {
		p, err := DevicePermissions(permInstance, "acme", device)
		require.NoError(t, err)
		return p
	}
	allows := func(list jwt.StringList, subject string) bool {
		for _, g := range list {
			if natsSubjectMatches(g, subject) {
				return true
			}
		}
		return false
	}
	p := grant("gw1")
	for _, child := range []string{"c1", "c-2", "anything-at-all"} {
		for _, leaf := range []string{"events", "responses", "reports"} {
			require.True(t, allows(p.Pub.Allow, messaging.GatewayDeviceSubject(permInstance, "acme", "gw1", child, leaf)), "%s/%s", child, leaf)
		}
		for _, leaf := range []string{"agent-commands", "commands", "desired"} { // an agent up to v2.0 listens on "commands"
			require.True(t, allows(p.Sub.Allow, messaging.GatewayDeviceSubject(permInstance, "acme", "gw1", child, leaf)), "%s/%s", child, leaf)
		}
	}
	require.True(t, allows(p.Sub.Allow, messaging.GatewayNoticesSubject(permInstance, "acme", "gw1")))

	// Another gateway's namespace, another tenant's, another instance's: none reachable.
	for _, subject := range []string{
		messaging.GatewayEventsSubject(permInstance, "acme", "gw2", "c1"),
		messaging.GatewayEventsSubject(permInstance, "other", "gw1", "c1"),
		messaging.GatewayEventsSubject("inst2", "acme", "gw1", "c1"),
	} {
		require.False(t, allows(p.Pub.Allow, subject), subject)
	}
	require.False(t, allows(p.Sub.Allow, messaging.GatewayNoticesSubject(permInstance, "acme", "gw2")))
	// A device cannot publish its own notices, which are the platform's word to it.
	require.False(t, allows(p.Pub.Allow, messaging.GatewayNoticesSubject(permInstance, "acme", "gw1")))

	// Constant size: the grant has no children in it.
	require.Equal(t, len(grant("gw1").Pub.Allow), len(grant("a-device-that-is-nobodys-gateway").Pub.Allow))
	require.Equal(t, len(grant("gw1").Sub.Allow), len(grant("another-one").Sub.Allow))
}

// 🔑 R4: a KV put is a publish into the bucket's subjects. Only a bucket's declared writers hold
// that grant, so no area but device-management can make one device's events resolve as another's.
func TestOnlyDeclaredWritersCanWriteABucket(t *testing.T) {
	all := allAreaPermissions(t)
	for _, b := range kv.All {
		if b.Account != kv.App {
			continue
		}
		// Every concrete bucket this declaration can be, whichever area opens it.
		var buckets []string
		for _, owner := range b.Admins() {
			buckets = append(buckets, messaging.KvBucketNames(permInstance, b, owner)...)
		}
		for area, p := range all {
			mine := messaging.KvBucketNames(permInstance, b, area)
			for _, bucket := range buckets {
				writer := kv.Writes(b.Name, area) && slices.Contains(mine, bucket)
				key := "key"
				if b.Name == kv.BucketMqttCaptureGap {
					key = messaging.MqttCaptureGapCheckpointKey(permInstance)
				}
				require.Equal(t, writer, p.publishes("$KV."+bucket+"."+key), "%s on %s", area, bucket)
			}
		}
	}
	byToken := messaging.CacheBucketName(permInstance, "device-management", kv.BucketDeviceByToken)
	for area, p := range all {
		require.Equal(t, area == "device-management", p.publishes("$KV."+byToken+".k"), area)
	}
}

// event-processing routes now: shardgroups.Enable, called at startup, watches the placement
// mirror when stream sharding is configured, so the area is a declared reader of the bucket and
// its login holds the read grant and nothing that writes. (Before it routed it held no grant at
// all; a grant without that use would be a role nothing uses.)
func TestEventProcessingHasReadOnlyPlacementGrantsNowThatItRoutes(t *testing.T) {
	p, err := AreaPermissions(permInstance, "event-processing")
	require.NoError(t, err)
	b, ok := kv.Lookup(kv.BucketPartitionPlacement)
	require.True(t, ok)
	require.Contains(t, b.Readers, "event-processing")
	require.NotContains(t, b.Writers, "event-processing")
	names := messaging.KvBucketNames(permInstance, b, "event-processing")
	require.Len(t, names, 1)
	stream := messaging.KvStreamName(names[0])
	require.True(t, p.publishes("$JS.API.STREAM.MSG.GET."+stream))
	require.True(t, p.publishes("$JS.API.CONSUMER.CREATE."+stream+".watch"))
	require.False(t, p.publishes("$KV."+names[0]+".key"))
	require.False(t, p.publishes("$JS.API.STREAM.PURGE."+stream))
	require.False(t, p.publishes("$JS.API.STREAM.DELETE."+stream))
	// The control: the bucket's writer holds the put on this same bucket name, so the refusal
	// above is event-processing not being a writer, not the subject failing to match.
	writer, err := AreaPermissions(permInstance, "user-management")
	require.NoError(t, err)
	require.True(t, writer.publishes("$KV."+names[0]+".key"))
}

// event-management reads device-roster facts (it records which deleted device tokens have been
// created again) through its OWN named durable, and may not publish a roster fact: the stream is
// device-management's. The control is device-management's publish on the same subject.
func TestEventManagementReadsTheDeviceRosterThroughItsOwnDurableOnly(t *testing.T) {
	p, err := AreaPermissions(permInstance, "event-management")
	require.NoError(t, err)
	name := messaging.StreamName(permInstance, streams.DeviceRoster)
	durables := messaging.DeclaredDurables(permInstance, streams.DeviceRoster,
		streams.Reader{Area: "event-management", Mode: streams.ReadDurable})
	require.NotEmpty(t, durables)
	for _, d := range durables {
		require.True(t, p.publishes("$JS.API.CONSUMER.CREATE."+name+"."+d+".inst1.*.x"), "create %s", d)
		require.True(t, p.publishes("$JS.API.CONSUMER.MSG.NEXT."+name+"."+d), "next %s", d)
		require.True(t, p.publishes("$JS.ACK."+name+"."+d+".1.2.3.4.5"), "ack %s", d)
	}
	other := messaging.DeclaredDurables(permInstance, streams.DeviceRoster,
		streams.Reader{Area: "event-processing", Mode: streams.ReadDurable})
	require.NotEmpty(t, other)
	require.False(t, p.publishes("$JS.API.CONSUMER.MSG.NEXT."+name+"."+other[0]), "event-processing's durable is not event-management's")
	subject := permInstance + ".acme." + streams.DeviceRoster
	require.False(t, p.publishes(subject), "event-management must not publish a roster fact")
	writer, err := AreaPermissions(permInstance, "device-management")
	require.NoError(t, err)
	require.True(t, writer.publishes(subject), "control: the writer publishes the same subject")
}

// 🔑 R3: a durable consumer is named exactly, so one area cannot rewrite, steal from or ack
// another's. The one wildcard-named grant is the ephemeral reader's, on its own stream, and it
// is the residue the stream-administration step removes.
func TestAnAreaCannotTouchAnotherAreasDurable(t *testing.T) {
	all := allAreaPermissions(t)
	for _, st := range streams.All {
		name := messaging.StreamName(permInstance, st.Suffix)
		for _, owner := range streams.ReadersOf(st.Suffix) {
			if !owner.Mode.Consumes() {
				continue
			}
			for _, d := range messaging.DeclaredDurables(permInstance, st.Suffix, owner) {
				for area, p := range all {
					if area == owner.Area {
						continue
					}
					for _, verb := range []string{
						"CONSUMER.CREATE." + name + "." + d,
						"CONSUMER.MSG.NEXT." + name + "." + d,
						"CONSUMER.DELETE." + name + "." + d,
						"CONSUMER.DURABLE.CREATE." + name + "." + d,
						"$JS.ACK." + name + "." + d + ".1.2.3.4.5",
					} {
						subject := verb
						if !strings.HasPrefix(verb, "$JS.") {
							subject = "$JS.API." + verb
						}
						require.False(t, p.publishes(subject), "%s can %s (the durable is %s's)", area, subject, owner.Area)
					}
				}
			}
		}
	}
}

// 🔴 STREAM CREATE AND UPDATE NAME THE STREAM, NOT ITS CONFIGURATION. Whoever may update a stream
// may give it sources, a subject transform or RePublish, and each of those writes into a stream
// past every publish permission; whoever may create one may give it any subjects, which captures
// another login's inbox, another bucket's keys or the broker's own authorization requests and
// reads them back. So NO AREA holds either verb on a catalog stream or bucket: they belong to the
// broker administrator. The exceptions are exactly two, each a named exception to the catalog and
// each pinned here by the full set it may touch: the MQTT gateway's own stores (event-sources) and
// nothing else. A new grant of either verb is a visible edit to this list.
func TestNoAreaCanCreateOrUpdateAStreamExceptTheGatewayStores(t *testing.T) {
	gatewayStores := map[string]bool{}
	for _, s := range messaging.MqttStoreNames() {
		gatewayStores[s] = true
	}
	for area, p := range allAreaPermissions(t) {
		for _, a := range p.Publish.Allow {
			for _, verb := range []string{"$JS.API.STREAM.CREATE.", "$JS.API.STREAM.UPDATE."} {
				target, ok := strings.CutPrefix(a, verb)
				if !ok {
					continue
				}
				require.Equal(t, mqttGatewayArea, area, "%s may %s%s: only the MQTT gateway's owner shapes a stream", area, verb, target)
				require.True(t, gatewayStores[target], "%s may %s%s, which is not one of the gateway's stores", area, verb, target)
			}
		}
	}
}

// The negative control for the test above: it must be able to fail. A generated grant that DID
// hold the verb on a catalog stream is built by hand and the same rule is applied to it.
func TestTheStreamShapingRuleCanFail(t *testing.T) {
	g := newGrant()
	g.api("STREAM.CREATE." + messaging.StreamName(permInstance, streams.ResolvedEvents))
	p := g.permissions(true)
	gatewayStores := map[string]bool{}
	for _, s := range messaging.MqttStoreNames() {
		gatewayStores[s] = true
	}
	var offending []string
	for _, a := range p.Publish.Allow {
		if target, ok := strings.CutPrefix(a, "$JS.API.STREAM.CREATE."); ok && !gatewayStores[target] {
			offending = append(offending, target)
		}
	}
	require.NotEmpty(t, offending, "the rule did not notice a CREATE on a catalog stream")
}

// The broker administrator is the one login that shapes the catalog's streams and buckets, and it
// is held to that: it can create, update and inspect every stream and bucket (and delete the one
// declared for a retention migration), reads its own reply inbox, and holds no publish right on
// any data subject and no consumer or message verb at all beyond the migration's durable.
func TestTheBrokerAdministratorShapesTheCatalogAndNothingElse(t *testing.T) {
	p, err := AdminPermissions(permInstance)
	require.NoError(t, err)
	for _, st := range streams.All {
		name := messaging.StreamName(permInstance, st.Suffix)
		for _, verb := range []string{"STREAM.INFO.", "STREAM.CREATE.", "STREAM.UPDATE."} {
			require.True(t, p.publishes("$JS.API."+verb+name), "the administrator cannot %s%s", verb, name)
		}
		require.Equal(t, st.RecreateOnRetentionChange, p.publishes("$JS.API.STREAM.DELETE."+name), "delete is for the declared migration only: %s", name)
		// No data goes in through this login.
		for _, subject := range messaging.StreamSubjects(permInstance, st.Suffix) {
			require.False(t, p.publishes(strings.ReplaceAll(subject, "*", "x")), "the administrator may publish into %s", subject)
		}
	}
	for _, b := range kv.All {
		if b.Account != kv.App {
			continue
		}
		for _, area := range b.Admins() {
			for _, bucket := range messaging.KvBucketNames(permInstance, b, area) {
				require.True(t, p.publishes("$JS.API.STREAM.CREATE."+messaging.KvStreamName(bucket)), "no create on %s", bucket)
				require.False(t, p.publishes("$KV."+bucket+".key"), "the administrator may write into %s", bucket)
			}
		}
	}
	// The one message read it holds: STREAM.MSG.GET and DIRECT.GET on the envelope-carrying streams
	// (dcctl's downgrade guard) and the operator-readable ones (dcctl broker facts), by exact name;
	// see TestTheAdministratorCanReadTheEnvelopeStreamsAndNoOthers.
	envelopeReads := map[string]bool{}
	for _, suffix := range append(streams.EnvelopeCarriers(), streams.OperatorReadable()...) {
		name := messaging.StreamName(permInstance, suffix)
		envelopeReads["$JS.API.STREAM.MSG.GET."+name] = true
		envelopeReads["$JS.API.DIRECT.GET."+name] = true
	}
	for _, a := range p.Publish.Allow {
		if strings.HasPrefix(a, "$JS.SNAPSHOT.ACK.") {
			continue
		}
		require.True(t, strings.HasPrefix(a, "$JS.API."), "the administrator may publish to %q, which is not a JetStream API subject", a)
		if envelopeReads[a] {
			continue
		}
		for _, forbidden := range []string{"STREAM.PURGE", "STREAM.MSG", "STREAM.RESTORE", "CONSUMER.CREATE", "CONSUMER.DELETE", "CONSUMER.MSG", "DIRECT.GET"} {
			require.NotContains(t, a, forbidden)
		}
	}
	require.Equal(t, []string{messaging.InboxPrefix(config.NatsAdminPrincipal) + ".>"}, p.Subscribe.Allow)
	require.False(t, p.AllowResponses)
	require.False(t, p.publishes("$MQTT.msgs.acme.devices.d1.events"), "the device-events deny rides on this login too")
}

func TestAdministratorSnapshotsOnlyPreservedStreams(t *testing.T) {
	p, err := AdminPermissions(permInstance)
	require.NoError(t, err)
	allowed := map[string]bool{"$MQTT_msgs": true}
	for _, st := range streams.All {
		if st.BackupClass == durability.BackupRequired || st.BackupClass == durability.BackupCheckpoint {
			allowed[messaging.StreamName(permInstance, st.Suffix)] = true
		}
	}
	for name := range allowed {
		require.True(t, p.publishes("$JS.API.STREAM.SNAPSHOT."+name), name)
		require.True(t, p.publishes("$JS.SNAPSHOT.ACK."+name+".token.1.1024"), name)
	}
	for _, name := range []string{messaging.StreamName("other", streams.All[0].Suffix), "KV_cache", "$MQTT_sess", "$MQTT_rmsgs"} {
		require.False(t, p.publishes("$JS.API.STREAM.SNAPSHOT."+name), name)
		require.False(t, p.publishes("$JS.SNAPSHOT.ACK."+name+".token.1.1024"), name)
	}
	for _, a := range p.Publish.Allow {
		if strings.HasPrefix(a, "$JS.API.STREAM.SNAPSHOT.") {
			require.True(t, allowed[strings.TrimPrefix(a, "$JS.API.STREAM.SNAPSHOT.")], a)
		}
		if strings.HasPrefix(a, "$JS.SNAPSHOT.ACK.") {
			require.True(t, allowed[strings.TrimSuffix(strings.TrimPrefix(a, "$JS.SNAPSHOT.ACK."), ".>")], a)
		}
	}
}

// Stream deletion, restore and message deletion are not granted wholesale: they appear only where
// a declaration calls for them.
func TestDestructiveVerbsAreGrantedOnlyWhereDeclared(t *testing.T) {
	for area, p := range allAreaPermissions(t) {
		for _, a := range p.Publish.Allow {
			require.NotContains(t, a, "STREAM.RESTORE", area)
			require.NotContains(t, a, "STREAM.SNAPSHOT", area)
			require.False(t, a == ">" || a == "*" || a == "$JS.API.>" || a == "$JS.>", "%s holds the blanket grant %q", area, a)
			if strings.HasPrefix(a, "$JS.API.STREAM.DELETE.") {
				// The only deletion an area holds is user-management retiring the shared-account
				// copies of the sign-in buckets. The retention migration's delete is the broker
				// administrator's.
				require.True(t, area == "user-management" && strings.Contains(a, "KV_"),
					"%s may delete a stream it has no declared reason to: %s", area, a)
			}
			if strings.HasPrefix(a, "$JS.API.STREAM.PURGE.") {
				require.Equal(t, "user-management", area, "only the tenant purge purges: %s holds %s", area, a)
			}
		}
	}
}

// Replies: an area subscribes to its own inbox prefix and to no other, and the broker-wide
// "_INBOX.>" is nobody's. Nothing else grants a publish into an inbox: replies ride
// allow_responses.
func TestInboxesAreEachAreasOwn(t *testing.T) {
	for area, p := range allAreaPermissions(t) {
		require.True(t, p.AllowResponses, area)
		require.True(t, p.subscribes(messaging.InboxPrefix(area)+".abc.def"), area)
		require.False(t, p.subscribes("_INBOX.abc"), area)
		for other := range allAreaPermissions(t) {
			if other != area {
				require.False(t, p.subscribes(messaging.InboxPrefix(other)+".abc"), "%s reads %s's inbox", area, other)
			}
		}
		for _, a := range p.Publish.Allow {
			require.False(t, strings.HasPrefix(a, "_INBOX"), "%s may publish into an inbox: %s", area, a)
		}
	}
}

func TestOnlyTheCalloutAreaAnswersDeviceAuthorization(t *testing.T) {
	for area, p := range allAreaPermissions(t) {
		require.Equal(t, area == "device-management", p.subscribes(AuthCalloutRequestSubject), area)
	}
}

// Every declared reader's durable is granted to that area, in full.
func TestEveryDeclaredDurableIsGrantedToItsArea(t *testing.T) {
	all := allAreaPermissions(t)
	for _, st := range streams.All {
		name := messaging.StreamName(permInstance, st.Suffix)
		for _, r := range streams.ReadersOf(st.Suffix) {
			p, ok := all[r.Area]
			if !ok {
				continue
			}
			for _, d := range messaging.DeclaredDurables(permInstance, st.Suffix, r) {
				require.True(t, p.publishes("$JS.API.CONSUMER.CREATE."+name+"."+d+".inst1.*.x"), "%s create %s", r.Area, d)
				require.True(t, p.publishes("$JS.API.CONSUMER.INFO."+name+"."+d), "%s info %s", r.Area, d)
				require.True(t, p.publishes("$JS.API.CONSUMER.MSG.NEXT."+name+"."+d), "%s next %s", r.Area, d)
				require.True(t, p.publishes("$JS.ACK."+name+"."+d+".1.2.3.4.5"), "%s ack %s", r.Area, d)
			}
		}
	}
}

func TestEveryDeclaredBucketHasAConcreteName(t *testing.T) {
	for _, b := range kv.All {
		if b.Account == kv.Identity {
			for _, area := range b.Admins() {
				require.Empty(t, messaging.KvBucketNames(permInstance, b, area), "%s lives in another account", b.Name)
			}
			continue
		}
		for _, area := range b.Admins() {
			require.NotEmpty(t, messaging.KvBucketNames(permInstance, b, area), "%s has no concrete name for %s", b.Name, area)
		}
		// An area that is not declared for a bucket gets no name for it, and so no grant.
		for _, area := range config.NatsLoginAreas() {
			if !slices.Contains(b.Admins(), area) {
				require.Empty(t, messaging.KvBucketNames(permInstance, b, area), "%s must not map for %s", b.Name, area)
			}
		}
	}
}

func TestSystemLoginKeepsItsAllowLists(t *testing.T) {
	sys := SysPermissions()
	require.ElementsMatch(t, SysPublishAllow(), sys.Publish.Allow)
	extra := []string{"$SYS.REQ.SERVER.*.LEAFZ", "$SYS.REQ.SERVER.*.GATEWAYZ", "$SYS.REQ.SERVER.*.ROUTEZ"}
	for _, s := range extra {
		require.NotContains(t, sys.Publish.Allow, s)
	}
	observer := PublisherCensusPermissions()
	require.ElementsMatch(t, append(extra, "$SYS.REQ.SERVER.PING", "$SYS.REQ.SERVER.*.CONNZ"), observer.Publish.Allow)
	require.Equal(t, []string{"_INBOX_dc_observer.>"}, observer.Subscribe.Allow)
	require.Contains(t, sys.Subscribe.Allow, "_INBOX.>")
	require.ElementsMatch(t, SysSubscribeAllow(), sys.Subscribe.Allow)
	require.False(t, sys.AllowResponses)
}

func TestServiceUsersCoverEveryStaticLogin(t *testing.T) {
	users, err := ServiceUsers(permInstance)
	require.NoError(t, err)
	app := users[AppAccount]
	// 🔴 THE SHARED LOGIN IS NOT A STATIC LOGIN OF THE GENERATED DOCUMENT. A document that carried it
	// by default would put it back on every fresh install and keep it through the retirement.
	require.NotContains(t, app, ServiceUser)
	require.Contains(t, app, AdminUser)
	for _, area := range config.NatsLoginAreas() {
		require.Contains(t, app, LoginUser(area))
	}
	require.Len(t, app, 1+len(config.NatsLoginAreas()))
	require.Contains(t, users[SystemAccount], SysUser)
	// Held out on purpose: the identity login's account is its boundary.
	for _, m := range users {
		require.NotContains(t, m, IdentityUser)
	}
}

// The permissions serialise as the keys nats-server reads. A renamed field would render a login
// with no restriction at all, which is the failure that matters.
func TestPermissionsSerialiseAsTheBrokerReadsThem(t *testing.T) {
	raw, err := json.Marshal(Permissions{
		Publish: &Rules{Allow: []string{"a.>"}, Deny: []string{"b"}}, Subscribe: &Rules{Allow: []string{"c"}}, AllowResponses: true,
	})
	require.NoError(t, err)
	require.JSONEq(t, `{"publish":{"allow":["a.>"],"deny":["b"]},"subscribe":{"allow":["c"]},"allow_responses":true}`, string(raw))
	raw, err = json.Marshal(ServicePermissions())
	require.NoError(t, err)
	require.JSONEq(t, `{"publish":{"deny":["*.*.devices.*.events","$MQTT.msgs.*.*.devices.*.events","*.*.gateways.*.devices.*.events","$MQTT.msgs.*.*.gateways.*.devices.*.events","*.*.devices.*.uplink","$MQTT.msgs.*.*.devices.*.uplink"]}}`, string(raw))
}

// The tenant purge deletes the gateway's consumers that name a tenant, whose names the gateway
// chooses, so it holds a wildcard over the message store's consumers. event-sources' fail-closed
// durables are in that store, and deleting one loses a PUBACKed message, so the wildcard is carved
// around exactly those names: purgeable consumers still are, the durables are not.
func TestThePurgeCannotDeleteTheFailClosedDurables(t *testing.T) {
	p, err := AreaPermissions(permInstance, tenantPurgeArea)
	require.NoError(t, err)
	names := messaging.MqttFailClosedConsumerNames(permInstance)
	require.NotEmpty(t, names)
	for _, d := range names {
		require.False(t, p.publishes("$JS.API.CONSUMER.DELETE."+messaging.MqttMessageStore+"."+d),
			"user-management may delete the fail-closed durable %s", d)
	}
	require.True(t, p.publishes("$JS.API.CONSUMER.DELETE."+messaging.MqttMessageStore+".a-gateway-consumer"),
		"the carve-out removed the purge of the gateway's own consumers")
	// event-sources, which owns the durables, still manages them.
	own, err := AreaPermissions(permInstance, mqttGatewayArea)
	require.NoError(t, err)
	require.True(t, own.publishes("$JS.API.CONSUMER.DELETE."+messaging.MqttMessageStore+"."+names[0]))
}

// ownedStreams are the streams an area may hold wildcard consumer verbs on, because it owns them
// and nobody else trusts them: the key-value streams of the buckets it opens (a watch or a key
// listing is an ordered consumer the client library names) and the MQTT gateway's stores (the
// tenant purge deletes the consumers that name a tenant).
func ownedStreams() map[string]bool {
	owned := map[string]bool{
		messaging.MqttSessionStore: true, messaging.MqttMessageStore: true, messaging.MqttPubRelStore: true,
	}
	for _, name := range messaging.IdentityBucketNames(permInstance) {
		owned[messaging.KvStreamName(name)] = true
	}
	for _, b := range kv.All {
		for _, area := range config.NatsLoginAreas() {
			for _, bucket := range messaging.KvBucketNames(permInstance, b, area) {
				owned[messaging.KvStreamName(bucket)] = true
			}
		}
	}
	return owned
}

// wildcardConsumerGrants lists every consumer verb, in p, with a wildcard in the consumer-name
// token on a stream that is not owned.
func wildcardConsumerGrants(p Permissions) []string {
	owned := ownedStreams()
	var out []string
	for _, a := range p.Publish.Allow {
		for _, verb := range []string{"CONSUMER.CREATE.", "CONSUMER.DURABLE.CREATE.", "CONSUMER.INFO.", "CONSUMER.DELETE.", "CONSUMER.MSG.NEXT.", "CONSUMER.LEADER.STEPDOWN."} {
			rest, ok := strings.CutPrefix(a, jsAPI+verb)
			if !ok {
				continue
			}
			stream, consumer, _ := strings.Cut(rest, ".")
			// The consumer is the token after the stream. "<name>.>" is a durable's own name followed
			// by the filter-subject form of a create, which is exact; "*" or ">" in the name's place is not.
			consumer, _, _ = strings.Cut(consumer, ".")
			if !owned[stream] && (consumer == "*" || consumer == ">") {
				out = append(out, a)
			}
		}
		if rest, ok := strings.CutPrefix(a, "$JS.ACK."); ok {
			stream, consumer, _ := strings.Cut(rest, ".")
			consumer, _, _ = strings.Cut(consumer, ".")
			if !owned[stream] && (consumer == "*" || consumer == ">") {
				out = append(out, a)
			}
		}
	}
	return out
}

// 🔴 NO AREA NAMES A CONSUMER WITH A WILDCARD ON A MESSAGE STREAM. A grant of "*" in the consumer
// name token lets its holder create-or-update, fetch from, acknowledge and delete any consumer on
// the stream, including another area's durable: rewriting its filter, or stealing and acknowledging
// its messages. It used to be needed by the one ephemeral reader (event-processing's replay), whose
// consumer the client library named; that reader reads by sequence now.
func TestNoAreaHoldsAWildcardConsumerNameOnAMessageStream(t *testing.T) {
	for area, p := range allAreaPermissions(t) {
		require.Empty(t, wildcardConsumerGrants(p), "%s holds a wildcard consumer name on a message stream", area)
	}
}

// The negative control: the grant the replay reader used to hold is caught by the same rule, and
// event-processing's real one is not it.
func TestTheWildcardConsumerRuleCanFail(t *testing.T) {
	name := messaging.StreamName(permInstance, streams.ResolvedEvents)
	g := newGrant()
	g.api("CONSUMER.CREATE."+name+".>", "CONSUMER.INFO."+name+".*", "CONSUMER.MSG.NEXT."+name+".*")
	g.publish("$JS.ACK." + name + ".*.>")
	require.Len(t, wildcardConsumerGrants(g.permissions(true)), 4)

	ep, err := AreaPermissions(permInstance, "event-processing")
	require.NoError(t, err)
	require.Empty(t, wildcardConsumerGrants(ep))
	require.True(t, ep.publishes("$JS.API.DIRECT.GET."+name), "event-processing reads resolved-events by sequence")
	require.True(t, ep.publishes("$JS.API.STREAM.MSG.GET."+name))
	// It still manages the two durables it declares.
	require.True(t, ep.publishes("$JS.API.CONSUMER.MSG.NEXT."+name+"."+messaging.AckFloorDurableName(permInstance, "event-processing", streams.ResolvedEvents)))
}

// The shared login is written by exactly one function, for exactly one broker configuration (the
// upgrade that introduces the per-area logins), and adds that login and nothing else.
func TestOnlyTheTransitionalDocumentCarriesTheSharedLogin(t *testing.T) {
	plain, err := ServiceUsersFor(permInstance, config.NatsLoginAreas())
	require.NoError(t, err)
	with, err := ServiceUsersWithSharedLogin(permInstance, config.NatsLoginAreas())
	require.NoError(t, err)
	require.NotContains(t, plain[AppAccount], ServiceUser)
	shared := with[AppAccount][ServiceUser]
	require.False(t, shared.publishes(messaging.ReplayResolveSubject(permInstance)))
	require.Contains(t, shared.Subscribe.Deny, messaging.InboxPrefix(config.NatsReplayRequester)+".>")
	delete(with[AppAccount], ServiceUser)
	require.Equal(t, plain, with, "the transitional document differs from the plain one by the shared login alone")
	for account, byUser := range plain {
		for u := range byUser {
			require.NotEqual(t, ServiceUser, u, "account %s", account)
		}
	}
}

// The operator's diagnostics list every stream and its consumers over the administrator's login,
// and that grant is a listing and nothing more.
func TestTheBrokerAdministratorCanEnumerateButNotRead(t *testing.T) {
	p, err := AdminPermissions(permInstance)
	require.NoError(t, err)
	for _, s := range []string{
		"$JS.API.STREAM.LIST", "$JS.API.STREAM.NAMES",
		"$JS.API.CONSUMER.LIST." + messaging.StreamName(permInstance, streams.All[0].Suffix),
		"$JS.API.CONSUMER.NAMES." + messaging.MqttSessionStore,
	} {
		require.True(t, p.publishes(s), s)
	}
	for _, s := range []string{
		"$JS.API.CONSUMER.MSG.NEXT.s.c", "$JS.API.CONSUMER.CREATE.s.c", "$JS.API.CONSUMER.DELETE.s.c",
		"$JS.API.STREAM.MSG.GET.s", "$JS.API.DIRECT.GET.s", "$JS.API.STREAM.PURGE.s",
	} {
		require.False(t, p.publishes(s), s)
	}
}

// The administrator may hand a leader over (dcctl upgrade evens leadership out after the broker
// rolls), and that is the whole of what it gains: no verb that reads, writes or removes.
func TestTheBrokerAdministratorCanStepALeaderDown(t *testing.T) {
	p, err := AdminPermissions(permInstance)
	require.NoError(t, err)
	for _, st := range streams.All {
		name := messaging.StreamName(permInstance, st.Suffix)
		require.True(t, p.publishes("$JS.API.STREAM.LEADER.STEPDOWN."+name), name)
		require.True(t, p.publishes("$JS.API.CONSUMER.LEADER.STEPDOWN."+name+".some-durable"), name)
		// The executor reads a consumer before and after moving it.
		require.True(t, p.publishes("$JS.API.CONSUMER.INFO."+name+".some-durable"), name)
	}
	// ...and the read is no wider than the move: nothing that fetches, acks or removes a consumer.
	name := messaging.StreamName(permInstance, streams.All[0].Suffix)
	for _, verb := range []string{"CONSUMER.MSG.NEXT.", "CONSUMER.DELETE.", "CONSUMER.CREATE."} {
		require.False(t, p.publishes("$JS.API."+verb+name+".some-durable"), verb)
	}
	require.False(t, p.publishes("$JS.API.CONSUMER.INFO.anything.d"), "an undeclared stream's consumer")
	require.False(t, p.publishes("$JS.API.META.LEADER.STEPDOWN"), "the meta group is not the administrator's to move")
}

// The account is shared between instances and with the broker's own MQTT gateway. An instance's
// administrator holds the step-down verbs for ITS OWN streams only: it cannot force an election
// on another instance's stream, on the MQTT streams, or on anything undeclared.
func TestTheBrokerAdministratorCannotStepDownAnotherInstancesStreams(t *testing.T) {
	p, err := AdminPermissions(permInstance)
	require.NoError(t, err)
	other := permInstance + "x"
	for _, st := range streams.All {
		name := messaging.StreamName(other, st.Suffix)
		require.False(t, p.publishes("$JS.API.STREAM.LEADER.STEPDOWN."+name), "another instance's stream %s", name)
		require.False(t, p.publishes("$JS.API.CONSUMER.LEADER.STEPDOWN."+name+".d"), "another instance's consumer on %s", name)
	}
	require.False(t, p.publishes("$JS.API.STREAM.LEADER.STEPDOWN."+messaging.MqttSessionStore), "the MQTT session store")
	require.False(t, p.publishes("$JS.API.STREAM.LEADER.STEPDOWN.anything"), "an undeclared stream")
	require.False(t, p.publishes("$JS.API.CONSUMER.LEADER.STEPDOWN.anything.d"), "an undeclared stream's consumer")
}

// The capture reader binds a durable under a new name and deletes the one an earlier build read
// with (messaging.CaptureDurableName). Its login must be able to manage the first and DELETE the
// second; a grant missing the delete would leave the old filtered durable on the work queue, where
// it refuses the new reader's create. Named literally, so a change to either name is seen here.
func TestEventSourcesCanManageItsCaptureDurableAndDeleteTheEarlierOne(t *testing.T) {
	p := allAreaPermissions(t)["event-sources"]
	stream := messaging.StreamName(permInstance, streams.DeviceEventsCapture)
	current := permInstance + "_event-sources_device-events-capture_unfiltered"
	legacy := permInstance + "_event-sources_device-events-capture"
	require.Equal(t, current, messaging.CaptureDurableName(permInstance, "event-sources", streams.DeviceEventsCapture))
	for _, verb := range []string{"CONSUMER.CREATE.", "CONSUMER.INFO.", "CONSUMER.DELETE.", "CONSUMER.MSG.NEXT."} {
		require.True(t, p.publishes("$JS.API."+verb+stream+"."+current), "event-sources %s%s", verb, current)
	}
	require.True(t, p.publishes("$JS.API.CONSUMER.DELETE."+stream+"."+legacy), "event-sources cannot delete %s", legacy)
	require.True(t, p.publishes("$JS.ACK."+stream+"."+current+".1.2.3.4.5"), "event-sources cannot ack on %s", current)
}

// 🔴 THE RAW-PAYLOAD SUBJECT IS GRANTED ONLY ON THE OPERATOR'S OPT-IN, AND ONLY THE DEVICE'S OWN.
func TestDeviceGrantCoversItsOwnUplinkSubjectOnlyWhenOptedIn(t *testing.T) {
	allows := func(list jwt.StringList, subject string) bool {
		for _, g := range list {
			if natsSubjectMatches(g, subject) {
				return true
			}
		}
		return false
	}
	own := messaging.DeviceUplinkSubject(permInstance, "acme", "pump-1")
	other := messaging.DeviceUplinkSubject(permInstance, "acme", "pump-2")
	otherTenant := messaging.DeviceUplinkSubject(permInstance, "globex", "pump-1")
	otherInstance := messaging.DeviceUplinkSubject("another", "acme", "pump-1")

	// Off (every earlier build's grant): no raw-payload subject at all.
	off, err := DevicePermissions(permInstance, "acme", "pump-1")
	require.NoError(t, err)
	require.False(t, allows(off.Pub.Allow, own), "the grant is opt-in")
	offExplicit, err := DevicePermissions(permInstance, "acme", "pump-1", WithDeviceUplink(false))
	require.NoError(t, err)
	require.Equal(t, off, offExplicit, "WithDeviceUplink(false) is the grant every earlier build minted")

	on, err := DevicePermissions(permInstance, "acme", "pump-1", WithDeviceUplink(true))
	require.NoError(t, err)
	require.True(t, allows(on.Pub.Allow, own), "the paired positive")
	require.False(t, allows(on.Pub.Allow, other), "never another device's payload topic")
	require.False(t, allows(on.Pub.Allow, otherTenant), "never another tenant's")
	require.False(t, allows(on.Pub.Allow, otherInstance), "never another instance's")
	// The events topic and everything else is exactly what it was.
	require.True(t, allows(on.Pub.Allow, messaging.DeviceEventsSubject(permInstance, "acme", "pump-1")))
	require.Equal(t, off.Sub.Allow, on.Sub.Allow)
	require.Len(t, on.Pub.Allow, len(off.Pub.Allow)+1)

	// A wildcard in the token never reaches the grant, with the option on as with it off.
	_, err = DevicePermissions(permInstance, "acme", "x.*", WithDeviceUplink(true))
	require.Error(t, err)
}

// The eSIM report subject of a replaced device's unit is one literal, and absent by default: a device
// that was never replaced keeps exactly the grant it had.
func TestReplacementGrantIsOneLiteralReportSubject(t *testing.T) {
	off, err := DevicePermissions(permInstance, "acme", "pump-1")
	require.NoError(t, err)
	zero, err := DevicePermissions(permInstance, "acme", "pump-1", WithReplacement(0))
	require.NoError(t, err)
	require.Equal(t, off, zero)
	on, err := DevicePermissions(permInstance, "acme", "pump-1", WithReplacement(42))
	require.NoError(t, err)
	own := messaging.DeviceScopedSubject(permInstance, "acme", messaging.SubjectDeviceReports, "pump-1~42")
	require.Equal(t, append(append(jwt.StringList{}, off.Pub.Allow...), own), on.Pub.Allow)
	require.Equal(t, off.Sub.Allow, on.Sub.Allow)
	require.Error(t, core.ValidateToken("pump-1~42"), "no device can be named like the subject")
}

// A service login can publish to no raw-payload subject, in either form the gateway stores it under.
func TestServiceLoginsCannotPublishToADevicesUplinkSubject(t *testing.T) {
	uplink := messaging.DeviceUplinkSubject(permInstance, "acme", "pump-1")
	require.False(t, ServicePermissions().publishes(uplink))
	require.False(t, ServicePermissions().publishes(messaging.MqttMsgsSubject(uplink)))
	for _, area := range []string{"event-sources", "device-management", "command-delivery"} {
		p, err := AreaPermissions(permInstance, area)
		require.NoError(t, err, area)
		require.False(t, p.publishes(uplink), area)
		require.False(t, p.publishes(messaging.MqttMsgsSubject(uplink)), area)
	}
}

// An uncaptured stream grants no fetch/delete permission for a recorder that cannot read it.
func TestUncapturedReaderHasNoRecorderMessagePermissions(t *testing.T) {
	p, err := AreaPermissions(permInstance, "outbound-connectors")
	require.NoError(t, err)
	name := messaging.StreamName(permInstance, streams.LpwanDownlinkEvents)
	for _, verb := range []string{"STREAM.MSG.GET.", "DIRECT.GET.", "STREAM.MSG.DELETE."} {
		require.False(t, p.publishes("$JS.API."+verb+name), "uncaptured stream grants %s", verb)
	}
}

func TestReplayBrokerCapabilityBelongsToTheNamedAreas(t *testing.T) {
	subject := messaging.ReplayResolveSubject(permInstance)
	get := "$JS.API.STREAM.MSG.GET." + messaging.StreamName(permInstance, streams.FailedEvents)
	for _, enabled := range []bool{false, true} {
		users, err := ServiceUsers(permInstance)
		require.NoError(t, err)
		AddReplayPermissions(permInstance, users, enabled)
		requester := users[AppAccount][LoginUser(config.NatsReplayRequester)]
		resolver := users[AppAccount][LoginUser(config.NatsReplayResolver)]
		require.Equal(t, enabled, requester.publishes(subject))
		require.Equal(t, enabled, requester.publishes(get))
		require.Equal(t, enabled, resolver.subscribes(subject))
		require.Equal(t, enabled, resolver.publishes(get))
		require.Equal(t, enabled, resolver.publishes(messaging.InboxPrefix(config.NatsReplayRequester)+".request"))
		require.False(t, resolver.publishes(messaging.ScopedSubject(permInstance, "tenant", streams.ResolvedEvents)))
	}
}
