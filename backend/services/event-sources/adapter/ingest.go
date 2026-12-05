// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"context"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/presence"
	"hash/fnv"
	"sort"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"

	esmodel "github.com/devicechain-io/dc-event-sources/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventlimit"
	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// IngestPolicy is the per-source parameters the shared ingester needs on every call:
// the event Source stamp and how (or whether) to auto-register a device the source has
// not seen before. It is fixed per connection (a source's client holds its own).
type IngestPolicy struct {
	// Source is stamped onto every emitted UnresolvedEvent and carried unchanged to the
	// resolved event and on into device_states.source, where callers classify a device BY
	// TRANSPORT by cutting at the first ":".
	//
	// 🔴 ONLY SOME SOURCES ARE QUALIFIED, AND WHICH ONES IS NOT A DETAIL A CALLER MAY GUESS.
	// Sparkplug mints "sparkplug:{hostId}"; LwM2M mints the BARE constant "lwm2m" with no
	// qualifier and no way to configure one; MQTT and HTTP mint the operator-chosen event-source
	// id, whose shipped defaults are "mqtt1" and "http1" — so the literal "mqtt" is not a value
	// this field ever takes. An earlier version of this comment offered "lwm2m:{serverId}" as an
	// example, which no emitter in the tree mints and which would talk a reader into matching on
	// a prefix that never arrives. device-state's schema.graphql documents all four cases and is
	// the authority; keep this line subordinate to it rather than restating it.
	Source string
	// DeviceTypeToken is the device type stamped on an auto-registered device.
	DeviceTypeToken string
	// AutoRegister enables creating a device on first sight; false drops an unknown
	// device (counted) instead.
	AutoRegister bool
}

// GraphQLClient is the narrow slice of svcclient.Client the registrar/reconciler need.
// adapter depends on the interface so they are testable without a live
// device-management/device-state or a minted service token.
type GraphQLClient interface {
	Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error
}

// EventWriter is the durable JetStream write the emitter needs (satisfied by
// messaging.MessageWriter). adapter depends on the interface so the emitter is testable
// without a live NATS.
type EventWriter interface {
	WriteMessages(ctx context.Context, msgs ...messaging.Message) error
}

// AsyncEventWriter is the part of messaging.AsyncWriter the emitter's asynchronous presence
// path needs: queue the messages and report the outcome later. Its done contract is
// messaging.AsyncWriter's (called once, nil only when every message was acknowledged).
type AsyncEventWriter interface {
	Submit(ctx context.Context, msgs []messaging.Message, done func(error))
}

// ErrNoAsyncWriter is what EmitPresenceAsync reports when the emitter was built without an
// asynchronous writer. It is an error rather than a quiet fallback to the synchronous write:
// a caller that chose the asynchronous path for its throughput must hear that it did not get
// one, and a presence transition must never go unaccounted for.
var ErrNoAsyncWriter = errors.New("adapter: this emitter has no asynchronous writer")

// IngestMetrics are the optional Prometheus counters the ingest path updates; any nil
// field is skipped so the ingester is usable in tests without a registry.
type IngestMetrics struct {
	MeasurementsEmitted prometheus.Counter // samples of batches durably written in full, less those dropped for age (see Emitter.Emit)
	PresenceEmitted     prometheus.Counter // presence StateChange events durably written
	DevicesRegistered   prometheus.Counter // devices auto-created on first sight
	UnknownDropped      prometheus.Counter // samples/presence dropped: unknown device, auto-register off
	// TenantGoneDropped counts samples/presence dropped because the tenant has been
	// deleted (ADR-077). Counted apart from UnknownDropped because they mean opposite
	// things to whoever is looking: one is a source misconfiguration to fix, the other is
	// the platform correctly refusing to write into a tenant being erased. No per-tenant
	// LABEL, deliberately — the ADR-023 cardinality lesson applies here more than
	// anywhere, since the label's values would be exactly the attacker-supplied tenant
	// strings this path does not otherwise trust.
	TenantGoneDropped prometheus.Counter
	// TooOldDropped counts samples dropped because their time is more than eventtime.MaxAge
	// before the platform received them (see Emitter.Emit). Counted once, when the rest of
	// their batch is durably written.
	TooOldDropped prometheus.Counter
}

// ResolveOutcome distinguishes how a device external id resolved, so the ingester can
// meter registrations and drops without the registrar owning a metrics handle, and so a
// direct caller (e.g. an LwM2M /rd registration) can choose its protocol reply from the
// outcome. Exported because Registrar.Resolve is a public registration API a
// non-emitting caller uses.
type ResolveOutcome int

const (
	ResolveDropped    ResolveOutcome = iota // unknown device + auto-register off — do not ingest
	ResolveFound                            // the device already existed
	ResolveCreated                          // the device was auto-registered on this call
	ResolveTenantGone                       // the tenant has been deleted (ADR-077) — do not ingest
	// ResolveRegisterBackoff: the device's auto-registration failed recently and it is waiting
	// out its backoff window (see register_backoff.go) — do not ingest, and do not retry.
	ResolveRegisterBackoff
)

// Ingestible reports whether an outcome produced a device token to emit under.
//
// Callers test THIS rather than listing the outcomes that mean "stop", and the
// difference is not stylistic: ResolveTenantGone was added after ResolveDropped, and a
// caller written as `if outcome == ResolveDropped { skip }` would have fallen straight
// through to Emit for the new one — ingesting into the tenant the outcome exists to stop
// ingesting into. Phrased this way, an outcome added later fails closed by default.
func (o ResolveOutcome) Ingestible() bool { return o == ResolveFound || o == ResolveCreated }

// The device-management GraphQL operations. Field names are pinned to the schema
// (DeviceCreateRequest.token/externalId/deviceTypeToken); graphql-go rejects
// an unknown field sent through a variable, so a typo here fails the call loudly rather
// than silently creating a half-formed device.
const (
	lookupByExternalId = `query($externalIds: [String!]!) {
  devicesByExternalId(externalIds: $externalIds) { token externalId }
}`
	createDeviceMutation = `mutation($request: DeviceCreateRequest) {
  createDevice(request: $request) { token }
}`
)

// Registrar resolves a source external id to a DeviceChain device token over the
// cross-service GraphQL client (ADR-044), auto-registering the device when the source's
// policy allows. A resolved token is cached per (tenant, external id) so steady-state
// telemetry never re-hits device-management — only the first sight of a device does.
// tokenPrefix namespaces every auto-derived token to the origin protocol ("sp-"/"lw-").
type Registrar struct {
	client      GraphQLClient
	url         string
	tokenPrefix string

	cache *tokenCache
	// backoff holds the devices whose auto-registration failed recently; see register_backoff.go.
	backoff *registerBackoff
	// now is the cache's clock (time.Now), replaced in tests so an entry's expiry can be
	// reached without sleeping through tokenCacheTTL.
	now func() time.Time
	// tenantDeleted reports whether a tenant has been through the ADR-077 delete door.
	// A closure rather than the governance resolver type, matching NewIngestLimiter's
	// injection: the adapter stays testable without a live user-management, and the
	// owning binary decides what backs it. Never nil; see NewRegistrar.
	tenantDeleted func(tenant string) bool
}

