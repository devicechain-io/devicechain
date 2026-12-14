// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"errors"
	"github.com/devicechain-io/dc-microservice/entityevent"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dmproto "github.com/devicechain-io/dc-device-management/proto"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

// signalArmRecheck marshals a device-membership RECHECK onto the single-writer loop for the dead-man
// armer (ADR-051 slice 4c-2b-2b). It sends only the device identity — the loop re-reads the
// authoritative roster projection and arms/disarms from that (applyArmRecheck). Deferring the read to
// the loop is deliberate: it is what keeps the roster and entity-deleted consumers (separate
// goroutines over reorderable streams) from applying their observations out of lifecycle order, since
// each consumer's own read+send is not atomic. It is a no-op when arming is disabled (nil armer, the
// scaffold path; the armer is built only when the read-model stores are wired). Returns false ONLY on
// shutdown mid-send (the caller then leaves the fact unacked; the durable projection + restart
// reconcile rebuild arming). The persist already committed the row, so a recheck is never lost to a
// dropped in-memory signal — at worst it is re-derived by reconcile.
func (rp *ResolvedEventsProcessor) signalArmRecheck(tenant, deviceToken string) bool {
	owner, err := rp.ruleWorker(tenant)
	if err != nil {
		rp.refuseRulePlacement(err)
		return false
	}
	rp = owner
	if rp.armer == nil {
		return true
	}
	select {
	case rp.armUpdates <- armUpdate{tenant: tenant, deviceToken: deviceToken}:
		return true
	case <-rp.pctx().Done():
		return false
	}
}

// validRosterToken bounds a token decoded from a fact before it becomes a durable projection
// column. The bound is the ADR-042 TOKEN GRAMMAR's own length limit (core.MaxTokenLen), not the
// projection column's width: a well-formed producer only ever emits tokens inside it, but the proto
// imposes no length at all, so a forged or buggy-producer fact can carry anything.
//
// Being the grammar bound makes this STRICTER than storage, which is worth stating so nobody
// "corrects" it to the column size. The projection columns are varchar(256) while MaxTokenLen is
// 128, so a 129–256 character token is dropped here even though it would have inserted cleanly.
// That is the intended direction: such a value is not a valid token in the first place, and the
// only producer that could emit one is already forged or broken. As a consequence the check also
// covers the storage hazard — a token longer than the column is a PERMANENT insert error, which
// would wedge the persist-before-ack retry forever and head-of-line-block the whole projection —
// but that is the wider net catching a case, not the reason the net is this size.
//
// Bounds-checking at consume turns the whole class into a drop-and-ack, mirroring the decode-poison
// path. Empty is allowed for a profile token (a device whose type has no profile) but not where
// noted (a device token).
func validRosterToken(tok string) bool { return len(tok) <= core.MaxTokenLen }

type persistResult uint8

const (
	persistInterrupted persistResult = iota
	persistCommitted
	persistPurged
)

// persistBeforeAck reports whether a fact may be acked. Consumers that apply the
// payload directly must distinguish a purge refusal from a commit via persistFact.
func (rp *ResolvedEventsProcessor) persistBeforeAck(desc string, op func() error) bool {
	result := rp.persistFact(desc, op)
	return result == persistCommitted || result == persistPurged
}

