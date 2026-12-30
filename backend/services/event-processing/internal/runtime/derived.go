// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

// Edge discriminates the two edges of an alarm-bearing detection ON THE WIRE (ADR-057): a rising
// edge (the condition became true) and a falling edge (it ceased). It is the string projection of
// core.EdgeKind so an ADR-037 subscriber and the REACT dispatcher read it without importing the core
// enum. EdgeRaised is the DEFAULT (a bare/legacy event with no edge field, or one carrying "raised",
// is a raise) so only an explicit "resolved" is a falling edge — see wireEdge / DerivedEvent.Edge.
const (
	EdgeRaised   = "raised"
	EdgeResolved = "resolved"
)

// wireEdge projects a core edge onto its wire token.
func wireEdge(e core.EdgeKind) string {
	if e == core.EdgeResolved {
		return EdgeResolved
	}
	return EdgeRaised
}

// DerivedEvent is DETECT's emitted signal on the wire — a first-class, subscribe-able
// product (ADR-037). Its fields are the stable, deterministic identity of a detection, so
// an at-least-once re-emission across a replay collapses downstream via
// (RuleID, Series, Kind, OccurredTime, Edge) as the idempotency key (ADR-051 §8 / ADR-057). It is a
// JSON envelope for slice 4a; the wire may harden to protobuf when the client subscription lands
// (slice 7) — pre-GA, changeable.
type DerivedEvent struct {
	Unit *core.SourceUnit `json:"unit,omitempty"`
	// Replayed marks a detection re-derived by startup replay rather than a fresh
	// trigger: one made from an event the resolved-events durable had already handed to
	// an earlier term, which may have acted on it before it died. A replayed event no
	// term was ever given (a backlog that arrived while nothing consumed) is a fresh
	// trigger and is NOT marked. REACT still dispatches a replayed detection (it may
	// never have been delivered) but does not charge it to the command loop guard or
	// the outbound budget. It is additive
	// on the wire and excluded from DedupID; pre-upgrade events decode as live, and a
	// pre-upgrade REACT ignores it and dispatches as before.
	Replayed bool `json:"replayed,omitempty"`
	// RuleID is the tenant-prefixed id of the rule that fired.
	RuleID string `json:"ruleId"`
	// Tenant is the owning tenant (redundant with the subject, carried for convenience).
	Tenant string `json:"tenant"`
	// Kind is the user-facing rule type (rules.RuleType: "threshold", "absence", …).
	Kind string `json:"kind"`
	// Edge is the transition this detection reports (ADR-057): "raised" on the rising edge, "resolved"
	// on the falling edge. It IS part of the dedup identity — a Raised and a Resolved that share an
	// OccurredTime (a gap-driven falling edge coinciding with a fresh rising edge on adjacent events)
	// must not collapse into one downstream. The Publisher always stamps it EXPLICITLY (wireEdge is
	// total), so omitempty never fires on the produce path; it is the DECODE contract for a pre-edge
	// rollout-backlog event — an absent value decodes as the EdgeRaised default, matching the old
	// Raised-only stream (the REACT dispatcher keys off an explicit "resolved", not off empty).
	Edge string `json:"edge,omitempty"`
	// Series is the keyed series the detection is for — the device token, or the anchor
	// token for a correlation rule.
	Series string `json:"series"`
	// OccurredTime is the logical (event) time the detection is stamped at — the same value
	// that anchors its dedup identity.
	OccurredTime        time.Time `json:"occurredTime"`
	PreviousClearedTime time.Time `json:"previousClearedTime,omitzero"`
	RaisedTime          time.Time `json:"raisedTime,omitzero"`
	// Severity is the detection's significance tier (ADR-041 vocabulary, lowercase) — an
	// INFORMATIONAL fire-time snapshot for ADR-037 subscribers, empty when the rule declares none.
	// It is NOT authoritative for what a raiseAlarm action raises at: the REACT dispatcher resolves
	// the tier from the rule as read from the durable projection at dispatch (RaiseAlarmAction), so
	// a reused-id def change between fire and dispatch raises at the projection's current tier, not
	// this snapshot. Like Kind, it is stamped here from the CURRENT registry rule at publish (the
	// same vanishingly-rare straggler skew documented for Kind), and it is excluded from the dedup
	// identity below.
	Severity string `json:"severity,omitempty"`
	// Value is the scalar the detection is about (the crossing sample, computed rate, or window
	// aggregate — see core.Detection.Value), carried so a raiseAlarm REACT action stamps the alarm
	// with the real triggering value instead of a zero (the slice-5c blocker for enabling raise-alarm
	// dispatch). It is a pointer so "no value" (silence-driven Absence/Duration, Correlation) is
	// distinct from "value is 0.0", and omitted from the wire when absent. Like Severity it is an
	// informational payload, NOT part of the dedup identity below.
	Value *float64 `json:"value,omitempty"`
	// Crossing is the passage a crossing rule found, on its raised edge. NOT part of the dedup identity.
	Crossing *GateCrossing `json:"crossing,omitempty"`
	// TriggeredAt is the PLATFORM time of the input that caused this detection to be emitted: the
	// lesser of the triggering resolved event's ProcessedTime (when the platform received it) and the broker time its message was
	// stored at — for a watermark-fired detection (Absence, Duration, Session, Aggregate) the message
	// that moved the frontier, and for an idle-advance firing the advance's own time. REACT's outbound
	// gate and the outbound-connectors egress limiter both meter the detection's connector actions on
	// it, so a backlog drained after a restart is charged on the timeline it happened on rather than
	// all at once (see core.MeteringTime).
	//
	//   - It is NEVER device time. OccurredTime is written by the device and may be anything within
	//     its tolerance; a rate limiter metered on a time the tenant chooses lets the tenant mint
	//     tokens (core.TenantRateLimiter.AllowAt), so this is only ever a time the platform stamped.
	//   - It is NEVER part of the dedup identity (DedupID) or the idempotency token. A replay
	//     re-stamps it from the replayed message, which carries the same ProcessedTime and broker
	//     time, so it is replay-stable in practice — but identity must not depend on that.
	//   - It is not projected on GraphQL. It is carried on the wire for REACT, and a subscriber that
	//     reads the raw feed sees it.
	//
	// Zero on an event published before it existed; REACT then falls back to the derived event's
	// own broker time.
	TriggeredAt time.Time `json:"triggeredAt,omitzero"`
	// StampedAt is TriggeredAt as DETECT stamped it, set by the REACT consumer before it
	// substitutes a metering time for a missing or implausible stamp. It is not on the wire.
	StampedAt time.Time `json:"-"`
	// ArmedAt is set when core.Detection.Armed is: a command from such an absence is dated by it,
	// the zero time meaning no date. NOT part of the dedup identity.
	ArmedAt *time.Time `json:"armedAt,omitempty"`
	// CAVEAT (dynamic thresholds): the dedup identity does NOT include the resolved threshold. For a
	// rule whose bound comes from a device attribute (slice 4c-3), replay resolves against the CURRENT
	// attribute value, not the value at original event time (see startAttributeView's non-determinism
	// note), so replay is not detection-identical: a detection that fired originally but was still
	// buffered at a crash can be SILENTLY LOST (replay's new value no longer matches), and conversely a
	// detection that did NOT fire originally can be re-derived and PHANTOM-published at the old event
	// time — its (RuleID, Series, Kind, OccurredTime) has no prior counterpart downstream, so it is NOT
	// collapsed. This is the accepted, device/rule-scoped divergence the upstream-embedded-bound fix
	// (deferred) closes; static-threshold rules are unaffected.
}