// NewRegistrar binds a registrar to a GraphQL client, device-management's endpoint URL,
// and the origin protocol's token prefix (e.g. "sp-", "lw-").
//
// tenantDeleted gates resolution on the ADR-077 tenant lifecycle. Nil disables the gate
// (every tenant reads live) — the same reading an unresolvable tenant gets from the
// resolver itself, so an unwired gate behaves like an unreachable authority rather than
// refusing every ingest on the instance.
func NewRegistrar(client GraphQLClient, graphqlURL, tokenPrefix string, tenantDeleted func(string) bool) *Registrar {
	if tenantDeleted == nil {
		tenantDeleted = func(string) bool { return false }
	}
	return &Registrar{
		client: client, url: graphqlURL, tokenPrefix: tokenPrefix,
		cache: newTokenCache(), backoff: newRegisterBackoff(), now: time.Now, tenantDeleted: tenantDeleted,
	}
}

// Resolve maps tenant + external id to a device token. It returns the token and how it
// resolved (found / created / dropped) on success, or an error for a RETRYABLE failure
// (device-management unreachable, a transient create failure). A ResolveDropped outcome
// (unknown device, auto-register off) is a definitive skip, not an error — the caller
// counts it and moves on.
func (r *Registrar) Resolve(ctx context.Context, tenant, externalId string, policy IngestPolicy) (string, ResolveOutcome, error) {
	// The ADR-077 lifecycle gate, checked BEFORE the cache and therefore before every
	// other path in this function. Placing it first is what makes it one gate instead of
	// three: it stops a hot device that resolves from memory (the case device deletion
	// alone cannot stop until its cache entry expires, since the cache does not re-ask), it stops the
	// lookup, and it stops auto-registration — which is the worst of the three, because
	// a cache miss under an auto-register policy issues createDevice under a SERVICE
	// token naming the purged tenant, re-seeding the entity root every other area's rows
	// cascade from, after that area may already have swept.
	//
	// Definitive, not retryable: a purge does not un-happen, so returning an error here
	// would have the source retry this message for the lifetime of its session.
	if r.tenantDeleted(tenant) {
		r.cache.invalidateTenant(tenant)
		r.backoff.invalidateTenant(tenant)
		return "", ResolveTenantGone, nil
	}
	if tok, ok := r.cache.get(tenant, externalId, r.now()); ok {
		return tok, ResolveFound, nil
	}
	tok, found, err := r.lookup(ctx, tenant, externalId)
	if err != nil {
		return "", ResolveDropped, err
	}
	if found {
		r.cache.put(tenant, externalId, tok, r.now())
		r.backoff.clear(tenant, externalId)
		return tok, ResolveFound, nil
	}
	if !policy.AutoRegister {
		return "", ResolveDropped, nil
	}
	// A device whose create failed recently waits out its window without another create: a
	// persistently failing one (a device type that names no existing type) would otherwise spend
	// a lookup, a create and a re-lookup on every message it sends. See register_backoff.go.
	if _, waiting := r.backoff.blocked(tenant, externalId, r.now()); waiting {
		return "", ResolveRegisterBackoff, nil
	}

	token := core.DeriveDeviceToken(externalId, r.tokenPrefix)
	if err := r.create(ctx, tenant, token, externalId, policy.DeviceTypeToken); err != nil {
		// A create can fail because a concurrent burst already registered this device
		// (the deterministic token collides on the unique index). Re-look-up: if the
		// device now exists, use the winner. Only a create failure that ALSO leaves no
		// device behind (a bad device type, or device-management down) is returned for
		// the caller to retry.
		if again, found2, lerr := r.lookup(ctx, tenant, externalId); lerr == nil && found2 {
			r.cache.put(tenant, externalId, again, r.now())
			r.backoff.clear(tenant, externalId)
			return again, ResolveFound, nil
		} else if lerr == nil {
			// device-management answered and the device is still not there: the create itself is
			// what fails, so the device backs off. (A failed re-look-up says nothing about the
			// create, and backs nothing off.)
			r.backoff.fail(tenant, externalId, r.now())
		}
		return "", ResolveDropped, err
	}
	r.cache.put(tenant, externalId, token, r.now())
	r.backoff.clear(tenant, externalId)
	return token, ResolveCreated, nil
}

// deviceEnabledQuery reads one device's enabled flag by token.
const deviceEnabledQuery = `query($tokens: [String!]!) {
  devicesByToken(tokens: $tokens) { token enabled }
}`

// Disabled reports whether an operator has disabled the device with this token.
//
// 🔴 IT NEVER READS THE TOKEN CACHE. Resolve caches a device for an hour, which is right for
// "which device is this" and wrong for "is it quarantined": a device disabled after it resolved
// would read as live until the entry expired. Registration is rare, so a caller that must refuse a
// quarantined device (an LwM2M registration) pays one round trip for the truth instead.
//
// It fails closed: an error, or an answer without the flag, is returned as an error and never as
// "enabled". A device the tenant no longer has is not disabled; there is nothing to quarantine.
func (r *Registrar) Disabled(ctx context.Context, tenant, deviceToken string) (bool, error) {
	var out struct {
		DevicesByToken []struct {
			Token   string `json:"token"`
			Enabled *bool  `json:"enabled"`
		} `json:"devicesByToken"`
	}
	vars := map[string]any{"tokens": []string{deviceToken}}
	if err := r.client.Query(ctx, r.url, tenant, deviceEnabledQuery, vars, &out); err != nil {
		return false, err
	}
	for _, d := range out.DevicesByToken {
		if d.Token != deviceToken {
			continue
		}
		if d.Enabled == nil {
			return false, errors.New("device-management's answer carries no enabled flag")
		}
		return !*d.Enabled, nil
	}
	return false, nil
}

// lookup asks device-management for a device carrying externalId, returning its token
// and whether one was found.
func (r *Registrar) lookup(ctx context.Context, tenant, externalId string) (string, bool, error) {
	var out struct {
		DevicesByExternalId []struct {
			Token string `json:"token"`
		} `json:"devicesByExternalId"`
	}
	vars := map[string]any{"externalIds": []string{externalId}}
	if err := r.client.Query(ctx, r.url, tenant, lookupByExternalId, vars, &out); err != nil {
		return "", false, err
	}
	if len(out.DevicesByExternalId) == 0 {
		return "", false, nil
	}
	return out.DevicesByExternalId[0].Token, true, nil
}