// persistFact retries op until it commits or the loop shuts down, capping the backoff at
// maxRulePersistBackoff. It is the durability primitive the fact consumers share (ADR-051): the
// durable projection — not the finite-retention fact stream — is the restart source of truth, so
// a fact must stay UNACKED until its rows are committed, defeating the broker's finite redelivery
// (MaxDeliver) if the store is briefly down. op must be idempotent (a redelivery re-runs it), and
// cross-fact ordering must be irrelevant (it is: roster keys on the device, rule facts on the
// unique version token), since this blocks the consumer while the store recovers. desc labels the
// retry log. Returns persistInterrupted on shutdown mid-retry — the caller returns without acking, so
// the fact redelivers next start.
// 🔴 ONE ERROR IS TERMINAL AND MUST NOT BE RETRIED: the tenant has been deleted and this
// area's erasure fence refuses its writes (ADR-077). That refusal stands for the whole
// purge — twelve hours at the default token hold — and this loop blocks the consumer
// goroutine it runs on, which serves EVERY tenant. Retrying would stop rule and roster
// facts platform-wide until the pod restarted, with nothing but log lines to show it, and
// the broker's own purge then removes the message from under the loop so it could never
// drain even in principle. The fact is dropped and acked: the projection row it would have
// written is one the sweep is in the middle of erasing.
func (rp *ResolvedEventsProcessor) persistFact(desc string, op func() error) persistResult {
	backoff := persistRetryBackoffBase
	for err := op(); err != nil; err = op() {
		if errors.Is(err, rdb.ErrTenantPurged) {
			log.Warn().Str("what", desc).Err(err).
				Msg("Dropping a fact projection for a deleted tenant; its rows are being erased.")
			return persistPurged
		}
		rp.metrics.recordFactPersistRetry()
		log.Error().Err(err).Str("what", desc).Dur("backoff", backoff).Msg("Failed to persist a fact projection; retrying (fact stays unacked).")
		select {
		case <-time.After(backoff):
		case <-rp.pctx().Done():
			return persistInterrupted
		}
		if backoff *= 2; backoff > maxRulePersistBackoff {
			backoff = maxRulePersistBackoff
		}
	}
	return persistCommitted
}

// runRosterConsumer drains device-management's device-roster fact stream (ADR-051 slice 4c-2b).
// For each fact it persists the device's roster row to the durable projection BEFORE acking, so
// the set of devices expected to report survives a restart independent of the finite-retention
// stream — the same persist-before-ack durability spine the rule consumer uses. A re-typed device
// upserts its row in place (last-wins). After persisting, it signals the single-writer loop to
// re-read the device's authoritative membership (signalArmRecheck → applyArmRecheck), so the dead-man
// armer arms/disarms it from the converged projection (slice 4c-2b-2b) — never applying this fact's
// observation off the reorderable stream directly.
func (rp *ResolvedEventsProcessor) runRosterConsumer() {
	defer rp.readerWG.Done()
	// The term's context is taken ONCE, for the life of this loop. These loops belong to a
	// single leadership term and the next term relaunches them (ADR-070), so re-reading it
	// per iteration could only ever hand a loop from an ENDED term the successor's context
	// and let it go on reading.
	ctx := rp.pctx()
	messaging.RunConsumer(ctx, rp.RosterReader, rp.pacerFor("device roster"), func(msg messaging.Message) bool {
		// false means shutdown mid-persist/-send: leave unacked; the row redelivers next start.
		return rp.handleRosterFact(msg, true)
	})
}

// handleRosterFact persists one device-roster fact to the durable projection and acks it. When signal
// is true (the live consumer) it also marshals a membership recheck onto the single-writer loop so the
// armer arms/disarms the device; the pre-replay catch-up drain (catchUpFactProjections) passes false —
// it only needs the projection current for the gate + reconcile, and the loop is not running yet. It
// returns false ONLY on a shutdown mid-persist/-send (the fact is left unacked to redeliver); a poison
// or malformed fact is dropped-and-acked and returns true.
func (rp *ResolvedEventsProcessor) handleRosterFact(msg messaging.Message, signal bool) bool {
	tenant, ev, ok := decodeRosterFact(rp, msg)
	if !ok {
		// Unparseable/poison: redelivery cannot fix it. Ack so it stops redelivering forever.
		rp.ackFact(msg, "device-roster")
		return true
	}
	if _, err := rp.ruleWorker(tenant); err != nil {
		rp.refuseRulePlacement(err)
		return false
	}
	if reason, bad := rosterFactPoison(ev); bad {
		log.Warn().Str("device", ev.DeviceToken).Str("subject", msg.Subject).Str("reason", reason).
			Msg("Dropping malformed device-roster fact.")
		rp.ackFact(msg, "device-roster")
		return true
	}
	if rp.RosterStore != nil {
		roster := &model.DeviceRoster{
			Tenant:        tenant,
			DeviceToken:   ev.DeviceToken,
			ProfileToken:  ev.ProfileToken,
			ExpectedSince: ev.ExpectedSince,
		}
		if !rp.persistBeforeAck("device-roster "+tenant+"/"+ev.DeviceToken,
			func() error { return rp.RosterStore.Upsert(rp.pctx(), roster) }) {
			return false // shutdown mid-retry: leave unacked; the row redelivers next start
		}
		if signal && !rp.signalArmRecheck(tenant, ev.DeviceToken) {
			return false // shutdown mid-send: leave unacked; reconcile rebuilds arming next start
		}
	}
	rp.ackFact(msg, "device-roster")
	return true
}

