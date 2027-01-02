// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/packageclient"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

type replayDeviceLock func(context.Context, string, func(context.Context) error) error

// SetReplayDeviceLock installs the broker lifecycle fence used by device changes.
func (api *Api) SetReplayDeviceLock(lock func(context.Context, string, func(context.Context) error) error) {
	fence := replayDeviceLock(lock)
	api.replayDeviceLock.Store(&fence)
}

// GeoFenceCapsResolver reads a tenant's three RESOLVED geofence caps — the per-tenant
// override, else the tenant's tier, else the platform default, folded into three live
// numbers by whoever implements this (ADR-023 governance, ADR-065 packaging).
//
// It is a narrow READ seam, mirroring how command-delivery consumes
// governance.HeldCommandCeilingResolver: this package depends on the QUESTION, never on the
// machinery that answers it — a service-token client, a cache, user-management's governance
// query — so every cap can be exercised here with a two-line stub.
//
// 🔴 IT RETURNS AN ERROR, AND IT IS THE ONLY GOVERNANCE SEAM IN THIS CODEBASE THAT DOES.
// The others resolve on a hot path where the platform default is itself a real bound, so
// they answer from a cold cache and refresh out of band. These caps are enforced at
// AUTHORING, and what a fail-open window produces here is DURABLE — rows that mint a
// fence-set version and are compiled by the detection engine. A tier may also declare caps
// BELOW the platform defaults, so answering an unresolvable tenant with the defaults would
// hand exactly that tenant a LARGER cap than the operator granted it. There is no safe
// number to invent, so the error travels and the caller decides.
//
// 🔴 AND THE CALLERS DECIDE DIFFERENTLY, WHICH IS THE POINT. Refusing to GROW a fence set on
// an unresolvable cap is right; a DELETE needs no cap at all and must not be blocked by it.
// See Api.geoFenceCaps, which resolves once per mutation before the transaction opens and
// hands back an attempt rather than a number.
//
// 🔴 A SHRINK IS NOT IN THAT SECOND GROUP, AND THIS SENTENCE HAS NOW PUT IT THERE FOUR TIMES
// ACROSS THIS ARC — INCLUDING ONCE IN THE COMMIT THAT CORRECTED IT ELSEWHERE. Shrinking one
// of several identically-drawn fences UN-DEDUPLICATES them, which raises the whole-set total,
// so a shrink can legitimately need a number and is blocked when none can be had. Only the
// delete path is exempt, and it is exempt structurally (geoFenceCapsNotNeeded), not by rule.
// 🔴 AN IMPLEMENTATION OWES THREE LIVE, POSITIVE NUMBERS ON THE SUCCESS PATH. Every field of
// the returned GeoFenceCaps is used as a bound directly, with no folding and no clamp here —
// governance.GeoFenceCaps already promises that ("there is no value at any level meaning
// unlimited", and its fetch folds each field onto the platform default). A zero would refuse
// everything, which is at least the safe direction, but it is stated as an obligation on the
// implementation rather than defended against here: a clamp guarding a value that cannot
// arrive is a comment wearing an if-statement, and this codebase has shipped several.
type GeoFenceCapsResolver interface {
	Resolve(ctx context.Context, tenant string) (governance.GeoFenceCaps, error)
}

// GeoFenceCapRefusalCounter counts authoring calls refused by a geofence cap, so an
// operator can see a tenant hitting its packaging ceiling without reading logs.
//
// 🔴 THE LABEL IS THE CAP, NEVER THE TENANT. A per-tenant label on a Prometheus metric is
// unbounded cardinality on a multi-tenant instance — a denial of service on the monitoring
// stack delivered by the monitoring stack. Which of the three caps refused is a
// three-valued label and answers the question an operator actually has: whether to raise a
// tier's ceiling, its fence count, or its budget. Which TENANT is a question for the API
// error, which names the number and the reason at the point of refusal.
type GeoFenceCapRefusalCounter interface {
	CountGeoFenceCapRefusal(cap string)
}