// GateCrossing is one passage of a device through a gate (rules.TypeCrossing).
type GateCrossing struct {
	Gate      string          `json:"gate"` // the box geofence's token
	Direction rules.Direction `json:"direction"`
	// At is the interpolated instant of the passage.
	At time.Time `json:"at"`
	// Side and Up are where in the opening the device passed: 0 is the centre, 1 the edge to the
	// right of the gate's heading or the top edge, -1 the other.
	Side float64 `json:"side"`
	Up   float64 `json:"up"`
	// GapMillis is the time between the two positions the passage lies between.
	GapMillis float64 `json:"gapMillis"`
	// Speed is metres per second through the gate, never negative.
	Speed float64 `json:"speed"`
}

func gateCrossing(gate string, det core.Detection) *GateCrossing {
	c := det.Crossing
	if c == nil || det.Edge != core.EdgeRaised {
		return nil
	}
	direction := rules.DirectionForward
	if c.Direction == core.DirectionReverse {
		direction = rules.DirectionReverse
	}
	return &GateCrossing{Gate: gate, Direction: direction, At: c.At, Side: c.Side, Up: c.Up,
		GapMillis: float64(c.Gap) / float64(time.Millisecond), Speed: math.Abs(det.Value)}
}

// DedupID is the derived event's broker dedup id (its Nats-Msg-Id): "de." + hex(sha256(RuleID,
// Tenant, Kind, Series, OccurredTime.UnixNano, Edge)) — the identity documented on DerivedEvent,
// and nothing else. TriggeredAt, Severity and Value are excluded: they are payload, not identity,
// and a replay that re-derived one of them differently must still collapse onto the original.
//
// It is what lets the derived-events stream's duplicate window store a detection DETECT
// re-publishes after a restart exactly once, so REACT neither re-dispatches it nor charges the
// tenant's outbound ceiling for it a second time.
func (de DerivedEvent) DedupID() string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%d\x00%s",
		de.RuleID, de.Tenant, de.Kind, de.Series, de.OccurredTime.UTC().UnixNano(), de.Edge)
	return "de." + hex.EncodeToString(h.Sum(nil))
}