// rosterFactPoison reports why a device-roster fact is unusable, if it is. It is the ONE drop rule
// for a roster entry: the live consumer drops-and-acks such a fact, and the fact reconcile skips a
// device-management roster entry it would describe, so the repair path never writes a row the live
// path refuses.
//
//   - an empty or over-long device token: it is the row's identity and its dead-man series key, so
//     it is a forged/buggy-producer fact — persisting it would write a phantom row or wedge on a
//     varchar overflow.
//   - an over-long profile token, for the varchar reason (empty is valid: "no profile").
//   - a zero ExpectedSince: it would defeat the monotonic guard.
func rosterFactPoison(ev *dmcontract.DeviceRosterEvent) (string, bool) {
	switch {
	case ev.DeviceToken == "" || !validRosterToken(ev.DeviceToken):
		return "empty or over-long device token", true
	case !validRosterToken(ev.ProfileToken):
		return "over-long profile token", true
	case ev.ExpectedSince.IsZero():
		return "zero expected-since", true
	}
	return "", false
}

// runEntityDeletedConsumer drains device-management's entity-deleted fact stream (ADR-044) as an
// independent consumer, tearing down a DELETED DEVICE's derived state: it tombstones the device's
// roster row so its dead-man arming is cancelled rather than firing a false absence forever (ADR-051
// slice 4c-2b), AND purges the device's dynamic-threshold attribute projection so a reused token
// cannot inherit its thresholds (slice 4c-3). The stream carries every edge entity's deletion; a
// non-device deletion is nothing these projections track, so it is acked and ignored. Both teardowns
// are idempotent (removing/purging absent rows is a no-op), persisted before ack.
func (rp *ResolvedEventsProcessor) runEntityDeletedConsumer() {
	defer rp.readerWG.Done()
	// The term's context is taken ONCE, for the life of this loop. These loops belong to a
	// single leadership term and the next term relaunches them (ADR-070), so re-reading it
	// per iteration could only ever hand a loop from an ENDED term the successor's context
	// and let it go on reading.
	ctx := rp.pctx()
	messaging.RunConsumer(ctx, rp.EntityDeletedReader, rp.pacerFor("entity deletions"), func(msg messaging.Message) bool {
		// false means shutdown mid-persist/-send: leave unacked; the deletion redelivers next start.
		return rp.handleEntityDeletedFact(msg, true)
	})
}