// create registers a device with the derived token, the raw external id, and the
// source's device type.
func (r *Registrar) create(ctx context.Context, tenant, token, externalId, deviceTypeToken string) error {
	var out struct {
		CreateDevice struct {
			Token string `json:"token"`
		} `json:"createDevice"`
	}
	vars := map[string]any{"request": map[string]any{
		"token":           token,
		"externalId":      externalId,
		"deviceTypeToken": deviceTypeToken,
	}}
	return r.client.Query(ctx, r.url, tenant, createDeviceMutation, vars, &out)
}

// assertedActiveQuery asks device-state for every ASSERTED + active device the calling
// tenant owns FOR THIS SOURCE (ADR-067). The response is tenant-scoped by the caller's
// token and source-scoped by the argument, so a source only ever sees — and so can only
// reconcile — its own asserted-online devices, never a sibling source's.
//
// activeOnly:true is this reconciler's question and not the only one the field answers:
// it diffs the believed-online set against live probes, so an asserted device the
// projection already thinks is offline is not its business. The MQTT tap asks the other
// way; see device-state's schema.
// 🔴 IT IS READ IN PAGES, and `id` is selected as the page cursor rather than for the
// diff. The set is one tenant's asserted-online fleet, which crosses the cross-service
// response cap in the thousands of devices — and past the cap the read FAILS rather than
// shortening, so an unpaged read here takes failover reconciliation offline for exactly
// the fleets that most need it.
const assertedActiveQuery = `query($source: String!, $afterId: ID, $pageSize: Int!) {
  assertedDeviceStates(source: $source, activeOnly: true, afterId: $afterId, pageSize: $pageSize) {
    id externalId sessionId
  }
}`

// assertedActivePageSize is how many rows one page of the walk asks for.
const assertedActivePageSize = 500

// AssertedDevice is one asserted-active device the failover reconciliation must account
// for: its external id (the source identity to probe) and the presence SessionId last
// applied to it (the projection's ordering epoch, which floors the adapter's epoch
// generator).
type AssertedDevice struct {
	ExternalId string
	SessionId  uint64
}

// Reconciler reads the device-state presence projection — the authoritative source of
// which devices the platform believes are online (ADR-067) — over the same
// cross-service GraphQL client the registrar uses (a state:read-scoped service token).
// It is the failover repopulation input: a newly-elected leader enumerates the
// asserted-active devices, floors its epoch generator from them, and probes each.
type Reconciler struct {
	client GraphQLClient
	url    string
}

// NewReconciler binds a reconciler to a GraphQL client and device-state's endpoint URL.
func NewReconciler(client GraphQLClient, deviceStateURL string) *Reconciler {
	return &Reconciler{client: client, url: deviceStateURL}
}

// AssertedActive returns the tenant's asserted-active devices and the maximum SessionId
// among them (0 when there are none) — the floor input for the adapter's epoch
// generator so a fresh emission always supersedes any stored session. A device whose
// external id is null is skipped: it cannot be reconciled against a source identity (a
// row with no external id is not one this adapter emitted).
// 🔴🔴 A FAILURE PART-WAY THROUGH THE WALK FAILS THE WHOLE READ, AND HERE THAT IS NOT A
// STYLE CHOICE — THE PARTIAL ANSWER IS ACTIVELY POISONOUS. The maximum sessionId returned
// is the FLOOR for the adapter's epoch generator, whose whole job is to mint sessions
// that supersede whatever the projection already holds. Keep the pages read before a
// failure and the floor is computed from a subset, so it can be LOWER than a session
// already stored — and every emission the adapter then makes is rejected by presence
// ordering, for devices this pass will never revisit. A failed read is retried on the
// next pass; a floor that is too low wedges until a restart.
func (r *Reconciler) AssertedActive(ctx context.Context, tenant, source string) ([]AssertedDevice, uint64, error) {
	devices := make([]AssertedDevice, 0, assertedActivePageSize)
	var max uint64
	var afterId string
	for {
		var out struct {
			AssertedDeviceStates []struct {
				Id         string  `json:"id"`
				ExternalId *string `json:"externalId"`
				SessionId  string  `json:"sessionId"`
			} `json:"assertedDeviceStates"`
		}
		vars := map[string]any{"source": source, "pageSize": assertedActivePageSize}
		if afterId != "" {
			vars["afterId"] = afterId
		}
		if err := r.client.Query(ctx, r.url, tenant, assertedActiveQuery, vars, &out); err != nil {
			return nil, 0, err
		}
		rows := out.AssertedDeviceStates
		for _, d := range rows {
			if d.ExternalId == nil || *d.ExternalId == "" {
				continue
			}
			session, err := strconv.ParseUint(d.SessionId, 10, 64)
			if err != nil {
				// A malformed sessionId would poison the floor; skip the row and let the
				// probe still cover its external id (fail toward reconciling, not toward a
				// bad epoch floor).
				log.Warn().Str("tenant", tenant).Str("externalId", *d.ExternalId).Str("sessionId", d.SessionId).
					Msg("Skipping an asserted device with an unparseable sessionId during reconciliation.")
				continue
			}
			if session > max {
				max = session
			}
			devices = append(devices, AssertedDevice{ExternalId: *d.ExternalId, SessionId: session})
		}
		if len(rows) < assertedActivePageSize {
			return devices, max, nil
		}
		// From the last row READ, not the last row kept: rows with no external id and rows
		// with an unreadable session are dropped above, and resuming from the last kept row
		// would re-read them on every subsequent page.
		next := rows[len(rows)-1].Id
		// 🔴🔴 THE GUARD IS THAT THE CURSOR MOVED, NOT THAT THE PAGE COUNT IS SMALL. Row
		// ids ascend strictly, so a FULL page always advances the cursor; one that does not
		// means the server ignored afterId, and no number of further pages will make
		// progress. It replaces a fixed page ceiling, which put a hard limit on fleet size
		// above which this read would have failed on every pass forever — the failure this
		// change exists to remove, reintroduced above the new bound.
		if next == afterId {
			return nil, 0, fmt.Errorf("the asserted-active walk for source %s is not advancing past id %q; "+
				"the server is ignoring the page cursor", source, afterId)
		}
		afterId = next
	}
}

// Emitter builds an UnresolvedEvent from a device's samples and writes it durably to the
// shared inbound-events stream, reusing the event-sources wire contract so the
// device-management resolver ingests it unchanged. dedupPrefix namespaces every emitted
// dedup id to the origin protocol ("sp"/"lw") so two protocols' ids never collide in the
// shared InboundEvents dedup window.
type Emitter struct {
	writer      EventWriter
	now         func() time.Time
	dedupPrefix string
	// authenticatedTransport stamps every emitted event as transport-authenticated
	// (the device authenticated at DTLS-PSK / broker upstream, so it carries no
	// per-event credential). The resolver trusts the self-asserted device token on
	// such an event under deviceAuthMode=required. Only the transport-authenticating
	// ingest services (lwm2m, sparkplug) construct this true; a caller must opt in
	// consciously — it is NEVER derived from device-controlled input.
	authenticatedTransport bool
	// async is the writer EmitPresenceAsync submits to; nil unless WithAsyncWriter set it.
	async        AsyncEventWriter
	liveReadings func(tenant, source string, readings int) error
}

