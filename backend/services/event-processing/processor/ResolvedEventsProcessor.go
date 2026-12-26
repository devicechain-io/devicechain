// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-event-processing/internal/rulehealth"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/rs/zerolog/log"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// persistRetryBackoffBase is the first pause when a fact projection cannot be written,
// doubling from there to maxRulePersistBackoff.
//
// It was called readErrorBackoff and was shared with six read loops, which is how those
// loops came to retry an unclearable read forever: a fixed pause bounds the RATE of the
// retries and says nothing about how many of them there may be. The read loops now use
// core.ReadPacer, which bounds both. This is the persist path only, and its retry is
// deliberately unbounded -- a fact that cannot be written stays unacked and redelivers, so
// retrying is how the message survives rather than a way of ignoring the failure.
const persistRetryBackoffBase = 200 * time.Millisecond

// fenceReconcileInterval is how often the live loop re-seeds the geofence projection from
// device-management's frozen fence-set archive, on top of the two reconciles startup already runs.
//
// 🔴 IT REPAIRS THE ONE FEED NEITHER OTHER PATH CAN: A LOST FENCE-SET PUBLISH. The projection is
// fed by a fact stream (a fence edit announces its frozen set) and seeded at startup and on a
// tenant's first published fence rule. Every one of those is driven by an EVENT. But
// emitMintedGeoFenceSet is deliberately best-effort — the authoring action has already committed
// and must not be failed by a wire problem — so a dropped publish leaves device-management
// stamping version N while DETECT holds ≤N−1, and there is no later event to notice: no fact was
// written, so no fact redelivers, and no rule changed. Containment then reports a counted eval
// error on every location event of that tenant, indefinitely, and the only repair a human could
// perform is to re-save a fence they did not want to change. The trigger here is the ABSENCE of an
// event, which is why it must be a timer and cannot be a hook.
//
// Five minutes is chosen against the cost, not the urgency: each sweep is one archive read per
// tenant that actually holds a fence rule (TenantsWithFenceRules), and those are human-authored,
// so the steady-state load is a handful of reads per interval. A tighter cadence would buy a
// shorter dead window for a fault that is already rare; a much looser one would leave a tenant's
// geofencing dead for an operator-visible stretch.
const fenceReconcileInterval = 5 * time.Minute

// maxRulePersistBackoff caps the backoff of the in-process retry that persists a published
// rule to the durable projection. The retry runs until the write succeeds (or shutdown), so a
// DB outage does not lose the rule to the broker's finite redelivery (MaxDeliver) — rule facts
// are rare and cross-fact ordering is irrelevant (unique version tokens), so blocking this
// goroutine while the store recovers is safe.
const maxRulePersistBackoff = 30 * time.Second

// ReplayOpener opens a bounded, ordered replay of a stream from a start sequence
// (satisfied by *messaging.NatsManager). Narrowed to an interface so the checkpoint
// loop can be tested without a broker.
type ReplayOpener interface {
	NewReplayReader(suffix string, startSeq uint64) (messaging.ReplayReader, uint64, error)
	// NewRangeReader reads exactly the stream sequences [from, to] in order, for the live
	// loop's gap fill (live_gap.go). A sequence the stream no longer holds produces no
	// message; any other failure is an error, never a short result.
	NewRangeReader(suffix string, from, to uint64) (messaging.ReplayReader, error)
}

// Config tunes the checkpoint loop (ADR-051 correctness spine).
type Config struct {
	// PartitionId is the single-writer partition this loop owns; GA runs one active
	// DETECT per Instance, so one partition.
	PartitionId string
	// Suffix is the resolved-events subject suffix, used to open the replay reader on
	// the same stream the live durable reader consumes.
	Suffix string
	// CheckpointEvents is the minimum applied events between count-triggered commits.
	// Commits are spaced by at least 4x the last snapshot cost, capped at
	// CheckpointInterval, and forced when buffered acks reach half the consumer's
	// max-ack-pending.
	CheckpointEvents int
	// CheckpointInterval is the max wall-clock time between commits, so a quiet
	// stream still checkpoints (and its buffered acks are released).
	CheckpointInterval time.Duration
	// TickInterval is how often the live loop wakes to honor the checkpoint interval
	// on a quiet stream. Defaults to one second.
	TickInterval time.Duration
	// CheckpointTimeout bounds one checkpoint (the derived-event publishes plus the snapshot
	// save). Zero means defaultCheckpointTimeout. See that constant for the reasoning.
	CheckpointTimeout time.Duration
	// Lateness bounds how far event time is held back before advancing the watermark
	// (out-of-orderness tolerance).
	Lateness time.Duration
	// AppliedGuard enables the duplicate-event guard (runtime.AppliedGuard). It follows
	// infrastructure.messaging.envelopes.resolved: false builds, primes and consults nothing.
	AppliedGuard bool
	// AppliedMaxEntries overrides the guard's entry cap (tests). Zero means the default.
	AppliedMaxEntries int
	// AppliedRetention is how far back, in broker append time, the duplicate-event guard remembers an
	// applied event (runtime.AppliedGuard). Zero means runtime.DefaultAppliedRetention.
	AppliedRetention time.Duration
	// IdleAdvanceGuard is how long the read loop must be quiet (no delivery) before the loop
	// tests broker emptiness and, if caught up, advances the watermark off the wall clock so a
	// silent series' absence/duration/session timer fires (ADR-051 slice 4c). It is one of
	// several gates — quiet-for-guard drains the reader's local fetch buffer; the durable's zero
	// pending + ack-pending backlog is the authoritative caught-up signal. Non-positive disables
	// idle-advance. See idleAdvance.
	IdleAdvanceGuard time.Duration
	// Clock is the wall clock used for checkpoint-interval timing; defaults to the
	// real clock.
	Clock detectcore.Clock
	// MaxRulesPerTenant and MaxLiveKeysPerTenant are the per-tenant runtime state budget ceilings
	// (ADR-023 amendment, ADR-051 slice 6c). Slice 6c-1 measures usage against them at each checkpoint
	// and exposes bounded gauges (a count of over-budget tenants, not a per-tenant label); slice 6c-2
	// enforces them. Non-positive means unmeasured (the tests' default); the service always supplies
	// the fail-safe platform ceiling from config.
	MaxRulesPerTenant    int
	MaxLiveKeysPerTenant int
	// MaxRetainedSamplesPerTenant is the second state-budget axis: the per-sample records a
	// tenant's window-shaped rules may hold (core.RetainedSampleCounts). It is separate from
	// MaxLiveKeysPerTenant because the two overrun independently — many cheap keys versus a few
	// windows retaining a very large number of samples — and the key count is flat in the latter.
	// Non-positive means unmeasured (the tests' default); the service always supplies the
	// fail-safe platform ceiling from config.
	MaxRetainedSamplesPerTenant int
	// MaxWindowBytesPerTenant is what the windows of a tenant's calculated metrics may add to the
	// snapshot (runtime.WindowStore). 0 is runtime.DefaultWindowBytesPerTenant.
	MaxWindowBytesPerTenant int
	// ResolvedWriter writes the values of those metrics to resolved-events, and ResolvedDenied asks
	// the broker whether this service lacks the right to (messaging.NatsManager.PublishDenied).
	ResolvedWriter messaging.MessageWriter
	ResolvedDenied func(ctx context.Context) (bool, error)
	// Shards is K, the number of ways the live engine is split by key (the engine's own series key).
	// 0 and 1 are the plain single engine. The snapshot format is the same for every K, so it may be
	// changed at any restart. See newDetector.
	Shards int
	// RuleHealth bounds the rule-health fire counters' accumulator (internal/rulehealth). The
	// zero value is rulehealth.DefaultConfig; the service always supplies a validated one.
	RuleHealth rulehealth.Config
	// Output bounds how many derived events a checkpoint has waiting for the broker at once
	// (derived_publish.go). The zero value is runtime.DefaultOutputConfig, the serial path; the
	// service always supplies a validated one.
	Output runtime.OutputConfig
}

// ResolvedEventsProcessor is event-processing's single-writer tap on the
// resolved-events stream (ADR-051). It feeds each resolved event into the owned
// keyed-streaming DETECT engine, periodically commits the engine's state to the
// Postgres snapshot store, and acks JetStream only AFTER that commit — the
// ack-on-checkpoint contract that makes restart-and-replay correct rather than
// false-or-missed.
//
// The correctness spine is a two-phase startup:
//   - RESTORE: rebuild the engine from the last committed snapshot.
//   - REPLAY: read the stream IN ORDER from the snapshot sequence up to the head
//     captured at startup, feeding the engine, BEFORE any live consumption. This is
//     essential: a durable consumer's post-crash redelivery is not ordered (an
//     AckWait-held message can be overtaken by a newer one), which would let the
//     engine's idempotent guard permanently discard a never-applied event. Replaying
//     by sequence also re-reads any message that exhausted MaxDeliver on the durable,
//     so a checkpoint outage plus a crash cannot silently drop events.
//
// 🔴 A DECLARATION RESTS ON THIS. resolved-events names event-processing REPLAY-COVERED
// (streams.Stream.ReplayCovered), so the platform's max-delivery recorder writes no dead
// letter when this durable's deliveries run out — it counts them instead. That is true only
// while this processor acks behind a committed checkpoint, applies every delivery on first
// sight (or, when the broker's delivery order skipped ahead of it, reads what was skipped from
// the stream and applies that first: see the live loop below), and replays the stream by
// sequence on restart; replay_covers_exhausted_test.go proves each against a real broker. A change that breaks any of the three must remove the
// declaration, or an exhausted event is lost with no record anywhere.
//
// "Every delivery on first sight" holds only for ONE writer, so the declaration also rests
// on the partition lease (messaging.Lease; see leadership.go): one replica consumes the
// shared durable at a time. Its residual is a split brain, and it is not an exhaustion
// loss. A zombie leader that still believes it holds the partition can pull from the shared
// durable and apply messages whose checkpoint is then refused — by the ownership check in
// checkpoint, or by SnapshotStore.Save as a backward move (ErrStaleCheckpoint). Those
// messages stay unacked and redeliver to the real leader. They are not lost to the duplicate
// guard: the zombie took them out of the delivery order, so the real leader's next message
// sits past them, and the live gap check reads the range from the stream and applies it
// before moving on (live_gap.go). Exhausting deliveries would further need the zombie to outlive
// AckWait x MaxDeliver (5 minutes), and Holder.Held() goes false at the lease's LOCAL
// deadline (last successful renew + DefaultLeaseTTL, 30s), which makes that unrealistic.
//
// 🔴 THE DURABLE ACKNOWLEDGES AT A FLOOR, not per message (messaging.ReaderWithAckFloor). A
// checkpoint sends ONE ack, for the snapshot's sequence, and the broker deletes the pending entry
// of every message at or below it, whether this process handled it or not (ackThroughCommitted).
// That is safe because of the guarantee below: the engine's sequence never passes a stream
// sequence that exists and was neither applied nor judged unprocessable, and the snapshot holds
// the engine as of that sequence. So the ceiling is the committed row's sequence and nothing
// else, and it rests on the LAST MESSAGE PROCESSED, never the last one fetched: a reader that
// fetched ahead of the loop must leave what it has not processed pending. The durable is created
// at the committed sequence plus one (CommittedFloorStart) and has its own name
// (messaging.AckFloorDurableName); the explicit-ack durable of the previous release is deleted
// when a term starts. A crash between the snapshot and the ack costs nothing: the restart restores
// the snapshot and replays by sequence, and the broker's redelivery from the old floor is
// guard-dropped.
//
// Only after replay reaches the head does the live loop run, consuming the durable
// reader. Redelivered duplicates (seq <= the engine's) are dropped by the engine's guard and
// acked; new events advance it.
//
// THE LIVE LOOP'S GUARANTEE: the engine's sequence never passes a stream sequence that exists
// and has been neither applied nor judged unprocessable. The durable's delivery order is not
// the stream's: a delivery lost on the way (a Fetch cut short by a dropped connection, a
// co-writer that took part of the stream) is redelivered only at AckWait, when the engine may
// be well past it and the guard would drop it as a duplicate. So a live message more than one
// past the engine's has the missing range read from the stream by position and applied before
// it, ahead of the decode and the guard; sequences the stream no longer holds (a tenant purge,
// retention) are counted, not applied. If the range cannot be read the loop parks on the
// message and retries on the ticker, applying nothing past the gap. A duplicate the guard
// drops is therefore always one that was applied or already judged unprocessable. live_gap.go has the mechanism and the
// metrics (detect_live_gap_fills_total, detect_live_gap_sequences_total).
//
// Single-writer discipline: all engine mutation AND snapshotting happen on one
// goroutine (replay runs on the startup goroutine before the live loop launches;
// thereafter only the live loop touches the engine), so the engine needs no lock.
//
// The loop feeds each resolved event through the rule fan-out (runtime.Plan): it selects
// the rules the event applies to (by tenant + profile version), builds the metric-scoped
// per-rule events, and hands them to the engine as one message-sequenced batch. Emitted
// detections are drained onto a buffer that the next checkpoint DELIVERS as subscribe-able
// derived events BEFORE it commits/acks past the producing message (deliver-before-
// checkpoint), enforcing the runtime tenant backstop at the publish boundary. With no rules
// (the scaffold path) the loop still advances the watermark and checkpoints its position,
// emitting nothing. When the consumer is caught up to the live tail the ticker also drives
// wall-clock idle advance (idleAdvance), which fires a silent series' absence/duration/session
// timer that no later event would otherwise trigger — gated on BROKER-CONFIRMED emptiness (the
// durable's pending + ack-pending backlog is zero), not read-loop silence, so a restored timer
// never fires ahead of an unconsumed backlog during an outage, re-bind, or rolling-update overlap.
type ResolvedEventsProcessor struct {
	worker               *workerIdentity
	ruleRouting          *groupRuleRouting
	groupWorkers         []*ResolvedEventsProcessor
	supervised           bool
	Microservice         *core.Microservice
	ResolvedEventsReader messaging.MessageReader
	Replay               ReplayOpener
	Store                *model.SnapshotStore

	// Lease makes this replica a LEASED SINGLE WRITER (ADR-070): it fetches, acks,
	// checkpoints and publishes only inside a held leadership term, and stands by
	// otherwise. Nil disables leadership entirely and the processor behaves exactly
	// as it did before — one process, one writer by deployment convention — which is
	// the scaffold and unit-test path.
	//
	// 🔴 IT IS AN INTERFACE FOR ONE REASON: THE STANDBY IS OTHERWISE UNTESTABLE. Standing
	// by is what a replica does when Acquire answers ErrLeaseHeld, and with a concrete
	// *messaging.DistributedLease there is no way to produce that answer without a second
	// live process racing a real broker for the same key. The two methods here are the
	// whole of what the supervisor asks BEFORE it owns anything; everything after — the
	// watch, the renewal, the release — goes through the concrete *messaging.Lease that
	// Acquire hands back, which is the object with the mechanics worth testing against a
	// real broker (and core/messaging does).
	//
	// Nil means unleased. Note the usual interface hazard: a TYPED nil (a
	// (*messaging.DistributedLease)(nil) assigned here) is not nil and would enable
	// leadership with a lease that panics. Assign a real one or leave the field alone.
	Lease PartitionLease

	// Gate is the object the term-gated readers hold and this processor publishes
	// each term's ownership signal into. It exists as a separate object purely for
	// ORDERING: the readers are constructed before the processor is, so they cannot
	// close over it, and a gate they share instead lets the wiring stay a single pass
	// with no globals read across goroutines. Required whenever Lease is set.
	Gate *TermGate

	// ValidateTopology runs under the singleton lease before any term reads state
	// or admits facts. Main installs the durable fresh-install-only topology check.
	ValidateTopology func(context.Context) error

	// RuleUpdatesReader is the durable consumer of device-management's published-rule fact
	// stream (ADR-051 slice 4b-3). When set, a goroutine drains it, persists each fact's rules
	// to the durable projection (RuleStore) and marshals the compiled rules onto the
	// single-writer loop as a ruleUpdate, so live rule changes are durable AND never race the
	// fan-out. Nil disables live rule updates (the scaffold/test path); the startup rule set
	// still comes from the registry.
	RuleUpdatesReader messaging.MessageReader

	// RuleStore is the durable rule projection the fact consumer persists to before acking a
	// fact (ADR-051 slice 4b-3), so the rule set survives a restart independent of the
	// finite-retention fact stream. Nil disables persistence (the scaffold/test path).
	RuleStore *model.DetectRuleStore

	// RosterReader is the durable consumer of device-management's device-roster fact stream
	// (ADR-051 slice 4c-2b). When set, a goroutine drains it, persists each fact to the DeviceRoster
	// projection (RosterStore) before acking, and marshals the device's authoritative membership onto
	// the single-writer loop so the armer arms its dead-man (slice 4c-2b-2b). Nil disables it (the
	// scaffold/test path).
	RosterReader messaging.MessageReader

	// EntityDeletedReader is the durable consumer of device-management's entity-deleted fact
	// stream (ADR-044). When set, a goroutine drains it and, for a DELETED DEVICE, removes the
	// device's roster row (RosterStore.Delete) so its dead-man arming is cancelled rather than
	// firing a false absence forever. Non-device deletions are acked and ignored. Nil disables it.
	EntityDeletedReader messaging.MessageReader

	// RosterStore is the durable roster projection the roster/entity-deleted consumers maintain
	// before acking (ADR-051 slice 4c-2b), so the dead-man arming survives a restart independent
	// of the finite-retention fact streams. Nil disables persistence (the scaffold/test path).
	RosterStore *model.DeviceRosterStore

	// ProfileActiveStore is the durable "active published version per profile token" projection
	// (ADR-051 slice 4c-2b). The published-rule fact consumer maintains it alongside the rule
	// projection (last-fact-wins), so the arming path can resolve a roster entry's stable profile
	// token to the active version's absence rules and their grace base. Nil disables it.
	ProfileActiveStore *model.ProfileActiveStore

	// AttributeReader is the durable consumer of device-management's device-attribute fact stream
	// (ADR-051 slice 4c-3). When set, a goroutine drains it and persists each numeric, platform-set
	// attribute (or its removal) to the DeviceAttribute projection (AttributeStore) before acking, so
	// a detection rule can resolve a dynamic threshold from a device's own attribute (the CEL "attr"
	// var, wired in slice 4c-3b-2). Nil disables it (the scaffold/test path).
	AttributeReader messaging.MessageReader

	// AttributeStore is the durable device-attribute projection the attribute/entity-deleted
	// consumers maintain before acking (ADR-051 slice 4c-3), so a dynamic threshold's source value
	// survives a restart independent of the finite-retention fact stream. The entity-deleted consumer
	// also purges a deleted device's attributes and drops its resurrection fence here. When set, the
	// loop-owned attrView is reconciled from it at startup and re-reads it per-device on a recheck
	// (slice 4c-3b-2). Nil disables persistence + the dynamic-threshold view (the scaffold/test path).
	AttributeStore *model.DeviceAttributeStore

	// FenceSetReader is the durable consumer of device-management's geofence-set fact stream
	// (ADR-078). When set, a goroutine drains it and marshals each newly-minted version's FROZEN
	// fence set onto the single-writer loop, where it enters the loop-owned fenceView — so a
	// location event's containment predicate resolves from memory and the loop never blocks on a
	// read back into device-management. Nil disables live fence updates (the scaffold/test path).
	FenceSetReader messaging.MessageReader

	// FenceSets is the OFF-LOOP seam onto device-management's frozen fence-set archive, used to
	// re-seed fenceView at startup (CurrentFenceSet) — a live cache survives no restart, and the
	// fact stream carries only changes from now on, so without this a restarted engine would be
	// blind to every tenant's fences until their next fence edit.
	//
	// 🔴 IT IS NEVER CONSULTED ON THE LOOP. The hot path reads fenceView and nothing else; a
	// version the view does not hold is reported as a loud counted eval error, never resolved by
	// a network call taken while every tenant's event processing waits behind it. Nil leaves the
	// view disabled entirely (the scaffold/test path), which is the honest state: an unfed
	// projection that errors is visible, an empty one that answers "outside" would not be.
	FenceSets runtime.CurrentFenceSetSource

	// VersionedFenceSets is the VERSION-ADDRESSED half of the same archive seam, used by the fact
	// consumer to resolve a POINTER fact and by startup to hydrate recent historical versions.
	// A pointer fact carries only the version when its set is too large for one broker message.
	//
	// It is a second field rather than a second use of FenceSets because the two answer different
	// questions and only one of them is right here: "what is the current set" would install a
	// LATER version under a fact that announced an earlier one, leaving the announced version
	// permanently missing from the view. See runtime.FenceSetSource / CurrentFenceSetSource for why
	// the split is enforced by the compiler and not by a comment.
	//
	// 🔴 IT IS NEVER CONSULTED ON THE LOOP either — the read happens on the fact consumer's own
	// goroutine or during startup before the loop begins. Nil leaves pointer facts and historical
	// backfill unresolved rather than installing an empty set.
	VersionedFenceSets runtime.FenceSetSource

	// FenceManifests assembles a fence set from a manifest that ARRIVED — the fence-set fact's
	// road into the projection, as opposed to the two archive reads above which go and find a
	// version out for themselves.
	//
	// It is a third seam rather than a use of VersionedFenceSets because the fact already
	// carries what that read would go and fetch. Routing the fact through the version-addressed
	// source would re-read a manifest this service is holding, and would do it on every fence
	// edit — throwing away the property that makes manifest delivery cheap, which is that an
	// edit to one fence of a hundred transfers one geometry document and nothing else.
	//
	// All three share one compiled-geometry cache, so the roads reinforce each other: geometry
	// fetched for a fact is already held when the next reconcile sweep asks about that version.
	FenceManifests runtime.FenceManifestResolver

	// DeviceManagement is the off-loop seam the fact reconcile (fact_reconcile.go) reads
	// device-management's authoritative rules, roster and attributes — and user-management's
	// tenant list — through, to repair the rule, active-version, roster and attribute projections
	// when a fact never reached its stream. Nil disables the reconcile: the scaffold/test path,
	// and a deployment with no service secret or no device-management / user-management
	// coordinate, which main logs loudly.
	DeviceManagement DeviceManagementFacts

	// armer arms dead-man absence timers for never-seen devices, cross-referencing the roster +
	// active-version read-models (ADR-051 slice 4c-2b-2b). It is built in ExecuteStart once the
	// engine is final (after replay), reconciled from the durable projections, then driven live on
	// the single-writer loop by the fact consumers (armUpdates / applyRuleUpdate). Nil on the
	// scaffold/test path (no stores), where all arming is skipped.
	armer *runtime.DeadmanArmer
	// armUpdates carries one device's authoritative post-merge membership (from the roster /
	// entity-deleted consumers, after they re-read the projection) to the single-writer loop, where
	// the armer arms or disarms the device. Buffered so a burst of device facts does not block the
	// consumers on the loop between resolved-event batches.
	armUpdates chan armUpdate
	// armRetries holds device arming rechecks whose RosterStore.Load failed transiently
	// (applyArmRecheck), to be re-attempted on the ticker (retryArmRechecks) — the exact mirror of
	// attrRetries. It closes the one-DB-blip window in which the driving fact is already
	// persisted-and-acked but the armer kept stale membership: the argument is STRICTER than the
	// attribute case, because the fact that drove the recheck is often the device's LAST fact ever
	// (an entity-deleted tombstone), so there is no "next fact" to heal it — an un-retried drop leaves
	// a deleted device dead-man-armed (a published FALSE absence) or a created device never armed (a
	// missed absence) until the next restart. Loop-owned (only applyArmRecheck / retryArmRechecks
	// touch it); bounded by distinct devices, so an outage cannot grow it with event volume.
	armRetries map[armUpdate]struct{}

	// attrView is the loop-owned in-memory dynamic-threshold projection (ADR-051 slice 4c-3b-2): each
	// device's flattened SERVER-over-SHARED attribute map, which the fan-out binds as predicate.Input.
	// Attr so a rule's dynamic threshold resolves from the device's own attribute. Built + reconciled
	// from AttributeStore in ExecuteStart (parallel to the dead-man armer), then kept live on the
	// single-writer loop by rechecks the attribute + entity-deleted consumers signal. Nil on the
	// scaffold/test path (no AttributeStore), where every dynamic threshold reads an empty map (a
	// presence-guarded clean non-match).
	attrView *runtime.DeviceAttributeView
	// fenceView is the loop-owned in-memory geofence projection (ADR-078): each tenant's FROZEN
	// fence sets keyed by fence-set version, which the fan-out binds as predicate.Input.Fences so
	// a location event's containment predicate evaluates against the fences that were live when
	// the event was resolved rather than the ones live now. Unlike every other view here it
	// retains SUPERSEDED versions — see runtime.MaxRetainedFenceSetVersions for the bound and why
	// it is the design's real obligation.
	//
	// It is fed from BOTH directions, and it needs both. The live feed is the geofence-set fact
	// stream (FenceSetReader → applyFenceSet): a fence edit mints a version and announces its
	// frozen set, so the loop's next event evaluates against it with no read at all. The startup
	// feed is the reconcile (FenceSets / VersionedFenceSets → reconcileFenceView), which re-seeds
	// current and recent retained versions from the archive — because a live cache survives no
	// restart and a fact stream carries only changes from now on, so the feed alone would leave a restarted engine
	// blind until somebody happened to edit a fence.
	//
	// Neither feed can be complete, and the view does not pretend otherwise: an event may name a
	// version the reconcile did not seed and no fact announced (a replay, a late redelivery, a
	// preview of last week). Such a miss stays nil here, the fan-out passes a nil fence set, and a
	// rule calling inFence errors (ErrNoFenceSet, counted on the eval-error metric) rather than
	// quietly answering "outside". That is the fail-closed direction and it is deliberately NOT
	// repaired by an on-demand fetch from the loop: an unfed projection is visible, an empty one
	// would be invisible, and a blocking read here would stall every tenant behind one round trip.
	// The off-loop callers that MAY block — the authoring preview, a replay — resolve such a
	// version through a FenceSetSource instead (runtime.LoadingFenceSets).
	//
	// Nil on the scaffold/test path (no FenceSets source), where every containment call errors.
	fenceView *runtime.FenceSetView
	// attrUpdates carries a device-identity RECHECK (NOT a value delta) from the attribute /
	// entity-deleted consumers to the single-writer loop, where applyAttrRecheck re-reads the
	// authoritative projection for that device and REPLACES its view entry. Same convergence
	// discipline as armUpdates: the loop reads the monotonically-converged projection, so the two
	// consumers cannot install a stale value out of lifecycle order. Buffered generously (attribute
	// facts can burst on a fleet config push); the loop drains one per resolved-event-batch iteration.
	attrUpdates chan attrUpdate

	// seriesDrops carries a deleted device's identity to the loop, which drops the device's keyed
	// state from the engine (applySeriesDrop).
	seriesDrops chan seriesDrop
	// attrRetries holds device rechecks whose LoadDevice failed transiently (applyAttrRecheck), to be
	// re-attempted on the ticker (retryAttrRechecks). It closes the one-DB-blip window in which the
	// driving fact is already persisted-and-acked but the view kept a stale bound: without a retry the
	// staleness would last until the device's NEXT fact (which may never come) or a restart. Loop-owned
	// (only applyAttrRecheck / retryAttrRechecks touch it); bounded by distinct devices, so an outage
	// cannot grow it with event volume.
	attrRetries map[attrUpdate]struct{}
	// fenceUpdates carries one tenant's newly-minted FROZEN fence set from the geofence-set fact
	// consumer to the single-writer loop, where applyFenceSet installs it in fenceView. Unlike
	// armUpdates/attrUpdates it carries the VALUE rather than a recheck identity — see
	// signalFenceSet for why an immutable versioned snapshot needs no re-read to converge.
	// Buffered modestly: fence edits are human authoring actions, so they do not burst the way a
	// fleet provisioning run or a config push does.
	fenceUpdates chan fenceUpdate

	cfg       Config
	registry  *runtime.RuleRegistry
	publisher *runtime.Publisher
	// ruleStats is the rule-health store, nil on the scaffold and test paths (no counters are
	// kept). health is the current term's accumulator over it: started by buildTerm, stopped by
	// stopRuleHealth when the term ends, nil between terms. Both are touched only on the
	// goroutine that builds and ends terms, or on the loop it starts and joins in between.
	ruleStats rulehealth.Store
	health    *rulehealth.Accumulator
	clock     detectcore.Clock
	metrics   *DetectMetrics
	// phases is the live loop's stopwatch (loop_phases.go): armed by run, a no-op everywhere else.
	phases loopPhases
	// backlogProbe reports the broker-confirmed pending + ack-pending backlog on the resolved-
	// events consumer, gating idle-advance on positive caught-up evidence (see consumerBacklog).
	// It is resolved from ResolvedEventsReader in ExecuteStart (a test may pre-set it); a nil
	// probe fails idle-advance safe (it never advances).
	backlogProbe consumerBacklog
	// ruleUpdates carries compiled rule changes from the fact consumer goroutine to the
	// single-writer loop, where applyRuleUpdate mutates the registry and engine together.
	ruleUpdates chan ruleUpdate
	// tenantPurges carries an ADR-077 tenant eviction from the NATS responder goroutine to
	// the single-writer loop, and — unlike the three fact channels — carries a reply channel
	// back, because the caller's whole purpose is to learn whether the state is gone. It is
	// the only inbound command on this loop that another SERVICE waits on.
	tenantPurges chan tenantPurgeRequest
	// evictions counts, per tenant, the evictions this worker's loop has applied. Rule senders
	// read it off the loop, so it carries its own lock (see installMark).
	evictions tenantEvictions

	// engine and the checkpoint bookkeeping below are owned exclusively by the
	// startup goroutine (restore/replay) and then the live loop goroutine; nothing
	// else reads or writes them.
	engine detectcore.Detector
	// windows computes the calculated metrics with a time function before the engine is given a
	// reading. It is replaced with the engine (newWindows) and saved in its snapshot.
	windows *runtime.WindowStore
	// computed is what it computed and publishComputed has still to write. computedOff is set when
	// this service has no right to.
	computed    []runtime.ComputedOutput
	computedOff bool
	pendingAcks []messaging.Message
	// pendingEvents is how many EVENTS the messages in pendingAcks carry (an event envelope
	// carries many), and appliedEvents how many the last applyResolved took. The checkpoint
	// cadence counts events as well as messages, so an envelope of 64 does not stretch the span
	// between snapshots - and so the replay a crash costs - 64-fold.
	pendingEvents int
	appliedEvents int
	pendingDets   []pendingDetection
	// publishPasses numbers publishPending's passes, so an outcome can name the pass it belongs to.
	publishPasses  uint64
	lastCheckpoint time.Time
	// lastCheckpointCost is serialization plus save time of the last committed snapshot.
	lastCheckpointCost time.Duration
	// flushDetections' last failure; see there.
	flushFailedAt time.Time
	// detOrd numbers buffered detections (pendingDetection.ord).
	detOrd uint64
	// lastBudgetSample is the wall-clock time of the most recent per-tenant state-budget
	// measurement (slice 6c). The budget is sampled from the ticker on its OWN cadence, decoupled
	// from checkpoint() — which every call site activity-gates, so a rule-budget breach that changes
	// no snapshot state would otherwise never be measured on a quiet stream.
	lastBudgetSample time.Time
	// lastLagSample is the wall-clock time of the most recent consumer-lag gauge sample (slice 8).
	// Sampled from the ticker on the checkpoint cadence — the same decoupling as lastBudgetSample —
	// so the operations board's #1 "falling behind" signal keeps updating even while the stream is
	// quiet and nothing checkpoints (the exact moment a backlog is most worth seeing).
	lastLagSample time.Time
	// lastFenceReconcile is when the periodic geofence reconcile last STARTED (not finished) —
	// loop-owned, read and written only in the ticker branch. Stamping the start is what keeps a
	// slow sweep from being immediately re-scheduled the moment it finishes; the in-flight guard
	// below is what makes that safe rather than merely unlikely.
	//
	// It is initialized in ExecuteStart rather than left zero (as lastBudgetSample and lastLagSample
	// deliberately are, so their gauges publish on the first tick). A zero here would fire a third
	// archive sweep seconds after the two startup reconciles have already run, which is the one
	// moment the projection is certainly fresh.
	lastFenceReconcile time.Time
	// fenceReconciling is set while an off-loop periodic fence sweep is in flight. It is the ONE
	// field here touched by two goroutines — the loop sets it, the sweep clears it — hence the
	// atomic. It bounds concurrency to one sweep: if device-management is slow or wedged, ticks
	// keep arriving and would otherwise pile sweeps up against it, turning a cross-service blip
	// into a self-inflicted read storm on the service that is already struggling.
	fenceReconciling atomic.Bool
	// lastFactReconcile is when the periodic fact reconcile last STARTED — loop-owned, like
	// lastFenceReconcile. Unlike that one it is deliberately left ZERO at the start of a term
	// (resetForTerm), so the first tick of every term sweeps: a term build is exactly when a fact
	// lost while this replica was down or standing by needs repairing, and the sweep runs off the
	// loop, so it adds nothing to the build.
	lastFactReconcile time.Time
	// factReconciling is the fact sweep's in-flight guard, exactly as fenceReconciling is the
	// fence sweep's: the loop sets it, the sweep clears it, and a tick that finds it set drops
	// its own sweep.
	factReconciling atomic.Bool
	// factAbsent is the fact reconcile's memory of rows device-management did not return on the
	// previous sweep (see absentSeen). Owned by the sweep goroutine; cleared per term.
	factAbsent *absentSeen
	// lastLiveRead is the wall-clock time of the most recent live read-pump delivery (a
	// message or a read error). It drains the reader's local fetch buffer before idle-advance
	// (the authoritative caught-up signal is the broker backlog, not this timer): idle-advance
	// waits until the loop has been quiet for cfg.IdleAdvanceGuard so a message the pump already
	// fetched but the loop has not yet received is not missed by the backlog check.
	lastLiveRead time.Time
	dirty        bool
	// restoredSeq and restoredWatermark are the checkpoint ROW's values this term restored
	// from (zero when there was none). They are the compare half of Store.Reset's compare-and-swap:
	// the only destructive write in a term build is conditioned on the row still being the one this
	// replica read, so a replica that lost the partition mid-build cannot clear the
	// checkpoint its successor has already committed to. Written by restore, read by
	// replayToHead — both on the build path, before any loop starts.
	restoredSeq       int64
	restoredWatermark time.Time
	// committedSeq is the stream sequence the checkpoint row holds: what restore read, then
	// what each Save wrote. It is the CEILING of the ack at a checkpoint (ackThroughCommitted)
	// and nothing else is, not the engine's LastSeq, which can be ahead of the row between a
	// message being applied and the Save that covers it. Owned by the loop, as the engine is.
	// Under the synchronous loop the ceiling equals LastSeq at ack time, so naming it
	// separately is defence in depth; it becomes load-bearing once a reader fetches ahead of
	// the loop, when the engine and the broker's delivered set can differ.
	committedSeq uint64
	// idleUncommitted latches when idleAdvance moved the watermark off the wall clock but its
	// checkpoint could NOT commit (broker/store outage). The wall-clock advance is not
	// replayable, so a live event applied against the uncommitted inflated frontier would
	// diverge on replay — while it is set, the loop refuses to apply further live events until a
	// checkpoint commits (see the items branch and checkpoint).
	idleUncommitted bool
	// deliveredUnknown says once that the reader cannot report its delivered sequence.
	deliveredUnknown sync.Once
	// replaying is loop-owned startup reconstruction mode; captured on each
	// pending output so a deferred publish cannot turn replay into live actuation.
	replaying bool
	// gapHeld is the live message the loop is parked on: its stream sequence was more than one
	// past the engine's and the range in between could not be read (live_gap.go). While it is
	// set the loop receives no live messages and idle-advance does not run; the ticker retries
	// the fill, and on success applies the held message in order. The message is not in
	// pendingAcks, so it is not acked until it has been applied and checkpointed.
	gapHeld *messaging.Message
	// gapFailLogged limits the gap-fill failure log to once per park, since the ticker retries.
	gapFailLogged bool
	// gapParkedSince is when the current run of consecutive failed fills began; zero when the
	// last fill succeeded or none is failing. See gapParkLimit.
	gapParkedSince time.Time
	// lastSaveDuration is how long the last snapshot Save that completed took; it sizes the next
	// one's deadline (saveTimeout). snapshotRetryAfter and snapshotBackoff pace the retry of a
	// failed snapshot (noteSnapshotFailure). All three belong to the single-writer loop.
	lastSaveDuration   time.Duration
	snapshotFn         func() ([]byte, error)
	snapshotRetryAfter time.Time
	snapshotBackoff    time.Duration
	// poisonSkipped counts sequences recorded as handled without applying (skipPoison). The gap
	// fill reads it around each message to tell a skipped poison message from an applied one,
	// since applyResolved reports both as having advanced the engine.
	poisonSkipped uint64
	// applied is the duplicate-event guard (runtime.AppliedGuard): loop-owned, rebuilt by every
	// term build (primeApplied) and replaced wherever the engine is reset.
	applied *runtime.AppliedGuard
	// primedPartial records that the last priming found the stream no longer reaching back the
	// guard's whole retention (primeApplied).
	primedPartial bool
	// stale latches when Save refuses a backward checkpoint (ErrStaleCheckpoint) — proof that
	// another writer owns this partition (split-brain: a rolling-update overlap or operator
	// error). A stale writer has no legitimate future, so the loop halts: this bounds its
	// derived-event emissions (which now precede the Save, unlike the fully-contained Slice-2a
	// path) to the single detecting cycle instead of one per checkpoint forever.
	stale bool

	// Shutdown coordination (A5): procCancel stops the loop and the pump; readerWG
	// lets ExecuteStop wait for the loop to exit before the reader is torn down.
	//
	// 🔴 THESE ARE RE-MINTED PER LEADERSHIP TERM (ADR-070), so they are read through
	// pctx()/pcancel() under procMu rather than directly. The loops that select on
	// them all belong to one term and are relaunched by the next; the tenant-purge
	// responder, however, reads from its own goroutine at any time, so a plain field
	// re-assignment here would be a data race with it. Tests that drive the processor
	// without a lease still assign the fields directly during single-threaded setup.
	procMu sync.RWMutex
	// newPacer builds the read pacer for one of this processor's streams. It is a FIELD
	// rather than a direct call to core.NewReadPacer for one reason: a pacer on the real
	// clock makes a test that measures the retry budget take the retry budget. A test
	// installs one that returns virtual-clock pacers; nil means the real thing.
	//
	// It returns a NEW pacer per call, and every caller keeps its own. A pacer's budget
	// measures one unbroken run on one stream, and a shared one would let a wedged stream
	// tear the process down over a healthy one's shoulder.
	newPacer func(what string) *core.ReadPacer

	procCtx context.Context
	// decodeResolved replaces the protobuf decode of a resolved event. Nil in production; a
	// test sets it to count decodes and prove the sequence guard runs first.
	decodeResolved func([]byte) (*resolvedevent.ResolvedEvent, error)
	procCancel     context.CancelFunc
	readerWG       sync.WaitGroup

	// supCtx bounds the PROCESS, not a term: it is minted once in ExecuteInitialize
	// and every term context descends from it, so cancelling it ends leadership for
	// good. Do not confuse it with procCtx — cancelling procCtx ends one term and the
	// supervisor immediately starts trying for another.
	supCtx    context.Context
	supCancel context.CancelFunc
	supWG     sync.WaitGroup
	// stopDeadline is the teardown deadline in unix nanoseconds, or 0 while the process
	// is not stopping. ExecuteStop writes it once, BEFORE it ends stopBegun; endTerm's
	// release reads it (releaseContext) to know how long it may wait for the broker.
	stopDeadline atomic.Int64
	// stopBegun ends when ExecuteStop begins, and on nothing else. It is NOT supCtx:
	// supCtx also ends with no stop under way (haltStaleWriter, failProcess), and a
	// release that took that edge as "the stop is here" would read no deadline and
	// never look again when the real stop followed. Minted in ExecuteInitialize.
	stopBegun  context.Context
	signalStop context.CancelFunc
	// termBuildFailures counts CONSECUTIVE failed term builds, and only those. It is
	// touched solely by the supervisor goroutine. See maxConsecutiveTermBuildFailures
	// for why Acquire failures must never reach it.
	termBuildFailures int

	lifecycle core.LifecycleManager
}