// handleEntityDeletedFact tombstones a deleted device's roster row and purges its dynamic-threshold
// attributes (both durable, persist-before-ack), then acks. When signal is true (the live consumer) it
// also marshals the membership + attribute rechecks onto the single-writer loop; the pre-replay catch-up
// (catchUpFactProjections) passes false. It returns false only on a shutdown mid-persist/-send.
func (rp *ResolvedEventsProcessor) handleEntityDeletedFact(msg messaging.Message, signal bool) bool {
	tenant, ev, ok := decodeEntityDeletedFact(rp, msg)
	if !ok {
		rp.ackFact(msg, "entity-deleted")
		return true
	}
	if _, err := rp.ruleWorker(tenant); err != nil {
		rp.refuseRulePlacement(err)
		return false
	}
	// Only a device deletion touches these projections; every other entity type (groups, assets,
	// relationships, anchors) is consumed elsewhere (event-management) and ignored here.
	// DeletedTime is the lifecycle clock both teardowns are ordered on, so a stale redelivered
	// delete cannot erase a device whose newer create/re-set already advanced the clock.
	// The live consumer also tells the loop to forget the device's keyed detection state (latches,
	// runs, windows), whose series is the device token: a recreated device reuses the token and would
	// otherwise inherit the deleted one's "already raised" latch, so its first matching reading would
	// raise nothing. The loop decides what to drop by re-reading the device's roster row, so with
	// a roster store it is signalled only AFTER the tombstone is persisted: signalled first, the
	// loop could read the still-live row, drop nothing, and leave the latch to the next
	// incarnation. Without a roster store the drop does not read one, and is signalled here.
	// The catch-up path (signal=false) runs before the engine is restored.
	dropSeries := signal && ev.EntityType == entity.TypeDevice && ev.EntityToken != "" &&
		validRosterToken(ev.EntityToken) && !ev.DeletedTime.IsZero()
	if dropSeries && rp.RosterStore == nil {
		if !rp.signalSeriesDrop(tenant, ev.EntityToken) {
			return false // shutdown mid-send: leave unacked; the deletion redelivers next start
		}
	}
	if ev.EntityType == entity.TypeDevice && (rp.RosterStore != nil || rp.AttributeStore != nil) {
		// A malformed device fact is skipped rather than applied — symmetric with the roster
		// consumer's drop: an over-long token would overflow the tombstone/fence insert, and a
		// zero DeletedTime would defeat the monotonic guard (silently no-op'ing against a live
		// row). The well-formed producer always stamps a real token and time, so this only guards
		// a forged/buggy-producer fact.
		if ev.EntityToken == "" || !validRosterToken(ev.EntityToken) || ev.DeletedTime.IsZero() {
			log.Warn().Str("device", ev.EntityToken).Str("subject", msg.Subject).
				Msg("Dropping malformed device entity-deleted fact (empty/over-long token or zero deleted-time).")
		} else {
			deletedTime := ev.DeletedTime
			if rp.RosterStore != nil {
				if !rp.persistBeforeAck("roster-delete "+tenant+"/"+ev.EntityToken,
					func() error { return rp.RosterStore.Delete(rp.pctx(), tenant, ev.EntityToken, deletedTime) }) {
					return false // shutdown mid-retry: leave unacked; the deletion redelivers next start
				}
				if dropSeries && !rp.signalSeriesDrop(tenant, ev.EntityToken) {
					return false // shutdown mid-send: leave unacked; the deletion redelivers next start
				}
				// Signal the loop to re-check membership: it re-reads the projection (a tombstone
				// disarms; a stale delete the monotonic guard rejected leaves the row live, so the
				// re-read arms — no spurious disarm) in lifecycle order regardless of consumer races.
				if signal && !rp.signalArmRecheck(tenant, ev.EntityToken) {
					return false // shutdown mid-send: leave unacked; reconcile rebuilds arming next start
				}
			}
			// Purge the device's dynamic-threshold attributes and drop its resurrection fence
			// (ADR-051 slice 4c-3), so a straggler set reordered after the deletion cannot leave a
			// phantom value a reused token would inherit. Idempotent and monotonic on deletedTime,
			// so a redelivered deletion is a no-op and cannot erase a token-reused device's newer
			// attributes. After purging, signal the loop to re-read the (now-empty) attribute set
			// into the live dynamic-threshold view (slice 4c-3b-2) so the deleted device's bound
			// stops resolving; the loop re-reads the converged projection, so a stale delete the
			// monotonic guard rejected leaves live rows and the re-read keeps the value.
			if rp.AttributeStore != nil {
				if !rp.persistBeforeAck("attribute-purge "+tenant+"/"+ev.EntityToken,
					func() error { return rp.AttributeStore.PurgeDevice(rp.pctx(), tenant, ev.EntityToken, deletedTime) }) {
					return false // shutdown mid-retry: leave unacked; the purge redelivers next start
				}
				if signal && !rp.signalAttrRecheck(tenant, ev.EntityToken) {
					return false // shutdown mid-send: leave unacked; reconcile rebuilds the view next start
				}
			}
		}
	}
	rp.ackFact(msg, "entity-deleted")
	return true
}