// RejectReason is a bounded label for a dropped detection (bounded cardinality per the
// ADR-023 G.3 per-tenant-label DoS lesson — a fixed, small enum, never a tenant/rule value).
type RejectReason string

const (
	// RejectBackstop: the rule's id-tenant prefix disagrees with its owning tenant — a
	// mis-minted/mis-filed rule the tenant backstop refuses to publish (fail-closed).
	RejectBackstop RejectReason = "backstop"
	// RejectOrphan: the rule that produced the detection is no longer in the registry (e.g.
	// removed after it fired but before its buffered detection flushed). Dropped — a tenant
	// cannot be safely attributed to an unknown rule.
	RejectOrphan RejectReason = "orphan"
	// RejectMarshal: the derived-event envelope failed to serialize (practically unreachable
	// for a fixed scalar struct). Dropped — it can never succeed on retry.
	RejectMarshal RejectReason = "marshal"
)

// Metrics is the fan-out/publish observability sink, implemented by the processor (which
// owns the prometheus registration). Bounded cardinality: no per-tenant labels.
type Metrics interface {
	RecordFanout(events, evalErrors, noHeight int)
	RecordDerivedPublished()
	RecordDerivedRejected(reason RejectReason)
	// RecordDerivedPublishAck observes how long one derived publish waited for the broker's
	// positive acknowledgement: the write's own round trip, nothing before it (the detection
	// may have sat in the pending buffer until the checkpoint) and nothing after it (the
	// rule-health write the publish then makes). It is called only for a positive outcome; a
	// failed or timed-out write is counted as a failed checkpoint instead.
	RecordDerivedPublishAck(wait time.Duration)
}

// FireRecorder is the durable per-rule firing sink (ADR-051 slice 7b), implemented by the
// processor over the RuleStat projection. The Publisher calls it once per detection it
// durably publishes so the console rule-health view can show last-fired / fire-count. It is
// OFF the correctness path: a nil recorder disables it, and the implementation swallows write
// errors — a failed stat write must never wedge the publish/checkpoint loop. Unlike Metrics
// it is per-rule, so it lives in a durable table, not a Prometheus series (the ADR-023 G.3
// cardinality guard).
type FireRecorder interface {
	RecordFire(ctx context.Context, ruleID, tenant string, at time.Time, edge string)
}