// readItem is one result off the read pump: a message or a read error.
type readItem struct {
	msg messaging.Message
	err error
}

// pacerFor builds a read pacer for one of this processor's streams, through the newPacer
// seam when a test has installed one.
func (rp *ResolvedEventsProcessor) pacerFor(what string) *core.ReadPacer {
	if rp.newPacer != nil {
		return rp.newPacer(what)
	}
	return core.NewReadPacer(rp.Microservice, what)
}

// ruleUpdate is one live change to the rule set, applied on the single-writer loop
// (ADR-051 slice 4b-3). upserts are the compiled rules of one published-rule fact
// (add-or-replace; a redelivered fact is an idempotent no-op that preserves running state).
// removals evict rules by id. The published-rule path only ever produces upserts — versions
// are immutable and superseded ones are retained — so removals stay empty in this slice; the
// field exists so the removal primitive is reachable on the loop for the deferred governance/
// teardown path (ADR-023/052) without an engine change.
type ruleUpdate struct {
	upserts  []runtime.ScopedRule
	removals []string
	// active, when set, is the authoritative active-version of the fact's profile (re-read from the
	// ProfileActive projection after persist). applyRuleUpdate hands it to the dead-man armer AFTER
	// installing the fact's rule cores in the engine — the engine-first wiring contract SetExpected
	// depends on (a rule must be in the engine before a dead-man referencing it is armed). Nil for a
	// rule fact with no resolvable active version (malformed token) or the scaffold path.
	active *runtime.ActiveEntry
	// mark, when set, is the worker's eviction mark for the update's tenant as the sender read it
	// before its last fence check. applyRuleUpdate refuses the update if an eviction of that
	// tenant has been applied since (see installMark). Nil (tests, the scaffold) is unchecked.
	mark *installMark
}

// armUpdate is a signal to RE-CHECK one device's dead-man arming on the single-writer loop (ADR-051
// slice 4c-2b-2b). It carries only the device identity, NOT a membership snapshot: the loop re-reads
// the authoritative roster projection and arms/disarms from THAT (applyArmRecheck). Doing the read on
// the loop — not in the fact consumers — is what keeps the roster and entity-deleted consumers (two
// goroutines over reorderable streams) from applying their observations out of lifecycle order. Each
// consumer's read of the row and its channel send are not atomic, so their sends can reach the loop
// in the reverse of commit order; but because the loop re-reads the monotonically-converged
// projection on every recheck, whichever recheck it processes last installs the converged truth, and
// a stale fact can never corrupt the projection (the store's monotonic guard), so no in-memory
// ordering guard is needed.
type armUpdate struct {
	tenant      string
	deviceToken string
}

// attrUpdate is a signal to RE-CHECK one device's dynamic-threshold attributes on the single-writer
// loop (ADR-051 slice 4c-3b-2). Like armUpdate it carries only the device identity, NOT the changed
// value: the loop re-reads the authoritative DeviceAttribute projection for the device and replaces
// its attrView entry (applyAttrRecheck). Doing the read on the loop — not in the consumer that
// signaled it — keeps the attribute and entity-deleted consumers (separate goroutines over
// reorderable streams) from installing an observation out of lifecycle order: the loop always reads
// the monotonically-converged projection, so whichever recheck it runs last reflects the settled
// truth, and a stale fact (which the store's monotonic guard bars from mutating the row) is never
// seen as current.
type attrUpdate struct {
	tenant      string
	deviceToken string
}

// seriesDrop is a signal to FORGET a deleted device's keyed detection state on the single-writer
// loop (applySeriesDrop). The detection series is the device token, and tokens are reusable, so a
// recreated device inherits whatever the deleted one left behind (an "already raised" latch makes
// its first matching reading a non-edge) unless the deletion tears it down.
type seriesDrop struct {
	tenant      string
	deviceToken string
}

// fenceUpdate is one tenant's FROZEN fence set, compiled off-loop by the geofence-set fact
// consumer and installed on the single-writer loop by applyFenceSet (ADR-078).
//
// It is the one loop signal in this file that carries a VALUE rather than an identity to re-read.
// armUpdate and attrUpdate carry identities because the state they mirror is mutable and two
// consumers over reorderable streams could otherwise install a stale observation; a fence-set
// version is immutable once minted, so there is no ordering in which two of these could disagree
// about what version N is, and the set is filed under the version it carries.
type fenceUpdate struct {
	tenant string
	set    *geofence.FenceSet
}

// NewResolvedEventsProcessor creates a checkpointing resolved-events processor. The
// engine is built (or restored) from the registry's core rule set at ExecuteStart; the
// registry (built from a RuleSource) and the derived-event writer are supplied by the
// caller. A nil registry is treated as the empty set (the scaffold path — no rules, no
// detections). The publisher is built over the writer + registry so it and the loop share
// this processor's bounded-cardinality metrics.
//
// metrics is built once in the initialize phase (see NewDetectMetrics) and shared by
// every processor this service constructs, because this constructor runs again on every
// start.
func NewResolvedEventsProcessor(ms *core.Microservice, reader messaging.MessageReader,
	replay ReplayOpener, store *model.SnapshotStore, registry *runtime.RuleRegistry,
	derivedWriter messaging.MessageWriter, ruleStats *model.RuleStatStore, cfg Config,
	callbacks core.LifecycleCallbacks, metrics *DetectMetrics) *ResolvedEventsProcessor {
	if cfg.Clock == nil {
		cfg.Clock = detectcore.RealClock{}
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = time.Second
	}
	if registry == nil {
		registry = runtime.NewRuleRegistry(nil)
	}
	groups := max(1, configuredWorkerGroups(ms))
	rp := &ResolvedEventsProcessor{
		Microservice:         ms,
		ResolvedEventsReader: reader,
		Replay:               replay,
		Store:                store,
		cfg:                  cfg,
		registry:             registry,
		clock:                cfg.Clock,
		metrics:              metrics,
		// Buffered so a burst of published-rule facts does not block the fact consumer on the
		// loop between resolved-event batches; the loop drains it promptly (rule updates are rare).
		ruleUpdates: make(chan ruleUpdate, 64/groups),
		// Buffered generously: device create/delete/re-type facts can arrive in bursts (a fleet
		// provisioning run), and the loop drains one per resolved-event-batch iteration.
		armUpdates: make(chan armUpdate, 256/groups),
		// Buffered generously for the same reason as armUpdates: an attribute config push across a
		// fleet bursts, and the loop drains one recheck per resolved-event-batch iteration.
		attrUpdates: make(chan attrUpdate, 256/groups),
		seriesDrops: make(chan seriesDrop, 256/groups),
		// Buffered modestly: a fence edit is a human authoring action, so these arrive at
		// authoring rates rather than at fleet rates, and the loop drains one per iteration.
		fenceUpdates: make(chan fenceUpdate, 32/groups),
		// Unbuffered on purpose, unlike the three fact channels. A sender here is a request
		// waiting for an answer, so buffering would only let it queue behind other purges
		// while its own deadline ran down; the responder already bounds its wait on the
		// send. One tenant purge is in flight at a time in any case — the coordinator holds
		// an instance-wide advisory lock.
		tenantPurges: make(chan tenantPurgeRequest),
		factAbsent:   newAbsentSeen(),
	}
	rp.publisher = runtime.NewPublisher(derivedWriter, registry, rp.metrics)
	// The rule-health fire projection (slice 7b) is kept when a store is supplied; each term
	// starts its own accumulator over it (startRuleHealth). It is off the correctness path, so
	// the scaffold/test paths pass nil and record none.
	if ruleStats != nil {
		rp.ruleStats = ruleStats
	}
	rp.metrics.setRulesActive(registry.Count())
	rpname := fmt.Sprintf("%s-%s", ms.FunctionalArea, "resolved-events-proc")
	rp.lifecycle = core.NewLifecycleManager(rpname, rp, callbacks)
	return rp
}

// Initialize component.
func (rp *ResolvedEventsProcessor) Initialize(ctx context.Context) error {
	return rp.lifecycle.Initialize(ctx)
}

// ExecuteInitialize sets up the cancelable loop context.
func (rp *ResolvedEventsProcessor) ExecuteInitialize(ctx context.Context) error {
	if err := rp.validateWorkerResources(); err != nil {
		return err
	}
	rp.supCtx, rp.supCancel = context.WithCancel(ctx)
	rp.stopBegun, rp.signalStop = context.WithCancel(context.Background())
	rp.newTermContext()
	return nil
}

// Start component.
func (rp *ResolvedEventsProcessor) Start(ctx context.Context) error {
	return rp.lifecycle.Start(ctx)
}

// ExecuteStart brings DETECT up.
//
// Without a lease it does exactly what it always did: build one term on this
// process and run it until shutdown (the scaffold and unit-test path, where single
// writership is a deployment convention rather than something enforced).
//
// With a lease it RETURNS IMMEDIATELY and leaves the supervisor to win the partition:
// this replica reports Ready as a WARM STANDBY and takes its first term whenever the
// partition becomes free (ADR-070 decision 4a).
//
// 🔴 IT USED TO BLOCK, AND WHAT UNBLOCKED IT IS THE TERM-SCOPED EVICTION ANSWER, NOT A
// CHANGE OF MIND ABOUT READINESS. The tenant-purge responder answers the ADR-077 purge
// coordinator, and a standby that answered "no work here" would have the coordinator
// record a tenant's detection state as erased while the real leader still held it.
// Blocking here was what made that unreachable — awaiting the first term meant the
// per-term context between terms was always cancelled, and an eviction reaching a
// processor with no loop could only fail. That is a guarantee made of a side effect.
// The answer is now gated on the term itself (see errNoTermHeld), which is what a
// standby can be Ready against.
//
// What Ready now means for this area is worth stating, because it is not "detection is
// live": /readyz reports the auth gate and has never seen this processor. It means the
// pod can serve its GraphQL — including the synchronous rule-validation call a device
// profile publish makes, which fails closed on a transport error — and can answer for
// the partition IF it holds it. detect_is_leader and detect_live are the signals that
// say which replica is doing the work, and the chart's alerts read them across pods.
func (rp *ResolvedEventsProcessor) ExecuteStart(ctx context.Context) error {
	if rp.supervised {
		return fmt.Errorf("group workers are started only by the singleton supervisor")
	}
	// A lease with no gate would take the partition and then consume ungoverned —
	// the fail-open shape this whole change exists to remove, arrived at by a wiring
	// slip rather than a design one. Refuse to start instead: leadershipEnabled() is
	// an AND of the two, so without this the processor would quietly run as if no
	// lease had been configured at all.
	if rp.Lease != nil && rp.Gate == nil {
		return fmt.Errorf("event-processing: DETECT was given a partition lease but no TermGate, so its readers " +
			"would consume without checking ownership; set both or neither")
	}
	if !rp.leadershipEnabled() {
		if err := rp.buildTerm(ctx); err != nil {
			// No ExecuteStop follows a start that failed, so the term's worker is joined here.
			rp.stopRuleHealth(false, context.Background())
			return err
		}
		return nil
	}
	// Deliberately not "standing by": at replicas:1 this replica normally acquires within
	// milliseconds, and a log line claiming otherwise would send an operator looking for a
	// leader that is right here. acquireWithBackoff logs the actual standby state, once,
	// when the partition turns out to be held.
	log.Info().Str("partition", rp.partitionID()).
		Msg("DETECT leadership supervisor started; this replica is Ready and leads as soon as it holds the partition.")
	rp.supWG.Add(1)
	go func() {
		defer rp.supWG.Done()
		rp.runTerms()
	}()
	return nil
}