type Api struct {
	BuildingPictureStorage PictureStorage
	// ReportedPositions reads latest fixes from device-state as the caller. Nil: unavailable.
	ReportedPositions ReportedPositionReader

	OwnerTransport  *controljournal.OwnerTransport
	PlacementMirror controljournal.PlacementMirror
	holds           holdCoordinator
	Replacement     ReplacementBoundary
	unwiredReported atomic.Bool // the one report of a qualified replacement with no boundary
	// ProfileCapabilitiesEnabled allows new capability binding drafts after all
	// older profile publishers have drained.
	ProfileCapabilitiesEnabled bool

	commandEvidence commandEvidencePools

	// attributeControlReadBudgetForTest gives PostgreSQL journal tests their own read budget.
	attributeControlReadBudgetForTest time.Duration
	// Test-only: reproduce a previous-minor pod's delete for repair coverage.
	skipFleetErasureForOldPodTest bool
	suppressionCache              suppressionCache
	// fleetExpiryCursor is where the next expiry pass resumes its tenant discovery.
	fleetExpiryCursor             fleetExpiryCursor
	fleetDriver                   fleetDriverState
	fleetMetrics                  fleetMetricsRefresh
	fleetSettlementFastCursor     fleetSettlementCursor
	fleetSettlementDeadlineCursor fleetSettlementCursor
	fleetMaintenanceCursor        fleetMaintenanceCursor
	// fleetSnapshotLimits overrides the target snapshot walk's sizes (tests only); zero is production.
	fleetSnapshotLimits fleetSnapshotLimits
	// No participant is installed by default, even on a fully upgraded instance.
	fleetSnapshots *fleetSnapshotActivation
	// snapshotScale is the opted-in census (fleet_snapshot_scale_preview.go); nil unless
	// DC_FLEET_SNAPSHOT_SCALE_PREVIEW=true.
	snapshotScale  *snapshotScaleCensus
	stripeNewPlans bool
	// fleetErasureCursor is where each tenant's next erasure repair pass resumes.
	fleetErasureCursor fleetErasureCursor
	// refusedRepairs paces the attribute repairs a control claim refused.
	refusedRepairs refusedRepairs
	// controlClaimSweepCursor is where the next lapsed-claim pass resumes its tenant discovery.
	controlClaimSweepCursor fleetExpiryCursor
	// controlFloorRelayCursor is where the next floor relay pass resumes in each store.
	controlFloorRelayCursor controlFloorRelayCursor
	// controlObs counts what control admission would have said about committed effects
	// (api_control_observation.go). It records and refuses nothing.
	controlObs controlObserver

	ControlJournal *controljournal.Journal
	interlocks     controljournal.InterlockSource
	// DeviceCredentialChecker shares password backoff between HTTP uplinks and MQTT connects.
	DeviceCredentialChecker *credential.Checker

	// RuleComparer is nil when recorded comparison is unavailable; runs fail closed.
	RuleComparer      RuleComparer
	PrincipalStanding PrincipalStandingChecker
	// The peer can recover committed reservations while new admission is closed.
	OTAEligibility func(context.Context, string) (FleetOTAArtifact, []string, error)
	OTAHandoff     fleetOTAPeer
	// CommandHandoff reaches command-delivery for bulk commands; nil leaves the kind unavailable.
	CommandHandoff fleetCommandPeer
	// IntentSeam runs the automation area's observation statements under this process's seam
	// limits. NewApi sets it; an Api without it refuses every seam question.
	IntentSeam *intentseam.Seam
	// IntentActing is this process's opt-in to acting intents. Off, none is offered, started or driven,
	// and no line of an earlier wave is applied.
	IntentActing    bool
	OutcomePreview  bool
	OutcomeProfiles []string
	// LiveAverages is this process's opt-in to making a profile version with an average over a time
	// window active. Off, the next publish or rollback to one is refused; a version that is already
	// active keeps its averages.
	LiveAverages    bool
	OutcomeObserver func(context.Context, outcome.Batch) outcome.Answer
	// skipReviewGuardForOldPodTest is test-only: emulate previous-release writes so triggers can be tested.
	skipReviewGuardForOldPodTest bool

	RDB              *rdb.RdbManager
	TokenQuarantine  TokenQuarantineBroker
	tokenPruneMu     sync.Mutex
	tokenPruneTenant string
	tokenPruneToken  string
	// tokenWindow is this replica's copy of the broker's retention window for token reuse.
	tokenWindow tokenWindowCache

	TokenQuarantineEarlyReleases prometheus.Counter
	// Tests can exercise early release before the instance-wide fence is implemented.
	tokenQuarantineFenceForTest bool

	deviceGenerationInvalidator atomic.Pointer[deviceGenerationInvalidator]

	// FleetNatsConfig supplies informational broker evidence at START and RESUME.
	// Nil means fail-closed MQTT is off; it never gates execution or settlement.
	FleetNatsConfig *config.NatsConfiguration

	// AgentDecider asks user-management for the tenant's decisions on agent proposals, under the
	// caller's own token (actiongate.CallerDecider). Nil refuses every proposal and approval with
	// POLICY_UNAVAILABLE: without the policy nothing is decided.
	AgentDecider actiongate.Decider
	// DelegatedAlarmAuthority supplies live membership and customer review terms from
	// user-management under the caller's own token. A missing authority refuses proposals.
	DelegatedAlarmAuthority DelegatedAlarmAuthority
	// DelegatedAlarmReviewAuthority checks stored proposer evidence under the reviewer's bearer.
	DelegatedAlarmReviewAuthority DelegatedAlarmReviewAuthority
	// KillFeed is the liveness of the kill-event consumer that feeds the local actuation fence.
	// Nil refuses every agent execution (fail closed).
	KillFeed *KillFeed
	// AgentEffectsExhausted counts committed transitions to the outbox attempt cap.
	AgentEffectsExhausted prometheus.Counter
	// beforeFenceForTest runs after the dependency check, before erasure and kill fence reads (tests only).
	beforeFenceForTest func(tx *gorm.DB) error
	// afterDecisionForTest runs right after the commit-point decision returns, before the
	// in-memory checks; tests only; production SQL there would break the tail rule.
	afterDecisionForTest func(tx *gorm.DB) error
	// afterFenceForTest runs after the fence read and before effects (tests only).
	afterFenceForTest func(tx *gorm.DB) error

	// AgentMetrics is shared by all APIs built during messaging reconnects.
	AgentMetrics *AgentMetrics

	// ceilings exports the observed size of the ceilinged collections (ceilings.go). Nil
	// disables it.
	ceilings *ceilingMetrics

	// AlarmPublisher publishes the alarm events the relay takes from their outbox
	// (alarm_event_outbox.go), and the agent-effect and deletion outboxes' alarm events. Nil
	// keeps queued events queued and makes the alarm-event drain fail closed. Wiring that may
	// run while relay passes do (a broker restart) sets it through SetAlarmPublisher.
	AlarmPublisher AlarmEventPublisher

	replayDeviceLock atomic.Pointer[replayDeviceLock]
	// AlarmEventObserver, when set, is told the backlog on every periodic alarm-event drain
	// pass: transitions still owed to the broker, how long the oldest has waited, and how many
	// are quarantined. Wired to the service gauges.
	AlarmEventObserver func(pending int, oldest time.Duration, quarantined int)
	// AlarmEventDeadLetter indexes a committed quarantine by reference with its raw payload.
	// Nil skips indexing; replacements use SetAlarmEventDeadLetter.
	AlarmEventDeadLetter func(ctx context.Context, reference string, payload []byte, cause error) error
	// The post-commit relay (alarm_event_wait.go). alarmEventMu guards every field below and
	// replacements of AlarmPublisher and AlarmEventDeadLetter.
	alarmEventMu      sync.Mutex
	alarmEventRunning bool
	alarmEventPending chan struct{}
	alarmEventWait    time.Duration
	alarmRelayStopped bool
	alarmRelayCtx     context.Context
	alarmRelayCancel  context.CancelFunc
	alarmRelayIdle    chan struct{}
	// afterAlarmTransitionLockForTest runs after acknowledge or clear has locked and re-read
	// the alarm row, inside its transaction (tests only).
	afterAlarmTransitionLockForTest func()
	// suppressAlarmEventKickForTest simulates a crash immediately after commit.
	suppressAlarmEventKickForTest bool
	// afterAlarmEventEnqueueForTest can fail after enqueue to prove atomic rollback.
	afterAlarmEventEnqueueForTest func(*gorm.DB) error

	// EntityDeletedPublisher acknowledges deletion facts from the transactional outbox.
	// Injected at wiring time; a nil publisher makes the drain fail and retain its rows.
	EntityDeletedPublisher EntityEventPublisher

	// CacheEvictor drops cached entries a write invalidates (ADR-044 F2). Without
	// it, after a delete the ingest hot path keeps resolving the removed device and
	// keeps a referencing device's tracked relationships cached for up to the TTL,
	// re-creating the very event_anchors the reconciler just removed; and a revoked or
	// changed credential keeps authenticating events from memory until it expires.
	// Injected at wiring time (it holds the cache layer); nil in tests disables eviction.
	CacheEvictor CacheEvictor

	// SessionKicker ends a device's live broker sessions when its authority is withdrawn (a
	// credential disabled, rotated or deleted; the device disabled, replaced or deleted); see
	// SessionKicker. Nil on an instance that runs no MQTT auth callout, and in tests.
	SessionKicker SessionKicker

	// RevocationResweepAfter is how long after its first sweep a certificate revocation's kick is
	// repeated, to end a session admitted in the race with the revocation. Zero means
	// DefaultRevocationResweepAfter; wiring validates it (ValidateRevocationResweepAfter).
	RevocationResweepAfter time.Duration
	// CrlFetcher downloads the revocation lists of configured sources (an *ocspclient.CRLFetcher
	// over the egress guard). Nil refuses to add a source and fetches nothing.
	CrlFetcher CrlFetcher
	// CertificateSessionKicker accepts only a scoped broker connection or credential generation.
	CertificateSessionKicker func(context.Context, PendingCertificateRetirementKick) error

	// DeviceSecretKey digests every device credential secret a create or update carries,
	// and verifies a presented one against its stored digest on the per-event path. It is
	// derived from the instance root key at wiring time. NIL FAILS CLOSED: a secret
	// cannot be stored (the write is refused) and no stored digest can be checked
	// (ErrCredentialMisconfigured); nothing falls back to storing or comparing plaintext.
	DeviceSecretKey *credential.DeviceSecretKey

	// DeviceAuthMode is the configured one. A replacement confirmation warns when it is not "required".
	DeviceAuthMode string

	// EnrollmentKeys digest the shared secret of every provisioning profile and the secret of
	// every device claim a create, update or initiate carries, each under a key of its own.
	// They are different keys from DeviceSecretKey, derived from the same root key
	// (credential.DeriveEnrollmentSecretKeys). NIL FAILS CLOSED: a profile cannot be created
	// or have its secret changed, a claim cannot be opened, and nothing falls back to storing
	// the secret.
	EnrollmentKeys *credential.EnrollmentSecretKeys

	// ProvisioningChecker compares the two secrets of device self-registration through the
	// credential Checker: a profile's shared secret (credential.KindProvisioningProfile, under
	// EnrollmentKeys.Provisioning) and the REPLAY of a device's own material
	// (credential.KindProvisionedCredential, under DeviceSecretKey). Both kinds are
	// Unthrottled, so it needs no attempt store. It is built by processor.NewProvisioningChecker
	// from the same two keys this Api digests with, which is the property that makes a digest
	// written here verify there. NIL FAILS CLOSED: AuthenticateProvisioningProfile and
	// ProvisionDevice answer ErrProvisioningUnavailable, and nothing compares a secret itself.
	ProvisioningChecker *credential.Checker

	// MisconfiguredSecrets counts checks refused with ErrCredentialMisconfigured, by path
	// (CredentialPathConnect, CredentialPathEvent). Nil counts nothing (tests).
	MisconfiguredSecrets *prometheus.CounterVec

	// DetectionRuleValidator compiles a profile's draft detection rules against
	// event-processing at publish (ADR-044 sync gate / ADR-051 slice 4b); a rule that
	// does not compile fails the publish closed. Injected at wiring time (it holds the
	// svcclient); nil in tests / before wiring / with the service secret unset, in which
	// case the publish gate is skipped.
	DetectionRuleValidator DetectionRuleValidator

	// DetectionRulesPublishedPublisher emits the enabled detection rules frozen into a
	// newly-published profile version (ADR-051 slice 4b-3) so event-processing's DETECT
	// engine can run them. Injected at wiring time (the concrete publisher owns a NATS
	// writer) and may be nil — in tests, or before wiring — disabling emission. Emission is
	// post-commit and best-effort (at-most-once): a DELIVERED fact is durably persisted by
	// event-processing, and a fact that never reaches the stream is repaired by
	// event-processing's reconcile against this service (ActiveProfileRules, at the start of
	// its DETECT term and every five minutes), not by replay.
	DetectionRulesPublishedPublisher DetectionRulesPublishedPublisher

	// DeviceRosterPublisher emits device-roster events (ADR-051 slice 4c-2) when a device
	// is created or re-typed, so event-processing's DETECT engine can arm absence for a
	// device that has never reported. Injected at wiring time (the concrete publisher owns
	// a NATS writer) and may be nil — in tests, or before wiring — disabling emission.
	// Emission is post-commit and best-effort (at-most-once), like the other fact publishers.
	DeviceRosterPublisher DeviceRosterPublisher
	// DeviceOwnershipPublisher is what the ownership drain (DrainOwnershipFacts) publishes a
	// device's complete current anchor set through, after a write that may have moved its
	// owners queued it (ADR-081, ownership_outbox.go). Writes queue the fact whether or not
	// it is set; the drain refuses to run without it rather than discard what is queued.
	DeviceOwnershipPublisher DeviceOwnershipPublisher
	// SessionKickObserver, when set, is told how many session kicks are still owed and how long
	// the oldest has waited, on every pass of the session-kick drain (DrainSessionKicksLocked).
	// Wired to the service gauges; nil in tests that do not measure them.
	SessionKickObserver func(pending int, oldest time.Duration)
	// ownershipNow replaces the process clock where the engine keeps no clock of its own
	// (ownershipChangedTime). Tests only.
	ownershipNow func() time.Time

	// DeviceAttributePublisher emits device-attribute events (ADR-051 slice 4c-3) when a
	// numeric, platform-set attribute of a device is upserted or deleted, so
	// event-processing can resolve a dynamic detection threshold from it. Injected at
	// wiring time (the concrete publisher owns a NATS writer) and may be nil — in tests, or
	// before wiring — disabling emission. Emission is post-commit and best-effort
	// (at-most-once), like the other fact publishers.
	DeviceAttributePublisher DeviceAttributePublisher

	// DeviceDesiredPublisher delivers a minted per-device configuration revision to its device
	// on the device-desired channel, post-commit and best-effort (the device's next sync
	// repairs a miss). Injected at wiring time and may be nil — in tests, or before wiring —
	// which disables delivery without disabling the revision.
	DeviceDesiredPublisher DeviceDesiredPublisher
	EdgeAlarmsWriter       messaging.MessageWriter
	CompileEdgeRules       EdgeCompiler
	GatewayDesiredInstance string
	GatewayReply           func(subject string, body []byte) error

	// GeoFenceSetPublisher emits the MANIFEST of each newly-minted fence-set version
	// (ADR-078) — which fences it holds and the content address of each one's geometry —
	// so event-processing's live containment projection tracks fence edits without
	// re-reading the whole set on every edit. Injected at wiring
	// time (the concrete publisher owns a NATS writer) and may be nil — in tests, or
	// before wiring — disabling emission. Emission is post-commit and best-effort
	// (at-most-once), like the other fact publishers.
	GeoFenceSetPublisher GeoFenceSetPublisher

	// GeoFenceCapsResolver, when set, supplies the tenant's three geofence caps.
	//
	// 🔴 NIL MEANS THE PLATFORM DEFAULTS, NOT "UNBOUNDED", AND NOT "SKIP THE CHECKS". A
	// unit test, or a deployment whose service secret or user-management coordinate is
	// unset, still meters every tenant at governance.DefaultGeoFenceCaps() — which is
	// exactly the numbers this service enforced as hard constants before the caps became
	// tier-driven, so an unconfigured instance behaves as the previous release did rather
	// than as an ungoverned one. main.go warns at startup when it leaves this nil.
	GeoFenceCapsResolver GeoFenceCapsResolver

	// Areas3D admits writes of three-dimensional geofences (geofence_height.go). Off by default:
	// a pod of the previous release cannot evaluate them.
	Areas3D bool
	Zones3D bool

	AutomationPackages bool
	PackageClient      *packageclient.Client

	// CalculatedMetricsCeiling, when set, supplies how many calculated metrics one of the
	// tenant's profiles may publish. NIL MEANS THE PLATFORM DEFAULT, WHICH IS ZERO: with
	// nothing wired, no profile may publish a calculated metric.
	CalculatedMetricsCeiling CalculatedMetricsCeilingResolver

	// IntegrationsCeiling, when set, supplies how many inbound integrations the tenant may
	// hold. NIL MEANS THE PLATFORM DEFAULT (governance.DefaultIntegrationsPerTenant), never
	// unbounded: with nothing wired a tenant is still held to the default.
	IntegrationsCeiling IntegrationsCeilingResolver

	// FleetCeiling is reserved for snapshot admission. A nil resolver denies scale.
	FleetCeiling *governance.FleetCeilingResolver

	// RulesCeiling supplies the tier limit on active rules; nil uses the platform default.
	RulesCeiling RulesCeilingResolver

	// IntegrationChecker compares the bearer token of an inbound integration through the
	// credential Checker (credential.KindIntegration, under EnrollmentKeys.Integration). The
	// kind is Unthrottled, so it needs no attempt store. It is built by
	// processor.NewIntegrationChecker from the same key this Api digests with, which is the
	// property that makes a digest written here verify there. NIL FAILS CLOSED:
	// AuthenticateIntegration answers ErrIntegrationsUnavailable, and nothing compares a
	// token itself.
	IntegrationChecker *credential.Checker

	// GeoFenceCapRefusals, when set, counts refusals by which cap refused. Nil disables
	// counting only; it never changes a verdict.
	GeoFenceCapRefusals GeoFenceCapRefusalCounter

	// revocation holds the X.509 revocation store's fixed bounds and the slots that bound the
	// CRL uploads one replica works on at once (SetRevocationLimits). Unset means the defaults.
	revocation atomic.Pointer[revocationConfig]

	// ocspPolicy is the instance-wide OCSP switch (SetOcspPolicy). Unset means everything off.
	ocspPolicy atomic.Pointer[OcspPolicy]
}