// WithLiveReadingCredits gives authenticated adapters a locally funded spend
// hook. BuildMeasurements runs before admission and attaches the charge only to
// messages it built successfully.
func (e *Emitter) WithLiveReadingCredits(spend func(tenant, source string, readings int) bool) *Emitter {
	if spend == nil {
		return e.WithLiveReadingDebit(nil)
	}
	return e.WithLiveReadingDebit(func(tenant, source string, readings int) error {
		if spend(tenant, source, readings) {
			return nil
		}
		return messaging.ErrLiveReadingCredit
	})
}

// WithLiveReadingDebit funds measurements from an authority-bound publisher.
func (e *Emitter) WithLiveReadingDebit(debit func(tenant, source string, readings int) error) *Emitter {
	e.liveReadings = debit
	return e
}

// WithAsyncWriter gives the emitter the writer EmitPresenceAsync submits to, and returns the
// emitter. The synchronous Emit* methods never use it.
func (e *Emitter) WithAsyncWriter(w AsyncEventWriter) *Emitter {
	e.async = w
	return e
}

// NewEmitter binds an emitter to a durable message writer, a clock (nil ⇒ time.Now),
// the origin protocol's dedup-id prefix (e.g. "sp", "lw"), and whether this source
// authenticated its devices at the transport (see Emitter.authenticatedTransport).
func NewEmitter(writer EventWriter, now func() time.Time, dedupPrefix string, authenticatedTransport bool) *Emitter {
	if now == nil {
		now = time.Now
	}
	return &Emitter{writer: writer, now: now, dedupPrefix: dedupPrefix, authenticatedTransport: authenticatedTransport}
}

// Emit writes the samples for one device as measurements UnresolvedEvents under the
// connection's tenant. The tenant flows through core.WithTenant into the message subject
// (never from the source's own addressing — the connection-scoped tenancy invariant).
//
// 🔴 A BATCH OVER THE PER-EVENT LIMIT IS SPLIT, NEVER REFUSED AND NEVER TRUNCATED. The samples
// are cut, in order, into consecutive events of at most eventlimit.MaxReadingsPerEvent (one
// entry, one reading, per sample), because a protocol gateway's device legitimately reports
// more in one message than one event may carry — an industrial Sparkplug birth carries
// hundreds to thousands of metrics — and refusing it would lose data the device cannot resend
// in a smaller shape. A batch at or under the limit is ONE event, byte-for-byte what it was
// before the limit existed. An empty batch writes nothing.
//
// Each piece's DedupID, and the event_id event-management derives, are functions of the
// piece's own content, and the split is deterministic, so a retry of the identical batch
// splits identically and every piece dedups at JetStream. (Two pieces of one batch with
// identical name=value@time content would share an id, and the second would be dropped as a
// duplicate. Only a device repeating the same readings within one message can do that, and
// event-management would collapse those rows by event_id anyway.)
//
// All pieces go to the writer in ONE call, which publishes them in order under the device
// key and whose backpressure refusal is whole-call, before anything is published. A call is
// NOT atomic, and what a failure leaves stored depends on the writer. The synchronous writer
// stops at the first piece that fails, so only LEADING pieces are stored. The asynchronous
// one (messaging.AsyncWriter, which the Sparkplug host publishes through) sends several
// pieces at once: when one fails, the pieces not yet sent are not sent, but those already in
// flight cannot be recalled, so ANY subset of the pieces may be stored, including a later
// piece without an earlier one. Either way every piece is a complete event that stands
// alone, and the call reports the error. The Sparkplug host resubmits the whole batch and
// each stored piece dedups (the ids below are functions of content), and the LwM2M Notify
// path counts the Notify as dropped, which means "not fully stored" rather than "none of
// it stored".
//
// Detection sees one event per piece. A piece advances the detection frontier to its own
// latest time before its samples apply, so a sample never meets a later frontier than it
// did in one combined event (nothing is admitted as late that was on time before), but a
// hold or absence timer can now fire between two pieces of one wide message.
//
// 🔴 A SAMPLE DATED MORE THAN eventtime.MaxAge BEFORE RECEIPT IS DROPPED ALONE, NEVER CLAMPED,
// and the rest of the batch is emitted. Emit returns how many were dropped, for the caller to
// count, and logs one warning per call that drops any. Device-management refuses such a time
// whole-event, which is right for a device's own message and wrong here: a gateway batch is
// assembled by this host, not sent by one device as a unit, so there is no atomicity to keep
// and no client to answer. Sparkplug is report-by-exception, so a metric's timestamp is when
// its value last changed and a birth carries every metric: a setpoint untouched for more than
// MaxAge arrives that old on every birth, and refusing the whole birth would lose every fresh
// metric with it on every rebirth. A node with no clock set (dates near 1970) has those
// readings dropped the same way. The check reads the SAME instant the events are stamped with
// as ProcessedTime, so nothing emitted here is refused downstream. (A retry is stamped anew, so
// a sample within milliseconds of the limit can be kept on one attempt and dropped on the next;
// its piece then hashes differently and is stored as a new event.)
func (e *Emitter) Emit(ctx context.Context, tenant, source, deviceToken string, samples []Sample) (tooOld int, err error) {
	msgs, tooOld, err := e.BuildMeasurements(tenant, source, deviceToken, samples)
	if err != nil || len(msgs) == 0 {
		return tooOld, err
	}
	ctx = core.WithTenant(ctx, tenant)
	for {
		err := e.writer.WriteMessages(ctx, msgs...)
		if !errors.Is(err, messaging.ErrLiveReadingCredit) {
			return tooOld, err
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return tooOld, ctx.Err()
		case <-timer.C:
		}
	}
}

// BuildMeasurements is Emit without the write: it returns the messages Emit would publish, in
// order, and how many samples were dropped for age, and publishes nothing. It exists for a
// caller that publishes through a writer of its own (the Sparkplug host's
// messaging.AsyncWriter) and may have to publish the SAME messages again: each message
// carries its content-derived DedupID and its already-stamped times, so submitting the
// returned slice twice stores each piece once, which building it again from the samples
// would not promise (a retry is stamped anew; see Emit). No message is returned for an empty
// batch. The caller publishes them under core.WithTenant(ctx, tenant).
func (e *Emitter) BuildMeasurements(tenant, source, deviceToken string, samples []Sample) (msgs []messaging.Message, tooOld int, err error) {
	// ONE receipt instant per call, and one fallback event time for the whole batch. A piece
	// whose samples carry no positive time of their own is dated at the BATCH's latest, not at
	// the clock, so its dedup id is the same on a retry; only a batch with no positive time
	// anywhere falls back to receipt, exactly as the unsplit batch always did.
	now := e.now()
	samples, tooOld = e.dropTooOld(tenant, source, deviceToken, samples, now)
	pieces := eventlimit.Split(samples)
	if len(pieces) == 0 {
		return nil, tooOld, nil
	}
	var batchLatest int64
	for _, s := range samples {
		if s.Time > batchLatest {
			batchLatest = s.Time
		}
	}
	if batchLatest == 0 {
		batchLatest = now.UnixMilli() // never emit a year-0/1970 event time
	}
	msgs = make([]messaging.Message, 0, len(pieces))
	for _, piece := range pieces {
		msg, err := e.measurementMessage(tenant, source, deviceToken, piece, now, batchLatest)
		if err != nil {
			return nil, tooOld, err
		}
		if e.authenticatedTransport && e.liveReadings != nil {
			n := len(piece)
			msg = msg.WithLiveReadingDebit(func() error {
				return messaging.LiveReadingResult(e.liveReadings(tenant, source, n))
			}).HoldForLiveReadingCredit()
		}
		msgs = append(msgs, msg)
	}
	return msgs, tooOld, nil
}