// buildTerm restores the engine from the last committed snapshot, replays the
// stream in order up to the head, then launches the live loop and the fact
// consumers. A store or replay error aborts the build (fail-closed) rather than
// silently starting from a stale or partial state and re-deriving false/missed
// detections.
//
// 🔴 IT RUNS ONCE PER LEADERSHIP TERM, NOT ONCE PER PROCESS, and everything it
// touches has to be re-entrant. resetForTerm below is that contract; read it before
// adding state to this type.
func (rp *ResolvedEventsProcessor) buildTerm(ctx context.Context) error {
	rp.resetForTerm()
	if err := rp.prepareGroupRules(ctx); err != nil {
		return err
	}
	// Before the replay, which can checkpoint and so publish detections that count as fires.
	if err := rp.startRuleHealth(); err != nil {
		return err
	}
	// Attach the durables for this term. Doing it here rather than at the END of the
	// previous term is what keeps a bind failure visible: see bindTermReaders.
	if rp.leadershipEnabled() && !(rp.ruleRouting != nil && !rp.supervised) {
		if err := rp.bindTermReaders(); err != nil {
			return fmt.Errorf("event-processing: could not bind DETECT durables for this leadership term: %w", err)
		}
	}
	if err := rp.restore(ctx); err != nil {
		return err
	}
	// 🔴 RECONCILE THE REGISTRY HERE, BEFORE CATCH-UP AND REPLAY, AND AGAIN AFTER.
	//
	// The registry is loaded once at process start, and a standby's rule consumer is
	// gated for the whole of its standby, so on a term after the first it is as stale
	// as the standby was long. restore builds the engine from it, and replay evaluates
	// against it — so without this the term's whole replay window would be judged by a
	// rule set that predates the term.
	//
	// It CANNOT run before restore (the engine is nil and this drives UpsertRule /
	// RemoveRule on it), and it must not be a swap of the registry POINTER: the
	// registry is shared with the publisher and with main's global, so a fresh one
	// would leave the publisher reading the old. reconcileRegistry is a diff in place,
	// which is why this is a REORDER rather than a reload.
	//
	// detectcore.Restore keys state by rule id regardless of which rules are in the
	// set, so restoring against a stale registry loses no state and this binds what it
	// missed. That makes the term's contract STRICTER than the process's used to be,
	// which explicitly accepted that a rule added mid-window missed its share of
	// replay.
	if rp.leadershipEnabled() {
		if err := rp.reconcileRegistry(ctx); err != nil {
			return err
		}
	}
	// Catch the MEMBERSHIP fact projections (roster, entity-deleted, published-rule) up to head FIRST,
	// before the views build and replay runs, so the absence gate reads CURRENT membership. A device
	// deleted / re-typed / superseded (or created) while this deployment was DOWN has its fact still
	// unconsumed; without draining it first, the gate reads a frozen projection during replay — it would
	// publish a false absence for a departed device, or drop a real one for a created-while-down device.
	// This persists the backlog to the projections without arming or signaling (the loop is not running);
	// startDeadmanGate + the reconciles below then see it, and the live consumers (launched after replay)
	// resume from the advanced durable position. NOTE it drains the entity-deleted stream (which also
	// purges attributes), so a deleted device's dynamic bound is current too; it does NOT drain the
	// attribute-SET stream, so a bound CHANGED (not purged) while down still replays against its pre-down
	// value — the accepted dynamic-threshold non-determinism documented at startAttributeView, unchanged.
	if rp.ruleRouting == nil {
		if err := rp.catchUpFactProjections(); err != nil {
			return err
		}
	}
	// Build the dynamic-threshold view BEFORE replay (ADR-051 slice 4c-3b-2): replayToHead re-feeds
	// events through applyResolved, which reads attrView to resolve a rule's dynamic bound. If the
	// view were built after replay, every replayed dynamic-threshold evaluation would see an empty
	// map and never match — worse than a miss: a Match=false on a dynamic Duration rule DELETES a
	// snapshot-restored hold and cancels its timer (engine.go), so an in-flight hold that should fire
	// AFTER the replay window would be destroyed. Building first avoids that.
	//
	// REPLAY IS NON-DETERMINISTIC FOR DYNAMIC THRESHOLDS, by accepted design. The view holds CURRENT
	// projection values (LoadAll), so a replayed evaluation resolves against the attribute's value NOW,
	// not its value when the event first processed — because attributes are external mutable state, not
	// part of the replayable event stream (embedding the resolved bound into the ResolvedEvent upstream
	// at resolution time is the known determinism fix, deferred). Consequences to be honest about:
	//   - a detection that fired at event time but was still buffered (unpublished) when the process
	//     crashed is SILENTLY LOST if the attribute changed across the crash, since replay now resolves
	//     the new value and does not re-fire;
	//   - conversely a detection that did NOT fire originally can be re-derived and PHANTOM-published at
	//     the old event time (downstream dedup keys on rule+series+kind+time, so it does not collapse);
	//   - the window is "small" only on the healthy path; under a checkpoint outage (broker/store down,
	//     which the loop is designed to ride out) it spans the whole outage.
	// This is device/rule-scoped divergence (unlike a watermark divergence, which corrupts every
	// tenant's windows), and it mirrors the dead-man armer's reconcile-from-current-projection stance.
	// See the checkpoint() re-derivability note, which is qualified for this reason.
	if err := rp.startAttributeView(ctx); err != nil {
		return err
	}
	// Build the dead-man armer and load its membership views BEFORE replay (ADR-051 slice 4c-2b; the
	// whole-Slice-4 hardening), symmetric with startAttributeView. The publish-time absence gate
	// (dropSupersededDetections → AbsenceLive) must be live DURING replay: a replayed watermark advance can
	// fire a stale heartbeat absence timer for a device deleted or superseded while the process was
	// down, and replay publishes its detections through checkpoint — so without the gate active here
	// that false absence escapes before the post-replay reconcile could sweep the timer. This only
	// loads the membership maps (no arming — arming needs the final post-replay engine, done in
	// reconcileDeadmanArming).
	if err := rp.startDeadmanGate(ctx); err != nil {
		return err
	}
	// Build the geofence projection BEFORE replay (ADR-078), for the same reason startAttributeView
	// runs here: replayToHead re-feeds events through applyResolved, which reads fenceView to
	// resolve the fence set each event was stamped with. Built after replay, every replayed
	// containment call would report an unresolvable fence set and be skipped — and a skipped sample
	// on a Duration rule leaves an in-flight hold intact rather than re-deriving it, so the replay
	// would not reproduce the state the pre-restart engine had.
	//
	// Unlike the attribute view, seeding this one is NOT a determinism compromise: the view is keyed
	// on the VERSION the event carries, so a replayed event resolves the fences that were live when
	// it happened or nothing at all — never today's fences under yesterday's stamp. The current-
	// version seed also hydrates the recent retained versions; older versions remain counted misses.
	if err := rp.startFenceView(ctx); err != nil {
		return err
	}
	if err := rp.replayToHead(); err != nil {
		return err
	}
	if rp.stale {
		// A stale refusal on replay's final checkpoint means another writer already owns a
		// higher checkpoint: fail startup rather than launch a pod whose DETECT loop is halted
		// but whose health endpoints read green (a silently-dead singleton). The leader keeps
		// consuming; this pod backs off and retries into a clean single-writer replay.
		return fmt.Errorf("event-processing: DETECT checkpoint is stale at startup for partition %q (another writer owns it); not starting", rp.partitionID())
	}
	rp.lastCheckpoint = rp.clock.Now()
	// Seed the idle-advance clock at startup so the first guard interval of live consumption
	// (which may still be draining a live backlog past the replay head) suppresses idle-advance
	// until the stream genuinely goes quiet.
	rp.lastLiveRead = rp.clock.Now()
	// Resolve the broker-backlog probe that gates idle-advance. A test may pre-set it; the
	// production reader (*messaging.NatsManager's durable reader) satisfies it. If idle-advance
	// is enabled but the reader cannot report the backlog, FAIL startup (fail-closed) rather than
	// silently disable absence-on-silence — the production reader always satisfies it, so this
	// only trips if a future change wraps the reader without forwarding Backlog.
	if rp.backlogProbe == nil {
		if cb, ok := rp.ResolvedEventsReader.(consumerBacklog); ok {
			rp.backlogProbe = cb
		} else if rp.cfg.IdleAdvanceGuard > 0 {
			return fmt.Errorf("event-processing: idle-advance is enabled but the resolved-events reader does not report Backlog; cannot gate absence-on-silence safely")
		}
	}
	// Refresh the dynamic-threshold view from the freshest projection now replay is done: the pre-
	// replay snapshot drove replay, but the live path should start from CURRENT values so a peer pod's
	// attribute committed during our replay (a rolling-update overlap) is not served stale for a full
	// window (see reconcileAttributeView). Runs on this startup goroutine, before the loop launches.
	if err := rp.reconcileAttributeView(ctx); err != nil {
		return err
	}
	// Reconcile the rule registry from the freshest rule projection now replay is done, BEFORE the
	// dead-man armer reconciles against it. The registry was loaded once at Initialize; across the
	// RDB/NATS start + the whole replay a peer pod (rolling-update overlap, pre-Slice-6 singleton) can
	// commit-and-ack a published-rule fact this pod never receives — leaving the registry blind to a
	// whole profile version. That is the SAME rolling-overlap staleness reconcileAttributeView closes
	// for attributes, but with a strictly worse blast radius here: the armer's Reconcile below resolves
	// absence rules through this registry, so a stale registry makes it sweep away restored dead-man
	// timers for the fleet (a version it can't see has no absence rules) AND live events for the new
	// version match no rules at all. Runs on this startup goroutine, before the loop launches.
	if err := rp.reconcileRegistry(ctx); err != nil {
		return err
	}
	// Forget keyed state of device incarnations the roster says have ended, BEFORE the dead-man
	// reconcile below (which re-arms a live device whose dead-man entry this may have dropped).
	if err := rp.reconcileDetectionState(ctx); err != nil {
		return err
	}
	// Arm the dead-man over the FINAL (post-replay) engine and reconcile it from the durable
	// read-models BEFORE any live consumption (ADR-051 slice 4c-2b-2b): the restored snapshot is
	// authoritative for FIRED state, the projections for MEMBERSHIP. The armer was already built for
	// the gate (startDeadmanGate); this binds it to the final engine and arms. It runs on this startup
	// goroutine (single-writer) so it never races the loop or the fact consumers launched below.
	if err := rp.reconcileDeadmanArming(ctx); err != nil {
		return err
	}
	// Re-seed the geofence projection from the freshest archive now replay is done — AFTER
	// reconcileRegistry, so a tenant whose fence rule only became visible in that reconcile (a
	// rolling-update overlap in which a peer acked its published-rule fact) is seeded too. Same
	// freshness the attribute view and the registry take, on this startup goroutine before the loop.
	if err := rp.reconcileFenceView(ctx); err != nil {
		return err
	}
	// The projection is fresh as of here, so start the periodic sweep's clock now rather than
	// letting a zero value fire one immediately on the first tick.
	rp.lastFenceReconcile = rp.clock.Now()
	// Group loops also launch periodic source repair. None may start until every
	// sibling has finished initializing its loop-owned views and term channels.
	if rp.ruleRouting == nil {
		rp.readerWG.Add(1)
		go rp.run()
	}
	// Launch the live rule-update consumer after the loop is running (so the ruleUpdates
	// channel has a receiver) and after replay is complete (so the startup rule set is
	// already in place). Both goroutines stop on procCancel and are joined by readerWG.
	if rp.RuleUpdatesReader != nil && rp.ruleRouting == nil {
		rp.readerWG.Add(1)
		go rp.runRuleConsumer()
	}
	// The roster and entity-deleted consumers maintain the dead-man read-models (ADR-051 slice
	// 4c-2b) and, after persisting, marshal each device's authoritative membership onto the single-
	// writer loop (armUpdates) so the armer arms/disarms it (slice 4c-2b-2b). They persist and ack
	// independently of the resolved stream (the roster projection's monotonic ordering resolves
	// cross-fact races, not the stream order), so they need no ordering against it; each stops on
	// procCancel and is joined by readerWG.
	if rp.RosterReader != nil && rp.ruleRouting == nil {
		rp.readerWG.Add(1)
		go rp.runRosterConsumer()
	}
	if rp.EntityDeletedReader != nil && rp.ruleRouting == nil {
		rp.readerWG.Add(1)
		go rp.runEntityDeletedConsumer()
	}
	// The device-attribute consumer maintains the dynamic-threshold projection (ADR-051 slice 4c-3),
	// persisting each fact before acking and then signaling the loop to re-read the device into the
	// live attrView (slice 4c-3b-2), so a rule's dynamic bound tracks the current value. It stops on
	// procCancel and is joined by readerWG.
	if rp.AttributeReader != nil && rp.ruleRouting == nil {
		rp.readerWG.Add(1)
		go rp.runAttributeConsumer()
	}
	// The geofence-set consumer keeps the containment projection live (ADR-078): a fence edit mints
	// a version and announces its MANIFEST, which this consumer resolves off-loop — fetching only
	// the geometry it does not already hold — and hands to the loop. It stops on procCancel and is
	// joined by readerWG.
	if rp.FenceSetReader != nil && rp.ruleRouting == nil {
		rp.readerWG.Add(1)
		go rp.runFenceSetConsumer()
	}
	return nil
}

// catchUpFactProjections drains the membership fact streams (roster, entity-deleted, published-rule) to
// head and persists each fact to its durable projection BEFORE the dead-man gate loads and replay runs.
// It closes the down-window staleness the publish-time absence gate (dropSupersededDetections) would otherwise
// hit: a device deleted / re-typed / superseded while THIS deployment was DOWN has its fact sitting
// unconsumed in the stream, so a projection loaded without draining it is frozen — the gate would then
// publish a false absence for a departed device (or drop a real one for a created-while-down device)
// during replay, before the post-replay reconcile could correct it. Draining here makes the projection
// current so startDeadmanGate's membership load and the post-replay reconciles reflect the down-window
// departures. It persists WITHOUT signaling the loop (handleXFact with signal=false; the loop is not
// running yet); the live consumers, launched after replay, resume from the advanced durable position for
// incremental updates. Runs on the startup goroutine, before startDeadmanGate + replay.
func (rp *ResolvedEventsProcessor) catchUpFactProjections() error {
	// Preserve legacy replay semantics. Group workers load the shared attribute
	// projection only after the singleton consumer has caught up, without signals.
	if rp.ruleRouting != nil && rp.AttributeReader != nil {
		if err := rp.drainFactToHead(rp.AttributeReader, "device-attribute",
			func(m messaging.Message) bool { return rp.handleAttributeProjection(m, false) }); err != nil {
			return err
		}
	}
	if rp.RosterReader != nil {
		if err := rp.drainFactToHead(rp.RosterReader, "device-roster",
			func(m messaging.Message) bool { return rp.handleRosterFact(m, false) }); err != nil {
			return err
		}
	}
	if rp.EntityDeletedReader != nil {
		if err := rp.drainFactToHead(rp.EntityDeletedReader, "entity-deleted",
			func(m messaging.Message) bool { return rp.handleEntityDeletedFact(m, false) }); err != nil {
			return err
		}
	}
	if rp.RuleUpdatesReader != nil {
		if err := rp.drainFactToHead(rp.RuleUpdatesReader, "published-rule",
			func(m messaging.Message) bool { return rp.handleRuleFact(m, false) }); err != nil {
			return err
		}
	}
	return nil
}

// drainFactToHead reads a durable fact reader forward until it is caught up to the broker's live tail,
// applying handle (persist-before-ack, no loop signal) to each message. Each outer pass probes the
// broker (Backlog): when NOTHING is undelivered AND nothing is in flight (pending==0 && ackPending==0)
// it is fully caught up. Otherwise it drains every currently-available message in a tight inner loop —
// undelivered ones (a Fetch pulls them) and any already in the local fetch buffer — bounding each read
// so it cannot block forever, then re-probes. It concludes early ONLY when a read yields nothing AND
// the last probe reported pending==0: the remaining backlog is then delivered-unacked, which is not
// redelivered here — a PEER's during a rolling-update overlap, OR (see the ackWait caveat below) this
// pod's OWN dead incarnation's. Either way it lands in the shared projection later (the peer persists
// it; a dead-incarnation fact redelivers after ackWait and the live consumer processes it).
//
// FAIL-CLOSED on trouble, matching the Backlog-probe error: a genuine read error, or a bounded read
// that yields nothing while the probe still reports UNDELIVERED work (pending>0) — a degraded broker
// that can answer ConsumerInfo but not serve a Fetch, a re-bind that outran the read budget — fails
// startup rather than proceed with a knowingly-stale gate.
//
// ackWait CAVEAT (residual, narrows toward zero at Slice-6): a restart WITHIN the durable's ackWait
// leaves this pod's previous incarnation's delivered-unacked facts (one mid-persist, or a whole
// prefetched batch) in ackPending, indistinguishable pre-Slice-6 from a live peer's — so those specific
// in-flight facts are NOT reflected in the projection this catch-up produces. They redeliver after
// ackWait and the live consumer applies them then, so the exposure is a false/dropped absence only for
// a device whose departure/creation fact was in flight at the exact moment of death, and only until the
// redelivery heals it. The Slice-6 singleton makes ackPending self-attributable and closes it.
//
// A reader that cannot report its backlog (the scaffold/test fake) is skipped — catch-up is a
// production durability concern and those paths wire no store to persist into anyway.
func (rp *ResolvedEventsProcessor) drainFactToHead(reader messaging.MessageReader, kind string, handle func(messaging.Message) bool) error {
	bl, ok := reader.(consumerBacklog)
	if !ok {
		return nil // reader cannot report backlog (scaffold/test): no durable projection to catch up
	}
	applied := 0
	// A group build must read once even if consumer accounting has not yet
	// observed newly published facts. Keep the unsharded startup path unchanged.
	initialRead := rp.ruleRouting != nil
	for {
		if rp.pctx().Err() != nil {
			return rp.pctx().Err() // shutdown during catch-up
		}
		pctx, cancel := context.WithTimeout(rp.pctx(), backlogProbeTimeout)
		pending, ackPending, err := bl.Backlog(pctx)
		cancel()
		if err != nil {
			return fmt.Errorf("catch-up backlog probe for %s facts: %w", kind, err)
		}
		if pending == 0 && ackPending == 0 && !initialRead {
			// Fully drained AND acked: nothing undelivered, nothing in our fetch buffer or in flight.
			log.Info().Str("kind", kind).Int("applied", applied).Msg("Caught up fact projection to head before replay.")
			return nil
		}
		// Work remains — undelivered messages, or ones already fetched into our local buffer. Drain
		// everything currently available in one inner pass (re-probing per message would cost an RPC
		// each), bounding each read so it cannot block forever.
		initialRead = false
		read := 0
		for {
			rctx, rcancel := context.WithTimeout(rp.pctx(), factCatchUpReadTimeout)
			msg, rerr := reader.ReadMessage(rctx)
			rcancel()
			if rerr != nil {
				if rp.pctx().Err() != nil {
					return rp.pctx().Err() // real shutdown, not the bounded read timeout
				}
				if !errors.Is(rerr, io.EOF) {
					// A genuine read error (not the bounded-read deadline): fail closed.
					return fmt.Errorf("catch-up read of %s facts: %w", kind, rerr)
				}
				break // bounded read yielded nothing available right now
			}
			if !handle(msg) {
				return rp.pctx().Err() // shutdown mid-persist
			}
			applied++
			read++
		}
		if read == 0 {
			// Nothing was available to read this pass. If the probe reported UNDELIVERED work we could
			// not fetch, the broker is degraded — fail closed rather than proceed stale. Otherwise the
			// only remaining backlog is delivered-unacked (a peer's, or our dead incarnation's within
			// ackWait); conclude caught up as far as this consumer can get.
			if pending > 0 {
				return fmt.Errorf("catch-up of %s facts stalled with %d undelivered pending (broker degraded)", kind, pending)
			}
			log.Info().Str("kind", kind).Int("applied", applied).
				Msg("Caught up fact projection to head before replay (remaining backlog is delivered-unacked; peer or in-flight).")
			return nil
		}
		// Made progress this pass; re-probe to catch anything that arrived or newly delivered.
	}
}

// startDeadmanGate builds the dead-man armer and loads its membership views from the durable roster +
// active-version projections BEFORE replay, so the publish-time absence gate (dropSupersededDetections →
// AbsenceLive) is live DURING replay (ADR-051 slice 4c-2b; the whole-Slice-4 hardening). It is a no-op
// unless BOTH read-model stores are wired (the scaffold/test path leaves the armer nil, and every
// arming and gate site guards on it). It does NOT arm any dead-man — arming needs the final post-replay
// engine and is done in reconcileDeadmanArming; this only populates the maps AbsenceLive reads. The
// armer is constructed over the current (restored) engine, which reconcileDeadmanArming rebinds to the
// final engine (BindEngine) in case replay reset it on a snapshot-ahead-of-head truncation.
func (rp *ResolvedEventsProcessor) startDeadmanGate(ctx context.Context) error {
	if rp.RosterStore == nil || rp.ProfileActiveStore == nil {
		return nil
	}
	rp.armer = runtime.NewDeadmanArmer(rp.registry, rp.engine)
	_, _, err := rp.loadMembership(ctx)
	return err
}

// reconcileDeadmanArming arms the dead-man over the FINAL (post-replay) engine and reconciles it from
// the durable roster + active-version projections (ADR-051 slice 4c-2b-2b). The armer itself was built
// pre-replay (startDeadmanGate) for the gate; here it is bound to the final engine (replay may have
// reset it on a snapshot-ahead-of-head truncation) and its arming is reconciled. It is a no-op unless
// the armer was built (both stores wired). Reconcile arms every still-rostered device under its active
// version — the engine's once-per-epoch SetExpected suppresses re-firing an already-fired dead-man —
// and sweeps engine dead-man AND heartbeat-armed absence timers whose membership is gone (a device
// deleted / a version superseded while down).
//
// It RELOADS the projections rather than reusing the gate's pre-replay load so a peer pod's roster or
// active-version fact committed DURING our replay (a rolling-update overlap) is armed from the freshest
// membership — the same freshness reconcileAttributeView / reconcileRegistry take.
//
// It deliberately does NOT force a checkpoint: the reconciled arming is fully re-derivable from the
// (durable) projections on every restart, and the once-fired latches live in the restored snapshot,
// so the output need not be persisted here. It becomes durable at the first natural checkpoint (a
// live event, or the idle-advance that fires a never-seen device's dead-man). This also sidesteps
// committing an equal-sequence snapshot against the monotonic Save guard.
func (rp *ResolvedEventsProcessor) reconcileDeadmanArming(ctx context.Context) error {
	// The armer is built (and non-nil) only when both stores are wired, so armer!=nil is the normal
	// gate; the store checks are a defensive backstop so this never derefs a nil store even if a future
	// wiring/test leaves the armer set without them.
	if rp.armer == nil || rp.RosterStore == nil || rp.ProfileActiveStore == nil {
		return nil
	}
	rp.armer.ResetMembership()
	rostered, profiles, err := rp.loadMembership(ctx)
	if err != nil {
		return err
	}
	rp.armer.BindEngine(rp.engine)
	rp.armer.ReconcileLoaded()
	log.Info().Int("rostered", rostered).Int("profiles", profiles).
		Msg("Reconciled DETECT dead-man arming from the roster + active-version projections.")
	return nil
}

// reconcileRegistry re-reads the whole durable rule projection and diff-applies it into the live
// registry + engine on the startup goroutine (single-writer), AFTER replay and BEFORE the dead-man
// armer reconciles. It closes the rolling-update overlap in which a peer pod acked a published-rule
// fact this pod never received (the fact readers are shared durables — exactly-once across pods — and
// the registry was loaded once at Initialize, so a fact in that window never reaches this registry).
// It uses the SAME projection + compile path as the boot load and the live consumer (StoreRuleSource
// → CompilePublishedRules), so a rule reconciled here is byte-identical to one that arrived live.
//
// The diff mirrors applyRuleUpdate: an unchanged id is left intact (preserving the running rule's
// snapshot-restored engine state), a changed body GCs the stale keyed state before re-installing (the
// reused-token reset-on-change), and an id the projection no longer holds is removed. The ADD /
// unchanged paths force no checkpoint: they are fully re-derivable — the reconcile re-runs from the
// durable projection on every restart (the same reasoning as reconcileAttributeView). The GC paths (a
// changed body, or a removal) are NOT self-re-derivable — a restart rebuilds the registry from the same
// projection, so the def then matches / the id is already gone and the branch no-ops while the old
// snapshot state would resurrect — so, exactly as applyRuleUpdate does on the live path, a GC here
// marks the loop dirty (below) to force the first natural checkpoint to persist the drop (finding E; the
// def-change-durability hardening, now closed on both paths). A rule ADDED here missed its share of the
// replay window (replay ran under the pre-reconcile registry), which is acceptable: it starts fresh from
// live consumption, the same current-value posture the attribute view accepts. No-op on the scaffold/
// test path (no RuleStore).
func (rp *ResolvedEventsProcessor) reconcileRegistry(ctx context.Context) error {
	if rp.RuleStore == nil {
		return nil
	}
	scoped, err := NewStoreRuleSource(rp.RuleStore).Load(ctx)
	if err != nil {
		return fmt.Errorf("reload rule projection for post-replay registry reconcile: %w", err)
	}
	scoped, err = rp.ownedRules(scoped)
	if err != nil {
		return err
	}
	fresh := make(map[string]struct{}, len(scoped))
	upserted, changed, removed := 0, 0, 0
	for i := range scoped {
		sr := scoped[i]
		if sr.Compiled == nil {
			continue
		}
		fresh[sr.Compiled.ID] = struct{}{}
		// A reused profile token can re-mint an existing id with a DIFFERENT body; GC the stale keyed
		// state before re-installing so a hold/accumulator is never grafted onto a rule that changed
		// meaning (the same comparison applyRuleUpdate makes on the live path).
		if old, ok := rp.registry.Lookup(sr.Compiled.ID); ok && sr.DiffersFrom(old) {
			rp.removeRuleState(sr.Compiled.ID)
			changed++
		}
		if rp.registry.Upsert(sr) {
			rp.installRule(sr)
			upserted++
		}
	}
	// Evict any rule the projection no longer holds (a teardown that acked on a peer pod during the
	// overlap). Snapshot the ids first so Remove does not mutate the map being ranged (registry.IDs).
	for _, id := range rp.registry.IDs() {
		if _, ok := fresh[id]; ok {
			continue
		}
		if rp.registry.Remove(id) {
			rp.removeRuleState(id)
			removed++
		}
	}
	if changed > 0 || removed > 0 {
		// A GC above dropped serializable keyed state that a restart would otherwise resurrect (the def
		// then matches / the id is gone, so the rebuild no-ops). Mark dirty so the first loop checkpoint
		// persists the drop — the same durability the live applyRuleUpdate GC gets. Safe here: this runs
		// pre-loop on the startup goroutine; the equal-seq/equal-watermark Save the ticker then issues is
		// accepted by the monotonic guard (it refuses only a backward move).
		rp.dirty = true
	}
	rp.metrics.setRulesActive(rp.registry.Count())
	log.Info().Int("upserted", upserted).Int("changed", changed).Int("removed", removed).Int("active", rp.registry.Count()).
		Msg("Reconciled DETECT rule registry from the durable rule projection (post-replay).")
	return nil
}