// CacheEvictor drops the hot-path caches (ADR-022 B2) that a mutation makes stale.
// Dependency-inverted so the model declares the need and the cache layer (CachedApi)
// satisfies it.
//
// EvictEntityDelete handles an entity delete: the deleted device's own by-token +
// relationship entries, plus the tracked relationships of every device that
// referenced it as a target. EvictRelationshipSources handles an edge *removal*
// (unassign): only the source devices' relationship entries, since the target
// entity survives — and unlike a delete, the reconciliation sweep will not repair a
// stale relationship set here (the target still resolves), so evicting is the only
// fix.
type CacheEvictor interface {
	EvictEntityDelete(ctx context.Context, etype entity.Type, id uint, token string, trackingSourceDeviceIds []uint)
	EvictRelationshipSources(ctx context.Context, sourceDeviceIds []uint)
	// EvictMemberships drops the cached group-membership entry of each given entity of
	// a family (ADR-062), called post-commit on every path that mutates a membership row
	// (recompute, entity delete, group register/deregister/delete). A missed eviction on
	// the negative-cached read is a permanently stale stamp, so this fires precisely.
	EvictMemberships(ctx context.Context, entityType string, entityIds []uint)
	// EvictScopedGroupsExist drops the tenant's cached "any rule-scoped group exists"
	// flag (ADR-062 Decision 7), called post-commit on register/deregister/group-delete so
	// the resolver's pay-nothing short-circuit re-evaluates promptly (else a just-armed
	// group is skipped, or a torn-down one still pays, until the flag's TTL).
	EvictScopedGroupsExist(ctx context.Context)
	// EvictFenceSetVersion drops whatever cached the tenant's fence-set version (ADR-078),
	// called post-commit by a geofence mutation that MINTED one — an edit leaving the fence
	// set as it was mints nothing and evicts nothing, because the cached version is still
	// exactly right. The version rides in the
	// cached per-type ProfileResolution — the resolve path's existing per-device-type
	// lookup — rather than in a cache of its own, so "the tenant's" here means every device type of the
	// tenant. A missed eviction keeps stamping the previous version until the TTL, which
	// is stale but never incoherent: those events name a version whose snapshot is on
	// record and describes the fences they were resolved against.
	EvictFenceSetVersion(ctx context.Context)
	// EvictDeviceCredentials drops the cached credentials of each given device of tenant,
	// on every replica. It is called post-commit by every write that can change what a
	// presented credential authenticates as: a credential updated (any field) or deleted,
	// a device updated, replaced or deleted. tenant is the changed row's, never the
	// context's.
	EvictDeviceCredentials(ctx context.Context, tenant string, deviceIds []uint)
	// EvictDeviceByToken drops the cached device-by-token entry for token, on every
	// replica. It is called post-commit by every write that changes the device row an
	// event resolves to (an update, a re-type), under the tenant of the context. A
	// delete reaches it through EvictEntityDelete instead.
	EvictDeviceByToken(ctx context.Context, token string)
}