// tooOldNamesLogged bounds how many metric names one warning lists: a birth can carry
// thousands of metrics, and the warning's job is to name the device, not to copy its payload.
const tooOldNamesLogged = 5

// dropTooOld returns the samples whose time is within eventtime.MaxAge of now, and how many
// were not. A sample with no positive time is kept: it is dated at receipt (measurementMessage).
// The input is returned as is when nothing is dropped.
func (e *Emitter) dropTooOld(tenant, source, deviceToken string, samples []Sample, now time.Time) ([]Sample, int) {
	var kept []Sample
	var names []string
	dropped := 0
	var oldest int64
	for i, s := range samples {
		if s.Time <= 0 || eventtime.CheckAge(time.UnixMilli(s.Time), now) == nil {
			if kept != nil {
				kept = append(kept, s)
			}
			continue
		}
		if kept == nil {
			kept = append(make([]Sample, 0, len(samples)), samples[:i]...)
		}
		if dropped == 0 || s.Time < oldest {
			oldest = s.Time
		}
		dropped++
		if len(names) < tooOldNamesLogged {
			names = append(names, s.Name)
		}
	}
	if dropped == 0 {
		return samples, 0
	}
	log.Warn().Str("tenant", tenant).Str("source", source).Str("device", deviceToken).
		Int("dropped", dropped).Int("kept", len(kept)).Strs("metrics", names).
		Time("oldest", time.UnixMilli(oldest).UTC()).
		Msgf("Dropped readings dated more than %d days before they were received; the platform does not "+
			"store a reading that old, and the rest of the message was kept. Check the device's clock, or "+
			"the timestamp it reports for a value that has not changed.", int(eventtime.MaxAge/(24*time.Hour)))
	return kept, dropped
}

// measurementMessage builds ONE event from a piece of at most eventlimit.MaxReadingsPerEvent
// samples. now is the call's receipt instant; fallbackLatest dates a piece none of whose
// samples carries a positive time.
func (e *Emitter) measurementMessage(tenant, source, deviceToken string, piece []Sample,
	now time.Time, fallbackLatest int64) (messaging.Message, error) {
	entries := make([]esmodel.UnresolvedMeasurementsEntry, 0, len(piece))
	var latest int64
	for _, s := range piece {
		if s.Time > latest {
			latest = s.Time
		}
		// This sample's OWN instant, which is the whole reason a batch is emitted as a
		// batch: a store-and-forward upload spanning a minute of history must be stored
		// as a minute of history, not flattened onto the envelope's single time.
		//
		// 🔴 THE GUARD BELOW IS PER SAMPLE, BECAUSE THE ENVELOPE'S IS NOT ENOUGH. The
		// envelope falls back only when NO sample carried a positive time, and `latest`
		// cannot be raised by a zero or negative one — so a batch where every time was
		// negative produced an envelope stamped "now" over entries every one of which was
		// dated before 1970, and a MIXED batch produced pre-1970 entries under a perfectly
		// ordinary envelope, which nothing anywhere would have looked at twice.
		//
		// The substitution is the receipt clock, matching the LwM2M decoder's discipline for
		// a device-relative time. It deliberately does NOT feed `latest`: the envelope time
		// and the dedup id are both derived from the RAW times, so a retry of the identical
		// batch must still hash to the same id.
		ms := s.Time
		if ms <= 0 {
			ms = now.UnixMilli()
		}
		occurred := time.UnixMilli(ms).UTC()
		entries = append(entries, esmodel.UnresolvedMeasurementsEntry{
			// Format 'f', not 'g': 'g' switches to exponent notation for large
			// magnitudes (1e6 → "1e+06"), which the resolver's Int-declared metric
			// validation (strconv.ParseInt) rejects — dead-lettering the WHOLE event,
			// every sibling sample with it. 'f' with -1 precision still yields the
			// shortest round-tripping decimal, but never an exponent, so an integer like
			// 12345678 arrives as "12345678" and parses as both Int and Double.
			Measurements: map[string]string{s.Name: strconv.FormatFloat(s.Value, 'f', -1, 64)},
			OccurredTime: &occurred,
		})
	}
	if latest == 0 {
		latest = fallbackLatest
	}
	ev := &esmodel.UnresolvedEvent{
		Source:                 source,
		Device:                 deviceToken,
		EventType:              eventtype.Measurement,
		OccurredTime:           time.UnixMilli(latest).UTC(),
		ProcessedTime:          now.UTC(),
		Payload:                &esmodel.UnresolvedMeasurementsPayload{Entries: entries},
		AuthenticatedTransport: e.authenticatedTransport,
	}
	encoded, err := esproto.MarshalUnresolvedEvent(ev)
	if err != nil {
		return messaging.Message{}, err
	}
	return messaging.Message{
		Key:     []byte(deviceToken),
		Value:   encoded,
		DedupID: measurementDedupID(e.dedupPrefix, tenant, deviceToken, latest, piece),
	}, nil
}

// formatOptionalSessionId renders a session id that may be absent. Zero is the "no
// claim" sentinel for ExpectedSessionId and is rendered as the empty string, so a
// producer that never sets it puts nothing new on the wire.
func formatOptionalSessionId(id uint64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}

// EmitPresence writes one presence transition as a StateChange UnresolvedEvent (ADR-067)
// under the connection's tenant. OccurredTime is the receipt-clock time the source's
// session/lifetime logic stamped (never a device payload ts). SessionId rides the wire
// as a string (an epoch-sized UnixNano would lose precision through a JSON hop). The
// DedupID makes a retry — or a failover re-derivation — of the same (device, session,
// state) transition idempotent at JetStream.
func (e *Emitter) EmitPresence(ctx context.Context, tenant, source, deviceToken string, ev PresenceEvent) error {
	return e.emitStateChange(ctx, tenant, source, deviceToken, presenceStateChange(ev))
}