// startAttributeView builds the loop-owned dynamic-threshold view and reconciles it from the durable
// DeviceAttribute projection (ADR-051 slice 4c-3b-2), parallel to startDeadmanArmer. It is a no-op
// unless AttributeStore is wired (the scaffold/test path leaves attrView nil, and every read/recheck
// site guards on it). Like the armer's reconcile it does NOT force a checkpoint: the view is fully
// re-derivable from the (durable) projection on every restart, so nothing here need be persisted.
func (rp *ResolvedEventsProcessor) startAttributeView(ctx context.Context) error {
	if rp.AttributeStore == nil {
		return nil
	}
	rp.attrView = runtime.NewDeviceAttributeView()
	return rp.reconcileAttributeView(ctx)
}

// reconcileAttributeView (re)loads the whole device-attribute projection and rebuilds the view from
// it. It runs TWICE at startup: once before replay (startAttributeView, so replayed dynamic-threshold
// evaluations resolve against real values) and once AFTER replay (so the live path starts from the
// FRESHEST projection). The second read narrows the rolling-update window in which a peer pod could
// commit-and-ack an attribute AFTER this pod's pre-replay LoadAll — a fact that never redelivers here,
// so the pre-replay snapshot alone would serve a stale bound across the whole replay and beyond.
// No-op when the view is disabled (scaffold/test path).
func (rp *ResolvedEventsProcessor) reconcileAttributeView(ctx context.Context) error {
	if rp.attrView == nil {
		return nil
	}
	rows, err := rp.AttributeStore.LoadAll(ctx)
	if err != nil {
		return fmt.Errorf("load device-attribute projection for dynamic-threshold view: %w", err)
	}
	if rp.ruleRouting != nil {
		owned := make([]model.DeviceAttribute, 0, len(rows))
		for _, row := range rows {
			owner, err := rp.ruleWorker(row.Tenant)
			if err != nil {
				return err
			}
			if owner == rp {
				owned = append(owned, row)
			}
		}
		rows = owned
	}
	rp.attrView.Reconcile(toAttrEntries(rows))
	log.Info().Int("attributes", len(rows)).Msg("Reconciled DETECT dynamic-threshold view from the device-attribute projection.")
	return nil
}

// toAttrEntries maps the persistence rows to the view's model-free input shape. LoadAll/LoadDevice
// return only LIVE rows (tombstones excluded), so every entry is a value to weigh.
func toAttrEntries(rows []model.DeviceAttribute) []runtime.AttrEntry {
	out := make([]runtime.AttrEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, runtime.AttrEntry{Tenant: r.Tenant, DeviceToken: r.DeviceToken, Scope: r.Scope, Key: r.AttrKey, Value: r.Value})
	}
	return out
}

// startFenceView builds the loop-owned geofence projection and seeds it from device-management's
// frozen fence-set archive (ADR-078), parallel to startAttributeView. It is a no-op unless a fence
// source is wired (the scaffold/test path leaves fenceView nil, and every read/put site guards on
// it) — and leaving it nil there is the honest state, since a view that exists but holds nothing
// would answer "unresolvable" identically while looking configured.
//
// Like the armer's and the attribute view's reconciles it forces no checkpoint: the view is fully
// re-derivable from device-management's durable snapshots on every restart, so nothing here needs
// to be persisted.
func (rp *ResolvedEventsProcessor) startFenceView(ctx context.Context) error {
	if rp.FenceSets == nil {
		return nil
	}
	rp.fenceView = runtime.NewFenceSetView()
	return rp.reconcileFenceView(ctx)
}

// reconcileFenceView seeds (or re-seeds) each fence-rule tenant's CURRENT frozen fence set into
// the loop-owned projection, reading device-management's archive over the off-loop source.
//
// WHY IT EXISTS AT ALL: the projection is an in-memory cache, and the fact stream that feeds it
// live carries only changes from now on. A restarted engine with no reconcile therefore holds
// nothing until some human happens to edit a fence — every containment call in between is a
// counted eval error, i.e. every geofence rule in the instance is silently non-functional for an
// unbounded stretch after a rollout. That is the gap this closes, and it is the reason a live feed
// alone was never sufficient.
//
// The current version anchors a bounded backfill of the preceding versions, matching the live
// view's retention bound. Versions are minted consecutively by device-management. This restores
// recent history before replay without waiting for another fact or a preview. It does not warm
// the entire archive: older or unavailable versions remain counted misses, never today's geometry
// under a historical stamp. All reads happen during startup, before the single-writer loop.
//
// It runs TWICE at startup, before and after replay, for the same reason reconcileAttributeView
// does: the pre-replay seed makes replayed containment evaluable, and the post-replay one picks up
// a peer pod's fence edit committed during our replay (a rolling-update overlap) and any tenant
// the post-replay registry reconcile has only just revealed to have a fence rule.
//
// A per-tenant read failure is logged and skipped rather than failing startup. Refusing to start
// on it would be the wrong trade: the fence sets are one input to one rule kind, and a
// device-management blip would otherwise take the whole DETECT engine down for every tenant and
// every rule. A skipped tenant's containment reports its miss loudly, which is the same fail-safe
// posture as any other unresolvable version.
func (rp *ResolvedEventsProcessor) reconcileFenceView(ctx context.Context) error {
	if rp.fenceView == nil {
		return nil
	}
	tenants := rp.registry.TenantsWithFenceRules()
	seeded := 0
	for _, tenant := range tenants {
		if err := rp.ownsRuleTenant(tenant); err != nil {
			return err
		}
		set, err := rp.FenceSets.CurrentFenceSet(ctx, tenant)
		if err != nil {
			log.Error().Err(err).Str("tenant", tenant).
				Msg("Unable to seed the DETECT geofence projection for a tenant; its containment calls report unresolvable until a fence edit.")
			continue
		}
		if set == nil {
			continue
		}
		rp.fenceView.Put(tenant, set)
		rp.hydrateRetainedFenceSets(ctx, tenant, set.Version())
		seeded++
	}
	log.Info().Int("tenants", len(tenants)).Int("seeded", seeded).
		Msg("Reconciled the DETECT geofence projection from device-management's frozen fence sets.")
	return nil
}

// hydrateRetainedFenceSets warms only the recent retention window. A failed read leaves that
// version unknown but must not prevent independent versions from being hydrated. Repeat startup
// reconciliation skips held versions, and cancellation stops further archive calls.
func (rp *ResolvedEventsProcessor) hydrateRetainedFenceSets(ctx context.Context, tenant string, current int32) {
	if rp.VersionedFenceSets == nil {
		return
	}
	for offset := int32(1); offset < int32(runtime.MaxRetainedFenceSetVersions) && offset < current; offset++ {
		if ctx.Err() != nil {
			return
		}
		version := current - offset
		if rp.fenceView.For(tenant, version) != nil {
			continue
		}
		set, err := rp.VersionedFenceSets.FenceSetAt(ctx, tenant, version)
		if err != nil || set == nil || set.Version() != version {
			log.Error().Err(err).Str("tenant", tenant).Int32("version", version).
				Msg("Unable to hydrate a retained DETECT fence-set version; containment remains unresolvable.")
			continue
		}
		rp.fenceView.Put(tenant, set)
	}
}

// applyFenceSet installs one tenant's FROZEN fence set in the loop-owned projection, on the
// single-writer loop. It mutates only the in-memory view — never engine state or the checkpoint
// sequence (the view is re-derived from device-management's durable snapshots on restart, never
// snapshotted here) — so it needs no checkpoint of its own.
func (rp *ResolvedEventsProcessor) applyFenceSet(fu fenceUpdate) {
	if err := rp.ownsRuleTenant(fu.tenant); err != nil {
		rp.refuseRulePlacement(err)
		return
	}
	if rp.fenceView == nil {
		return
	}
	rp.fenceView.Put(fu.tenant, fu.set)
}

// newDetector builds an empty live engine split cfg.Shards ways. One shard (or none configured)
// is the plain single *Engine, not a one-shard wrapper, so the default runs exactly the code it
// ran before sharding existed.
func (rp *ResolvedEventsProcessor) newDetector() detectcore.Detector {
	rp.metrics.recordShards(max(rp.cfg.Shards, 1))
	rp.applied = rp.newAppliedGuard()
	rp.newWindows()
	if rp.cfg.Shards <= 1 {
		return detectcore.NewEngine(rp.registry.Cores(), rp.cfg.Lateness)
	}
	return rp.observed(detectcore.NewConcurrentSharded(rp.cfg.Shards, rp.registry.Cores(), rp.cfg.Lateness, rp.shardQueueDepth()))
}

// restoreDetector rebuilds the live engine from a committed snapshot at the CONFIGURED shard
// count, whatever count wrote it: the snapshot is the same bytes for every K, so a restart is
// the whole of what changing K takes.
func (rp *ResolvedEventsProcessor) restoreDetector(payload []byte) (detectcore.Detector, error) {
	rp.metrics.recordShards(max(rp.cfg.Shards, 1))
	rp.applied = rp.newAppliedGuard() // primed by replayToHead
	if rp.cfg.Shards <= 1 {
		return detectcore.Restore(rp.registry.Cores(), rp.cfg.Lateness, payload)
	}
	c, err := detectcore.RestoreConcurrentSharded(rp.cfg.Shards, rp.registry.Cores(), rp.cfg.Lateness, payload, rp.shardQueueDepth())
	if err != nil {
		return nil, err
	}
	return rp.observed(c), nil
}

// restore loads the durable checkpoint and rebuilds the engine from it, or builds a
// fresh empty engine when none exists (a new Instance). It runs before any loop, so
// it needs no synchronization.
func (rp *ResolvedEventsProcessor) restore(ctx context.Context) error {
	rp.closeDetector() // the previous term's engine, if it had shard goroutines
	start := rp.clock.Now()
	snap, ok, err := rp.Store.Load(ctx, rp.partitionID())
	if err != nil {
		return fmt.Errorf("load snapshot for partition %q: %w", rp.partitionID(), err)
	}
	if !ok {
		rp.engine = rp.newDetector()
		rp.restoredSeq = 0
		rp.restoredWatermark = time.Time{}
		rp.committedSeq = 0
		rp.metrics.recordRestore(0, 0)
		log.Info().Str("partition", rp.partitionID()).Msg("No prior DETECT snapshot; starting from empty engine.")
		return nil
	}
	if err := rp.admitGroupSnapshot(snap.Payload); err != nil {
		return fmt.Errorf("DETECT snapshot placement for partition %q: %w", rp.partitionID(), err)
	}
	payload, err := rp.adoptStoredFallFloors(ctx, snap)
	if err != nil {
		return fmt.Errorf("fold the stored fall floors into the snapshot for partition %q: %w", rp.partitionID(), err)
	}
	payload, err = detectcore.UndateAbsences(rp.registry.Cores(), payload)
	if err != nil {
		return fmt.Errorf("mark the undated absences in the snapshot for partition %q: %w", rp.partitionID(), err)
	}
	engine, err := rp.restoreDetector(payload)
	if err != nil {
		return fmt.Errorf("restore engine from snapshot for partition %q: %w", rp.partitionID(), err)
	}
	rp.engine = engine
	rp.newWindows()
	if err := rp.windows.Restore(payload); err != nil {
		// Detection goes on: the windows fill again from the readings to come.
		log.Error().Err(err).Str("partition", rp.partitionID()).
			Msg("The windows of calculated metrics in the snapshot could not be read; they start again empty.")
		rp.newWindows()
	}
	// Take both axes from the ROW rather than the restored engine: the compare-and-swap
	// must use what was actually read from the table, including database timestamp precision.
	rp.restoredSeq = snap.StreamSeq
	rp.restoredWatermark = snap.Watermark
	rp.committedSeq = uint64(snap.StreamSeq)
	rp.metrics.recordRestore(rp.clock.Now().Sub(start).Seconds(), uint64(snap.StreamSeq))
	log.Info().Str("partition", rp.partitionID()).Uint64("lastSeq", engine.LastSeq()).
		Time("watermark", engine.Watermark()).Msg("Restored DETECT engine from snapshot.")
	if v := engine.RestoredFrontier(); v < detectcore.FrontierVersion {
		// Written before the frontier was clamped to broker append time: a device clock that ran ahead may have
		// carried it up to the resolver's future-skew bound past real time. It only moves forward, so it
		// corrects itself once real time catches up; say so rather than leave an early absence unexplained.
		log.Warn().Str("partition", rp.partitionID()).Int("frontierVersion", v).Int("current", detectcore.FrontierVersion).
			Msg("Restored a DETECT snapshot whose watermark predates the append-time clamp; it may run ahead of real time until time catches up.")
	}
	return nil
}

// replayToHead reads the stream in order from the restored sequence up to the head
// captured at open, feeding the engine so its state reflects every event through the
// head BEFORE live consumption begins. It checkpoints periodically so a crash mid-
// replay resumes further along. If the stream head is behind the snapshot (a
// re-created/truncated stream vs. a stale snapshot — an operator error pre-GA), it
// resets the engine to empty rather than replaying against sequences the stream no
// longer holds.
func (rp *ResolvedEventsProcessor) replayToHead() error {
	rp.replaying = true
	defer func() {
		// Concurrent shards may still hold detections after a failed checkpoint.
		// Capture their replay mode before returning to live consumption.
		rp.syncDetector()
		rp.replaying = false
	}()
	// The duplicate guard first: it reads the stream before LastSeq, and the replay reader below
	// is the last one opened (a snapshot ahead of the stream head primes nothing; the reset below
	// replaces the guard with the engine).
	if err := rp.primeApplied(); err != nil {
		return err
	}
	startSeq := rp.engine.LastSeq() + 1
	reader, head, err := rp.openReplay(startSeq)
	if err != nil {
		return fmt.Errorf("open replay reader from seq %d: %w", startSeq, err)
	}
	defer func() { _ = reader.Close() }()

	if head < rp.engine.LastSeq() {
		log.Warn().Uint64("snapshotSeq", rp.engine.LastSeq()).Uint64("streamHead", head).
			Msg("Snapshot is ahead of the stream head (re-created/truncated stream); resetting DETECT engine to empty.")
		// 🔴 THE OWNERSHIP CHECK COMES BEFORE THE DESTRUCTIVE WRITE, and this is the one
		// place in the term BUILD that writes at all. Everything else the build does reads:
		// restore, catch-up, the view builds. This deletes the partition's checkpoint, and
		// the build is long enough (a restore, three view builds and a whole replay) that a
		// lease can be lost inside it — so the replica issuing the delete may no longer own
		// what it is deleting. checkpoint() makes the same check for the same reason.
		if rp.leadershipEnabled() && !rp.heldNow() {
			return fmt.Errorf("refusing to reset the DETECT snapshot for partition %q: this "+
				"replica lost the partition during its term build, and the successor is "+
				"leading from that checkpoint", rp.partitionID())
		}
		observed := rp.restoredSeq
		observedWatermark := rp.restoredWatermark
		rp.closeDetector()
		rp.engine = rp.newDetector()
		rp.dirty = false
		rp.committedSeq = 0
		// Clear the stale row (the deliberate backward move Save's monotonic guard
		// refuses); live consumption then writes a fresh checkpoint from sequence 1. The
		// sequence and watermark are from the row we RESTORED, captured before replacing
		// the engine — the store refuses the delete if the row has moved since (see Reset), which
		// is what stops a replica that lost its term mid-build from clearing the checkpoint
		// its successor is already committing to.
		if err := rp.Store.Reset(rp.pctx(), rp.partitionID(), observed, observedWatermark); err != nil {
			return fmt.Errorf("reset stale snapshot for partition %q: %w", rp.partitionID(), err)
		}
		// The durable was created at the stale row's sequence plus one, past everything the new
		// stream holds, so it would deliver nothing until the stream's head caught up with it
		// (and report nothing pending meanwhile). Put it back at the start the cleared row implies.
		if rr, ok := rp.ResolvedEventsReader.(messaging.AckFloorRecreator); ok {
			if err := rr.RecreateAtFloor(); err != nil {
				return fmt.Errorf("recreate the resolved-events durable after resetting the snapshot: %w", err)
			}
		}
		return nil
	}

	// 🔴 REPLAY IS TWO THINGS, AND ONLY THE FIRST IS A RE-DERIVATION. The part of the window
	// the durable already handed out was applied by an earlier term, which may have drained and
	// even delivered its detections before it died: those are re-derived output, marked
	// Replayed, and REACT sends them without charging its command guards (the idempotency token
	// collapses a second delivery). The part past it is a backlog that arrived while nobody was
	// consuming: no engine has ever seen it, so its detections are fresh triggers and must be
	// governed like live ones. Marking the whole window Replayed let a backlog of any size
	// actuate past the tenant's command ceiling and the loop guard.
	//
	// The boundary errs toward governing. A replay reads by sequence and moves no durable, so
	// a term that died part-way through its OWN replay leaves the next one charging that
	// stretch again (its commands collapse downstream on their tokens; only the allowance is
	// spent twice). The other way, messages the broker handed to the dead term that it never
	// applied count as delivered, and are sent uncharged. That is not one fetch: the delivered
	// sequence covers the batch in hand, the reader's fetch-ahead and a pull whose reply was
	// lost, so it can run about two batches past what was applied.
	delivered, err := rp.deliveredThrough()
	if err != nil {
		return fmt.Errorf("read how far the resolved-events durable has delivered before replay: %w", err)
	}
	// A term can reset the snapshot and then fail to delete the old durable. On
	// rebind JetStream still reports its start minus one, beyond the new head.
	// Repair it before replay so fresh events also face the usual command limits.
	if delivered > head {
		if rp.leadershipEnabled() && !rp.heldNow() {
			return errors.New("refusing to recreate the resolved-events durable: partition ownership lost")
		}
		rr, ok := rp.ResolvedEventsReader.(messaging.AckFloorRecreator)
		if !ok {
			return fmt.Errorf("cannot recreate the resolved-events durable ahead of stream head %d", head)
		}
		if err := rr.RecreateAtFloor(); err != nil {
			return fmt.Errorf("recreate the resolved-events durable ahead of stream head %d: %w", head, err)
		}
		delivered = rp.committedSeq
	}
	replayed := 0
	for {
		msg, err := reader.Read(rp.pctx())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("replay read: %w", err)
		}
		if rp.replaying && msg.StreamSeq > delivered {
			// The first message no earlier term was given. A concurrent engine stamps on
			// collection, so take in everything the re-derived part made before the stamp flips.
			rp.syncDetector()
			rp.replaying = false
		}
		// A replay read acknowledges nothing (it is a read by sequence), so nothing is
		// buffered for the durable here — only the engine is advanced.
		if rp.applyResolved(msg) {
			replayed += rp.appliedEvents
		}
		if err := rp.awaitComputed(); err != nil {
			return fmt.Errorf("replay: %w", err)
		}
		if replayed >= rp.cfg.CheckpointEvents && rp.clock.Now().Sub(rp.lastCheckpoint) >= rp.checkpointMinSpacing() {
			rp.checkpoint(rp.pctx())
			replayed = 0
		}
	}
	rp.checkpoint(rp.pctx()) // commit the final replay position
	if head >= startSeq {
		log.Info().Uint64("fromSeq", startSeq).Uint64("toHead", head).Uint64("lastSeq", rp.engine.LastSeq()).
			Msg("Replayed DETECT engine to stream head; starting live consumption.")
	}
	return nil
}

// run is the single-writer live loop. It selects over the read pump, a checkpoint-
// interval ticker (so a quiet stream still commits and releases buffered acks), and
// shutdown. On a NORMAL exit it flushes a final checkpoint; message processing and
// checkpointing never overlap — both run here.
func (rp *ResolvedEventsProcessor) run() {
	defer rp.readerWG.Done()

	items := make(chan readItem)
	pumpDone := make(chan struct{})
	go rp.readPump(items, pumpDone)
	// Always cancel and join the pump on the way out (including a panic unwind).
	defer func() { rp.pcancel(); <-pumpDone }()

	rp.metrics.setTickInterval(rp.cfg.TickInterval)
	ticker := time.NewTicker(rp.cfg.TickInterval)
	defer ticker.Stop()

	rp.phases.start(rp.metrics)
	defer rp.phases.stop()

	for {
		// While parked on an uncommitted idle advance, STOP receiving live messages by disabling
		// the items case (a nil channel blocks forever in select). Applying a live event against
		// the uncommitted inflated frontier would diverge on replay — and receive-and-skip would
		// be worse: a skipped, unacked message redelivers only at AckWait, by which time fresh
		// traffic has advanced the engine past its sequence, so it is then guard-dropped as a
		// duplicate AND acked — silently lost. Not receiving instead makes the pump HOLD the next
		// message in delivery order; the ticker retries the commit and, once it succeeds and
		// clears the park, the held message is delivered and applied in order, nothing skipped.
		//
		// The same park serves a sequence gap the loop could not read (gapHeld): the message in
		// hand is applied only after the range before it, so nothing later may be received. And it
		// serves calculated values that cannot be written, until the tick has written some.
		liveItems := items
		if rp.idleUncommitted || rp.gapHeld != nil || rp.computedFull() {
			liveItems = nil
		}
		// Stamp progress at the top of EVERY pass. The select below wakes at least once per tick,
		// so an idle loop still stamps once a tick, and a loop hung inside any case never gets
		// back here: its heartbeat goes stale while every gauge sampled on the loop freezes.
		rp.metrics.recordLoopHeartbeat(rp.clock.Now())
		if liveItems == nil {
			rp.phases.enter(phaseParked)
		} else {
			rp.phases.enter(phaseWait)
		}
		select {
		case <-rp.pctx().Done():
			rp.phases.enter(phaseControl)
			rp.finalCheckpoint()
			return
		case upd := <-rp.ruleUpdates:
			rp.phases.enter(phaseControl)
			// Rule-set mutation on the single writer: a plain add/replace changes only which rules
			// run, not the engine's serializable state (the rule set is not in the snapshot — it is
			// rebuilt from the durable rule projection on restart), so it needs no checkpoint of its
			// own. The ONE exception is a RemoveRule (a reused-id def change, or a removal): it GCs
			// serializable keyed state, so applyRuleUpdate marks the loop dirty in that case to force
			// a checkpoint (otherwise a restart would replay the GC'd state back to life).
			rp.applyRuleUpdate(upd)
		case au := <-rp.armUpdates:
			rp.phases.enter(phaseControl)
			// Device membership recheck on the single writer: re-read the authoritative roster
			// projection and arm/disarm. Like a rule update it mutates engine timer state but not the
			// checkpoint sequence; it is made durable by the next checkpoint (or re-derived by
			// reconcile on restart), so it needs no checkpoint of its own. A nil armUpdates channel
			// (scaffold path) never selects here.
			rp.applyArmRecheck(au)
		case sd := <-rp.seriesDrops:
			rp.phases.enter(phaseControl)
			rp.applySeriesDrop(sd)
		case at := <-rp.attrUpdates:
			rp.phases.enter(phaseControl)
			// Dynamic-threshold recheck on the single writer: re-read the authoritative attribute
			// projection for the device and replace its view entry (applyAttrRecheck). It mutates only
			// the in-memory view — NOT engine state or the checkpoint sequence (the view is re-derived
			// from the durable projection on restart, never snapshotted) — so it needs no checkpoint.
			rp.applyAttrRecheck(at)
		case fu := <-rp.fenceUpdates:
			rp.phases.enter(phaseControl)
			// A newly-minted FROZEN fence set on the single writer: file it under its version in the
			// containment projection (ADR-078). Like the rechecks above it mutates only an in-memory
			// view — never engine state or the checkpoint sequence — so it needs no checkpoint; the
			// view is re-derived from device-management's durable snapshots on restart. A nil
			// fenceUpdates channel (scaffold path) never selects here.
			rp.applyFenceSet(fu)
		case tp := <-rp.tenantPurges:
			rp.phases.enter(phaseControl)
			// ADR-077 tenant eviction on the single writer. Unlike every other case here it
			// answers, and unlike every other case it FORCES a checkpoint: the eviction is not
			// re-derivable from a replay (replay re-feeds the tenant's events into a rule set
			// that a restart would rebuild from the durable projection), so a crash before the
			// next scheduled checkpoint would resurrect exactly what was just erased — and the
			// caller would already have been told it was gone.
			//
			// It stays serviceable while idleUncommitted parks liveItems, which is deliberate:
			// an erasure must not be blocked behind an idle-advance commit that is retrying.
			tp.reply <- rp.applyTenantPurge(tp.tenant)
		case item := <-liveItems:
			rp.phases.enter(phaseDecode)
			// Stamp the read time on ANY pump delivery — a message or a read error. For a
			// message it means the reader had work; for an error it is the fail-safe posture:
			// an error (outage / re-bind) is no evidence of an empty tail, so treat it as
			// activity and let the backlog gate — not this timer — decide caught-up. Either
			// way idle-advance holds off until the loop has been quiet for the full guard.
			rp.lastLiveRead = rp.clock.Now()
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					log.Info().Msg("Detected EOF on resolved events stream")
					rp.finalCheckpoint()
					return
				}
				rp.ResolvedEventsReader.HandleResponse(item.err)
				continue
			}
			rp.handle(item.msg)
			// Flush by buffered-ack count (bounds in-flight acks regardless of whether
			// messages advanced the engine, were duplicates, or were poison).
			if rp.checkpointDue() {
				rp.checkpoint(rp.pctx())
			}
			if rp.computedFull() {
				rp.flushDetections(rp.pctx())
			}
		case <-ticker.C:
			if err := rp.checkRulePlacement(); err != nil {
				rp.refuseRulePlacement(err)
				return
			}
			tickStarted := time.Now()
			rp.phases.enter(phaseControl)
			rp.phases.flush()
			// Read the clock through cfg.Clock (not the ticker's wall-clock value) so every
			// time comparison in the loop — the guard, the interval, the idle-advance target —
			// shares one injectable clock; a ManualClock test then drives the loop coherently.
			now := rp.clock.Now()
			// A gap the loop could not read is retried before anything else the tick does:
			// idle-advance below stays off until it has been (it checks gapHeld).
			rp.retryGapFill()
			rp.phases.enter(phaseControl) // retryGapFill leaves the stopwatch in whatever phase the retried message ended in
			// Fire silent-series timers off the wall clock when the stream is caught up, then
			// checkpoint. idleAdvance itself commits (and delivers) whenever it moved state, so
			// the interval checkpoint below only handles the case idle-advance did not: buffered
			// acks/detections from live messages, or a suppressed (not-caught-up) advance.
			rp.sampleShardLoad() // before idleAdvance: its emptiness check waits for the queues to drain
			rp.idleAdvance(rp.pctx(), now)
			// A control-plane disarm queues its Resolved in the engine and dirties nothing; drain it
			// here so the gate below sees it and a quiet stream still delivers the clear. For a
			// concurrent engine the same call takes in what its shards have finished (drainDetections
			// collects without waiting), so the checks below and the early flush see that too.
			if !rp.stale {
				rp.drainControlPlane()
			}
			// 🔴 THE TICK'S PASS IS ONLY AS GOOD AS ITS CHECKPOINT. The interval checkpoint is the
			// one piece of the arm's work that can fail, and a tick filed complete over a
			// checkpoint that did not commit would keep detect_tick's last-success stamp fresh
			// through a database outage -- the series would read "working" while nothing became
			// durable. A deferred retry (snapshot backoff) is the same: the work is still undone.
			var tickErr error
			if (rp.dirty || len(rp.pendingAcks) > 0 || len(rp.pendingDets) > 0) && now.Sub(rp.lastCheckpoint) >= rp.cfg.CheckpointInterval {
				if !rp.checkpoint(rp.pctx()) {
					tickErr = errTickCheckpointNotCommitted
				}
			} else {
				// Not a checkpoint tick: deliver what has fired and replays identically, so such a
				// detection waits one tick for the broker and not up to a whole checkpoint interval.
				// The result is discarded on purpose: a failed flush leaves the buffer as it was,
				// is counted by detect_derived_publish_failures_total, and is retried and reported
				// by the next checkpoint.
				rp.flushDetections(rp.pctx())
			}
			// Per-tenant state-budget accounting (ADR-023 amendment, slice 6c), sampled on the ticker
			// on its own cadence — NOT from checkpoint(), whose every call site is activity-gated
			// (dirty / buffered acks / idle-advance-moved-state). A plain rule upsert changes the rule
			// count but dirties nothing and buffers nothing, so on a quiet stream a rule-budget breach
			// would never be measured or logged if this rode checkpoint(). It is a governance read on
			// the single-writer loop; gating to the checkpoint interval bounds its O(state) cost.
			if now.Sub(rp.lastBudgetSample) >= rp.cfg.CheckpointInterval {
				rp.recordStateBudget()
				rp.lastBudgetSample = now
			}
			// Consumer-lag gauge (slice 8), sampled on the ticker at the checkpoint cadence off the
			// same broker Backlog probe idle-advance uses. It is the operations board's primary
			// falling-behind signal, so it must keep refreshing on a quiet-but-backlogged stream —
			// hence its own timer, not a ride on the activity-gated checkpoint().
			if now.Sub(rp.lastLagSample) >= rp.cfg.CheckpointInterval {
				rp.sampleConsumerLag(rp.pctx())
				rp.lastLagSample = now
			}
			// Retry any recheck a transient store error deferred (bounded, idempotent) — dynamic-threshold
			// attribute rechecks and dead-man arming rechecks alike. Both share ONE per-tick wall-clock
			// budget so that even a black-holed DB (every read burning loopReadTimeout) cannot stall the
			// single-writer loop for cap×timeout: whatever does not fit carries to the next tick.
			recheckDeadline := now.Add(loopRecheckBudget)
			rp.retryAttrRechecks(recheckDeadline)
			rp.retryArmRechecks(recheckDeadline)
			// Periodically re-seed the geofence projection from device-management's archive, so a
			// LOST fence-set publish heals on its own rather than leaving the tenant's containment
			// unresolvable until the next restart (see fenceReconcileInterval). Unlike the rechecks
			// above this takes no share of the loop's read budget, because it does no reading here:
			// it only snapshots the tenant list off the loop-owned registry and hands it to a
			// goroutine.
			if now.Sub(rp.lastFenceReconcile) >= fenceReconcileInterval {
				rp.startFenceReconcile()
				rp.lastFenceReconcile = now
			}
			// Periodically compare the rule, active-version, roster and attribute projections
			// with device-management, so a LOST rule, device or attribute fact is repaired rather
			// than lasting until the next change (see factReconcileInterval). Like the fence sweep
			// it does no reading here; the first tick of a term always sweeps (lastFactReconcile
			// starts zero).
			if now.Sub(rp.lastFactReconcile) >= factReconcileInterval {
				rp.startFactReconcile()
				rp.lastFactReconcile = now
			}
			rp.metrics.recordTickPass(rp.pctx(), tickErr, tickStarted)
		}
	}
}