// dlqMax bounds the in-memory dead-letter ring. The backstop should never fire in correct
// operation (it guards against a generator bug), so a bounded, restart-volatile record plus
// the counter and a loud error log is proportionate; a durable DLQ stream is a Slice-8 ops
// follow-up.
const dlqMax = 128

// DeadLetter records one backstopped detection for operator inspection.
type DeadLetter struct {
	RuleID        string
	OwningTenant  string
	ClaimedTenant string
	Series        string
	At            time.Time
	Reason        RejectReason
}

// Publisher turns drained detections into per-tenant derived events, enforcing the runtime
// tenant backstop at the publish boundary: it derives the sink subject's tenant from the
// rule (via the tenant-scoped writer's context) and refuses to publish when the rule's
// id-tenant prefix disagrees with the tenant it is registered under. A refused detection is
// dead-lettered and counted — never written to a tenant subject — so a mis-generated rule
// cannot leak one tenant's detection onto another's feed.
type Publisher struct {
	writer   messaging.MessageWriter
	reg      *RuleRegistry
	metrics  Metrics
	recorder FireRecorder

	mu  sync.Mutex
	dlq []DeadLetter
}

// NewPublisher builds a derived-event publisher over a tenant-scoped writer.
func NewPublisher(writer messaging.MessageWriter, reg *RuleRegistry, metrics Metrics) *Publisher {
	return &Publisher{writer: writer, reg: reg, metrics: metrics}
}

// SetFireRecorder wires the per-rule firing sink (ADR-051 slice 7b). It is set after
// construction (rather than a constructor param) so the many existing publisher call sites —
// including tests — need no change; a Publisher with no recorder simply records no stats.
func (p *Publisher) SetFireRecorder(r FireRecorder) { p.recorder = r }

// Publish emits one detection as a derived event on its owning tenant's subject. It returns
// a non-nil error ONLY on a retryable broker failure — the caller must then NOT advance the
// checkpoint past the producing message (deliver-before-checkpoint), so a replay re-derives
// and re-emits the detection. A terminal drop (backstop reject, orphan rule, marshal
// failure) returns nil: it is intentional and must not wedge the checkpoint loop.
//
// triggeredAt is stamped on the event as DerivedEvent.TriggeredAt. It is a parameter rather than
// a field of core.Detection on purpose: the engine is replay-correct and never holds a
// wall-derived value, so the processor, which knows which message caused the drain, supplies it.
// The event is written with its DedupID, so a re-publish within the stream's duplicate window
// is stored once.
//
// It is Prepare, Send, Published and RecordFire in sequence: the serial path, one detection at a
// time. The processor's publisher calls the four itself, so that it can overlap the broker waits
// of independent series while keeping everything except Send on its own loop.
func (p *Publisher) Publish(ctx context.Context, det core.Detection, triggeredAt time.Time) error {
	po, ok := p.Prepare(det, triggeredAt, false)
	if !ok {
		return nil
	}
	wait, err := p.Send(ctx, po)
	if err != nil {
		return err
	}
	p.Published(wait)
	// Record the fire for the rule-health projection AFTER a durable publish, so a stat only
	// ever counts a detection that actually reached the feed. It is off the correctness path
	// (the recorder swallows its own errors), so it can never turn a published detection into a
	// retryable failure or a wedged checkpoint.
	p.RecordFire(ctx, po)
	return nil
}

// PreparedOutput is one detection made ready to publish: the derived event's bytes and broker
// dedup id, the backstop-validated tenant whose subject it goes to, and what a rule-health fire
// needs once it is acknowledged. It is immutable once Prepare returns it, which is what lets a
// publish of it run off the loop: nothing in it refers back to the registry or the engine.
//
// 🔴 A RETRY SENDS THIS VALUE AGAIN, NOT A NEW ONE. A publish whose outcome is unknown (a timeout,
// a lost acknowledgement) may already be stored. Re-preparing it from the current registry could
// stamp a different Kind, which is part of the dedup identity, so the broker would store the
// retry as a second, different event. The same bytes under the same id are collapsed.
type PreparedOutput struct {
	// Tenant is the owning tenant, already checked against the rule id's prefix and the token
	// grammar: the subject the event is written to.
	Tenant string
	// RuleID, Series, At and Edge are the detection's identity, for the rule-health fire.
	RuleID string
	Series string
	At     time.Time
	Edge   string
	// Payload is the derived event as written; DedupID is its Nats-Msg-Id.
	Payload []byte
	DedupID string
}