// EmitPresenceAsync queues one presence transition on the emitter's asynchronous writer and
// returns without waiting for the broker's acknowledgement; done reports the outcome exactly
// once (nil only once the transition was acknowledged), on the writer's goroutine, so it must
// be quick and must not submit again. The message is byte-identical to EmitPresence's, dedup
// id included, which is a pure function of (tenant, device, session, state): concurrency
// cannot make two different transitions share one, and an identical one stores once.
//
// Ordering is the writer's: one submitting goroutine's calls are published, and their done
// callbacks run, in that goroutine's call order, and nothing is promised across goroutines.
func (e *Emitter) EmitPresenceAsync(ctx context.Context, tenant, source, deviceToken string,
	ev PresenceEvent, done func(error)) {
	if e.async == nil {
		done(ErrNoAsyncWriter)
		return
	}
	tctx, msg, err := e.buildStateChange(ctx, tenant, source, deviceToken, presenceStateChange(ev))
	if err != nil {
		done(err)
		return
	}
	e.async.Submit(tctx, []messaging.Message{msg}, done)
}

// presenceStateChange and demotionStateChange are the ONLY mappings from a public event
// onto the wire shape. They are named functions rather than literals inside the emitters
// so the dedup-id golden tests can assert the frozen key through the SAME mapping
// production uses — a golden built from a hand-written literal agrees with whatever the
// real mapping forgot.
func presenceStateChange(ev PresenceEvent) stateChange {
	state := presence.StateDisconnected
	if ev.Connected {
		state = presence.StateConnected
	}
	return stateChange{
		state:             state,
		reason:            ev.Reason,
		sessionId:         ev.SessionId,
		expectedSessionId: ev.ExpectedSessionId,
		occurredAt:        ev.OccurredAt,
		dedupNonce:        ev.DedupNonce,
	}
}

func demotionStateChange(ev DemotionEvent) stateChange {
	// expectedSessionId is unset and unreachable: the resolver refuses a demotion that
	// carries one.
	return stateChange{
		state:      presence.StateDemoted,
		reason:     ev.Reason,
		sessionId:  ev.SessionId,
		occurredAt: ev.OccurredAt,
		dedupNonce: ev.DedupNonce,
	}
}

// EmitPresenceDemotion writes one custody release as a StateChange UnresolvedEvent
// (ADR-067). It carries no compare-and-set claim, and cannot: the resolver REFUSES a
// demotion with a non-zero ExpectedSessionId, because a demotion is already matched
// against the stored session and a second precondition either restates that or
// contradicts it.
func (e *Emitter) EmitPresenceDemotion(ctx context.Context, tenant, source, deviceToken string, ev DemotionEvent) error {
	return e.emitStateChange(ctx, tenant, source, deviceToken, demotionStateChange(ev))
}

// stateChange is the wire shape shared by every presence claim. It exists so the two
// public emitters differ ONLY in the fields they are allowed to set — a demotion cannot
// reach expectedSessionId at all — rather than in two hand-written copies of the same
// marshalling, which is where a newly added field goes missing on one path.
type stateChange struct {
	state             presence.State
	reason            string
	sessionId         uint64
	expectedSessionId uint64
	occurredAt        time.Time
	dedupNonce        string
}

func (e *Emitter) emitStateChange(ctx context.Context, tenant, source, deviceToken string, sc stateChange) error {
	tctx, msg, err := e.buildStateChange(ctx, tenant, source, deviceToken, sc)
	if err != nil {
		return err
	}
	return e.writer.WriteMessages(tctx, msg)
}

// buildStateChange builds the tenant-scoped context and the inbound-events message for one
// presence claim. It is the ONE definition both the synchronous and the asynchronous write
// use, so the two cannot drift apart in what they put on the wire.
func (e *Emitter) buildStateChange(ctx context.Context, tenant, source, deviceToken string,
	sc stateChange) (context.Context, messaging.Message, error) {
	msg, err := e.stateChangeMessage(tenant, source, deviceToken, sc)
	if err != nil {
		return nil, messaging.Message{}, err
	}
	return core.WithTenant(ctx, tenant), msg, nil
}

// BuildPresence is EmitPresence without the write: the message EmitPresence would publish,
// for a caller that publishes through a writer of its own and may submit it again (the
// DedupID is a function of the transition, so a resubmission is stored once). It carries
// BypassBackpressure, as the emitted one does. The caller publishes it under
// core.WithTenant(ctx, tenant).
func (e *Emitter) BuildPresence(tenant, source, deviceToken string, ev PresenceEvent) (messaging.Message, error) {
	return e.stateChangeMessage(tenant, source, deviceToken, presenceStateChange(ev))
}

// stateChangeMessage is the single place a presence claim becomes a wire message.
func (e *Emitter) stateChangeMessage(tenant, source, deviceToken string, sc stateChange) (messaging.Message, error) {
	// 🔴 NEVER EMIT THE ZERO INSTANT, AND FOR A DEMOTION THAT IS NOT A TIDINESS RULE. The
	// resolver refuses a demotion carrying no occurred time outright ("a demotion is applied
	// only when it is newer than the row it releases"), so an unstamped one is dead-lettered
	// every time — and the row it was releasing stays frozen, which is the exact failure the
	// demotion existed to repair. Every producer stamps a clock today; this makes the
	// invariant belong to the emitter rather than to its callers, which is the only place it
	// can hold for a caller added later.
	//
	// It substitutes rather than returning an error deliberately: a caller counts a failure
	// and retries, and a retry of the same unstamped event fails identically forever. The
	// receipt clock is also the RIGHT answer — a demotion means "as of now, this source no
	// longer knows" — so the substitution repairs the event rather than masking it, and the
	// warning is what makes the producer defect visible.
	occurredAt := sc.occurredAt
	if occurredAt.IsZero() {
		occurredAt = e.now()
		log.Warn().Str("tenant", tenant).Str("source", source).Str("device", deviceToken).
			Str("state", string(sc.state)).
			Msg("A presence state change was produced with no occurred time; stamping the receipt clock. " +
				"The resolver refuses an unstamped demotion outright, so this would otherwise have been " +
				"dead-lettered and left the device's row asserted.")
	}
	occurred := occurredAt.UTC()
	occStr := occurred.Format(time.RFC3339Nano)
	uev := &esmodel.UnresolvedEvent{
		Source:                 source,
		Device:                 deviceToken,
		EventType:              eventtype.StateChange,
		OccurredTime:           occurred,
		ProcessedTime:          e.now().UTC(),
		AuthenticatedTransport: e.authenticatedTransport,
		Payload: &esmodel.UnresolvedStateChangePayload{
			State:  sc.state,
			Reason: sc.reason,
			// Left EMPTY rather than "0" when there is no compare-and-set claim, which is
			// every transport advisory. The resolver reads empty as "no claim", so the wire
			// shape of an ordinary presence event is unchanged by this field existing.
			ExpectedSessionId: formatOptionalSessionId(sc.expectedSessionId),
			SessionId:         strconv.FormatUint(sc.sessionId, 10),
			OccurredTime:      &occStr,
		},
	}
	encoded, err := esproto.MarshalUnresolvedEvent(uev)
	if err != nil {
		return messaging.Message{}, err
	}
	return messaging.Message{
		Key:     []byte(deviceToken),
		Value:   encoded,
		DedupID: stateChangeDedupID(e.dedupPrefix, tenant, deviceToken, sc),
		// A presence transition is admitted while inbound-events refuses readings. Every
		// producer of one here (the broker presence tap, Sparkplug births and deaths, LwM2M
		// registration and disconnect) has no durable retry, so a refused transition would
		// leave the device shown connected, or not, until a failover or reconciliation
		// repaired it. It lands in the margin the gate keeps below the ceiling, and the
		// backpressure gate does not bound how many do: a device that reconnects in a loop
		// sends one each time. The broker tap's transitions are still subject to the tenant
		// ceiling, which is checked before this write. See
		// messaging.Message.BypassBackpressure.
		BypassBackpressure: true,
	}, nil
}