// readPump repeatedly reads one message and hands it (or the error) to the loop. It
// selects on ctx.Done when sending so a shutdown mid-read never deadlocks against a
// loop that has already stopped receiving.
func (rp *ResolvedEventsProcessor) readPump(items chan<- readItem, done chan<- struct{}) {
	defer close(done)
	pacer := rp.pacerFor("resolved events")
	for {
		msg, err := rp.ResolvedEventsReader.ReadMessage(rp.pctx())
		select {
		case items <- readItem{msg: msg, err: err}:
		case <-rp.pctx().Done():
			return
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			// The error has already gone to the loop, which logs it via HandleResponse.
			// Pacing here spaces the retries out AND ends the pump once the failures
			// stop looking transient: a bad subscription the reader's own self-heal
			// does not cover used to spin here for as long as the pod lived, with the
			// loop dutifully logging every one of them.
			if pacer.PauseAfterError(rp.pctx(), err) {
				return
			}
			continue
		}
		pacer.Succeeded()
	}
}

// handle processes one LIVE message: first make sure the engine has seen every stream
// sequence before it (fillGap), then buffer it for a post-checkpoint ack and feed it to the
// engine (or drop it if unprocessable). A duplicate (at or below LastSeq) changes nothing; it
// was applied or recorded as handled already, because the gap check ahead of this point reads
// any range the engine skipped. Poison with a stream sequence records that sequence via
// Engine.Skip and marks the loop dirty, without applying any state. Every buffered message,
// either kind, is acked at the next checkpoint.
func (rp *ResolvedEventsProcessor) handle(msg messaging.Message) {
	// THE ENGINE'S SEQUENCE NEVER PASSES A MESSAGE IT HAS NOT SEEN, and this is the only place
	// that is enforced for live traffic, so it comes before the decode, the duplicate guard in
	// applyResolved and anything that judges the message itself. Without it a delivery lost
	// on the way (see live_gap.go) is redelivered later at a sequence the guard has already
	// moved past, dropped as a duplicate, and acked. With no gap this is one comparison.
	if msg.StreamSeq > rp.engine.LastSeq()+1 && !rp.fillGap(msg) {
		return // parked on msg: it is applied, in order, once the gap has been read
	}
	rp.pendingAcks = append(rp.pendingAcks, msg)
	rp.applyResolved(msg)
	rp.pendingEvents += rp.appliedEvents
}

const (
	checkpointDutyFactor         = 4
	ackPendingCheckpointOverride = messaging.ReaderMaxAckPending / 2
)

// checkpointMinSpacing bounds snapshot work relative to consumption time while
// preserving the configured maximum interval between checkpoints.
func (rp *ResolvedEventsProcessor) checkpointMinSpacing() time.Duration {
	return min(checkpointDutyFactor*rp.lastCheckpointCost, rp.cfg.CheckpointInterval)
}

// checkpointCountReached is whether enough has been applied since the last checkpoint:
// CheckpointEvents messages (which bounds the broker's ack-pending) or that many events
// (which bounds the replay), or buffered acks at the override that releases them before the
// consumer exhausts its limit. It is the trigger without the cost spacing.
func (rp *ResolvedEventsProcessor) checkpointCountReached() bool {
	return len(rp.pendingAcks) >= ackPendingCheckpointOverride ||
		len(rp.pendingAcks) >= rp.cfg.CheckpointEvents || rp.pendingEvents >= rp.cfg.CheckpointEvents
}

// checkpointDue gates count-triggered commits by snapshot cost, with an override
// that releases buffered acknowledgements before the consumer exhausts its limit.
func (rp *ResolvedEventsProcessor) checkpointDue() bool {
	return len(rp.pendingAcks) >= ackPendingCheckpointOverride ||
		(rp.checkpointCountReached() && rp.clock.Now().Sub(rp.lastCheckpoint) >= rp.checkpointMinSpacing())
}

// applyResolved parses a resolved-event message, fans it out across the applicable rules
// (metric-scoped feed, runtime.Plan), and feeds the resulting per-rule events to the engine
// as ONE message-sequenced batch. It returns true iff the message advanced the engine. A
// message with no stream sequence (StreamSeq==0), no parseable tenant, or an unparseable
// payload is unprocessable and dropped — redelivery/replay cannot make it processable — and,
// when it has a sequence, that sequence is recorded as handled (Engine.Skip). A
// redelivered/replayed message at or below the engine's sequence is skipped before fan-out
// (the engine's message-level guard would drop it anyway; skipping early avoids the wasted
// predicate evaluations) — still acked upstream, but not counted or marked dirty.
func (rp *ResolvedEventsProcessor) applyResolved(msg messaging.Message) bool {
	if !msg.IsEnvelope() {
		traced, _, span := msg.Process(rp.pctx(), "resolved-events.processing")
		msg = traced
		if span != nil {
			defer span.End()
		}
	}
	rp.appliedEvents = 1 // an event envelope sets the number of its members (applyEnvelope)
	if msg.StreamSeq == 0 {
		// A JetStream-delivered message always carries a sequence; a 0 means the
		// broker metadata was unreadable. Treat it as unprocessable rather than feed
		// the engine a 0 the idempotent guard would silently swallow.
		log.Warn().Str("subject", msg.Subject).Msg("Dropping resolved event with no stream sequence (unreadable metadata).")
		return false
	}
	// The sequence guard runs BEFORE the tenant parse and the protobuf decode: it needs only the
	// stream sequence, so a redelivered or replayed duplicate costs neither.
	if msg.StreamSeq <= rp.engine.LastSeq() {
		// A duplicate/replayed message — acked, but no re-fan-out. On the live path this is only
		// ever a message the engine applied or recorded as handled: a sequence the engine passed
		// without seeing it is read from the stream by handle's gap check before this is reached.
		return false
	}
	_, tenant, ok := messaging.TenantContextFromSubject(rp.pctx(), msg.Subject)
	if !ok {
		log.Warn().Str("correlation", msg.CorrelationID()).
			Msgf("Dropping resolved event with no parseable tenant in subject %q", msg.Subject)
		return rp.skipPoison(msg.StreamSeq)
	}
	if err := rp.ownsRuleTenant(tenant); err != nil {
		rp.refuseRulePlacement(err)
		return false
	}
	if msg.IsEnvelope() {
		return rp.applyEnvelope(msg, tenant)
	}
	event, err := rp.decode(msg.Value)
	if err != nil {
		log.Warn().Err(err).Str("correlation", msg.CorrelationID()).
			Msgf("Dropping resolved event that could not be parsed from subject %q", msg.Subject)
		return rp.skipPoison(msg.StreamSeq)
	}
	return rp.applyEvent(msg, tenant, event, rp.engine.LastSeq(), false)
}

// decode is the resolved-event decoder: the protobuf one, or the test seam.
func (rp *ResolvedEventsProcessor) decode(value []byte) (*resolvedevent.ResolvedEvent, error) {
	if rp.decodeResolved != nil {
		return rp.decodeResolved(value)
	}
	return resolvedevent.UnmarshalResolvedEvent(value)
}

// applyEnvelope applies an event-envelope message: its members, one at a time and in member
// order, under the ONE stream sequence the envelope holds.
//
// Each member takes the step a message of its own would: its plan, its descopes, then the
// engine advances the watermark to the member's own time and applies it
// (Engine.ProcessReceivedMember). For the same events in the same order that is the same engine
// input as legacy messages carry, which is what keeps detection replay-correct without a new
// sequence coordinate: the snapshot, the ack floor, gap detection and the idempotency guard
// all stay keyed on the envelope's sequence, and an envelope already at or below LastSeq was
// dropped by applyResolved before it got here. (The differential in envelope_differential_test.go
// holds it: the same events delivered both ways give byte-identical snapshots and derived dedup
// ids.)
//
// A member that cannot be decoded is skipped alone (counted as poison) and the others apply; an
// envelope that cannot be read at all is skipped whole, by its sequence, as a poison message is.
// Whatever the members did, LastSeq ends at the envelope's sequence: an envelope whose members
// were all skipped or disabled is still handled.
func (rp *ResolvedEventsProcessor) applyEnvelope(msg messaging.Message, tenant string) bool {
	units, _, err := messaging.SplitEnvelope(msg, tenant, func(string) {}, nil)
	if err != nil {
		log.Warn().Err(err).Str("correlation", msg.CorrelationID()).
			Msgf("Dropping event envelope that could not be read from subject %q", msg.Subject)
		return rp.skipPoison(msg.StreamSeq)
	}
	prev := rp.engine.LastSeq()
	advanced := false
	rp.appliedEvents = max(len(units), 1)
	for _, u := range units {
		event, err := rp.decode(u.Msg.Value)
		if err != nil {
			idx, _ := u.Msg.MemberIndex()
			log.Warn().Err(err).Str("correlation", msg.CorrelationID()).Uint32("member", idx).
				Msgf("Skipping envelope member that could not be parsed from subject %q", msg.Subject)
			rp.poisonSkipped++
			continue
		}
		if rp.applyEvent(u.Msg, tenant, event, prev, true) {
			advanced = true
		}
	}
	// The envelope is handled even when no member applied.
	if rp.engine.Skip(msg.StreamSeq) {
		rp.dirty = true
		advanced = true
	}
	return advanced
}

// applyEvent applies one decoded event of msg. prev is the engine's LastSeq before msg began
// (the descope gate), and member says the event is one of an envelope's, whose sequence the
// engine records after the first of them (Engine.ProcessReceivedMember).
func (rp *ResolvedEventsProcessor) applyEvent(msg messaging.Message, tenant string, event *resolvedevent.ResolvedEvent, prev uint64, member bool) bool {
	if member {
		traced, _, span := msg.Process(rp.pctx(), "resolved-events.processing")
		msg = traced
		if span != nil {
			defer span.End()
		}
	}
	// An event this service wrote itself is skipped like a disabled device's below: the rules were
	// given its values with the reading they were computed from, and it is no reading of its own.
	// It is skipped before the duplicate guard, whose room is for readings.
	if event.Computed {
		if member {
			return false
		}
		if rp.engine.Skip(msg.StreamSeq) {
			rp.dirty = true
			return true
		}
		return false
	}
	// 🔴 AN EVENT ALREADY APPLIED IS SKIPPED, whatever sequence it arrived under (see
	// runtime.AppliedGuard). It is handled exactly as a disabled device's event is: a member
	// leaves the envelope's sequence to applyEnvelope, a legacy message records its own with
	// Skip. This is the first thing a reading meets, and primeApplied runs the same call over
	// the window before LastSeq on a restart, so live and replay agree.
	if rp.duplicateEvent(msg.AppendTime, tenant, event) {
		rp.metrics.recordDuplicateSkipped()
		if member {
			return false
		}
		if rp.engine.Skip(msg.StreamSeq) {
			rp.dirty = true
			return true
		}
		return false
	}
	// 🔴 A DISABLED DEVICE'S EVENT IS SKIPPED WHOLE, NOT FED AS AN EMPTY PLAN. Plan already
	// gives it no rule, but ProcessResolved with an empty batch still ADVANCES the shared
	// watermark to its time — firing other devices' due timers and closing panes at this
	// message — and before these presence transitions were let through resolution the event
	// never reached the stream at all. Skip records the sequence as handled and moves nothing
	// else, which is exactly that: a quarantined device's connection is the projection's and
	// the history's to record, not an input to detection. The mark is frozen into the event,
	// so a replay skips it at the same sequence.
	if event.SourceDeviceDisabled {
		if member {
			return false // the envelope's sequence is recorded once, by applyEnvelope
		}
		if rp.engine.Skip(msg.StreamSeq) {
			rp.dirty = true
			return true
		}
		return false
	}

	// The event's own time, bounded against the server clock at RESOLUTION and travelling
	// immutably ever since. DETECT does not bound it again and holds no tolerance to bound it
	// with: the watermark it drives is a shared, snapshotted, monotonic frontier, so a
	// far-future value would advance it decades and fire every tenant's timers at once — which
	// is exactly why the bound is applied before the value is ever published, where every
	// consumer inherits it, rather than by each consumer that happens to remember. See
	// core/eventtime.
	occurred := event.OccurredTime

	// Resolve the source device's dynamic-threshold attributes (SERVER-over-SHARED, slice 4c-3b-2)
	// once for the whole fan-out: the flattened map the loop-owned view holds, bound onto every
	// sample's Input so a dynamic comparison reads the device's own bound. Nil on the scaffold path
	// (no view) or for a device with no attributes — a presence-guarded clean non-match either way.
	rp.phases.enter(phasePlan) // the view lookups below are part of the fan-out
	var attr map[string]float64
	if rp.attrView != nil {
		attr = rp.attrView.For(tenant, event.SourceDeviceToken)
	}
	// Resolve the frozen fence set THIS event was stamped with (ADR-078), once for the whole
	// fan-out: a pure in-memory read of the loop-owned projection, keyed on the event's own tenant
	// and its own stamped version — which is what makes one tenant's fences unreachable from
	// another's evaluation. Nil when the view is unwired or has evicted that version, which
	// inFence reports as an error (the sample is skipped and counted) rather than as "outside".
	var fences *geofence.FenceSet
	if rp.fenceView != nil {
		fences = rp.fenceView.ForEvent(tenant, event)
	}
	// Before the fan-out, so that every rule is given the reading with these values.
	if out := rp.windows.Apply(tenant, event, msg.AppendTime); out != nil {
		rp.computed = append(rp.computed, *out)
	}
	// Fan out: select the rules this event feeds (by tenant + profile version) and build one
	// core event per applicable rule per sample it carries. The batch shares the message
	// sequence — the single idempotency + checkpoint unit — so N same-seq events cannot each
	// trip the guard; all events share the clamped event time.
	plan := rp.registry.Plan(msg.StreamSeq, tenant, event, occurred, attr, fences)
	rp.metrics.RecordFanout(len(plan.Events), plan.EvalErrors)
	// ADR-062 S4 membership-flip: apply descopes for the rules this event is OUT of scope
	// for BEFORE ProcessResolved advances the watermark. Ordering is load-bearing — advance()
	// fires due timers, so a stale Duration/Absence timer for a departed series must be
	// dropped first or it would fire a spurious detection for a series the rule no longer
	// covers. Gated on the SAME message-seq idempotency as ProcessResolved (only a fresh
	// message applies): a redelivered older message must not re-drop state a later in-scope
	// message already rebuilt. Descope is otherwise idempotent (a series with no state / no
	// latch is a no-op).
	descoped := false
	rp.phases.enter(phaseApply)
	rp.tagNext(triggerTime(msg, event), true)
	if msg.StreamSeq > prev {
		for _, d := range plan.Descopes {
			if rp.engine.Descope(d.RuleID, d.Series, d.At) {
				descoped = true
			}
		}
	}
	if member {
		rp.engine.ProcessReceivedMember(msg.StreamSeq, occurred, runtime.ReceiptOf(event, msg.AppendTime), plan.Events)
	} else {
		rp.engine.ProcessReceived(msg.StreamSeq, occurred, runtime.ReceiptOf(event, msg.AppendTime), plan.Events)
	}
	// Samples the engine declined as late (the sliding kinds' foldsIn, Duration's hold budget in
	// applyDuration). Drained here rather than left on the engine so the counter is the only place
	// the number lives — a store-and-forward fleet whose windowed or duration rules stop firing
	// shows up as a rising detect_late_samples_total instead of silence.
	rp.metrics.recordLateSamples(rp.engine.DrainLateSamples())
	if rp.pipelined() == nil {
		rp.drainDetections(triggerTime(msg, event), true)
	}
	if rp.engine.LastSeq() > prev || descoped {
		rp.dirty = true
		rp.metrics.recordApplied()
		return true
	}
	return false
}

// skipPoison records an unprocessable message's sequence as handled (Engine.Skip) and marks
// the loop dirty so the next checkpoint snapshots the advanced LastSeq. Replay re-skips the
// same poison at the same sequence, so the snapshot is deterministic. No state changes, so it
// is not counted as an applied event.
func (rp *ResolvedEventsProcessor) skipPoison(seq uint64) bool {
	if !rp.engine.Skip(seq) {
		return false
	}
	rp.dirty = true
	rp.poisonSkipped++
	return true
}

// pendingDetection is a drained detection awaiting publish, with the platform time of the input
// that caused it to be emitted (runtime.DerivedEvent.TriggeredAt). The time rides beside the
// detection rather than inside it because core.Detection is the replay-correct engine's output and
// must never hold a wall-derived value.
type pendingDetection struct {
	detectcore.Detection
	replayed    bool
	triggeredAt time.Time
	// early is whether the tick may publish this detection ahead of the checkpoint (see
	// earlyPublishable). It is decided where the detection is buffered and never revisited.
	early bool
	// ord is the detection's place in the buffer's arrival order, which a partial flush uses to put
	// what it leaves behind back in order.
	ord uint64
	// out and state are the publisher's (derived_publish.go): the prepared output once one has
	// been built, and whether it is still to be sent or already acknowledged. A detection that is
	// buffered and never published has neither.
	out   runtime.PreparedOutput
	state outputState
}

// triggerTime is the platform time of the resolved event msg carries: the lesser of the event's
// ProcessedTime (stamped by the ingest path as the time the platform received the event) and msg.AppendTime (the
// broker time the resolved event was stored), taking whichever are non-zero, or zero when neither
// is. The lesser, because each is a platform clock and either may run ahead of the other; the
// earlier one is the closer bound on when the telemetry reached the platform.
//
// 🔴 NEVER the event's OccurredTime, and never a detection's At: both are DEVICE time, and REACT's
// outbound gate meters on this value — a tenant that chooses the time it is metered on can mint
// tokens (core.TenantRateLimiter.AllowAt).
func triggerTime(msg messaging.Message, ev *resolvedevent.ResolvedEvent) time.Time {
	processed := time.Time{}
	if ev != nil {
		processed = ev.ProcessedTime
	}
	switch {
	case processed.IsZero():
		return msg.AppendTime
	case msg.AppendTime.IsZero() || processed.Before(msg.AppendTime):
		return processed
	default:
		return msg.AppendTime
	}
}

// drainDetections moves the engine's emitted detections into the pending-detections buffer,
// which the next checkpoint publishes BEFORE it commits/acks past the producing message
// (deliver-before-checkpoint, see checkpoint). Draining marks the loop dirty so a checkpoint
// is guaranteed to fire and flush them even if the engine's serializable state did not
// otherwise change (e.g. a pure Threshold rule that emits without retaining state).
//
// Every drained detection is stamped with triggeredAt: the time of the message that moved the
// frontier (applyResolved), or the advance's own time (idleAdvance). A watermark-fired detection
// — one series' Absence fired by another series' event — is therefore stamped with the message
// that fired it, which is the input that caused the emission, not the silent series' last event.
//
// replayable is whether the detections came from applying a stream event (true) or from a
// wall-clock advance (false). Only the first can be published early.
func (rp *ResolvedEventsProcessor) drainDetections(triggeredAt time.Time, replayable bool) int {
	if p := rp.pipelined(); p != nil {
		// The shards stamped their own detections as they made them (tagNext); this takes in what
		// is ready. applyEvent does not call it for a concurrent engine: a lock per shard per
		// message to collect what a tick or a checkpoint collects anyway.
		return rp.absorb(p.Collect())
	}
	dets := rp.engine.Drain()
	for _, d := range dets {
		rp.detOrd++
		rp.pendingDets = append(rp.pendingDets, pendingDetection{
			Detection: d, triggeredAt: triggeredAt, ord: rp.detOrd, replayed: rp.replaying,
			early: replayable && rp.earlyPublishable(d),
		})
	}
	if len(dets) > 0 {
		rp.dirty = true
	}
	return len(dets)
}

// drainControlPlane moves detections the engine queued OUTSIDE message application into the pending
// buffer. A dead-man disarm (applyArmRecheck, ApplyActiveVersion, a roster fact) emits a Resolved the
// moment it runs, but the only drains are the next message's (applyResolved) and the idle advance's, so
// with no message after it the checkpoint would commit the cleared latch while the Resolved never left
// the engine: the downstream alarm would stay raised forever, because a restored engine holds no latch
// and never re-emits it.
//
// Every path that commits a snapshot calls this first, so a checkpoint never covers state whose
// detections are not yet buffered for publication. The detections are stamped with the wall clock and
// are not early-publishable: a control-plane clear is not a replay re-derivation, so it waits for the
// checkpoint that commits the latch it clears. When there is nothing to drain this is a no-op.
func (rp *ResolvedEventsProcessor) drainControlPlane() {
	if rp.engine == nil {
		return // a term that ended before its engine was built has nothing to drain
	}
	rp.drainDetections(rp.clock.Now(), false)
}

// consumerDelivered reports the highest stream sequence the resolved-events durable has handed
// to any consumer instance. *messaging.NatsManager's reader satisfies it (a ConsumerInfo call).
type consumerDelivered interface {
	DeliveredThrough(ctx context.Context) (uint64, error)
}