// Create a new API instance.
func NewApi(rdb *rdb.RdbManager) *Api {
	api := &Api{IntentSeam: intentseam.New()}
	api.RDB = rdb
	return api
}

// alarmDeviceLookupTimeout bounds the device read that names an alarm event.
const alarmDeviceLookupTimeout = 500 * time.Millisecond

// describeAlarmDevice names the originating device on the event (token, name, type token) so
// a subscriber such as notification-management can show a person which device it is. It is
// best effort before the transition transaction, so a failed read
// publishes the event without the names rather than not at all.
func (api *Api) describeAlarmDevice(ctx context.Context, event *AlarmStateChangeEvent) {
	if !alarmNeedsDevice(event) {
		return
	}
	// A short bound: naming is a courtesy to the reader, and a slow database must not hold the
	// transition's emission.
	rctx, cancel := context.WithTimeout(ctx, alarmDeviceLookupTimeout)
	defer cancel()
	devices, err := api.DevicesById(rctx, []uint{event.OriginatorId})
	if err != nil {
		log.Warn().Err(err).Str("alarm", event.AlarmToken).
			Msg("Could not read the alarm's device to name it on the event; publishing it unnamed")
		return
	}
	if len(devices) == 0 {
		return
	}
	describeAlarmDevice(event, devices[0])
}