// Prepare runs every publish-boundary check on det and builds its derived event. ok is false
// when the detection is a TERMINAL drop (orphan rule, tenant backstop, invalid tenant token,
// marshal failure); the drop has then already been counted and dead-lettered, and there is
// nothing to publish or retry.
//
// It reads the registry, so it runs on the processor's loop, never in a publish callback.
func (p *Publisher) Prepare(det core.Detection, triggeredAt time.Time, replayed bool) (PreparedOutput, bool) {
	// ADR-057 two-edge model (6d-pre-2b): BOTH edges are now published — a Raised on the rising edge
	// and a Resolved on the falling edge, discriminated by DerivedEvent.Edge and dedup-distinct even at
	// a shared OccurredTime. The REACT dispatcher routes a Resolved to a clear (skipping send-command,
	// which has no falling-edge twin), and the ADR-037 subscriber sees the full lifecycle. A Resolved
	// carries no value (the condition ceased, not a reading).
	sr, ok := p.eligible(det)
	if !ok {
		return PreparedOutput{}, false
	}

	// Kind is stamped from the CURRENT registry rule's Type, not re-derived from det.Kind (the
	// core enum at fire time). On the healthy path they agree. A reused-id def change between fire
	// and publish is the one skew case: a detection already buffered (pendingDets) when the rule's
	// body changed is stamped with the NEW type here. It is a pre-GA, vanishingly-rare edge (RemoveRule
	// drops the engine's UNdrained e.out on a def change, so only detections already drained into the
	// processor's buffer are exposed), and downstream dedups on (rule, series, kind, time, edge) —
	// the full key documented on DerivedEvent, edge included — so the skew is a mis-typed straggler,
	// not a correctness break. Accepted; noted for honesty. A detection already PREPARED keeps the
	// type it was prepared with on every retry (see PreparedOutput).
	de := DerivedEvent{
		Replayed:            replayed,
		Unit:                det.Unit,
		RuleID:              det.RuleID,
		Tenant:              sr.Tenant,
		Kind:                string(sr.Compiled.Type),
		Series:              det.Series,
		OccurredTime:        det.At,
		PreviousClearedTime: det.PreviousFall,
		RaisedTime:          det.RaisedAt,
		Severity:            string(sr.Compiled.Severity),
		Edge:                wireEdge(det.Edge),
		TriggeredAt:         triggeredAt,
		Crossing:            gateCrossing(sr.Compiled.Gate, det),
	}
	// A value rides only on a RAISED edge: a Resolved reports the condition ceased, not a reading. The
	// core never stamps a value on a falling edge today (resolve() emits none), but pinning it here
	// keeps the wire contract true by construction if a future kind's falling edge ever carries one.
	if det.HasValue && det.Edge == core.EdgeRaised {
		v := det.Value // copy the loop-local before taking its address
		de.Value = &v
	}
	if det.Armed {
		at := det.ArmedAt
		de.ArmedAt = &at
	}
	payload, err := json.Marshal(de)
	if err != nil {
		// A fixed-shape struct of scalars does not fail to marshal; if it somehow does, drop
		// (terminal — it can never succeed on retry) and account for it like any other drop.
		log.Error().Err(err).Str("rule", det.RuleID).Msg("Dropping detection that failed to marshal.")
		p.metrics.RecordDerivedRejected(RejectMarshal)
		p.record(DeadLetter{RuleID: det.RuleID, OwningTenant: sr.Tenant, Series: det.Series, At: det.At, Reason: RejectMarshal})
		return PreparedOutput{}, false
	}
	return PreparedOutput{
		Tenant:  sr.Tenant,
		RuleID:  det.RuleID,
		Series:  det.Series,
		At:      det.At,
		Edge:    de.Edge,
		Payload: payload,
		DedupID: de.DedupID(),
	}, true
}