// deliveredThrough is how far an earlier term may have applied the stream: the durable's
// delivered sequence, read before this term's loop fetches anything. A reader that cannot say
// (the unit-test fakes) proves no earlier delivery, so the whole replay window is governed as
// fresh: the guards then over-count a re-derivation rather than wave a backlog through. That
// is said once, at warn: the production reader always reports it, so a reader that does not
// is a wrapper that forgot to forward it, and every restart then charges re-derived commands.
func (rp *ResolvedEventsProcessor) deliveredThrough() (uint64, error) {
	dr, ok := rp.ResolvedEventsReader.(consumerDelivered)
	if !ok {
		rp.deliveredUnknown.Do(func() {
			log.Warn().Str("partition", rp.partitionID()).
				Msg("The resolved-events reader does not report how far its durable has delivered; startup replay will treat every replayed detection as new and charge its commands to the tenant's command limits.")
		})
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(rp.pctx(), backlogProbeTimeout)
	defer cancel()
	return dr.DeliveredThrough(ctx)
}

// consumerBacklog reports the resolved-events durable consumer's UNDELIVERED (pending) and
// DELIVERED-BUT-UNACKED (ackPending) message counts from the broker — the authoritative "is
// anyone still working the tail?" signal. *messaging.NatsManager's reader satisfies it (via a
// ConsumerInfo call). It is the crux of a SOUND idle-advance: a quiet read loop is NOT proof of
// caught-up (the loop is equally quiet during a broker outage or a consumer re-bind while
// messages pile up), so idle-advance gates on these broker counts, not on read-loop silence.
// ackPending additionally surfaces messages a PEER consumer took during a rolling-update
// overlap (invisible to pending), narrowing the split-brain window.
type consumerBacklog interface {
	Backlog(ctx context.Context) (pending, ackPending uint64, err error)
}

// backlogProbeTimeout bounds the ConsumerInfo call so a broker black-hole (a request parked in
// the reconnect buffer awaiting a reply) cannot wedge the single-writer loop indefinitely.
const backlogProbeTimeout = 2 * time.Second

// loopReadTimeout bounds a per-device projection read issued ON the single-writer loop (an arming or
// dynamic-threshold recheck) so a slow / black-holed DB call cannot wedge the loop — the same posture
// as backlogProbeTimeout for the idle-advance probe. On timeout the recheck defers to the ticker retry
// set exactly as any other transient store error does, so nothing is lost.
const loopReadTimeout = 2 * time.Second

// loopRecheckDrainCap bounds how many deferred rechecks the ticker re-attempts per tick, so a large
// backlog (a long DB outage spanning many devices) is worked down at a steady rate instead of firing
// hundreds of loop-blocking reads in a single tick. The remainder carries to the next tick; map
// iteration order varies, so successive ticks cover different entries until the set drains.
const loopRecheckDrainCap = 64

// factCatchUpReadTimeout bounds each catch-up read so the drain cannot block forever when the only
// remaining backlog is a PEER's delivered-unacked messages (a rolling-update overlap) that are never
// redelivered to this consumer. A buffered/undelivered message returns well within it; on timeout the
// drain concludes caught up as far as this consumer can get (drainFactToHead).
const factCatchUpReadTimeout = 2 * time.Second

// loopRecheckBudget bounds the TOTAL wall-clock a single tick spends re-attempting deferred rechecks
// (arming + dynamic-threshold combined). The count cap alone bounds reads to 2×cap, but under a
// black-holed DB each read burns the full loopReadTimeout, so cap×timeout could stall the single-writer
// loop for minutes; this deadline caps the per-tick stall regardless of set size. It only bites while
// the DB is already degraded (healthy reads are far under it and drain the whole cap), and the loop
// cannot checkpoint against a dead DB anyway, so throttling recovery here loses nothing (unacked
// messages redeliver). The remainder retries next tick.
const loopRecheckBudget = 2 * time.Second

// idleAdvance moves the engine's logical clock forward off the wall clock when the resolved
// stream is genuinely caught up, so a silent series' absence/duration/session timer fires — the
// timer that no later event would otherwise trigger (a device that STOPS reporting produces no
// event to advance the event-time watermark past its deadline). It runs on the single-writer
// loop (the ticker branch), so it never races message processing.
//
// THE CAUGHT-UP GATE IS THE CORRECTNESS CRUX (and the naive form is unsound). Idle-advance is
// wall-clock-derived; if it advanced the frontier past a deadline whose re-arming heartbeat sat
// unconsumed, it would fire a FALSE absence and then durably commit the inflated watermark
// (late-dropping the heartbeat on recovery). Read-loop silence cannot distinguish "caught up"
// from "broker outage / consumer re-bind with a growing backlog," so the gate is layered:
//   - not already parked on an uncommitted advance (idleUncommitted), and there is pending work
//     to fire (HasPendingWork) — otherwise a bare watermark move would checkpoint every interval
//     forever on an idle engine with nothing to fire;
//   - quiet for cfg.IdleAdvanceGuard — drains the reader's local fetch buffer, so a message the
//     pump already fetched but the loop has not yet received is not missed by the backlog check
//     below (that check counts only what the broker has NOT delivered);
//   - the checkpoint interval has elapsed — rate-limit, AND the discipline that the frontier only
//     ever moves at a commit point (see below); the interval also lets our own prior acks settle
//     so the ackPending count reflects a PEER, not us;
//   - Backlog reports pending == 0 AND ackPending == 0 — the BROKER confirms nothing is undelivered
//     and nothing is in flight at any consumer (a rolling-update peer's delivered-unacked message
//     shows as ackPending). This is the positive evidence read-loop silence cannot provide; an
//     unavailable/erroring probe fails safe (no advance). It still cannot see an event in flight
//     UPSTREAM of the stream (device → ingest → resolution): that latency budget is cfg.Lateness,
//     documented on WatermarkLatenessSeconds.
//
// Passing `now` advances the frontier to now-lateness (symmetric with an event arriving at now).
//
// COMMIT-BEFORE-EVENT. The wall-clock advance is not replayable (it carries no stream sequence).
// If a later event were applied against an idle-inflated frontier that was never committed, a
// crash would replay that event against the LOWER event-derived frontier and diverge (different
// window eviction / session merge). So idle-advance runs only at a commit point and checkpoints
// immediately: on success the committed snapshot carries the inflated watermark and replay's
// monotonic watermark reproduces it exactly. If that checkpoint CANNOT commit (broker/store
// outage), it latches idleUncommitted, and the loop refuses to apply further live events until a
// checkpoint commits — so an event is never applied against an uncommitted inflated frontier.
// Fired detections publish before the commit (deliver-before-checkpoint), so a crash re-derives
// rather than drops them.
func (rp *ResolvedEventsProcessor) idleAdvance(ctx context.Context, now time.Time) {
	if rp.stale || rp.cfg.IdleAdvanceGuard <= 0 || rp.idleUncommitted {
		return // halted / disabled / already parked on an uncommitted advance (a checkpoint owes)
	}
	if rp.gapHeld != nil {
		return // parked on a sequence gap: a wall-clock advance must not run ahead of unapplied events
	}
	// The two time guards come first because they are free, and HasPendingWork is a barrier on a
	// concurrent engine (it waits for every shard to drain). Each of the three only returns, so their
	// order changes nothing for the single engine.
	if now.Sub(rp.lastLiveRead) < rp.cfg.IdleAdvanceGuard {
		return // recent read-loop activity: the reader's fetch buffer may still hold messages
	}
	if now.Sub(rp.lastCheckpoint) < rp.cfg.CheckpointInterval {
		return // hold to the commit cadence: the frontier moves only at commit points
	}
	if !rp.engine.HasPendingWork() {
		return // nothing armed to fire: leave the frontier at rest (no perpetual idle checkpoint)
	}
	if rp.backlogProbe == nil {
		return // no way to confirm the broker tail is empty: fail safe, never advance blind
	}
	prevPhase := rp.phases.enter(phaseProbe)
	pctx, cancel := context.WithTimeout(ctx, backlogProbeTimeout)
	pending, ackPending, err := rp.backlogProbe.Backlog(pctx)
	cancel()
	rp.phases.enter(prevPhase)
	if err != nil || pending > 0 || ackPending > 0 {
		// A backlog remains (a pause/outage let messages pile up), a peer holds delivered-unacked
		// messages, or the broker/consumer is unreachable: we are NOT caught up. Suppress.
		if err != nil {
			log.Debug().Err(err).Msg("Idle-advance suppressed: cannot confirm the resolved-events tail is empty.")
		}
		return
	}
	// Broker-confirmed caught up. Fence a split brain BEFORE emitting: idle detections are
	// wall-clock-fabricated (not replay-duplicates of real events), so a stale co-writer emitting
	// one injects a false, non-collapsible signal. detectStaleOwner halts this writer if another
	// owns a higher checkpoint — the pre-publish fence Save's post-hoc guard cannot provide.
	if rp.detectStaleOwner(ctx) {
		return
	}
	rp.tagNext(now, false)
	changed := rp.engine.Advance(now)
	if n := rp.drainDetections(now, false); n > 0 {
		rp.metrics.recordIdleAdvance(n)
	}
	if changed {
		rp.dirty = true
		rp.checkpoint(ctx) // commit the inflated frontier (and deliver any fired detections first)
		if rp.dirty {
			// The checkpoint deferred (broker/store outage): the frontier moved in-memory but is
			// NOT durable. Park live-event application until a later checkpoint commits it, so no
			// event is applied against an uncommitted, non-replayable frontier.
			rp.idleUncommitted = true
		}
	}
}

// detectStaleOwner reports whether another writer has committed a checkpoint AHEAD of this
// engine's applied sequence — proof this pod lost a split brain (a rolling-update overlap where
// the peer consumes the heartbeats and commits past us). It reads only the committed SEQUENCE
// (not the state payload) and does not mutate it, so it fences an idle firing BEFORE it publishes
// a fabricated detection, which checkpoint's post-hoc Save guard (publish-then-Save) cannot. On
// detection it latches stale and halts the loop (matching checkpoint's split-brain handling). A
// read error returns false — a transient store blip must not halt a healthy writer; the checkpoint
// Save guard remains the hard backstop.
//
// Residual: this catches only a peer that has already COMMITTED past us. A peer that has consumed
// heartbeats but not yet committed its first post-overlap checkpoint is invisible here (committed
// seq still equals ours) — the ackPending gate in idleAdvance covers the common case (the peer's
// delivered-unacked messages), but a peer that fetched then crashed leaves a sub-AckWait window
// where one fabricated detection can still escape. It is bounded to one cycle (stale latches on
// the next fence/Save), and the definitive fix is the Slice-6 singleton deploy (one writer, no
// overlap); this fence + the Save equal-seq/watermark guards are the pre-Slice-6 runtime backstop.
func (rp *ResolvedEventsProcessor) detectStaleOwner(ctx context.Context) bool {
	// The same deadline discipline as the checkpoint: this read runs on the loop, and an
	// unanswered one must come back as the "transient blip" below rather than hold the loop.
	readCtx, cancel := context.WithTimeout(ctx, rp.checkpointTimeout())
	seq, ok, err := rp.Store.LoadCommittedSeq(readCtx, rp.partitionID())
	cancel()
	if err != nil || !ok {
		return false
	}
	if uint64(seq) > rp.engine.LastSeq() {
		log.Error().Str("partition", rp.partitionID()).Int64("committedSeq", seq).
			Uint64("appliedSeq", rp.engine.LastSeq()).
			Msg("Idle-advance fenced: another writer owns a higher checkpoint (split brain); halting this writer.")
		rp.haltStaleWriter()
		return true
	}
	return false
}

// applyRuleUpdate mutates the registry and engine together on the single-writer loop
// (ADR-051 slice 4b-3), keeping the two consistent — the publisher's Lookup and the fan-out's
// RulesFor both read the registry, so a rule present in one but not the other would
// mis-attribute or orphan detections. An upsert installs the rule and preserves any running
// state for a re-seen id (engine.UpsertRule); a removal GCs the rule's keyed state
// (engine.RemoveRule). Both are gated on the registry admitting/holding the rule so a rejected
// upsert (nil compiled / empty tenant) or an absent removal touches no engine state.
//
// NOTE on removal durability: a removal sweeps engine state that IS snapshotted, but rule
// updates do not checkpoint (see the loop), so a removal is durable only once a later
// checkpoint commits — and it is re-derivable only if the driving fact is re-applied on
// restart. In this slice nothing drives a removal (the publish path only upserts), so the
// concern is inert; the deferred teardown path (ADR-023/052) that adds removal-driving facts
// owns making them replay-durable.
func (rp *ResolvedEventsProcessor) applyRuleUpdate(upd ruleUpdate) {
	if upd.mark != nil && !rp.installMarkCurrent(*upd.mark) {
		// The tenant was evicted after the sender's last fence check: installing now would put a
		// purged tenant's rules back into an engine that has just reported them gone.
		log.Debug().Str("tenant", upd.mark.tenant).
			Msg("Dropped a rule update for a tenant evicted from the DETECT engine after it was sent.")
		return
	}
	if upd.active != nil {
		if err := rp.ownsRuleTenant(upd.active.Tenant); err != nil {
			rp.refuseRulePlacement(err)
			return
		}
	}
	for _, sr := range upd.upserts {
		if err := rp.ownsRuleTenant(sr.Tenant); err != nil {
			rp.refuseRulePlacement(err)
			return
		}
	}
	for _, id := range upd.removals {
		tenant, _ := runtime.RuleTenant(id)
		if err := rp.ownsRuleTenant(tenant); err != nil {
			rp.refuseRulePlacement(err)
			return
		}
	}
	// Whether a detection may be published early is judged from its rule, at the moment it is
	// taken into the buffer. A concurrent engine's shards may still hold detections made under the
	// rule being replaced, so take them in first, as the single engine's per-message drain already has.
	rp.syncDetector()
	gcd := false
	for i := range upd.upserts {
		sr := upd.upserts[i]
		// A reused profile token can re-mint an existing rule id with a DIFFERENT body whose
		// change lives only in the predicate — invisible to the engine's core.Rule comparison.
		// Compare the raw definitions here (the authoritative, complete change test) and GC the
		// stale rule's keyed state before installing the replacement, so a Duration hold or a
		// window accumulator is never grafted onto a rule that now means something else. An
		// unchanged redelivery leaves state intact (the whole point of preserve-on-reupsert).
		if old, ok := rp.registry.Lookup(sr.Compiled.ID); ok && sr.DiffersFrom(old) {
			rp.removeRuleState(sr.Compiled.ID)
			gcd = true
		}
		if rp.registry.Upsert(sr) {
			rp.installRule(sr)
		}
	}
	for _, id := range upd.removals {
		if rp.registry.Remove(id) {
			rp.removeRuleState(id)
			gcd = true
		}
	}
	if gcd {
		// A RemoveRule above GC'd serializable keyed state (a reused-id def change, or a removal).
		// Unlike a plain upsert — the rule SET is not snapshotted; it is rebuilt from the durable rule
		// projection on restart — dropping a rule's keyed windows/timers DOES change the snapshot. Mark
		// the loop dirty so the GC is captured by the next checkpoint; otherwise a checkpoint might not
		// fire before a restart, and replay would resurrect the GC'd state under the (reused) id — e.g.
		// a stale Duration hold firing a false detection (finding E).
		rp.dirty = true
	}
	rp.metrics.setRulesActive(rp.registry.Count())
	// Dead-man arming for the fact's profile, AFTER the rule cores are installed above (engine-first,
	// the contract SetExpected depends on): record the active version, disarm a superseded version's
	// dead-men across the fleet, and arm every rostered device of the profile. Nil active (malformed
	// token / scaffold) or nil armer skips it.
	if rp.armer != nil && upd.active != nil {
		rp.armer.ApplyActiveVersion(*upd.active)
	}
}

// applySeriesDrop forgets a deleted device's keyed state in every rule of its tenant, on the
// single-writer loop. It is the fast path; reconcileDetectionState is the durable one (it runs at the
// start of every term and catches whatever this signal lost to a leadership change or a crash).
//
// What counts as stale is decided from the roster row, not from the signal: a tombstone means the
// device is gone, and a LIVE row means it was recreated, so only state older than the row's current
// incarnation goes. That makes a delete fact redelivered after a recreate harmless (the roster's
// monotonic guard rejected it, so the row is still the newer incarnation and the new device's own
// latch survives). With no roster wired (scaffold path) there is nothing to consult and the signal
// is trusted. A failed read leaves the state for the next term's reconcile.
//
// The state is serialized, so a drop that removed anything dirties the loop and the next checkpoint
// captures it; otherwise a restart would replay the dropped latch back to life.
func (rp *ResolvedEventsProcessor) applySeriesDrop(sd seriesDrop) {
	if err := rp.ownsRuleTenant(sd.tenant); err != nil {
		rp.refuseRulePlacement(err)
		return
	}
	stale := func(string, time.Time, bool) bool { return true }
	if rp.RosterStore != nil {
		rctx, cancel := context.WithTimeout(rp.pctx(), loopReadTimeout)
		row, _, err := rp.RosterStore.Load(rctx, sd.tenant, sd.deviceToken)
		cancel()
		if err != nil {
			log.Warn().Err(err).Str("tenant", sd.tenant).Str("device", sd.deviceToken).
				Msg("Detection-state drop for a deleted device could not read the roster; the next term's reconcile will repeat it.")
			return
		}
		// Load reports found=false as a zero row; an absent row selects nothing (see staleForRow).
		stale = staleForRow(sd.tenant, row, !row.LastEventAt.IsZero())
	}
	if rp.engine.DropSeries(sd.deviceToken, stale)+rp.windows.DropSeries(sd.tenant, sd.deviceToken, stale) > 0 {
		rp.dirty = true
	}
}

// staleForRow builds the DropSeries predicate for one device's roster row: everything of the tenant's
// rules if the device is tombstoned, and only a raised latch stamped before the row's last lifecycle
// event (its current incarnation began) if it is live. found=false (no row) selects nothing: a series
// the roster has never heard of is not evidence of a deletion.
func staleForRow(tenant string, row model.DeviceRoster, found bool) func(string, time.Time, bool) bool {
	return func(ruleID string, raisedAt time.Time, raised bool) bool {
		if !found {
			return false
		}
		if t, ok := runtime.RuleTenant(ruleID); !ok || t != tenant {
			return false
		}
		if row.Deleted {
			return true
		}
		return raised && raisedAt.Before(row.LastEventAt)
	}
}

// reconcileDetectionState drops keyed engine state that belongs to a device incarnation which has
// ended, derived entirely from durable state, so it does not depend on the one-shot entity-deleted
// signal reaching the loop and a checkpoint. It runs at the start of every leadership term, after
// restore + catch-up + replay, and closes what the signal cannot: a drop queued when the term ended,
// a crash between the fact's ack and the next checkpoint (the restored snapshot still holds the
// latch), a device deleted while the service was down, and a device deleted AND recreated while
// down. State is stale when its device is tombstoned, or when it is a raised latch older than the
// live row's last lifecycle event (the device's current incarnation began after it).
//
// Only the raised latch carries a time to compare, so for a live (recreated) device that is the
// state judged; a recreated device's other keyed state (an open window, a Duration run) is judged
// by the tombstone alone. It runs before reconcileDeadmanArming, which re-arms a live device whose
// dead-man entry this may have dropped. Startup goroutine, single writer.
func (rp *ResolvedEventsProcessor) reconcileDetectionState(ctx context.Context) error {
	if rp.RosterStore == nil {
		return nil
	}
	// ForEachKeyBatch sorts and deduplicates the tokens shared by multiple
	// rules. No keys means no database work, even for a very large fleet.
	byTenant := make(map[string][]string)
	for _, k := range rp.engine.SeriesKeys() {
		if tenant, ok := runtime.RuleTenant(k.Rule); ok {
			byTenant[tenant] = append(byTenant[tenant], k.Series)
		}
	}
	rp.windows.Devices(func(tenant, device string) { byTenant[tenant] = append(byTenant[tenant], device) })
	dropped := 0
	for tenant, tokens := range byTenant {
		owner, err := rp.ruleWorker(tenant)
		if err != nil {
			return err
		}
		if owner != rp {
			continue
		}
		err = rp.RosterStore.WalkLifecycle(ctx, tenant, tokens, func(row model.DeviceRoster) {
			stale := staleForRow(tenant, row, true)
			dropped += rp.engine.DropSeries(row.DeviceToken, stale) + rp.windows.DropSeries(tenant, row.DeviceToken, stale)
		})
		if err != nil {
			return fmt.Errorf("load roster lifecycle for detection-state reconcile: %w", err)
		}
	}
	if dropped > 0 {
		// Serialized state changed and a restart would restore it: force the next checkpoint.
		rp.dirty = true
		log.Info().Int("dropped", dropped).Msg("Dropped DETECT keyed state belonging to deleted or recreated devices.")
	}
	return nil
}

// applyArmRecheck re-reads a device's authoritative roster membership and arms or disarms its
// dead-man on the single-writer loop (ADR-051 slice 4c-2b-2b). The read runs HERE, not in the fact
// consumer that signaled the recheck, so the roster and entity-deleted consumers — separate
// goroutines over reorderable streams — cannot apply their observations out of lifecycle order: the
// loop always reads the current, monotonically-converged projection, so whichever recheck it
// processes last installs the converged truth, and a stale fact (which the store's monotonic guard
// prevents from mutating the row) can never be observed as current. A transient store error skips
// the recheck — the projection is durable, and the next fact for the device or the restart reconcile
// re-arms — rather than blocking the single-writer loop on a retry. A device with no row (never
// happens post-persist) or a tombstone reads as not-live and disarms.
func (rp *ResolvedEventsProcessor) applyArmRecheck(au armUpdate) {
	if err := rp.ownsRuleTenant(au.tenant); err != nil {
		rp.refuseRulePlacement(err)
		return
	}
	if rp.armer == nil || rp.RosterStore == nil {
		return
	}
	rctx, cancel := context.WithTimeout(rp.pctx(), loopReadTimeout)
	row, live, err := rp.RosterStore.Load(rctx, au.tenant, au.deviceToken)
	cancel()
	if err != nil {
		// A transient read error: the driving fact was already persisted-AND-acked, so a silently
		// dropped recheck would strand stale membership — and unlike a stale threshold the fact is
		// frequently the device's LAST fact ever (an entity-deleted tombstone), so "the next fact
		// heals it" is false: a deleted device would stay dead-man-armed and fire a FALSE absence, or
		// a created device would never arm (a missed absence), until a restart. Remember it and retry
		// on the ticker (retryArmRechecks) — the exact mirror of applyAttrRecheck.
		log.Warn().Err(err).Str("tenant", au.tenant).Str("device", au.deviceToken).
			Msg("Dead-man arming recheck failed to read the roster projection; will retry on the ticker.")
		if rp.armRetries == nil {
			rp.armRetries = map[armUpdate]struct{}{}
		}
		rp.armRetries[au] = struct{}{}
		return
	}
	// Clear any pending retry for this device: the load succeeded, so the membership below is current.
	delete(rp.armRetries, au)
	entry := runtime.RosterEntry{Tenant: au.tenant, DeviceToken: au.deviceToken}
	if live {
		entry.ProfileToken = row.ProfileToken
		entry.ExpectedSince = row.ExpectedSince
	}
	rp.armer.ApplyDeviceMembership(entry, live)
}

// retryArmRechecks re-attempts every arming recheck a prior RosterStore.Load error deferred, on the
// ticker so the retry rate is bounded to the tick cadence rather than hot-spinning the DB — the exact
// mirror of retryAttrRechecks. Each success clears the entry (applyArmRecheck); a continued failure
// re-adds it for the next tick. The pending set is bounded by distinct devices (an ADR-023 state-budget
// class, like the roster), so even a total DB outage cannot grow it with event volume. It runs only on
// the single-writer loop.
func (rp *ResolvedEventsProcessor) retryArmRechecks(deadline time.Time) {
	if len(rp.armRetries) == 0 {
		return
	}
	pending := make([]armUpdate, 0, min(len(rp.armRetries), loopRecheckDrainCap))
	for au := range rp.armRetries {
		pending = append(pending, au)
		if len(pending) >= loopRecheckDrainCap {
			break // cap per-tick loop-blocking reads; the remainder retries next tick
		}
	}
	for _, au := range pending {
		if rp.clock.Now().After(deadline) {
			break // per-tick wall-clock budget spent (shared with retryAttrRechecks); rest carries over
		}
		rp.applyArmRecheck(au)
	}
}

// applyAttrRecheck re-reads a device's authoritative live attributes and REPLACES its dynamic-
// threshold view entry on the single-writer loop (ADR-051 slice 4c-3b-2). Like applyArmRecheck the
// read runs HERE, not in the consumer that signaled it, so the attribute and entity-deleted consumers
// — separate goroutines over reorderable streams — cannot install a value out of lifecycle order: the
// loop reads the monotonically-converged projection, replacing (never merging) the entry, so a
// removed/purged attribute disappears and a stale straggler the store's guard rejected is never seen.
// A transient store error skips the recheck — the projection is durable, and the next fact for the
// device or the restart reconcile re-reads it — rather than blocking the single-writer loop on a retry.
func (rp *ResolvedEventsProcessor) applyAttrRecheck(at attrUpdate) {
	if err := rp.ownsRuleTenant(at.tenant); err != nil {
		rp.refuseRulePlacement(err)
		return
	}
	if rp.attrView == nil || rp.AttributeStore == nil {
		return
	}
	rctx, cancel := context.WithTimeout(rp.pctx(), loopReadTimeout)
	rows, err := rp.AttributeStore.LoadDevice(rctx, at.tenant, at.deviceToken)
	cancel()
	if err != nil {
		// A transient read error: the driving fact was already persisted-AND-acked, so a silently
		// dropped recheck would leave the view serving the PRE-fact bound until the device's next fact
		// (which may never come) or a restart. Remember it and retry on the ticker (retryAttrRechecks),
		// so one DB blip cannot strand a stale threshold.
		log.Warn().Err(err).Str("tenant", at.tenant).Str("device", at.deviceToken).
			Msg("Dynamic-threshold recheck failed to read the attribute projection; will retry on the ticker.")
		if rp.attrRetries == nil {
			rp.attrRetries = map[attrUpdate]struct{}{}
		}
		rp.attrRetries[at] = struct{}{}
		return
	}
	// Install the converged set and clear any pending retry for this device. This REPLACES the view
	// entry but deliberately GCs NO engine keyed state (a dynamic Duration hold, a windowed accumulator)
	// that used the old bound: the new bound takes effect at the device's NEXT event, not retroactively —
	// softer than applyRuleUpdate's GC-on-rule-definition-change. Note this is NOT replay-deterministic:
	// the view holds CURRENT projection values (attributes are external mutable state, not part of the
	// replayable event stream), so a replayed evaluation resolves against the value NOW, not at original
	// event time — the accepted divergence documented at startAttributeView (the determinism fix,
	// embedding the resolved bound into the ResolvedEvent upstream, is deferred).
	delete(rp.attrRetries, at)
	rp.attrView.ReplaceDevice(at.tenant, at.deviceToken, toAttrEntries(rows))
}

// retryAttrRechecks re-attempts every device recheck a prior LoadDevice error deferred, on the ticker
// so the retry rate is bounded to the tick cadence rather than hot-spinning the DB. Each success clears
// the entry (applyAttrRecheck); a continued failure re-adds it for the next tick. The pending set is
// bounded by distinct devices (an ADR-023 state-budget class, like the roster), so even a total DB
// outage cannot grow it with event volume. It runs only on the single-writer loop.
func (rp *ResolvedEventsProcessor) retryAttrRechecks(deadline time.Time) {
	if len(rp.attrRetries) == 0 {
		return
	}
	pending := make([]attrUpdate, 0, min(len(rp.attrRetries), loopRecheckDrainCap))
	for at := range rp.attrRetries {
		pending = append(pending, at)
		if len(pending) >= loopRecheckDrainCap {
			break // cap per-tick loop-blocking reads; the remainder retries next tick
		}
	}
	for _, at := range pending {
		if rp.clock.Now().After(deadline) {
			break // per-tick wall-clock budget spent (shared with retryArmRechecks); rest carries over
		}
		rp.applyAttrRecheck(at)
	}
}

// runRuleConsumer drains the published-rule fact stream (ADR-051 slice 4b-3). For each fact
// it (1) PERSISTS the rules to the durable projection, (2) compiles them (off the loop — pure,
// reads no engine state) and marshals them onto the single-writer loop as a ruleUpdate, then
// (3) acks. Persist-before-ack is the durability spine: the fact stream has finite retention,
// so the projection — not the stream — is what a restart rebuilds from; acking only after the
// rows are committed makes delivery at-least-once into the projection. A persist failure leaves
// the fact unacked to redeliver (idempotent upsert). Compilation drops uncompilable rules but
// still persists them, so the startup rebuild and the live path stay symmetric.
func (rp *ResolvedEventsProcessor) runRuleConsumer() {
	defer rp.readerWG.Done()
	// The term's context is taken ONCE, for the life of this loop. See runRosterConsumer.
	ctx := rp.pctx()
	messaging.RunConsumer(ctx, rp.RuleUpdatesReader, rp.pacerFor("rule updates"), func(msg messaging.Message) bool {
		// false means shutdown mid-persist/-send: leave unacked; the rows rebuild it next start.
		return rp.handleRuleFact(msg, true)
	})
}

// handleRuleFact persists one published-rule fact's rules (DetectRule projection) and its active-version
// row (ProfileActive projection), both persist-before-ack, then acks. When signal is true (the live
// consumer) it also compiles the rules and marshals them + the active-version arming trigger onto the
// single-writer loop (engine-first, in one ruleUpdate); the pre-replay catch-up (catchUpFactProjections)
// passes false — reconcileRegistry + reconcileDeadmanArming rebuild the registry and arming from the
// persisted projections afterward, so the loop signal (and its active-version re-read) is unneeded and
// the loop is not running yet. It returns false only on a shutdown mid-persist/-send.
func (rp *ResolvedEventsProcessor) handleRuleFact(msg messaging.Message, signal bool) bool {
	tenant, ev, ok := decodePublishedRuleFact(rp.pctx(), msg)
	if !ok {
		// Unparseable/poison: redelivery cannot fix it. Ack to stop it redelivering forever.
		rp.ackRuleFact(msg)
		return true
	}
	owner, err := rp.ruleWorker(tenant)
	if err != nil {
		rp.refuseRulePlacement(err)
		return false // leave the fact unacked; placement is an instance failure
	}
	rp = owner // persistence is shared; only this worker's channel receives the update
	// Taken before the fenced writes below, so an eviction the worker applies after them makes
	// the worker refuse this fact's update rather than reinstall the purged tenant's rules.
	mark := rp.installMarkFor(tenant)
	// A purge can fence either write. Ack the rejected fact without ever handing
	// its payload to the engine. Shutdown still leaves it unacked for redelivery.
	stop := func(result persistResult) bool {
		if result == persistPurged {
			rp.ackRuleFact(msg)
			return true
		}
		return false
	}
	// Persist BEFORE ack (durability): the projection — not the finite-retention stream —
	// is the restart source of truth. Retry in-process until it commits (or shutdown) so a
	// DB outage cannot lose the rule to the broker's finite redelivery (MaxDeliver); the
	// fact stays unacked throughout, and a redelivery mid-retry re-persists idempotently.
	if rp.RuleStore != nil {
		rows := factRuleRows(tenant, ev)
		if result := rp.persistFact("published rules "+tenant+"/"+ev.ProfileVersionToken,
			func() error { return rp.RuleStore.Upsert(rp.pctx(), rows) }); result != persistCommitted {
			return stop(result)
		}
	}
	// Maintain the active-version projection off the SAME fact (ADR-051 slice 4c-2b), before
	// ack and with the same retry discipline: it is where the grace-period base (PublishedAt)
	// lands durably, so a publish-then-restart does not lose it and re-burst the fleet. A
	// version token that does not split into "{profileToken}@{version}" yields no active-version
	// row (profileActiveFromFact returns ok=false) — the well-formed producer always mints the
	// "@"-joined form, so this only skips a forged/malformed fact; its rules (keyed by the whole
	// version token) may still install, they simply get no arming entry, which is inert.
	var activeEntry *runtime.ActiveEntry
	if rp.ProfileActiveStore != nil {
		if active, ok := profileActiveFromFact(tenant, ev); ok {
			if result := rp.persistFact("profile-active "+active.Tenant+"/"+active.ProfileToken,
				func() error { return rp.ProfileActiveStore.Upsert(rp.pctx(), active) }); result != persistCommitted {
				return stop(result)
			}
			// Re-read the AUTHORITATIVE active version for the armer: the upsert is monotonic on
			// publishedAt, so a stale rule fact does not regress the active version — the dead-man
			// must arm against the CURRENT active version (which the earlier fact's rules already
			// installed), not necessarily this fact's. Same persist-before-ack retry discipline;
			// only when arming is enabled and we intend to signal the loop.
			if signal && rp.armer != nil {
				var row model.ProfileActive
				var found bool
				if result := rp.persistFact("profile-active-load "+active.Tenant+"/"+active.ProfileToken,
					func() (err error) {
						row, found, err = rp.ProfileActiveStore.Load(rp.pctx(), active.Tenant, active.ProfileToken)
						return err
					}); result != persistCommitted {
					return stop(result)
				}
				if found {
					activeEntry = &runtime.ActiveEntry{Tenant: row.Tenant, ProfileToken: row.ProfileToken,
						ActiveVersionToken: row.ActiveVersionToken, PublishedAt: row.PublishedAt}
				}
			}
		}
	}
	// Apply live to the single-writer loop: the compiled rules AND (engine-first, in the SAME
	// ruleUpdate so applyRuleUpdate installs before it arms) the active-version arming trigger.
	// Send when there is either work — an empty batch with an active version still triggers a
	// version-transition disarm. Skipped during catch-up (signal=false): the reconciles rebuild it.
	if signal {
		rules, _ := runtime.CompilePublishedRules(tenant, ev.ProfileVersionToken, ev.Rules)
		// Fences BEFORE rules: a rule that tests containment must not go live against a view that
		// has nothing in it for its tenant. The startup reconcile cannot cover this case — the rule
		// did not exist when it ran — so this is the only thing standing between a tenant's FIRST
		// fence rule and an eval error on every event until someone edits a fence.
		if !rp.seedFencesForPublishedRules(rules) {
			return false // shutdown mid-send: leave unacked; the persisted rows rebuild it
		}
		if len(rules) > 0 || activeEntry != nil {
			select {
			case rp.ruleUpdates <- ruleUpdate{upserts: rules, active: activeEntry, mark: &mark}:
			case <-rp.pctx().Done():
				return false // shutdown before hand-off: leave unacked; the persisted rows rebuild it
			}
		}
	}
	rp.ackRuleFact(msg)
	return true
}

// ackRuleFact acks a published-rule fact, logging a failed ack (harmless: a redelivered fact
// re-persists and re-applies idempotently).
func (rp *ResolvedEventsProcessor) ackRuleFact(msg messaging.Message) {
	if err := msg.Ack(); err != nil {
		log.Warn().Err(err).Msg("Failed to ack a published-rule fact; it will redeliver (idempotent).")
	}
}

// checkpoint durably delivers buffered detections, commits any new engine state to the
// snapshot store, and then acks through the committed sequence — IN THAT ORDER (deliver-before-
// checkpoint). Publishing the detections first is the correctness contract: a detection is
// re-derivable by replaying from the last checkpoint, so as long as the acked/committed
// sequence never advances PAST a message whose detections are not yet published, a crash
// re-emits them (at-least-once, dedup-collapsible downstream). A publish failure therefore
// aborts the whole checkpoint — nothing committed, nothing acked, retried next cycle.
//
// CAVEAT for dynamic-threshold detections (ADR-051 slice 4c-3b-2): re-derivability holds only
// when a rule's leaf is a pure function of the replayed event. A dynamic threshold resolves its
// bound from the device-attribute view, which holds CURRENT (not event-time) values, so if the
// attribute changed across the crash a buffered-but-unpublished dynamic detection is NOT re-emitted
// (silently lost) and a non-detection can be re-derived as a phantom — so those are at-least-once
// only under attribute stability across the replay window. See the ExecuteStart startAttributeView
// note for the full accounting and the deferred determinism fix.
//
// The snapshot commit runs only when engine state changed since the last checkpoint (dirty);
// when it did not — the buffer holds only duplicates at or below LastSeq (the guard drops
// anything at or below LastSeq) — the ack is released against the already-durable prior
// snapshot with no redundant write. Poison above
// LastSeq is not that case: it advances LastSeq (Engine.Skip) and marks the loop dirty, so it
// is snapshotted. Because a
// committed snapshot captures engine.LastSeq(), every buffered valid event is at or below the
// durable sequence and every poison message carries no state beyond its skipped sequence, so
// acking through the committed sequence is safe (ackThroughCommitted: one ack, for the highest
// buffered message at or below it). A commit failure leaves the messages unacked (they redeliver / are re-read on replay).
// It reports whether everything buffered is now durable — the snapshot committed (or
// there was nothing dirty to commit) and every pending detection was handed off. Almost
// every caller ignores that: a scheduled checkpoint that defers has already logged, and
// the next tick retries. The ADR-077 tenant eviction is the exception, and the reason the
// return value exists at all: its answer to another service is a claim that the tenant's
// state is GONE, and a deferred checkpoint means the state it just evicted is still the
// durable truth. Reporting success off a call that silently declined to commit would put
// a false erasure in the deletion record.
func (rp *ResolvedEventsProcessor) checkpoint(ctx context.Context) bool {
	durable, _ := rp.runCheckpoint(ctx, false)
	return durable
}

// forceCheckpoint is checkpoint for the callers that cannot wait out the snapshot retry
// backoff: the final flush on the way out, and a tenant eviction, whose answer to another
// service is a claim about what is durable.
func (rp *ResolvedEventsProcessor) forceCheckpoint(ctx context.Context) bool {
	durable, _ := rp.runCheckpoint(ctx, true)
	return durable
}

// runCheckpoint also reports the failed stage and its cause. An ack failure can
// accompany a durable checkpoint because the snapshot has already committed.
func (rp *ResolvedEventsProcessor) runCheckpoint(ctx context.Context, force bool) (bool, error) {
	if err := rp.checkRulePlacement(); err != nil {
		rp.refuseRulePlacement(err)
		return false, fmt.Errorf("publish: %w", err)
	}
	// 🔴 EVERY NETWORK CALL IN A CHECKPOINT RUNS UNDER A DEADLINE, each phase under its own (the
	// publish and the Save below). This is the single-writer loop, and these calls are on a
	// context that otherwise has none: a black-holed database or broker socket would hold the
	// loop inside one of them with detect_is_leader and detect_live both reading 1, every gauge
	// the alerts read frozen at its last value (they are sampled on this very loop), and nothing
	// logged. With a deadline the same fault returns as an ordinary failed checkpoint, which is
	// already counted, already retried, and already alerted on. finalCheckpoint's own 5s on the
	// ctx it passes is shorter and wins.
	if rp.stale {
		return false, fmt.Errorf("publish: %w", model.ErrStaleCheckpoint)
	}
	// 🔴 EVERY MESSAGE THE SNAPSHOT WILL COVER MUST HAVE ITS DETECTIONS IN THE BUFFER FIRST. With
	// concurrent shards the loop has queued messages the shards have not finished, so wait for
	// them and take their detections in before anything is published or saved. A snapshot taken
	// without this would cover a message whose detections were never buffered, so a crash after
	// the commit would lose them.
	rp.syncDetector()
	// 🔴 THE OWNERSHIP CHECK GOES HERE, AND HERE IS NOT THE EXIT PATH.
	//
	// checkpoint() has seven callers and six of them are not shutdown: the batch-count
	// flush, the loop ticker, idleAdvance, applyTenantPurge, and twice during REPLAY.
	// Every one of them publishes derived events, Saves the snapshot and acks. So one
	// check here covers all of them, including a lease lost mid-replay.
	//
	// It also closes the window this design's time bound would otherwise have to
	// cover. Between a lease window ending and the term actually cancelling, the
	// reader gate has already stopped new messages — but whatever is ALREADY in
	// pendingAcks, pendingDets and dirty would be flushed by the next ticker
	// checkpoint, which is a Save outside the term. This removes that from the bound
	// entirely, leaving it to cover only the fact consumers' single in-flight persist.
	//
	// finalCheckpoint is deliberately NOT exempted: it runs on a fresh background
	// context so a term cancel cannot stop it, and the LOSS path runs it too. This is
	// therefore the loss path's publish guard, not a graceful-shutdown nicety — which
	// is also why endTerm flushes BEFORE releasing the lease rather than after.
	if rp.leadershipEnabled() && !rp.heldNow() {
		log.Warn().Str("partition", rp.partitionID()).
			Msg("DETECT refused a checkpoint because this replica no longer holds the partition; the messages stay unacked and redeliver to the leader")
		return false, errors.New("publish: partition ownership lost")
	}
	// Deliver-before-checkpoint: hand off every buffered detection first. If any fails
	// (retryable broker error), defer the entire checkpoint so the producing messages stay
	// unacked and a replay re-derives/re-emits.
	rp.drainControlPlane()
	defer rp.phases.enter(rp.phases.enter(phasePublish)) // hands the stopwatch back on every return below
	pubCtx, pubCancel := context.WithTimeout(ctx, rp.checkpointTimeout())
	publishErr := rp.publishPendingErr(pubCtx)
	if publishErr == nil {
		publishErr = rp.publishComputed(pubCtx)
	}
	pubCancel()
	if publishErr != nil {
		return false, fmt.Errorf("publish: %w", publishErr)
	}
	// The publish can outlast a placement move; the snapshot must not commit across one.
	if err := rp.checkRulePlacement(); err != nil {
		rp.refuseRulePlacement(err)
		return false, fmt.Errorf("save: %w", err)
	}
	if rp.dirty {
		// A snapshot that just failed is not rebuilt and re-sent on every tick: serializing the
		// whole engine and writing it is the expensive part, and a store that is struggling with
		// it is the last thing to hammer. Forced callers go through regardless.
		if !force && rp.clock.Now().Before(rp.snapshotRetryAfter) {
			return false, fmt.Errorf("save: snapshot retry deferred until %s", rp.snapshotRetryAfter)
		}
		rp.phases.enter(phaseSave)
		start := rp.clock.Now()
		serializeStart := time.Now()
		payload, err := rp.snapshotEngine()
		serializeDur := time.Since(serializeStart)
		if err != nil {
			log.Error().Err(err).Msg("Failed to serialize DETECT snapshot; deferring checkpoint")
			rp.metrics.recordCheckpointFailure(checkpointStageSerialize)
			rp.noteSnapshotFailure()
			return false, fmt.Errorf("serialize snapshot: %w", err)
		}
		// The floors' own copy, read from the engine the payload was just read from with nothing
		// applied in between, and committed by the one Save below (see storedFallFloors).
		floors, err := rp.storedFallFloors()
		if err != nil {
			log.Error().Err(err).Msg("Failed to serialize the DETECT fall floors; deferring checkpoint")
			rp.metrics.recordCheckpointFailure(checkpointStageSerialize)
			rp.noteSnapshotFailure()
			return false, fmt.Errorf("serialize fall floors: %w", err)
		}
		wm := rp.engine.Watermark()
		snap := &model.DetectSnapshot{
			PartitionId: rp.partitionID(),
			StreamSeq:   int64(rp.engine.LastSeq()),
			Watermark:   wm,
			Payload:     payload,
			FallFloors:  floors,
		}
		// The lease can expire during the last publish or serialization, after
		// the last admission check and before the acknowledgement guard.
		if rp.leadershipEnabled() && !rp.heldNow() {
			return false, errors.New("save: partition ownership lost")
		}
		saveCtx, saveCancel := context.WithTimeout(ctx, rp.saveTimeout())
		saveStart := time.Now()
		err = rp.Store.Save(saveCtx, snap)
		saveDur := time.Since(saveStart)
		saveCancel()
		if err != nil {
			if errors.Is(err, model.ErrStaleCheckpoint) {
				// Another writer advanced the checkpoint past ours: we are the losing side of a
				// split brain and must stop — no ack, no further publish. Halt the loop so this
				// writer emits no more derived events (bounding the containment regression to this
				// one cycle). Our unacked messages redeliver to the leader on the shared durable,
				// so detection continues there; the durable single-writer guarantee is Slice-6's
				// singleton deploy, of which this is the runtime safety net.
				log.Error().Err(err).Str("partition", rp.partitionID()).
					Msg("DETECT checkpoint refused as stale (split-brain); halting this writer.")
				rp.haltStaleWriter()
				return false, fmt.Errorf("save: %w", err)
			}
			log.Error().Err(err).Msg("Failed to commit DETECT snapshot; messages remain unacked and will redeliver")
			rp.metrics.recordCheckpointFailure(checkpointStageSave)
			rp.noteSnapshotFailure()
			return false, fmt.Errorf("save: %w", err)
		}
		rp.lastSaveDuration = saveDur
		rp.committedSeq = uint64(snap.StreamSeq)
		rp.snapshotBackoff, rp.snapshotRetryAfter = 0, time.Time{}
		rp.dirty = false
		// A committed snapshot makes any idle-advanced frontier durable, so the loop may resume
		// applying live events (see the items-branch park).
		rp.idleUncommitted = false

		// Observability (owned by this loop, ADR-051 thread).
		now := rp.clock.Now()
		rp.lastCheckpointCost = now.Sub(start)
		rp.metrics.recordCheckpointMinSpacing(rp.checkpointMinSpacing())
		rp.metrics.recordCheckpoint(rp.engine.LastSeq(), now.Sub(start).Seconds(), serializeDur, saveDur, len(payload), now.Sub(wm).Seconds())
	}

	rp.phases.enter(phaseAck)
	ackErr := rp.ackThroughCommitted()
	rp.pendingAcks = rp.pendingAcks[:0]
	rp.pendingEvents = 0
	rp.lastCheckpoint = rp.clock.Now()
	rp.phases.flush()
	if ackErr != nil {
		return true, fmt.Errorf("ack: %w", ackErr)
	}
	return true, nil
}

// earlyPublishable reports whether a detection may be published ahead of the checkpoint that
// commits the state behind it.
//
// Publishing early is safe only for a detection a replay would derive again, identically: a crash
// between the early publish and the commit replays from the last snapshot, and a detection that
// replay reproduces carries the same DedupID and collapses. One that replay does NOT reproduce
// would leave a Raised downstream with nothing behind it (a stuck alarm, since the restored
// engine holds no latch and so never emits the Resolved), or a phantom raise at a different
// OccurredTime that gets a new DedupID (a second command). Two things make a detection that kind:
//
//   - a dynamic bound. A leaf that reads a device attribute is evaluated against the attribute as
//     it is now, not as it was at the event (see the caveat on checkpoint and on
//     runtime.DerivedEvent).
//   - a publish-time gate. dropSupersededDetections judges Absence and the frontier-driven kinds
//     against the roster and active versions as they are when the publish happens, so the same
//     detection can be kept at one time and dropped at another.
//
// It is decided from the rule's compiled kind and leaf, at the point the detection is buffered.
// The kind switch lists every kind on purpose and ends in a default that says no: a kind added
// later publishes at the checkpoint, as it always did, until someone decides it belongs here.
func (rp *ResolvedEventsProcessor) earlyPublishable(d detectcore.Detection) bool {
	if rp.registry == nil {
		return false
	}
	sr, ok := rp.registry.Lookup(d.RuleID)
	if !ok || sr.Compiled == nil || sr.Compiled.Predicate == nil {
		return false
	}
	return earlyPublishableKind(sr.Compiled.Core.Kind, sr.Compiled.Predicate.ReferencesAttributes())
}

// earlyPublishableKind is earlyPublishable's decision, apart from the registry lookup.
func earlyPublishableKind(kind detectcore.RuleKind, readsAttributes bool) bool {
	switch kind {
	case detectcore.Threshold, detectcore.Repeating:
		// Decided on the arriving event alone and not gated at publish.
		return !readsAttributes
	case detectcore.Absence, // gated at publish on the roster (dropSupersededDetections)
		detectcore.Duration, detectcore.Session, detectcore.Aggregate, // frontier kinds, gated on the active version
		detectcore.DeltaRate, detectcore.CountWindow, detectcore.SlidingAgg,
		detectcore.Correlation,  // not gated, but not yet shown to replay identically across a membership change
		detectcore.Connectivity: // presence edges, likewise
		return false
	default:
		return false
	}
}

// flushDetections hands the replay-deterministic buffered detections (earlyPublishable) to the
// broker WITHOUT committing a snapshot or acking anything, so one reaches REACT within a tick of
// firing instead of waiting for the next checkpoint (up to CheckpointInterval, 10 s by default, on
// a quiet stream). Every other detection stays in the buffer for the checkpoint.
//
// This is the first step of runCheckpoint taken on its own, so it is the same publish under the
// same ownership check. It leaves the deliver-before-checkpoint contract intact: the contract is
// that the committed sequence never passes a message whose detections are unpublished, and this
// moves nothing past anything. A crash after an early flush and before the next commit replays
// from the last snapshot and re-derives the same detections, which carry the same DedupID and
// collapse in the derived stream's duplicate window: the case a checkpoint whose publish
// succeeded and whose Save failed has always been.
//
// A detection is flushed only when no earlier detection of its tenant and series is being held
// back, so a series is never published out of order. "Earlier" is the single engine's emission
// order, for a concurrent engine too: its Collect returns detections in exactly that order and only
// as a strictly advancing prefix (nothing is handed over while a slower shard may still owe an
// earlier one), so the buffer's order is the order the lane must keep whatever the shard count.
//
// A failed flush is not retried by the tick until a checkpoint has run, so a broker that has
// stopped answering costs one bounded attempt per interval and not one per tick; the checkpoint
// it falls back to retries the same buffer and reports the failure.
func (rp *ResolvedEventsProcessor) flushDetections(ctx context.Context) {
	if err := rp.checkRulePlacement(); err != nil {
		rp.refuseRulePlacement(err)
		return
	}
	if rp.stale || (len(rp.pendingDets) == 0 && len(rp.computed) == 0) || (!rp.flushFailedAt.IsZero() && !rp.flushFailedAt.Before(rp.lastCheckpoint)) {
		return
	}
	if rp.leadershipEnabled() && !rp.heldNow() {
		return // the checkpoint's ownership check, ahead of the same publish
	}
	type lane struct{ tenant, series string }
	held := map[lane]bool{}
	var flush, keep []pendingDetection
	for _, d := range rp.pendingDets {
		tenant, _ := runtime.RuleTenant(d.RuleID)
		k := lane{tenant, d.Series}
		if d.early && !held[k] {
			flush = append(flush, d)
			continue
		}
		held[k] = true
		keep = append(keep, d)
	}
	if len(flush) == 0 && len(rp.computed) == 0 {
		return
	}
	defer rp.phases.enter(rp.phases.enter(phasePublish))
	pubCtx, pubCancel := context.WithTimeout(ctx, rp.checkpointTimeout())
	defer pubCancel()
	rp.pendingDets = flush
	ok := rp.publishPending(pubCtx)
	// What the pass did not retire (all of it on a failure) goes back among the rest, in arrival order.
	rp.pendingDets = mergeByOrd(rp.pendingDets, keep)
	if !ok || rp.publishComputed(pubCtx) != nil {
		rp.flushFailedAt = rp.clock.Now()
	}
}

// mergeByOrd merges two lists, each in ascending ord, into one.
func mergeByOrd(a, b []pendingDetection) []pendingDetection {
	out := make([]pendingDetection, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if a[0].ord < b[0].ord {
			out, a = append(out, a[0]), a[1:]
		} else {
			out, b = append(out, b[0]), b[1:]
		}
	}
	out = append(out, a...)
	return append(out, b...)
}

// ackThroughCommitted acknowledges everything the checkpoint just made durable, with ONE
// ack. The resolved-events durable is an ack-floor consumer (messaging.ReaderWithAckFloor): an
// ack of a message deletes the pending entry of every message at or below its stream sequence,
// handled or not, so what is acked is decided by the ceiling and the ceiling is the committed
// snapshot sequence, never the last message handled and never the engine's LastSeq.
//
// WHY EVERYTHING AT OR BELOW THE CEILING MAY GO. The engine's sequence never passes a stream
// sequence that exists and was neither applied nor judged unprocessable (the live gap fill, and
// Engine.Skip for poison), and the snapshot holds the engine as of that sequence. So every
// sequence at or below committedSeq is either inside the snapshot or absent from the stream,
// including one the broker had sent and this process never received (a delivery lost on the way,
// a zombie's share): the gap fill read it from the stream before LastSeq moved past it. Acking
// such a sequence at the broker deletes a pending entry whose message the snapshot already
// holds, which is what an ack means.
//
// 🔴 THE FLOOR IS THE LAST MESSAGE PROCESSED AND COMMITTED, NEVER THE LAST ONE FETCHED. A
// reader that fetched ahead of the loop (pipelined fetch) would hold messages above the
// ceiling that the broker has already sent; they must stay pending, and they do, because
// AckThrough never acks above the ceiling. Moving this ceiling to anything the reader has
// merely seen would delete unread messages outright.
//
// It is also the only place the floor moves, and it moves only inside a held term: a floor ack
// from any replica moves the floor for all of them, so the ownership check is repeated here,
// microseconds before the ack, instead of relying on the one at the top of the checkpoint
// (before a publish and a Save that can take seconds).
//
// Messages the call does not ack are dropped from the buffer with it: those above the ceiling
// (none by construction) and any with no stream sequence stay pending at the broker, and the next
// checkpoint's floor, which is above them, deletes them.
func (rp *ResolvedEventsProcessor) ackThroughCommitted() error {
	if len(rp.pendingAcks) == 0 {
		return nil
	}
	if rp.leadershipEnabled() && !rp.heldNow() {
		log.Warn().Str("partition", rp.partitionID()).Uint64("committedSeq", rp.committedSeq).
			Msg("DETECT lost the partition between committing its snapshot and acknowledging; the messages stay " +
				"unacked and redeliver to the leader, which drops them as already applied")
		return errors.New("partition ownership lost")
	}
	res, err := messaging.AckThrough(rp.pendingAcks, rp.committedSeq)
	if err != nil {
		// A failed ack leaves the floor where it was: the messages redeliver, and the sequence
		// guard drops them. The next checkpoint's floor covers them.
		log.Warn().Err(err).Uint64("committedSeq", rp.committedSeq).
			Msg("Failed to acknowledge through the committed sequence; the messages will redeliver (idempotent).")
		return err
	}
	if res.Above > 0 {
		log.Error().Int("above", res.Above).Uint64("committedSeq", rp.committedSeq).
			Msg("A buffered resolved event is above the committed sequence at a checkpoint; it was left unacked. " +
				"The engine applies every message it buffers, so this is a bug.")
		return fmt.Errorf("%d buffered messages above committed sequence %d", res.Above, rp.committedSeq)
	}
	return nil
}

// haltStaleWriter stops this writer for good after a checkpoint has been refused as
// stale — proof that another writer owns a higher checkpoint for our partition.
//
// 🔴 THERE ARE TWO PLACES THAT DISCOVER THIS AND THEY MUST DO THE SAME THING. Save
// returning ErrStaleCheckpoint is one; detectStaleOwner's idle-advance fence, which
// reads the committed sequence directly, is the other. The first version of the
// leadership work fixed only the Save site, which left the fence site ending the
// TERM but not leadership — and since the flag never clears, the supervisor would
// re-acquire (uncontended, so without even the handover wait), pay a full rebuild
// (six binds, restore, catch-up, three view builds, a whole replay), have replay's
// own checkpoint refused on the flag, and count one term-build failure. Five of
// those, with detect_is_leader reading 1 throughout, before anything gave up.
//
// 🔴 STALE IS PERMANENT FOR THIS PROCESS, so ending the term is never enough. A
// writer another has passed has no legitimate future: every future checkpoint is
// refused before it starts, which makes a re-acquired term a leader that commits
// nothing while holding the partition against a healthy standby.
//
// So the process ends, non-zero, rather than lingering Ready. With replicas:1 there
// is no standby waiting to take over — the pod has to be replaced. The chart's
// DetectHasNoLeader rule covers the gap while it is gone, and its absent() half is
// what makes it fire for a pod that is crash-looping rather than merely idle.
func (rp *ResolvedEventsProcessor) haltStaleWriter() {
	rp.stale = true
	rp.pcancel()
	if !rp.leadershipEnabled() && rp.Microservice == nil {
		// Only a struct-literal processor (no Microservice to fail) stops here: halting the
		// loop is all it can do. Nothing here took a partition, so nothing is being held from
		// anyone. A processor wired into a service always reaches FailNow below, whether or
		// not leadership is enabled: a halted writer behind a Ready pod is the shape this
		// function exists to prevent, and "unleased" is not a reason to allow it.
		return
	}
	if rp.supCancel != nil {
		rp.supCancel()
	}
	err := fmt.Errorf("event-processing: the DETECT checkpoint for partition %q was refused as stale — "+
		"another writer owns a higher checkpoint, so this replica can never commit again", rp.partitionID())
	// Called from the single-writer loop, which FailNow's teardown (ExecuteStop) joins; safe
	// because FailNow returns at once and tears down on its own goroutine. A nil Microservice
	// is FailNow's to report.
	rp.Microservice.FailNow(err)
}

// stateBudgetStats is the bounded, tenant-label-free result of a per-tenant state-budget sample: the
// aggregate totals on both memory axes (live keys and retained samples) plus the COUNTS of tenants
// over each ceiling (never a per-tenant series — the ADR-023 G.3 DoS lesson). It is what the gauges
// publish.
type stateBudgetStats struct {
	totalLiveKeys        int
	totalRetainedSamples int
	// totalPendingTimers is the timer wheel's heap size — the third memory axis, aggregate-only
	// because attributing it would mean walking the heap (see core.PendingTimerCount). It has no
	// per-tenant ceiling for the same reason; it is a gauge an operator watches, not a budget.
	totalPendingTimers int
	// totalFallFloors is the retained last-fall instants (core.FallFloorCounts): one per series that
	// has cleared, kept with no horizon so a raise the alarm fold would ignore is never latched.
	totalFallFloors    int
	tenantsOverRules   int
	tenantsOverKeys    int
	tenantsOverSamples int
	// tenantsOverKeyedState counts the tenants whose live keys PLUS retained fall floors exceed the
	// live-key ceiling. A floor is a keyed entry the tenant holds exactly as a live key is, so it is
	// measured against the same ceiling; it is a separate count from tenantsOverKeys because a floor
	// is not sheddable (the alarm fold still holds the resolve it mirrors), so whatever acts on a
	// live-key breach must not be handed a breach only floors caused. It is never below
	// tenantsOverKeys: a tenant over on live keys alone is over on keyed state too.
	tenantsOverKeyedState int
}

// recordStateBudget samples the per-tenant state budget and publishes the bounded gauges. Slice 6c-1
// measures only; slice 6c-2 acts on these same breaches.
func (rp *ResolvedEventsProcessor) recordStateBudget() {
	rp.metrics.recordStateBudget(rp.computeStateBudget())
	if p := rp.pipelined(); p != nil {
		rp.metrics.sampleShardKeys(p.ShardLiveKeys())
	}
}

// sampleConsumerLag probes the resolved-events durable consumer's broker backlog and publishes it
// as the consumer-lag gauges (slice 8). It reuses the same Backlog probe as idle-advance — safe to
// call concurrently with the read loop — and is bounded by backlogProbeTimeout so a black-holed
// broker cannot stall the single-writer loop. A probe error leaves the last-good gauge value in
// place (staleness an operator reads as "no fresh sample", not a false zero) and is logged at warn —
// a lag gauge that has silently stopped refreshing is broker trouble an operator should see — or at
// debug when the processor's own context is cancelled, so a shutdown does not warn. (Idle-advance
// runs the same probe and keeps its failure at debug, so one broker fault is warned about once.)
// A nil backlogProbe (the scaffold/test path, or a reader
// that cannot report backlog) is skipped.
func (rp *ResolvedEventsProcessor) sampleConsumerLag(ctx context.Context) {
	if rp.backlogProbe == nil {
		return
	}
	prevPhase := rp.phases.enter(phaseProbe)
	pctx, cancel := context.WithTimeout(ctx, backlogProbeTimeout)
	pending, ackPending, err := rp.backlogProbe.Backlog(pctx)
	cancel()
	rp.phases.enter(prevPhase)
	if err != nil {
		if ctx.Err() != nil {
			log.Debug().Err(err).Msg("Consumer-lag sample skipped: cannot read the resolved-events backlog.")
		} else {
			log.Warn().Err(err).Msg("Consumer-lag sample skipped: cannot read the resolved-events backlog.")
		}
		return
	}
	rp.metrics.recordConsumerLag(pending, ackPending)
}

// computeStateBudget rolls the engine's per-rule live-key counts and the registry's per-tenant rule
// counts up to per-tenant totals and returns the bounded stats, logging each over-budget tenant
// (rule-count and live-key breaches are distinct signals) so an operator can find the offender
// without a high-cardinality metric. It is split from the metric emission so the rollup + over-budget
// logic is unit-testable without a Prometheus registry (metrics are nil in tests).
func (rp *ResolvedEventsProcessor) computeStateBudget() stateBudgetStats {
	liveByTenant, totalLiveKeys := rollUpToTenants(rp.engine.LiveKeyCounts())
	// The retained-sample rollup is the SECOND, independent axis (ADR-051 slice 6c): live keys
	// count entries, which is flat in the data a long-window rule holds, so a tenant can be far
	// inside its key budget while its windows retain hundreds of thousands of samples. Watching
	// only one of the two leaves the other unbounded — see core.RetainedSampleCounts.
	samplesByTenant, totalSamples := rollUpToTenants(rp.engine.RetainedSampleCounts())
	// The retained fall floors are the keyed state LiveKeyCounts leaves out on purpose: a tenant
	// whose alarms have all cleared holds no live key and one floor per (rule, device) that ever
	// cleared, with no horizon. They are rolled up per tenant here so the report can name who holds
	// them. This only reads: a floor is never dropped to bring a tenant under a ceiling.
	floorsByTenant, totalFloors := rollUpToTenants(rp.engine.FallFloorCounts())
	rulesByTenant := rp.registry.RuleCountsByTenant()

	stats := stateBudgetStats{
		totalLiveKeys:        totalLiveKeys,
		totalRetainedSamples: totalSamples,
		totalPendingTimers:   rp.engine.PendingTimerCount(),
		totalFallFloors:      totalFloors,
	}
	if rp.cfg.MaxRulesPerTenant > 0 {
		for tenant, n := range rulesByTenant {
			if n > rp.cfg.MaxRulesPerTenant {
				stats.tenantsOverRules++
				log.Warn().Str("tenant", tenant).Int("rules", n).Int("budget", rp.cfg.MaxRulesPerTenant).
					Msg("Tenant is over its DETECT rule-count budget (ADR-023); enforcement lands in slice 6c-2.")
			}
		}
	}
	if rp.cfg.MaxLiveKeysPerTenant > 0 {
		for tenant, n := range liveByTenant {
			if n > rp.cfg.MaxLiveKeysPerTenant {
				stats.tenantsOverKeys++
				log.Warn().Str("tenant", tenant).Int("liveKeys", n).Int("budget", rp.cfg.MaxLiveKeysPerTenant).
					Msg("Tenant is over its DETECT live-key budget (ADR-023); enforcement lands in slice 6c-2.")
			}
		}
		for _, tenant := range keyedStateTenants(liveByTenant, floorsByTenant) {
			live, floors := liveByTenant[tenant], floorsByTenant[tenant]
			if live+floors <= rp.cfg.MaxLiveKeysPerTenant {
				continue
			}
			stats.tenantsOverKeyedState++
			if live > rp.cfg.MaxLiveKeysPerTenant {
				continue // the live-key warning above already names this tenant
			}
			log.Warn().Str("tenant", tenant).Int("liveKeys", live).Int("fallFloors", floors).Int("budget", rp.cfg.MaxLiveKeysPerTenant).
				Msg("Tenant's DETECT keyed state is over the live-key budget (ADR-023) once its retained last-clear instants are counted: its live keys alone are within it. One instant is kept per rule and device that has cleared, without expiry, and is released only when the device or the rule is removed. Reported only: nothing is suppressed and no retained instant is dropped.")
		}
	}
	if rp.cfg.MaxRetainedSamplesPerTenant > 0 {
		for tenant, n := range samplesByTenant {
			if n > rp.cfg.MaxRetainedSamplesPerTenant {
				stats.tenantsOverSamples++
				log.Warn().Str("tenant", tenant).Int("retainedSamples", n).Int("budget", rp.cfg.MaxRetainedSamplesPerTenant).
					Msg("Tenant is over its DETECT retained-sample budget (ADR-023): its rules' windows hold more samples than the platform allows. Every rule counted here is WITHIN the rule-duration ceiling — one over it would not have loaded at all — so this is breadth (many series, or many window rules), not one overlong window. Lowering maxRuleDurationSeconds will not help unless the offending rules are near it.")
			}
		}
	}
	return stats
}

// keyedStateTenants returns every tenant present in either rollup, sorted, so a tenant holding only
// floors (no live key) is visited and the warnings come out in a stable order.
func keyedStateTenants(liveByTenant, floorsByTenant map[string]int) []string {
	tenants := make([]string, 0, len(liveByTenant)+len(floorsByTenant))
	for tenant := range liveByTenant {
		tenants = append(tenants, tenant)
	}
	for tenant := range floorsByTenant {
		if _, ok := liveByTenant[tenant]; !ok {
			tenants = append(tenants, tenant)
		}
	}
	sort.Strings(tenants)
	return tenants
}

// rollUpToTenants sums a per-rule-id count into per-tenant totals, returning the map and the
// grand total. A rule id with no parseable tenant prefix is a mis-minted rule the publish
// backstop already contains; its count lands in the aggregate total but is attributed to no
// tenant, so it can neither be lost from the aggregate nor charged to an innocent tenant.
func rollUpToTenants(byRule map[string]int) (map[string]int, int) {
	byTenant := make(map[string]int, len(byRule))
	total := 0
	for ruleID, n := range byRule {
		total += n
		if tenant, ok := runtime.RuleTenant(ruleID); ok {
			byTenant[tenant] += n
		}
	}
	return byTenant, total
}

// dropSupersededDetections is the publish-time version/membership gate for FRONTIER-triggered
// detections — the kinds that fire off the shared event-time watermark (a timer or a window/pane close)
// rather than only on an arriving event, so the fan-out's per-version event scoping does NOT silence a
// superseded version's retained rule. It runs at the single publish choke point (every event-driven,
// idle-advance, and replay fire flows through publishPending), evaluated against the loop-owned roster +
// active views so a membership/version change since arming is honored. Two gates:
//   - ABSENCE (always frontier-triggered, membership-gated): a RAISE is dropped whenever it is not
//     AbsenceLive — the device left the rule's scope (deleted / disabled / re-typed / version superseded).
//     Fail-safe toward a missed absence: AbsenceLive treats an unknown device/rule as NOT live. A RESOLVED
//     is NOT gated on liveness (it is the clear the departure itself emits for an already-published
//     raise); it is dropped only when its own raise was dropped in the same pass, or when the rule is
//     carried forward under the same stable identity by the device's new active version (a republish
//     handoff, which must not flap the alarm — AbsenceCarriedForward).
//   - DURATION / SESSION / AGGREGATE (frontier-triggered, ADR-057 D6): dropped only on a CONFIRMED
//     version supersession (VersionSuperseded) — otherwise a superseded pane-close/timer would contribute
//     a false edge to the alarm object under the stable contributor id (a stale unsatisfied pane-close
//     resolving the ACTIVE version's raise at the same epoch-aligned timestamp = a fail-open false clear).
//     Fails the OTHER way (keep on uncertainty) so a real alarm is never dropped for an incomplete projection.
//
// Event-driven kinds and the scaffold path (no armer / no read-models) pass through untouched. A drop is
// TERMINAL (like the tenant backstop), so it never wedges the loop; a dropped Raised clears the engine's
// two-edge latch so a later legitimate fire is not suppressed.
func (rp *ResolvedEventsProcessor) dropSupersededDetections() {
	if rp.armer == nil {
		return
	}
	kept := rp.pendingDets[:0]
	var droppedRaise map[detectcore.SeriesKey]struct{} // absence raises dropped in THIS pass
	for _, d := range rp.pendingDets {
		if d.state == outputAcked {
			// Already positively acknowledged and waiting only for the items before it to settle.
			// A known-positive outcome is never turned into a drop afterwards, and its latch is
			// not cleared: downstream has seen it.
			kept = append(kept, d)
			continue
		}
		key := detectcore.SeriesKey{Rule: d.RuleID, Series: d.Series}
		var drop bool
		switch {
		case d.Kind == detectcore.Absence:
			// Absence is always frontier-triggered AND membership-gated: drop a RAISE on ANY
			// non-liveness (deleted / disabled / re-typed / version superseded), fail-safe toward a
			// missed absence. The gate exists to discard stale RAISES; a RESOLVED is the opposite
			// kind of edge. Disarming a departed device (RemoveExpected) emits a Resolved precisely so
			// the alarm raised before the departure is cleared, and at publish that device is by
			// definition no longer live — gating the clear on liveness would leave the alarm raised
			// forever. Publishing a clear for a non-live key is safe: the engine emits one only for a
			// latched raise (at most one per raise, in order, so it cannot clear a newer raise — a
			// later re-raise follows it in the buffer and is gated on its own liveness), and the one
			// case where downstream never saw the raise — the raise was dropped in this same pass —
			// is paired off below.
			if !rp.armer.AbsenceLive(key) {
				_, raiseDropped := droppedRaise[key]
				// A republish's disarm of the old version for a still-in-scope device is a handoff, not a
				// clear: the contributor id is stable across versions, so publishing it would flap the
				// alarm CLEARED then ACTIVE (resetting its acknowledgement) when the new grace expires.
				drop = d.Edge != detectcore.EdgeResolved || raiseDropped || rp.armer.AbsenceCarriedForward(key)
			}
		case frontierTriggeredKind(d.Kind):
			// The OTHER frontier kinds (Duration/Session timers, Aggregate pane closes, the DeltaRate and
			// CountWindow flush of held samples) ride the shared watermark, so a SUPERSEDED version's
			// retained rule still fires them even though the fan-out starves it of events (ADR-057 D6). Left unchecked, a stale unsatisfied pane-close resolves
			// the ACTIVE version's genuine raise at the same epoch-aligned timestamp under the stable
			// contributor id — a fail-open false clear. Drop ONLY on a CONFIRMED version mismatch, so a
			// real alarm is never dropped for a momentarily-incomplete projection.
			drop = rp.armer.VersionSuperseded(key)
		}
		if !drop {
			kept = append(kept, d)
			continue
		}
		// Terminal drop. If it is a Raised, clear the engine's two-edge latch so a later legitimate fire
		// is not suppressed by a latch set for a raise nothing downstream ever saw (ADR-057 H2/F5); a
		// Resolved drop needs no clear (resolve already cleared the latch on emit).
		if d.Edge == detectcore.EdgeRaised {
			rp.engine.ClearRaised(key)
			if d.Kind == detectcore.Absence {
				if droppedRaise == nil {
					droppedRaise = map[detectcore.SeriesKey]struct{}{}
				}
				droppedRaise[key] = struct{}{}
			}
		}
		if d.Kind == detectcore.Absence {
			rp.metrics.recordStaleAbsenceDropped()
		} else {
			rp.metrics.recordSupersededFrontierDropped()
		}
	}
	rp.pendingDets = kept
}

// frontierTriggeredKind reports whether a NON-absence detection kind fires off the shared event-time
// watermark rather than only on an arriving event: Duration (hold timer), Session (gap timer),
// Aggregate (tumbling pane close), and the sample-pairing kinds DeltaRate and CountWindow, which hold
// a sample until the frontier is past it and emit on that flush (detectcore reorder.go) — an idle
// advance can emit for them with no event at all — and SlidingAgg, which holds the falling edge a
// late sample found until the frontier is one lateness budget past it, and emits it off the frontier
// if no later reading settles it (detectcore holdLateResolve). These are the kinds whose superseded firings
// starvation does NOT silence, so they need the publish-time version gate (D6). The purely
// event-driven kinds (Threshold/Repeating/Correlation) are already version-scoped by the
// fan-out and pass through as legitimate late contributions. Absence is handled separately (stricter
// AbsenceLive membership gate).
func frontierTriggeredKind(k detectcore.RuleKind) bool {
	switch k {
	case detectcore.Duration, detectcore.Session, detectcore.Aggregate, detectcore.DeltaRate, detectcore.CountWindow, detectcore.SlidingAgg:
		return true
	default:
		return false
	}
}

// defaultCheckpointTimeout bounds one scheduled checkpoint. A healthy one is a handful of
// milliseconds of publish plus one snapshot upsert, and the largest snapshots are megabytes
// written in a single transaction, so seconds at the outside; 10s leaves a large multiple of
// that without letting a hung call hold the loop for longer than the stalled-loop alert's own
// window. It is twice finalCheckpoint's 5s deliberately: that one runs once, on the way out,
// where waiting longer delays a shutdown, while this one is retried on the next tick.
const defaultCheckpointTimeout = 10 * time.Second

// The snapshot Save's deadline adapts to the store it is talking to: the floor above, or
// checkpointSlowFactor times the last Save that completed, whichever is longer, up to
// maxSaveTimeout. A fixed 10s would turn a snapshot that is merely large (a whole-engine
// payload for a big fleet is one UPDATE of hundreds of megabytes) on a throttled database into
// a checkpoint that can never succeed, and every retry would re-send the whole payload. A Save
// that is slow but working is let through once one has been seen to complete; a hung one still
// gives up at the bound. A cold start has no observation, so its first Save is held to the
// floor (raise checkpointTimeoutSeconds for a store known to be slower).
const (
	checkpointSlowFactor = 4
	maxSaveTimeout       = 2 * time.Minute

	// A failed snapshot is retried no sooner than this, doubling per consecutive failure up to
	// the cap (under half the broker's ack window, which validateCheckpointInterval protects).
	snapshotBackoffBase = 2 * time.Second
	snapshotBackoffMax  = 30 * time.Second
)

// snapshotEngine serializes the engine. snapshotFn is a test seam for the one failure a real
// engine cannot be made to produce on demand.
func (rp *ResolvedEventsProcessor) snapshotEngine() ([]byte, error) {
	if rp.snapshotFn != nil {
		return rp.snapshotFn()
	}
	payload, err := rp.engine.Snapshot()
	if err != nil {
		return nil, err
	}
	return rp.windows.AppendSnapshot(payload)
}

// saveTimeout is the deadline for one snapshot Save. See checkpointSlowFactor.
func (rp *ResolvedEventsProcessor) saveTimeout() time.Duration {
	floor := rp.checkpointTimeout()
	d := checkpointSlowFactor * rp.lastSaveDuration
	if d < floor {
		d = floor
	}
	if ceiling := max(maxSaveTimeout, floor); d > ceiling {
		d = ceiling
	}
	return d
}

// noteSnapshotFailure schedules the earliest next attempt at a snapshot after a failure.
func (rp *ResolvedEventsProcessor) noteSnapshotFailure() {
	switch {
	case rp.snapshotBackoff == 0:
		rp.snapshotBackoff = snapshotBackoffBase
	case rp.snapshotBackoff < snapshotBackoffMax:
		rp.snapshotBackoff = min(rp.snapshotBackoff*2, snapshotBackoffMax)
	}
	rp.snapshotRetryAfter = rp.clock.Now().Add(rp.snapshotBackoff)
}

func (rp *ResolvedEventsProcessor) checkpointTimeout() time.Duration {
	if rp.cfg.CheckpointTimeout > 0 {
		return rp.cfg.CheckpointTimeout
	}
	return defaultCheckpointTimeout
}

// finalCheckpoint flushes on a NORMAL shutdown so a clean stop delivers buffered detections,
// commits the latest state, and releases buffered acks. It is called only from the loop's
// normal exit paths — never from a deferred/panic-unwind path, so a mid-mutation panic can
// never commit a half-updated engine or ack the message that triggered it (the unacked
// message redelivers/replays instead). It uses a fresh, bounded context because the loop
// context is already cancelled by the time this runs.
func (rp *ResolvedEventsProcessor) finalCheckpoint() {
	// A disarm leaves its Resolved in the engine and dirties nothing, so the clean-loop early return
	// below would skip the one flush that could deliver it.
	if !rp.stale {
		// A concurrent engine may still hold the disarm in a shard's queue: wait for the shards
		// before deciding there is nothing to flush, or the clean early return below would skip it.
		rp.syncDetector()
		rp.drainControlPlane()
	}
	if !rp.dirty && len(rp.pendingAcks) == 0 && len(rp.pendingDets) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rp.forceCheckpoint(ctx)
}

// Stop component.
func (rp *ResolvedEventsProcessor) Stop(ctx context.Context) error {
	return rp.lifecycle.Stop(ctx)
}

// ExecuteStop stops the loop and waits for it to exit (flushing a final checkpoint)
// before the reader is torn down (A5).
//
// On the leased path it ends LEADERSHIP first, and the order matters: cancelling the
// supervisor context stops the loop, the pump and the renewer through the term
// context that descends from it, and then joining the supervisor waits for endTerm
// to flush the final checkpoint and release the partition. Cancelling only the term
// would send the supervisor straight back into acquireWithBackoff on a process that
// is shutting down.
//
// The release waits for a broker that does not answer, up to ctx's deadline less
// releaseShutdownHeadroom (core's teardown hands this stop its whole budget, the grace
// period less the drain and a margin). So the deadline is recorded BEFORE the
// stop is signalled: a release already retrying when the stop arrives reads it the
// moment stopBegun ends, and one that starts afterwards reads it at once.
func (rp *ResolvedEventsProcessor) ExecuteStop(ctx context.Context) error {
	if rp.leadershipEnabled() {
		if dl, ok := ctx.Deadline(); ok {
			rp.stopDeadline.Store(dl.UnixNano())
		}
		if rp.signalStop != nil {
			rp.signalStop()
		}
		if rp.supCancel != nil {
			rp.supCancel()
		}
		rp.supWG.Wait()
		return nil
	}
	rp.pcancel()
	rp.readerWG.Wait()
	rp.closeDetector()
	rp.stopRuleHealth(true, ctx)
	return nil
}

// Terminate component.
func (rp *ResolvedEventsProcessor) Terminate(ctx context.Context) error {
	return rp.lifecycle.Terminate(ctx)
}

// ExecuteTerminate is a no-op; the loop and pump are already stopped in ExecuteStop.
func (rp *ResolvedEventsProcessor) ExecuteTerminate(context.Context) error {
	return nil
}