func alarmNeedsDevice(event *AlarmStateChangeEvent) bool {
	if event.OriginatorType != string(entity.TypeDevice) || event.OriginatorId == 0 {
		return false
	}
	// Only the transitions that notify a person. An acknowledgement does not, and bulk
	// acknowledgements (thousands of alarms) must not each pay a device read.
	switch event.EventType {
	case AlarmEventRaised, AlarmEventEscalated, AlarmEventCleared:
		return true
	default:
		return false
	}
}

// describeAlarmDevice copies the same device snapshot for ordinary and deletion clears.
func describeAlarmDevice(event *AlarmStateChangeEvent, d *Device) {
	event.DeviceToken = d.Token
	if d.Name.Valid {
		event.DeviceName = d.Name.String
	}
	if d.DeviceType != nil {
		event.DeviceTypeToken = d.DeviceType.Token
	}
}

// emitDetectionRulesPublished publishes a detection-rules-published event when a
// publisher is wired, and is a no-op otherwise (ADR-051 slice 4b-3). Like the other
// emit helpers it is best-effort and must be called AFTER the publish transaction has
// committed: PublishDeviceProfile emits only once its version-insert transaction
// returns nil, so the fact never fires for a rolled-back publish.
func (api *Api) emitDetectionRulesPublished(ctx context.Context, event *DetectionRulesPublishedEvent) {
	if api.DetectionRulesPublishedPublisher != nil {
		api.DetectionRulesPublishedPublisher.PublishDetectionRulesPublished(ctx, event)
	}
}

// emitDeviceRoster publishes a device-roster event when a publisher is wired, and is a
// no-op otherwise (ADR-051 slice 4c-2). Like the other emit helpers it is best-effort
// and must be called AFTER the device write has committed: the create/update paths emit
// only once their write returns nil, so the fact never fires for a rolled-back write.
//
// It returns the publisher's error so a fan-out can stop at the first refused publish
// (emitRosterEntries); a single-device caller has nothing to do with it.
func (api *Api) emitDeviceRoster(ctx context.Context, event *DeviceRosterEvent) error {
	if api.DeviceRosterPublisher != nil {
		return api.DeviceRosterPublisher.PublishDeviceRoster(ctx, event)
	}
	return nil
}

// emitDeviceAttribute publishes a device-attribute event when a publisher is wired, and
// is a no-op otherwise (ADR-051 slice 4c-3). Like the other emit helpers it is
// best-effort and must be called AFTER the attribute write has committed: the attribute
// set/delete paths run on the autocommit connection, so the emit is post-commit and
// never fires for a rolled-back write.
func (api *Api) emitDeviceAttribute(ctx context.Context, event *DeviceAttributeEvent) {
	if api.DeviceAttributePublisher != nil {
		api.DeviceAttributePublisher.PublishDeviceAttribute(ctx, event)
	}
}