// Recheck re-runs Prepare's eligibility checks for a detection prepared earlier whose publish
// has not been acknowledged, against the registry as it is NOW: the rule may have been removed,
// or its owning tenant may no longer be the one the output was prepared for. false is the same
// terminal drop Prepare makes, already counted and dead-lettered; true means po may be sent
// again exactly as it is. Loop only, like Prepare.
func (p *Publisher) Recheck(det core.Detection, po PreparedOutput) bool {
	sr, ok := p.eligible(det)
	if !ok {
		return false
	}
	if sr.Tenant != po.Tenant {
		// The rule now belongs to a different tenant than the subject its output was built for.
		// Sending the old bytes would write onto a feed the rule is no longer registered under.
		log.Error().Str("rule", det.RuleID).Str("owningTenant", sr.Tenant).Str("preparedTenant", po.Tenant).
			Msg("Tenant backstop: refusing to re-send a detection prepared for a tenant that no longer owns its rule.")
		p.metrics.RecordDerivedRejected(RejectBackstop)
		p.record(DeadLetter{RuleID: det.RuleID, OwningTenant: sr.Tenant, ClaimedTenant: po.Tenant,
			Series: det.Series, At: det.At, Reason: RejectBackstop})
		return false
	}
	return true
}

// eligible is the orphan check and the tenant backstop. A refusal is counted and dead-lettered
// here.
func (p *Publisher) eligible(det core.Detection) (*ScopedRule, bool) {
	sr, ok := p.reg.Lookup(det.RuleID)
	if !ok {
		log.Warn().Str("rule", det.RuleID).Str("series", det.Series).
			Msg("Dropping detection for a rule no longer in the registry (orphan).")
		p.metrics.RecordDerivedRejected(RejectOrphan)
		p.record(DeadLetter{RuleID: det.RuleID, Series: det.Series, At: det.At, Reason: RejectOrphan})
		return nil, false
	}

	// THE TENANT BACKSTOP. The sink subject a detection is published to is scoped to the
	// rule's tenant; that tenant must be exactly the one the rule's id declares. A divergence
	// means a mis-minted/mis-filed rule — publishing it would write onto the wrong tenant's
	// feed. Fail closed: dead-letter, count, drop.
	idTenant, ok := RuleTenant(det.RuleID)
	if !ok || idTenant != sr.Tenant {
		log.Error().Str("rule", det.RuleID).Str("owningTenant", sr.Tenant).Str("claimedTenant", idTenant).
			Msg("Tenant backstop: refusing to publish a detection whose rule-id tenant disagrees with its owning tenant.")
		p.metrics.RecordDerivedRejected(RejectBackstop)
		p.record(DeadLetter{RuleID: det.RuleID, OwningTenant: sr.Tenant, ClaimedTenant: idTenant,
			Series: det.Series, At: det.At, Reason: RejectBackstop})
		return nil, false
	}

	// A tenant token that violates the ADR-042 grammar can never be published: the writer
	// fail-closes on it (core.ValidateToken, the same check WriteMessages runs before splicing
	// a tenant into a subject). Reject it HERE as a TERMINAL backstop drop rather than let the
	// writer's deterministic error surface as a retryable one — otherwise one mis-minted rule
	// whose tenant is internally consistent but malformed would fail every publish attempt,
	// wedge the checkpoint loop, and stall detection for EVERY tenant on the singleton.
	if err := dccore.ValidateToken(sr.Tenant); err != nil {
		log.Error().Err(err).Str("rule", det.RuleID).Str("owningTenant", sr.Tenant).
			Msg("Tenant backstop: refusing to publish a detection for a rule whose tenant token is invalid (ADR-042).")
		p.metrics.RecordDerivedRejected(RejectBackstop)
		p.record(DeadLetter{RuleID: det.RuleID, OwningTenant: sr.Tenant, ClaimedTenant: idTenant,
			Series: det.Series, At: det.At, Reason: RejectBackstop})
		return nil, false
	}
	return sr, true
}