// signalSeriesDrop marshals a deleted device's detection-state teardown onto the single-writer loop.
// Returns false ONLY on shutdown mid-send.
func (rp *ResolvedEventsProcessor) signalSeriesDrop(tenant, deviceToken string) bool {
	owner, err := rp.ruleWorker(tenant)
	if err != nil {
		rp.refuseRulePlacement(err)
		return false
	}
	rp = owner
	if rp.seriesDrops == nil { // scaffold path: no loop to tell
		return true
	}
	select {
	case rp.seriesDrops <- seriesDrop{tenant: tenant, deviceToken: deviceToken}:
		return true
	case <-rp.pctx().Done():
		return false
	}
}

// ackFact acks a best-effort fact, logging a failed ack (harmless: a redelivered fact re-persists
// idempotently). It is the shared ack for the roster/entity-deleted consumers; kind labels the log.
func (rp *ResolvedEventsProcessor) ackFact(msg messaging.Message, kind string) {
	if err := msg.Ack(); err != nil {
		log.Warn().Err(err).Str("kind", kind).Msg("Failed to ack a fact; it will redeliver (idempotent).")
	}
}

// decodeRosterFact unmarshals one device-roster fact into its owning tenant (from the per-tenant
// subject) and payload. ok is false when the message is unusable (no parseable tenant, or an
// unmarshalable payload) — dropped, not fatal. The tenant travels on the subject, never the payload.
func decodeRosterFact(rp *ResolvedEventsProcessor, msg messaging.Message) (string, *dmcontract.DeviceRosterEvent, bool) {
	_, tenant, ok := messaging.TenantContextFromSubject(rp.pctx(), msg.Subject)
	if !ok {
		log.Warn().Str("correlation", msg.CorrelationID()).
			Msgf("Dropping device-roster fact with no parseable tenant in subject %q", msg.Subject)
		return "", nil, false
	}
	ev, err := dmproto.UnmarshalDeviceRosterEvent(msg.Value)
	if err != nil {
		log.Warn().Err(err).Str("correlation", msg.CorrelationID()).
			Msgf("Dropping device-roster fact that could not be parsed from subject %q", msg.Subject)
		return "", nil, false
	}
	return tenant, ev, true
}

// decodeEntityDeletedFact unmarshals one entity-deleted fact into its owning tenant and payload,
// with the same drop-not-fatal contract as decodeRosterFact.
func decodeEntityDeletedFact(rp *ResolvedEventsProcessor, msg messaging.Message) (string, *entityevent.EntityDeletedEvent, bool) {
	_, tenant, ok := messaging.TenantContextFromSubject(rp.pctx(), msg.Subject)
	if !ok {
		log.Warn().Str("correlation", msg.CorrelationID()).
			Msgf("Dropping entity-deleted fact with no parseable tenant in subject %q", msg.Subject)
		return "", nil, false
	}
	ev, err := entityevent.UnmarshalEntityDeletedEvent(msg.Value)
	if err != nil {
		log.Warn().Err(err).Str("correlation", msg.CorrelationID()).
			Msgf("Dropping entity-deleted fact that could not be parsed from subject %q", msg.Subject)
		return "", nil, false
	}
	return tenant, ev, true
}