// emitGeoFenceSet publishes a fence-set manifest when a publisher is wired, and is a no-op
// otherwise (ADR-078). Like the other emit helpers it is best-effort and must be called
// AFTER the minting transaction has committed: the geofence create/update/delete paths
// emit only once their transaction returns nil, so the fact never announces a fence set
// that was rolled back.
//
// Post-commit matters more than it used to. A manifest names geometry the consumer will go
// and FETCH, so the archive rows the mint wrote have to be durable before anyone can act on
// the announcement — emitting inside the transaction would publish addresses that resolve to
// nothing for as long as the commit takes, and the consumer would record every one of them
// as an unresolvable fence.
func (api *Api) emitGeoFenceSet(ctx context.Context, manifest *GeoFenceSetManifest) {
	if api.GeoFenceSetPublisher != nil {
		api.GeoFenceSetPublisher.PublishGeoFenceSetManifest(ctx, manifest)
	}
}

// evictEntityDelete drops the caches a delete invalidated when an evictor is wired,
// and is a no-op otherwise. Called after the delete and its outbox fact commit.
//
// The devices in sources tracked the deleted entity, so each has lost an owner (or an
// anchor): the delete's transaction queued their ownership facts (queueOwnershipOnTx), and
// sources is that proof.
func (api *Api) evictEntityDelete(ctx context.Context, etype entity.Type, id uint, token string, sources ownershipQueued) {
	if api.CacheEvictor != nil {
		api.CacheEvictor.EvictEntityDelete(ctx, etype, id, token, sources.ids)
	}
}

// evictDeviceCredentials drops the cached credentials of the given devices of tenant when
// an evictor is wired. Zero ids are skipped and duplicates folded; nothing left is a no-op.
// Called post-commit, with the tenant of the row that changed.
func (api *Api) evictDeviceCredentials(ctx context.Context, tenant string, deviceIds ...uint) {
	if api.CacheEvictor == nil {
		return
	}
	ids := make([]uint, 0, len(deviceIds))
	for _, id := range deviceIds {
		if id != 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		// An anchor withdrawal can name the whole fleet. Sort once to fold duplicates.
		slices.Sort(ids)
		api.CacheEvictor.EvictDeviceCredentials(ctx, tenant, slices.Compact(ids))
	}
}

// evictDeviceByToken drops the cached device-by-token entry of token when an evictor is
// wired. No-op otherwise. Called post-commit from every write that changes the device row.
func (api *Api) evictDeviceByToken(ctx context.Context, token string) {
	if api.CacheEvictor != nil && token != "" {
		api.CacheEvictor.EvictDeviceByToken(ctx, token)
	}
}

// evictRelationshipSources drops the cached tracked-relationship sets of the given
// source devices when an evictor is wired (ADR-044 F2). No-op otherwise.
//
// 🔑 IT IS ALSO THE OWNERSHIP FUNNEL (ADR-081). Every write that changes a device's tracked
// set must come through here — or ingest stamps stale anchors until the cache entry
// expires — and it takes the devices as an ownershipQueued, which only queueOwnershipOnTx
// makes: so a new edge writer cannot evict without having queued, in its own transaction,
// the ownership facts device-state is owed (ownership_outbox.go). The facts are queued
// whether or not an evictor is wired: the cache and the fact are two consumers of the same
// change, and an Api without a cache still changes ownership.
func (api *Api) evictRelationshipSources(ctx context.Context, sources ownershipQueued) {
	if api.CacheEvictor != nil && len(sources.ids) > 0 {
		api.CacheEvictor.EvictRelationshipSources(ctx, sources.ids)
	}
}

// evictMemberships drops the cached membership entries of the given entities when an
// evictor is wired (ADR-062). No-op otherwise, or for an empty list. Called post-commit
// from every membership-mutation path.
func (api *Api) evictMemberships(ctx context.Context, entityType string, entityIds []uint) {
	if api.CacheEvictor != nil && len(entityIds) > 0 {
		api.CacheEvictor.EvictMemberships(ctx, entityType, entityIds)
	}
}

// evictScopedGroupsExist drops the tenant's cached scoped-groups-exist flag when an
// evictor is wired (ADR-062 Decision 7). No-op otherwise. Called post-commit from
// register/deregister/group-delete, where the set of scoped groups may have changed.
func (api *Api) evictScopedGroupsExist(ctx context.Context) {
	if api.CacheEvictor != nil {
		api.CacheEvictor.EvictScopedGroupsExist(ctx)
	}
}

// evictFenceSetVersion drops the caches holding the tenant's fence-set version when an
// evictor is wired (ADR-078). No-op otherwise. Called post-commit from a geofence mutation
// that minted a version, so the next resolved location event stamps it. A mutation that
// changed no fence geometry mints nothing and does not call this: the cached version still
// names the set the fences are in, so evicting would cost a tenant-wide ProfileResolution
// miss to arrive at the same answer.
func (api *Api) evictFenceSetVersion(ctx context.Context) {
	if api.CacheEvictor != nil {
		api.CacheEvictor.EvictFenceSetVersion(ctx)
	}
}