// dedupID builds a compact, deterministic JetStream Nats-Msg-Id from its parts. It is a
// fixed-width fnv-64a over NUL-separated parts (base36 ≈ 13 chars) behind the origin
// prefix, so a device-controlled input can never inflate the id — the InboundEvents
// dedup window holds these in memory for its full window, so id size is a memory cost.
// Stable for a retry of the same logical event, distinct for genuinely different content.
func dedupID(prefix string, parts ...string) string {
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return prefix + strconv.FormatUint(h.Sum64(), 36)
}

// stateChangeDedupID keys a StateChange on (tenant, device, session, state): a given
// session's CONNECTED and DISCONNECTED are each emitted once, so a retry or a failover
// re-derivation dedups, while a genuinely new session (new epoch) or the opposite
// transition is distinct.
//
// A non-empty DedupNonce is appended, which makes an emission distinct from an otherwise
// identical one — see PresenceEvent.DedupNonce for why reconciliation needs that and
// advisories must not have it. It is appended only when set, so every id an advisory
// produces is byte-identical to what it produced before the field existed.
func stateChangeDedupID(prefix, tenant, deviceToken string, sc stateChange) string {
	parts := []string{"sc", tenant, deviceToken, strconv.FormatUint(sc.sessionId, 10), dedupStateToken(sc.state)}
	if sc.dedupNonce != "" {
		parts = append(parts, sc.dedupNonce)
	}
	return dedupID(prefix, parts...)
}

// dedupStateToken is the state's contribution to the dedup key. The two connectivity
// tokens are frozen at "0" and "1" — changing either would make every in-flight
// duplicate-window entry unreachable and re-admit transitions the stream has already
// accepted — so DEMOTED takes "2" rather than renumbering.
//
// 🔑 THE DEFAULT RETURNS THE STATE ITSELF RATHER THAN A SENTINEL. A shared fallback
// would give two different future states the SAME dedup key, which does not fail: it
// silently drops the second one for the length of the duplicate window, and reports
// success while doing it. The raw name cannot collide with the digits above, so a state
// added later is distinct by default even if nobody remembers this function exists.
func dedupStateToken(s presence.State) string {
	switch s {
	case presence.StateDisconnected:
		return "0"
	case presence.StateConnected:
		return "1"
	case presence.StateDemoted:
		return "2"
	default:
		return string(s)
	}
}

// measurementDedupID keys a measurement batch on (tenant, device, occurred-time, and the
// batch's sorted name=value=time content), so an emit-retry of the identical batch dedups
// but two distinct batches sharing an occurred-time stay distinct (the content hash keeps
// them apart — a collision moved to the id layer would otherwise silently drop a distinct
// reading).
func measurementDedupID(prefix, tenant, deviceToken string, occurredMillis int64, samples []Sample) string {
	pairs := make([]string, 0, len(samples))
	for _, s := range samples {
		pairs = append(pairs, s.Name+"="+strconv.FormatFloat(s.Value, 'f', -1, 64)+"@"+strconv.FormatInt(s.Time, 10))
	}
	sort.Strings(pairs)
	parts := append([]string{"m", tenant, deviceToken, strconv.FormatInt(occurredMillis, 10)}, pairs...)
	return dedupID(prefix, parts...)
}

// Ingester turns an accepted source message's samples into durable DeviceChain
// telemetry: resolve (and if needed register) the device, then emit. It is shared across
// all sources; the per-connection tenant and IngestPolicy are passed in on every call.
// It owns the ingest metrics so the registrar and emitter stay pure.
//
// NOTE (ADR-023 governance): the Ingester itself does NOT gate — it is the emit engine, and
// the per-tenant ingest gate belongs at the receive point, BEFORE decode, so a flood costs no
// parse. That gate is IngestLimiter in this package (ADR-075 L2c): a two-stage, label-free,
// fail-safe per-tenant limiter — a coarse message-rate ceiling charged before decode and a
// reading budget, at the same ceiling, charged with the decoded sample count. The LwM2M
// adapter, the device-facing source where authenticated devices reach the socket directly,
// wires both stages around this Ingester on its Register/Update and Notify paths. Sparkplug
// charges the reading stage alone (NewSampleLimiter), per DATA message, before Ingest; it has
// no message stage, because its session machine must observe every message.
//
// 🔴 WHAT THAT LEAVES IS NOT ABOUT RATE. Emit builds one entry per sample handed to it, so the
// samples in ONE call are also the FAN-OUT of one message — the stored rows, the projection
// writes and the evaluations on the single DETECT goroutine every tenant shares. Each EVENT
// is bounded by eventlimit.MaxReadingsPerEvent, because Emit splits a larger batch, and the
// reading stage bounds a tenant's readings per second; but a MESSAGE's total is still bounded
// only by the broker on the Sparkplug path, since samplesFrom appends one Sample per numeric
// metric with no cap. It runs on paho's ordered receive goroutine, so a wide DDATA also
// blocks that client's receive.
// Any gate here MUST stay label-free per tenant (no per-tenant metric labels — the ADR-023
// cardinality lesson), as these counters and IngestLimiter's do.
type Ingester struct {
	registrar *Registrar
	emitter   *Emitter
	metrics   IngestMetrics
}

// NewIngester assembles the ingest pipeline.
func NewIngester(registrar *Registrar, emitter *Emitter, metrics IngestMetrics) *Ingester {
	return &Ingester{registrar: registrar, emitter: emitter, metrics: metrics}
}