// Send writes one prepared output and waits for the broker's positive acknowledgement,
// returning how long that took. A non-nil error is a failed or UNKNOWN outcome (a timeout may
// have been stored): either way the caller keeps po and sends the same value again.
//
// It is the only part of a publish that may run off the processor's loop: it reads nothing but
// po and the writer, records nothing and calls no recorder. Concurrent Sends need a writer that
// is safe for concurrent use, which the production NATS writer is.
//
// The writer derives the subject from the tenant in context (fail-closed on none), so the sink
// is exactly "{instance}.{po.Tenant}.derived-events" — the backstop-validated tenant.
func (p *Publisher) Send(ctx context.Context, po PreparedOutput) (time.Duration, error) {
	tctx := dccore.WithTenant(ctx, po.Tenant)
	submitted := time.Now()
	if err := p.writer.WriteMessages(tctx, messaging.Message{Value: po.Payload, DedupID: po.DedupID}); err != nil {
		return 0, fmt.Errorf("publish derived event for rule %q: %w", po.RuleID, err)
	}
	return time.Since(submitted), nil
}

// Published counts one positive outcome and its acknowledgement wait. Loop only.
func (p *Publisher) Published(wait time.Duration) {
	p.metrics.RecordDerivedPublishAck(wait)
	p.metrics.RecordDerivedPublished()
}

// RecordFire hands one acknowledged output to the rule-health recorder, when one is wired. Only a
// positively acknowledged publish may be recorded. The processor records them in the order the
// engine produced them, not the order acknowledgements came back in, so two fires of one rule at
// one event time settle its last edge as the serial path does. Loop only.
func (p *Publisher) RecordFire(ctx context.Context, po PreparedOutput) {
	if p.recorder != nil {
		p.recorder.RecordFire(ctx, po.RuleID, po.Tenant, po.At, po.Edge)
	}
}

// record appends to the bounded dead-letter ring, evicting the oldest when full.
func (p *Publisher) record(dl DeadLetter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.dlq) >= dlqMax {
		copy(p.dlq, p.dlq[1:])
		p.dlq[len(p.dlq)-1] = dl
		return
	}
	p.dlq = append(p.dlq, dl)
}

// RemoveTenant drops one tenant's dead-letter entries and reports how many, for the
// ADR-077 erasure.
//
// The ring is small (dlqMax), in-memory, and only ever populated by the backstop refusing a
// detection — a path that should not fire in correct operation. So this is not a large
// residue, and it is worth being explicit about why it is swept anyway: an entry holds the
// tenant's rule id, its device token and the tenant names themselves, and a purge that
// reported the tenant erased while an operator could still read those identifiers out of a
// diagnostic would have made a claim that is not quite true. Between "erase it" and "note
// the exception", erase wins — the deletion record is the durable evidence a purge leaves
// behind, not this.
//
// It matches on EITHER tenant field for the same reason the registry does: the entries the
// backstop writes are precisely the ones where the two disagree.
//
// Takes the mutex: unlike everything else the eviction touches, the ring is shared with the
// publish path rather than owned by the single-writer loop.
func (p *Publisher) RemoveTenant(tenant string) int {
	if tenant == "" {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.dlq[:0]
	for _, dl := range p.dlq {
		idTenant, _ := RuleTenant(dl.RuleID)
		if dl.OwningTenant == tenant || dl.ClaimedTenant == tenant || idTenant == tenant {
			continue
		}
		kept = append(kept, dl)
	}
	removed := len(p.dlq) - len(kept)
	p.dlq = kept
	return removed
}

// DeadLetters returns a copy of the current dead-letter ring (operator inspection).
func (p *Publisher) DeadLetters() []DeadLetter {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]DeadLetter, len(p.dlq))
	copy(out, p.dlq)
	return out
}