// Interface for device management API (used for mocking)
type DeviceManagementApi interface {
	// Device types.
	DeviceTypesById(ctx context.Context, ids []uint) ([]*DeviceType, error)
	DeviceTypesByToken(ctx context.Context, tokens []string) ([]*DeviceType, error)
	DeviceTypes(ctx context.Context, criteria DeviceTypeSearchCriteria) (*DeviceTypeSearchResults, error)

	// Devices.
	DevicesById(ctx context.Context, ids []uint) ([]*Device, error)
	DevicesByToken(ctx context.Context, tokens []string) ([]*Device, error)
	Devices(ctx context.Context, criteria DeviceSearchCriteria) (*DeviceSearchResults, error)
	CustomerDevices(ctx context.Context, criteria CustomerDeviceSearchCriteria) (*DeviceSearchResults, error)
	AnchorDevices(ctx context.Context, criteria AnchorDeviceSearchCriteria) (*DeviceSearchResults, error)

	// Device credentials (ADR-014).
	CreateDeviceCredential(ctx context.Context, request *DeviceCredentialCreateRequest) (*DeviceCredential, error)
	UpdateDeviceCredential(ctx context.Context, token string, request *DeviceCredentialUpdateRequest) (*DeviceCredential, error)
	DeviceCredentialsById(ctx context.Context, ids []uint) ([]*DeviceCredential, error)
	DeviceCredentialsByToken(ctx context.Context, tokens []string) ([]*DeviceCredential, error)
	DeviceCredentials(ctx context.Context, criteria DeviceCredentialSearchCriteria) (*DeviceCredentialSearchResults, error)
	DeviceCredentialByCredentialId(ctx context.Context, credentialType string, credentialId string) (*DeviceCredential, error)

	// Device authentication (transport security, ADR-014).
	AuthenticateDevice(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, error)
	// AuthenticateDeviceConnect is AuthenticateDevice for an access-token MQTT connect. It
	// is never answered from memory: a connect is granted a session that outlives any
	// cached copy, so it must see a revocation at once.
	AuthenticateDeviceConnect(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, error)
	// CheckConnectUnit must follow a successful password comparison. The
	// bearer path checks internally, as does pin resolution for X.509.
	CheckConnectUnit(ctx context.Context, device *Device) error
	// ResolveDeviceCredential is AuthenticateDevice without the secret compare, for the
	// MQTT auth callout, which compares through credential.Checker. What it returns is
	// NOT authenticated until that compare succeeds, and the device carries only its
	// id, tenant and token.
	ResolveDeviceCredential(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, string, error)
	// ResolveX509Connect finds the certificate credential that pins a presented leaf's
	// fingerprint, with its device and trust anchor, for the MQTT auth callout. Like
	// AuthenticateDeviceConnect it is never answered from memory. What it returns is NOT
	// authenticated until the caller has verified the presented chain to the anchor.
	ResolveX509Connect(ctx context.Context, fingerprint string, now time.Time) (*X509Connect, error)
	// ConnectReplacement is the device's latest hardware replacement as the credential that
	// authenticated its connect sees it, for the session's grant. The callout calls it only once
	// the connect is authenticated. Zero when there is none, and when it cannot be read.
	ConnectReplacement(ctx context.Context, device *Device) uint
	CompleteX509Renewal(ctx context.Context, found *X509Connect, verified *x509trust.Verified,
		now time.Time, admission *X509Admission, confirm func(context.Context) error) error
	// ResolveX509Revocation reads what the connect's trust anchor knows about the identities on
	// the verified paths, for x509trust.Verified.ApplyRevocation. Never answered from memory, for
	// the reason ResolveX509Connect is not: a cached "not revoked" outlives the revocation. Any
	// error refuses the connect.
	ResolveX509Revocation(ctx context.Context, anchor *DeviceTrustAnchor, keys x509trust.RevocationQuery, now time.Time) (x509trust.RevocationState, error)

	// AuthenticateIntegration proves an inbound integration's bearer token (the resolver's check
	// of an integration's event). It returns the integration with its scope loaded; every
	// failure is ErrIntegrationAuthFailed, and a matching token on a disabled integration is
	// ErrIntegrationDisabled.
	AuthenticateIntegration(ctx context.Context, integrationToken, presented string) (*Integration, error)
	// DeviceHoldsAlias reports, from the database as it is now, whether the device holds the alias
	// (scheme, canonical form of value). The resolver asks it of every integration event: the route's
	// device cache can name a device that has since lost or handed on the alias.
	DeviceHoldsAlias(ctx context.Context, deviceId uint, scheme, value string) (bool, error)
	// RecordIntegrationUndecoded adds count to an integration's undecoded tally and keeps the
	// latest sample of the frame (hex). The resolver calls it for an uplink it flattened to
	// nothing, the way the ingest route does for one it flattened itself.
	RecordIntegrationUndecoded(ctx context.Context, integrationToken, presented string, count int64, sampleHex string) error

	// Entity relationships (uniform edge model, ADR-013).
	EntityRelationshipsById(ctx context.Context, ids []uint) ([]*EntityRelationship, error)
	EntityRelationshipsByToken(ctx context.Context, tokens []string) ([]*EntityRelationship, error)
	EntityRelationships(ctx context.Context, criteria EntityRelationshipSearchCriteria) (*EntityRelationshipSearchResults, error)
	// TrackedRelationshipsForDevice is the full-set read behind event resolution's
	// anchor denormalization, and the one relationship read served from cache. It is a
	// separate method rather than a flag on the search above; see its implementation.
	TrackedRelationshipsForDevice(ctx context.Context, deviceId uint) (*EntityRelationshipSearchResults, error)
	CreateEntityRelationship(ctx context.Context, request *EntityRelationshipCreateRequest) (*EntityRelationship, error)
	EntityRelationshipTypesByToken(ctx context.Context, tokens []string) ([]*EntityRelationshipType, error)

	// Dynamic-group membership read (ADR-062): the group@versions an entity belongs to,
	// stamped onto a resolved event by the resolver. Served through the cache.
	MembershipsForEntity(ctx context.Context, entityType string, entityId uint) ([]GroupMembership, error)
	// AnyScopedGroups (ADR-062 Decision 7): whether the tenant has any rule-scoped group,
	// gating the resolver's per-entity membership reads. Served through the cache.
	AnyScopedGroups(ctx context.Context) (bool, error)

	// Metric definitions (ADR-016).
	CreateMetricDefinition(ctx context.Context, request *MetricDefinitionCreateRequest) (*MetricDefinition, error)
	UpdateMetricDefinition(ctx context.Context, token string, request *MetricDefinitionUpdateRequest) (*MetricDefinition, error)
	MetricDefinitionsById(ctx context.Context, ids []uint) ([]*MetricDefinition, error)
	MetricDefinitionsByToken(ctx context.Context, tokens []string) ([]*MetricDefinition, error)
	MetricDefinitions(ctx context.Context, criteria MetricDefinitionSearchCriteria) (*MetricDefinitionSearchResults, error)
	TestMetricFormula(ctx context.Context, request *MetricFormulaTestRequest) (*MetricFormulaTestResult, error)

	// ProfileResolutionByDeviceType resolves a device type's active published profile
	// version as one value: its metric definitions and its rule-scoping identity
	// (ADR-016/045/051). Served through the cache on the resolve path.
	ProfileResolutionByDeviceType(ctx context.Context, deviceTypeId uint) (ProfileResolution, error)

	// LocationDeclarationByDeviceType resolves whether a device type's active PUBLISHED
	// profile version declares that its devices report their own position (ADR-078),
	// and with what expectations. nil means undeclared. 🔴 Descriptive only — ingest
	// never gates on it; a location event from an undeclared device is stored.
	LocationDeclarationByDeviceType(ctx context.Context, deviceTypeId uint) (*LocationDeclaration, error)
	// DeviceLocationDeclaration answers the same question for ONE DEVICE TOKEN, through
	// the same published resolution (ADR-078) — what a console asks to decide whether a
	// device gets a position panel. Distinguishes "no such device" from "declares
	// nothing"; both of which differ again from a declared-but-empty declaration.
	DeviceLocationDeclaration(ctx context.Context, deviceToken string) (*DeviceLocationCapability, error)

	// Command definitions (ADR-043).
	CreateCommandDefinition(ctx context.Context, request *CommandDefinitionCreateRequest) (*CommandDefinition, error)
	UpdateCommandDefinition(ctx context.Context, token string, request *CommandDefinitionUpdateRequest) (*CommandDefinition, error)
	CommandDefinitionsById(ctx context.Context, ids []uint) ([]*CommandDefinition, error)
	CommandDefinitionsByToken(ctx context.Context, tokens []string) ([]*CommandDefinition, error)
	CommandDefinitions(ctx context.Context, criteria CommandDefinitionSearchCriteria) (*CommandDefinitionSearchResults, error)
	CommandDefinitionsByDeviceType(ctx context.Context, deviceTypeId uint) ([]*CommandDefinition, error)
	// DeviceCommandVocabulary is the published vocabulary a device accepts — the
	// listing counterpart of the ValidateCommandEnqueue gate, which is built on it.
	DeviceCommandVocabulary(ctx context.Context, deviceToken string) (*CommandVocabulary, error)

	// Alarms (raised, ADR-041). Raised by DETECT's edge-triggered rules through the
	// contributor-set integrator (ADR-057); the API here is read + the operator transitions.
	AlarmsById(ctx context.Context, ids []uint) ([]*Alarm, error)
	AlarmsByToken(ctx context.Context, tokens []string) ([]*Alarm, error)
	AlarmLifecycles(ctx context.Context, tokens []string) ([]AlarmLifecycle, error)
	Alarms(ctx context.Context, criteria AlarmSearchCriteria) (*AlarmSearchResults, error)
	AlarmCountsByDeviceType(ctx context.Context, criteria AlarmCountCriteria) ([]AlarmDeviceTypeCount, error)
	AlarmCountsBySeverity(ctx context.Context, criteria AlarmCountCriteria, deviceType *string) ([]AlarmSeverityCount, error)
	AcknowledgeAlarm(ctx context.Context, token string, by *string) (*Alarm, error)
	ClearAlarm(ctx context.Context, token string) (*Alarm, error)
	// ApplyAlarmContributorEdge is the ADR-057 REACT alarm entry — the sole alarm-raise path since
	// the 6d cutover retired the measurement evaluator. It folds one rule's edge (raise or resolve,
	// per edge) into the (device, alarmKey) alarm's contributor set and re-derives its state
	// (max-tier severity over the active set; cleared when the set empties). The raise-alarm consumer
	// routes both edges here.
	ApplyRaiseAlarmRequest(ctx context.Context, deviceId uint, req *RaiseAlarmRequest, severity string) error

	// Entity attributes (ADR-012).
	SetEntityAttribute(ctx context.Context, request *EntityAttributeSetRequest) (*EntityAttribute, error)
	EntityAttributes(ctx context.Context, criteria EntityAttributeSearchCriteria) (*EntityAttributeSearchResults, error)
	DeleteEntityAttribute(ctx context.Context, entityType string, entity string, scope string, attrKey string) (bool, error)
	EntityAttributesByEntity(ctx context.Context, entityType string, entityId uint, scope *string) ([]*EntityAttribute, error)

	// Device provisioning + self-registration (ADR-012).
	CreateProvisioningProfile(ctx context.Context, request *ProvisioningProfileCreateRequest) (*ProvisioningProfile, error)
	UpdateProvisioningProfile(ctx context.Context, token string, request *ProvisioningProfileUpdateRequest) (*ProvisioningProfile, error)
	ProvisioningProfilesById(ctx context.Context, ids []uint) ([]*ProvisioningProfile, error)
	ProvisioningProfilesByToken(ctx context.Context, tokens []string) ([]*ProvisioningProfile, error)
	ProvisioningProfiles(ctx context.Context, criteria ProvisioningProfileSearchCriteria) (*ProvisioningProfileSearchResults, error)

	// Device→customer claiming (ADR-012).
	InitiateDeviceClaim(ctx context.Context, request *DeviceClaimInitiateRequest) (*DeviceClaim, error)
	ClaimDevice(ctx context.Context, request *DeviceClaimRequest, now time.Time) (*EntityRelationship, error)
	CancelDeviceClaim(ctx context.Context, deviceToken string) (bool, error)
	DeviceClaimByDeviceToken(ctx context.Context, deviceToken string) (*DeviceClaim, error)
}