// meterDrop counts and explains a non-ingestible outcome. It exists so the two ingest
// paths cannot drift, and so each drop is reported with the reason it actually had:
// "auto-registration is off" was the only reason before ADR-077, and reusing that line
// for a deleted tenant would make the one log entry an operator reads while debugging a
// silent fleet blame the wrong setting.
func (ing *Ingester) meterDrop(outcome ResolveOutcome, tenant, externalId string, n int) {
	if outcome == ResolveTenantGone {
		incr(ing.metrics.TenantGoneDropped, n)
		log.Debug().Str("tenant", tenant).Str("externalId", externalId).Int("events", n).
			Msg("Dropping ingest for a tenant that has been deleted; its data is being reclaimed.")
		return
	}
	if outcome == ResolveRegisterBackoff {
		incr(ing.metrics.UnknownDropped, n)
		log.Debug().Str("tenant", tenant).Str("externalId", externalId).Int("events", n).
			Msg("Dropping ingest for a device whose auto-registration failed moments ago; it is retried " +
				"when its backoff window ends. device-management's error for the failed create says why.")
		return
	}
	incr(ing.metrics.UnknownDropped, n)
	log.Debug().Str("tenant", tenant).Str("externalId", externalId).Int("events", n).
		Msg("Dropping ingest for an unregistered device (auto-registration is off for this source).")
}

// resolveIngestible resolves the device for externalId and says whether it can be emitted
// under: ok is false, with a nil error, for a definitive drop (counted and logged here), and
// err is a RETRYABLE failure. n is the number of samples or events the drop is counted in.
func (ing *Ingester) resolveIngestible(ctx context.Context, tenant string, policy IngestPolicy, externalId string, n int) (token string, ok bool, err error) {
	token, outcome, err := ing.registrar.Resolve(ctx, tenant, externalId, policy)
	if err != nil {
		return "", false, err
	}
	if !outcome.Ingestible() {
		ing.meterDrop(outcome, tenant, externalId, n)
		return "", false, nil
	}
	if outcome == ResolveCreated {
		incr(ing.metrics.DevicesRegistered, 1)
		log.Info().Str("tenant", tenant).Str("externalId", externalId).Str("token", token).
			Msg("Auto-registered a device on first sight.")
	}
	return token, true, nil
}

// Ingest resolves the device for externalId and emits its samples. It returns nil when
// the message was fully handled — whether emitted OR definitively dropped (unknown
// device, auto-register off) — and an error ONLY for a retryable failure
// (device-management or NATS unreachable), which the caller may retry within the session.
func (ing *Ingester) Ingest(ctx context.Context, tenant string, policy IngestPolicy, externalId string, samples []Sample) error {
	token, ok, err := ing.resolveIngestible(ctx, tenant, policy, externalId, len(samples))
	if err != nil || !ok {
		return err
	}
	tooOld, err := ing.emitter.Emit(ctx, tenant, policy.Source, token, samples)
	if err != nil {
		return err
	}
	incr(ing.metrics.TooOldDropped, tooOld)
	incr(ing.metrics.MeasurementsEmitted, len(samples)-tooOld)
	return nil
}

// Publication is what a caller that publishes through a writer of its own is handed in
// place of the Ingester doing the write: the messages, built and stamped once, and what to
// record when they are all stored.
//
// 🔑 IT IS BUILT ONCE AND MAY BE SUBMITTED MORE THAN ONCE. Every message carries a DedupID
// that is a function of its content, and its times were stamped when it was built, so a
// resubmission after a failure is the same message, and the stream stores it once whichever
// attempt landed. Do not rebuild it from the samples to retry: a rebuild is stamped anew.
type Publication struct {
	// Tenant the messages are published under (core.WithTenant).
	Tenant string
	// Messages in the order they must be published. Never empty.
	Messages []messaging.Message
	// Delivered records the publication's counters, and is called by the publisher exactly
	// once, after every message was acknowledged. Never nil.
	Delivered func()
	// Dropped optionally records a RetryBuffer loss exactly once per admission:
	// expired, abandoned or overflow. It runs outside the buffer lock and must be
	// quick. Invalid input and submissions after closure do not call it.
	Dropped func(reason string, err error)
}

// PrepareIngest is Ingest up to the write: it resolves (and if needed registers) the device
// and builds the messages for its samples, and returns them for the caller to publish. A nil
// Publication with a nil error means the message was definitively dropped (unknown device,
// auto-register off, tenant gone, nothing left after the age limit) and nothing is to be
// published; an error is the retryable failure Ingest reports.
//
// The resolve is the expensive, fallible half, and the caller runs it on its own goroutine
// so that it can keep a serial observer in order. Only the publish wait leaves it.
func (ing *Ingester) PrepareIngest(ctx context.Context, tenant string, policy IngestPolicy, externalId string, samples []Sample) (*Publication, error) {
	token, ok, err := ing.resolveIngestible(ctx, tenant, policy, externalId, len(samples))
	if err != nil || !ok {
		return nil, err
	}
	msgs, tooOld, err := ing.emitter.BuildMeasurements(tenant, policy.Source, token, samples)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		incr(ing.metrics.TooOldDropped, tooOld)
		return nil, nil
	}
	return &Publication{Tenant: tenant, Messages: msgs, Delivered: func() {
		incr(ing.metrics.TooOldDropped, tooOld)
		incr(ing.metrics.MeasurementsEmitted, len(samples)-tooOld)
	}}, nil
}

// IngestPresence resolves each presence event's device (auto-registering it under the
// source's policy — ASSERTED-on-first-sight happens in the projection when the
// StateChange lands) and emits a StateChange. It returns nil when every event was fully
// handled (emitted or definitively dropped) and an error for a retryable failure. The
// whole slice is re-processed on a retry; the DedupID makes an already-emitted event
// idempotent, so re-running is safe.
func (ing *Ingester) IngestPresence(ctx context.Context, tenant string, policy IngestPolicy, events []PresenceEvent) error {
	for _, ev := range events {
		token, ok, err := ing.resolveIngestible(ctx, tenant, policy, ev.ExternalId, 1)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := ing.emitter.EmitPresence(ctx, tenant, policy.Source, token, ev); err != nil {
			return err
		}
		incr(ing.metrics.PresenceEmitted, 1)
	}
	return nil
}

// PreparePresence is IngestPresence up to the write: it resolves each event's device and
// builds one StateChange message per ingestible event, in order, for the caller to publish
// as ONE submission. A nil Publication with a nil error means every event was dropped.
// Every message bypasses the backpressure gate, so the submission does.
func (ing *Ingester) PreparePresence(ctx context.Context, tenant string, policy IngestPolicy, events []PresenceEvent) (*Publication, error) {
	msgs := make([]messaging.Message, 0, len(events))
	for _, ev := range events {
		token, ok, err := ing.resolveIngestible(ctx, tenant, policy, ev.ExternalId, 1)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		msg, err := ing.emitter.BuildPresence(tenant, policy.Source, token, ev)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, msg)
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	return &Publication{Tenant: tenant, Messages: msgs, Delivered: func() {
		incr(ing.metrics.PresenceEmitted, len(msgs))
	}}, nil
}

// incr adds n to a counter, tolerating a nil counter (tests) and a zero/negative n.
func incr(c prometheus.Counter, n int) {
	if c != nil && n > 0 {
		c.Add(float64(n))
	}
}
