// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package react is DETECT's REACT stage (ADR-051 / ADR-054): the near-stateless dispatcher that
// turns a derived detection event into its authored side effects. It consumes the derived-event
// stream, resolves the rule that fired from the durable rule projection (NOT from the wire event,
// so an action-chain edit takes effect without re-publishing events), and dispatches each of the
// rule's bounded, declarative actions.
//
// REACT is deliberately separate from the DETECT single-writer engine: DETECT is a stateful,
// replay-correct keyed-streaming loop; REACT is a stateless, at-least-once consumer whose only
// durability requirement is that each action dispatch be idempotent under redelivery. (It still
// consumes only on the replica holding the DETECT lease — for its per-process outbound ceiling, not
// for ordering; see ConnectorRateGate.) That
// idempotency is carried by a DETERMINISTIC token (command-delivery is idempotent on the command
// token, ADR-051 slice 5b-1; the alarm fold is upsert-keyed) — so for commands and alarms a
// redelivered event, a DETECT replay that re-publishes the same detection, and a retry after a
// transient failure all collapse downstream rather than double-acting. Alarm and connector
// requests are also published with the action's token as the broker dedup id, on streams whose
// window covers the redelivery span, so a retry's re-publish is stored once. Past that window (a
// replay after a long outage), and inside the connectors service's own at-least-once execution, a
// connector call can still reach its destination twice; the token is forwarded as the
// destination's idempotency key for exactly that remainder. The token is derived from the
// detection's dedup identity plus the action's CONTENT, deliberately NOT its index in the action list: the rule is resolved
// fresh per attempt, so an author reordering the chain between attempts would, under an index-keyed
// token, re-send whichever action now sits at the old index under the old action's token. See
// idempotencyToken for the full argument. Dispatch failures are retried by DEFAULT — the event is
// not acked, and a genuinely un-dispatchable event is bounded by the consumer's redelivery cap
// (poison) — with ONE narrow exception: a sink that returns a *PermanentRejection is stating that
// the downstream service DECIDED the request is invalid, and that decision cannot change under
// redelivery. Those are dropped instead of retried. The asymmetry is deliberate and is not an
// invitation to interpret errors generally: a sink may only raise a permanent rejection from a
// typed verdict the downstream service actually returned, never from a string it recognized.
package react

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Outcome is the disposition of one derived event's dispatch, telling the consumer whether to ack.
type Outcome int

const (
	// Done: every action was dispatched (or a not-yet-enabled action was skipped, or the rule was
	// gone) — ack the event; there is nothing a redelivery would achieve.
	Done Outcome = iota
	// Retry: a failure the dispatcher cannot resolve now (the rule store or a sink was unreachable)
	// — do NOT ack. The event redelivers and EVERY action is attempted again. The tokens make that
	// safe: command-delivery replays a known token, and alarm and connector re-publishes are stored
	// once within their stream's duplicate window. The consumer's redelivery cap bounds a
	// permanently-failing event.
	Retry
)

// RuleResolver resolves a rule's REACT layer by the composed runtime rule id (ADR-051 slice 5b).
// It reads the authoritative rule definition from the durable projection — the same source the
// engine rebuilds from — so the dispatcher never trusts the (leaner, snapshot) wire event for the
// action chain.
type RuleResolver interface {
	// Resolve returns the decoded rule for id. found=false means no such rule is persisted (the
	// rule was removed after the detection fired — an orphan, dropped). A non-nil error is a
	// TRANSIENT store failure: the caller retries, never treating "store down" as "rule gone".
	Resolve(ctx context.Context, ruleID string) (rules.Rule, bool, error)
}

// CommandRequest is one send-command dispatch (ADR-043): a command enqueued for a device, carrying
// the deterministic idempotency Token command-delivery dedups on.
type CommandRequest struct {
	Unit        *core.SourceUnit `json:",omitempty"`
	Tenant      string
	Token       string
	DeviceToken string
	Command     string
	Payload     string
	// ExpiresAt, when non-zero, is the absolute time after which command-delivery must stop trying to
	// deliver the command. Zero ⇒ no expiry sent, and command-delivery's default TTL applies.
	ExpiresAt time.Time
	// Cause is WHY the platform sent the command: the detection that fired and, when the same rule
	// raised one on that detection, the alarm. The dispatcher always sets it. A sink that cannot
	// deliver it (a command-delivery older than the field) sends the command without it, because
	// the actuation matters more than its annotation.
	Cause *CommandCause
}

// Cause kinds. ALARM: the rule that fired also raised an alarm on this detection. RULE: it raised
// none (a rule may send a command without raising an alarm).
const (
	CauseKindAlarm = "ALARM"
	CauseKindRule  = "RULE"
)

// CommandCause is the detection (and alarm) a REACT command was sent because of.
//
// It records what REACT KNOWS when it sends the command, and deliberately not the alarm's token:
// the alarm row is created asynchronously by device-management's contributor fold, and a rule's
// raiseAlarm and sendCommand actions are siblings with no ordering between them, so the token may
// not exist yet. The alarm is named instead by its key — one alarm per (device, alarmKey), whose
// token is stable across cycles. DetectedAt does not by itself name an alarm cycle: another rule
// may have raised the alarm before this detection, so a reader matches a cycle only when the
// alarm's raisedTime is at or before DetectedAt and it was not cleared in between, and otherwise
// treats the cycle as unknown. Kind ALARM says the rule TARGETED the alarm on this detection; it
// does not prove the alarm was created or applied.
type CommandCause struct {
	// Kind is CauseKindAlarm or CauseKindRule.
	Kind string
	// RuleID is the composed runtime rule id that fired (the value DetectionEvent.ruleId serves).
	RuleID string
	// DetectionKind is the rule type (threshold, absence, ...).
	DetectionKind string
	// DetectedAt is the detection's event time, the time its identity is anchored at.
	DetectedAt time.Time
	// TriggeredAt is the platform time DETECT stamped on the triggering input, never device
	// time and never the consumer's substitute for a missing stamp; zero when unknown.
	TriggeredAt time.Time
	// Value is the triggering scalar; nil when the rule shape has none.
	Value *float64
	// AlarmKey is the key of the alarm the rule raised on this detection; set iff Kind is ALARM.
	AlarmKey string
	// PositionDerived is set when the rule tests geofence containment: its firing time says when the
	// device crossed a fence, so command-delivery withholds the cause from a reader without
	// location:read. It fails closed exactly as the alarm's RequiresPosition does.
	PositionDerived bool
}

// PermanentRejection is a sink's report that the downstream service DECIDED the request is
// invalid, in a form that cannot become valid by being sent again: the device does not exist, the
// command is not in the device's published vocabulary, the payload violates its schema.
//
// It exists because the dispatcher's retry-everything default has one genuinely wrong case. A
// permanently-invalid command was retried until the consumer's redelivery cap gave up, which spent
// the whole poison budget on a request that was answered correctly the first time and made a
// deleted device look exactly like a command-delivery outage.
//
// 🔴 IT MAY ONLY BE RAISED FROM A TYPED VERDICT THE DOWNSTREAM SERVICE RETURNED — command-delivery's
// createCommand rejection payload carries a stable code for exactly this purpose. Never from an
// error string, an HTTP status, or a substring match: a wrongly-permanent classification DROPS a
// real actuation with no retry and no record beyond a log line, while a wrongly-transient one costs
// a bounded number of retries. That asymmetry is why the default stays "retry" and why anything a
// sink cannot positively classify must NOT be wrapped in this.
type PermanentRejection struct {
	// Code is the downstream service's machine-readable classification (it is logged and
	// metered, never parsed).
	Code string
	// Reason is the human-readable explanation, relayed verbatim for the log.
	Reason string
}

func (e *PermanentRejection) Error() string {
	return fmt.Sprintf("permanently rejected (%s): %s", e.Code, e.Reason)
}

// CommandSink enqueues a command for a device (ADR-043), implemented over command-delivery. Send
// returns nil on success (a fresh enqueue OR an idempotent replay of an already-enqueued token,
// which command-delivery collapses) and a non-nil error on failure. The dispatcher retries every
// error EXCEPT a *PermanentRejection, which it drops (see PermanentRejection for why the default
// is retry and what a sink must have in hand before it may say otherwise). A repeat with the same
// Token never enqueues a second command (slice 5b-1), which is what makes at-least-once retry safe.
type CommandSink interface {
	Send(ctx context.Context, req CommandRequest) error
}

// AlarmRequest is one alarm-contributor dispatch (ADR-041 / ADR-057): raise/escalate (Edge=raised) or
// clear/de-escalate (Edge=resolved) this rule's contribution to a device's alarm. device-management's
// alarm integrator is an upsert keyed on (device, alarmKey) whose contributor-set mutations are
// idempotent and ordered by (OccurredTime, Edge): an older edge is ignored and at an equal
// OccurredTime a resolve wins a raise (RaiseAlarmRequest.OccurredTime), so an at-least-once
// redelivery converges on contributor activity. Cycle history can still depend on order. Token is not needed
// for that; it lets the broker drop a retry's re-publish before the fold ever sees it.
type AlarmRequest struct {
	Tenant string
	// Token is this edge's dedup key (alarmToken): stable across redeliveries of the same
	// detection, and distinct between its raised and resolved edges. The sink publishes it as the
	// message's broker dedup id.
	Token       string
	DeviceToken string
	AlarmKey    string
	MetricKey   string
	Severity    string
	// RuleID is the CONTRIBUTOR identity the alarm object reference-counts by — a Raised adds/updates
	// this rule's tier, a Resolved removes it, the alarm clears when the set empties (ADR-057). It is
	// the VERSION-FREE stable rule identity (stableContributorID), NOT the composed runtime id: the
	// composed id embeds the profile version token, which rotates every publish, so keying on it would
	// fork a stranded contributor per version (D6). Carried on every edge.
	RuleID string
	// Edge is "raised" (rising) or "resolved" (falling) — runtime.EdgeRaised / EdgeResolved. A raised
	// request raises/escalates; a resolved request removes this rule's contribution (and clears the
	// alarm if it was the last contributor).
	Edge                string
	OccurredTime        time.Time
	PreviousClearedTime time.Time
	RaisedTime          time.Time
	// Value is the triggering scalar the detection carried, stamped on the alarm so a re-raise
	// annotates the real last value rather than a zero. It is nil when the rule shape has none — a
	// silence-driven absence/duration fire, or a metric-less raw-CEL leaf — and device-management then
	// leaves the alarm's last value NULL rather than writing a fabricated 0. A value-bearing rule
	// (threshold/repeating crossing sample, deltaRate/aggregate computed scalar) carries a real value.
	// A resolved edge carries no value (the condition ceased, not a reading).
	Value *float64
	// Optional provenance for the display fields on the resulting Alarm.
	DisplaySource *dmcontract.AlarmDisplaySource
	// RequiresPosition is set, on both edges, when the rule's condition tests geofence
	// containment (rules.CompiledRule.RequiresPosition). device-management marks the alarm with it
	// and withholds the alarm from a caller without location:read, on the same judgement that
	// withholds the rule's live detections from that caller (graphql/detection_position_filter.go).
	RequiresPosition bool
}

// AlarmSink raises/escalates or clears/de-escalates an alarm contributor for a device (ADR-041 /
// ADR-057), implemented by publishing an alarm request to device-management (slice 5c / 6d-pre-2c).
// Dispatch returns a non-nil error on any failure; the dispatcher retries every error (the event
// redelivers, the idempotent contributor upsert makes the re-run safe). A nil AlarmSink means alarm
// dispatch is DISABLED, and the dispatcher treats a raiseAlarm action (and its paired resolve) as
// recognized-but-inert. That is a TEST-ONLY configuration now: since the 6d cutover the sink is
// always wired in production (see NewDispatcher), because it needs only a NATS writer and there is
// no peer evaluator left to double-raise against.
type AlarmSink interface {
	Dispatch(ctx context.Context, req AlarmRequest) error
}

// ConnectorRequest is one outbound-connector dispatch (ADR-060): a rendered httpCall/publish action
// to hand to the outbound-connectors service over NATS. REACT does NOT execute it (no HTTP call, no
// broker publish, no secret resolution here) — it publishes a durable connector-dispatch request that
// the dedicated service consumes, so the heavy connector dep-tree and any credential handling stay out
// of this replay-correct binary (ADR-060 §4). It carries the CEL payload template ALREADY RENDERED to
// bytes (so the connectors service never imports cel — the determinism/supply-chain firewall) plus the
// deterministic idempotency Token. The sink publishes the Token as the broker dedup id, so a re-publish
// within connector-dispatch's duplicate window is stored once; the connectors service also forwards it
// to the destination, which is the only thing that can collapse a duplicate past that window.
type ConnectorRequest struct {
	Tenant       string
	DeviceToken  string
	RuleID       string
	Edge         string
	OccurredTime time.Time
	// TriggeredAt is the time this dispatch was metered on at the source (runtime.DerivedEvent's
	// TriggeredAt, normalized by the REACT consumer through core.MeteringTime). It rides the wire so
	// the outbound-connectors egress limiter meters the SAME time rather than the dispatch's arrival.
	TriggeredAt time.Time
	// Token is the content-addressed idempotency key (idempotencyToken) — the SAME token family the
	// command sink dedups on. The sink publishes it as the broker dedup id, so REACT's own re-publish on
	// a redelivery is stored once within connector-dispatch's duplicate window. outbound-connectors
	// executes every dispatch it receives and forwards the key to the destination, so a duplicate the
	// window does not cover (an older replay, the connectors service's own retry) collapses only at a
	// destination that honours it.
	Token string
	// Payload is the rendered template output (the request body / message payload). Empty when the
	// action declares no template — the connectors service then sends an empty body.
	Payload string
	// Action is the resolved connector action (httpCall or publish variant) the sink flattens onto the
	// wire. Passing the authored action keeps all wire-shaping in the sink (one place), and the
	// dispatcher free of transport detail.
	Action rules.Action
}

// ConnectorSink hands a rendered connector action to the outbound-connectors service (ADR-060),
// implemented by publishing a connector-dispatch request onto the per-tenant NATS subject the service
// consumes. Dispatch returns a non-nil error on any failure (a marshal or broker-write failure); the
// dispatcher retries every error (the event redelivers and the request is published again under the
// same Token, which the stream's duplicate window collapses), so the sink need not classify. A nil ConnectorSink DISABLES connector dispatch: an httpCall/publish
// action is then recognized-but-inert (RecordNotEnabled), exactly like a nil command/alarm sink.
type ConnectorSink interface {
	Dispatch(ctx context.Context, req ConnectorRequest) error
}

// ConnectorRateGate is the per-tenant OUTBOUND egress cost-gate charged at the SOURCE (ADR-060
// SD-3). Before REACT publishes a connector-dispatch (httpCall/publish), it charges the
// tenant's outbound budget; a false result means over-quota, and the action is SHED at the source,
// NOT retried — so a runaway rule cannot flood the connector-dispatch stream and the downstream
// outbound-connectors service. It is a non-blocking test, never a wait: REACT's at-least-once
// derived-event consumer must not block on egress. A shed skips ONLY this connector action — other
// actions of the same detection still fire, and the event is acked, so a shed connector action does
// NOT wedge or redeliver the event. The shed is reported in Result.Shed, and the REACT consumer
// dead-letters it within a budget. A nil gate DISABLES source-charging (every connector dispatch is
// admitted); the outbound-connectors egress limiter still meters as the defense-in-depth backstop.
// *core.TenantRateLimiter satisfies this, kept as a narrow interface so this replay-correct package
// does not depend on core's limiter type.
//
// CLOCK. The gate meters on the derived event's TriggeredAt, not on arrival: REACT drains a backlog
// back to back after a restart, rollout or failover, and charged at arrival a compliant tenant's
// whole backlog lands at one instant — the burst passes and the rest is shed. TriggeredAt is a
// PLATFORM time devices cannot write: DETECT stamps it from the triggering resolved event's
// ProcessedTime and broker append time, and only event-sources, its adapter and device-state stamp
// ProcessedTime: event-sources with the capture stream's broker append time (else its own now()),
// the others with their own now(). Each is a platform clock no device can write; broker grants
// confine a device to its own events topic.
// The core limiter's mark bounds rewinds from clock skew between pods, replay and redelivery (the
// times fed here are not monotonic). The mark does NOT protect a forgeable clock, so TriggeredAt
// must never be derived from device data — OccurredTime would let a tenant mint tokens.
//
// DETERMINISM (ADR-056 boundary): charging a wall-clock rate limiter here is safe because REACT holds
// NO replay-correct state — it is a separate, at-least-once, DECOUPLED consumer of the derived-event
// stream (unlike the DETECT single-writer loop). A shed is a dropped SIDE EFFECT, never a mutation of
// engine state, so it cannot diverge a replay. One consequence of at-least-once: if ANY other action
// of the same detection fails, the whole event redelivers and every connector action of it is
// charged again on each re-run, at the bucket's mark — its re-publish is deduplicated at the stream,
// but the charge is not. That is a bounded over-count (at most MaxDeliver charges per action per
// detection), and it follows a routine condition, not only an outage: a tenant at its held-command
// ceiling keeps a [sendCommand, httpCall] rule retrying, and each retry spends outbound budget the
// tenant's other rules may then be shed for. A re-charge on a later attempt can also shed an action
// whose first attempt was published, and a shed letter written on the final Done then names an
// action that did go out. Both are accepted costs of keeping the gate a pure per-attempt test.
// Charging only a first delivery was the alternative, and it is worse: an action shed on that
// delivery would then be published UNCHARGED on a retry, which weakens the ceiling rather than
// over-counting against it.
//
// SCOPE: the gate (and its resolver cache) is PER-PROCESS. REACT's reader is gated on the DETECT
// lease (main.go, newReactReader), so only the replica that detects dispatches, and the gate is
// charged on that one replica: the configured per-tenant ceiling is the effective one at any replica
// count. During a lease handover both the old and the new owner can dispatch for up to about five
// seconds, and each charges its own bucket in that window. If REACT is ever scaled out as a queue
// group instead (post-GA, ADR-052), N replicas would each hold their own bucket and the effective
// source ceiling would become N× the configured value — at which point this gate would need a
// shared limiter (or a per-replica fraction) to keep matching the sink-side egress limiter it is
// sized against.
type ConnectorRateGate interface {
	AllowAt(tenant string, at time.Time) bool
}

// ShedAction is one action refused at the source: its kind (sendCommand, httpCall or publish, the
// metric enum) and its idempotency token, which is what distinguishes two shed actions of one event.
type ShedAction struct {
	Kind  string
	Token string
	// Code is the command policy reason; empty retains the connector "shed" vocabulary.
	Code string
}

// ReasonCode preserves the existing connector outcome while distinguishing
// command-rate refusals, feedback loops, and safety-state capacity refusals.
func (s ShedAction) ReasonCode() string {
	if s.Code != "" {
		return s.Code
	}
	return "shed"
}

// FailedAction is one action whose sink failed on this attempt: its kind (the metric enum:
// "sendCommand", "raiseAlarm", "clearAlarm", "httpCall", "publish") and the token it was sent under
// — the same token the sink dedups on, so an operator can match it downstream.
type FailedAction struct {
	Kind  string
	Token string
}

// Result is the disposition of one derived event's dispatch: whether the consumer may ack it, the
// actions source policy refused on this attempt, and the actions whose sink failed on it.
// Shed is reported on a Retry too, but a consumer letters each shed only on Done — a Retry re-runs
// the whole event, sheds included — and names the final attempt's sheds in the exhausted letter.
type Result struct {
	Outcome Outcome
	Shed    []ShedAction
	// Failed lists, in rule order, every action whose sink failed on this attempt. Outcome is
	// Retry exactly when Failed is non-empty, or when the rule could not be read at all (then no
	// action was attempted and Failed is empty).
	Failed []FailedAction
}

// Metrics is the REACT observability sink (bounded cardinality — no per-tenant labels, the ADR-023
// G.3 lesson). action is a fixed, small enum ("sendCommand"/"raiseAlarm"/"clearAlarm"/"httpCall"/
// "publish" — "clearAlarm" is the structural falling-edge clear, ADR-057), never a tenant/rule value.
type Metrics interface {
	// RecordDispatched: one action successfully handed to its sink (includes idempotent replays,
	// which command-delivery and the streams' duplicate windows collapse — so it counts accepted
	// ATTEMPTS). Every action is attempted on every delivery, so while one action of a detection
	// keeps failing, its siblings are counted again on each retry, up to MaxDeliver times each.
	RecordDispatched(action string)
	// RecordOrphan: one derived event whose rule was gone from the projection (nothing dispatched).
	RecordOrphan()
	// RecordNotEnabled: one action recognized but whose sink is disabled (nil) — in production that
	// means send-command on a deploy without command-delivery configured, or a connector action
	// (httpCall/publish) on a deploy without the connector writer. The alarm sink is always wired
	// since the 6d cutover, so raiseAlarm/clearAlarm reach this only in a test configuration.
	RecordNotEnabled(action string)
	// RecordConnectorShed: one connector dispatch ATTEMPT (httpCall/publish) shed at the source for
	// being over the tenant's outbound egress quota (ADR-060 SD-3). Per-attempt, not per permanently-
	// dropped action: a sibling-failure redelivery may shed this action on one attempt and admit it on
	// a later one. action is the same "httpCall"/"publish" enum — no per-tenant label (the ADR-023 G.3
	// cardinality lesson).
	RecordConnectorShed(action string)
	// RecordCommandRefused counts a policy refusal (result="unwanted"), by a fixed reason.
	RecordCommandRefused(reason string)
	// RecordPermanentlyRejected: one action DROPPED because the downstream service returned a
	// typed rejection that a retry cannot change (a *PermanentRejection) — today, a
	// send-command for a device that no longer exists or a command outside the device's
	// published vocabulary. It counts a permanently-dropped action, unlike RecordConnectorShed
	// which counts an attempt that a later redelivery may still admit. A non-zero rate here is
	// an AUTHORING defect (a rule pointed at commands its devices cannot accept), not an
	// infrastructure one — which is exactly why it must be countable separately from the
	// retries it replaces. The label is the same fixed action enum, never a tenant or rule
	// value, and never the rejection code (that is logged, not labelled).
	RecordPermanentlyRejected(action string)
	// RecordDropped: one action SKIPPED without being attempted, by a fixed reason enum
	// (never a tenant, rule or action-type value): "unknown_kind" (the definition carries an
	// action type no case handles) or "invalid_action" (a known kind whose stored configuration
	// the publish gate would refuse). Both are unreachable for a gate-validated rule, so any
	// non-zero count means a forged or hand-edited definition (or a build older than the rule)
	// and must be visible rather than a silent return.
	RecordDropped(reason string)
}

// DropUnknownKind is the RecordDropped reason for an action whose type no dispatch case handles.
const DropUnknownKind = "unknown_kind"

// DropInvalidAction is the RecordDropped reason for an action of a known kind whose stored
// configuration the publish gate would refuse (today: a sendCommand expiresAfter that does not
// parse or lies outside its bounds). Like DropUnknownKind it is unreachable for a gate-validated
// rule, so a non-zero count means a definition that never passed the gate.
const DropInvalidAction = "invalid_action"

// The reasons below are reported only to a WithDropObserver observer, never to Metrics: live REACT
// logs these skips, and its metric vocabulary is unchanged.
const (
	// DropMissingVariant: an action whose declared type has no payload variant.
	DropMissingVariant = "missing_variant"
	// DropGuardError: an action guard that failed to build or errored at evaluation.
	DropGuardError = "guard_error"
	// DropRenderError: a connector payload template that failed to build or errored.
	DropRenderError = "render_error"
	// DropAlarmKeyError: an alarm-key template that failed to build or yield a usable key.
	DropAlarmKeyError = "alarm_key_error"
)

// Dispatcher turns a derived event into its authored actions. It holds no per-detection state —
// idempotency lives in the deterministic token the command sink dedups on (and the upsert-keyed
// alarm) — so for commands and alarms it would be safe to run as a queue group. It is not run that
// way: its reader consumes only on the replica holding the DETECT partition lease (main.go,
// newReactReader), which is what keeps the per-process ConnectorRateGate charged once rather than
// once per replica.
// Each action kind has its own sink; a nil sink means that kind is DISABLED and
// its actions are recognized-but-inert (RecordNotEnabled), so send-command and raise-alarm are
// independently gateable.
type Dispatcher struct {
	resolver   RuleResolver
	commands   CommandSink
	alarms     AlarmSink
	connectors ConnectorSink
	// connectorRate is the SOURCE-side per-tenant outbound egress cost-gate (ADR-060 SD-3); nil
	// disables rate charging for connectors. See ConnectorRateGate.
	connectorRate ConnectorRateGate
	// commandRate has the same sizing as connectorRate, but an independent allowance.
	commandRate       ConnectorRateGate
	commandLoop       *commandLoopGuard
	commandSimulation bool
	metrics           Metrics

	// now is the clock a command's expiry is measured from. Injectable so a test can pin it.
	now func() time.Time

	// log is where a fail-closed drop is reported (the process logger by default, WithLogger).
	log zerolog.Logger
	// onDrop, when set (WithDropObserver), is told the reason of every action skipped fail-closed.
	onDrop func(reason string)

	// templates caches a compiled payload-template program per distinct template source (ADR-060),
	// mirroring the guard cache below: the dispatcher resolves rules.Rule (not a compiled form) fresh
	// per event, so without a cache it would recompile a connector action's CEL template on every
	// dispatch. Same monotonic, publish-gated growth bound as guards (a template string can only enter
	// via a rule that cleared the publish cost gate — never attacker-controlled at dispatch), so no
	// eviction. sync.Map for lock-free reads on the concurrent dispatch path.
	templates sync.Map // template source string → *rules.CompiledTemplate

	// guards caches a compiled guard program per distinct guard source (rules.Action.Guard), keyed by
	// the source string. The dispatcher resolves rules.Rule (not a compiled form) fresh per event, so
	// without a cache it would recompile every guard on every dispatch — instead a guard compiles once
	// and is reused. It grows MONOTONICALLY: every distinct guard string ever dispatched is retained for
	// the process lifetime (there is no eviction), so republish churn and since-deleted rules leave their
	// programs resident. That growth is slow and publish-gated (a guard string is not attacker-controlled
	// at dispatch — it can only enter via a rule that cleared the publish cost gate), so it is bounded in
	// practice by the distinct guards a tenant set authors, not the event rate. sync.Map for lock-free
	// reads on the concurrent (queue-group) dispatch path.
	guards sync.Map // guard source string → *rules.CompiledGuard

	// alarmKeys caches a compiled alarm-key template per distinct source, on exactly the same terms as
	// templates/guards above (publish-gated, monotonic, no eviction, lock-free reads). It is a separate
	// cache rather than a shared one with templates because the two compile against DIFFERENT
	// environments — an alarm key sees `series` alone (rules/alarmkey.go) — so one source string could
	// legitimately mean two different programs, and sharing the map would hand an alarm key a program
	// built against the wider guard env.
	alarmKeys sync.Map // alarm-key template source string → *rules.CompiledAlarmKeyTemplate

	// positions caches whether a rule tests geofence containment (AlarmRequest.RequiresPosition),
	// keyed by the rule's whole encoded definition WITH its id, so a rule id reused for a different
	// definition (a profile deleted and created again) can never be answered from the old one. Same
	// publish-gated, monotonic growth as the caches above.
	positions sync.Map // encoded rule → bool
	// crossings stores passages through gates; nil records none.
	crossings CrossingSink
}

// NewDispatcher builds a REACT dispatcher over a rule resolver and its action sinks. Any sink may be
// nil to disable that action kind: a nil commands sink disables send-command, a nil alarms sink
// disables raise-alarm, a nil connectors sink disables httpCall/publish (ADR-060). In production since
// 6d the alarms sink is always wired (the sole alarm-raise path); a nil alarms sink is a test-only
// configuration. A dispatcher with all sinks nil dispatches nothing (every action inert). connectorRate
// is the SOURCE-side outbound egress cost-gate (ADR-060 SD-3); a nil gate disables source-charging
// (every connector dispatch admitted, metered only by the downstream outbound-connectors egress limiter).
func NewDispatcher(resolver RuleResolver, commands CommandSink, alarms AlarmSink, connectors ConnectorSink, connectorRate ConnectorRateGate, metrics Metrics, opts ...Option) *Dispatcher {
	d := &Dispatcher{resolver: resolver, commands: commands, alarms: alarms, connectors: connectors, connectorRate: connectorRate, metrics: metrics, now: time.Now, log: log.Logger, commandLoop: newCommandLoopGuard()}
	for _, o := range opts {
		o(d)
	}
	return d
}

// Option configures a Dispatcher at construction.
type Option func(*Dispatcher)

// WithCommandRateGate sets the command-only source gate. Production supplies a separate
// limiter with the same defaults and tenant overrides as the connector gate. A nil gate
// disables command rate charging; it never falls back to the connector allowance.
func WithCommandRateGate(gate ConnectorRateGate) Option {
	return func(d *Dispatcher) { d.commandRate = gate }
}

// CrossingSink stores a passage through a gate. It must store one however often it is told of it: an
// event redelivers whenever one of its actions fails.
type CrossingSink interface {
	RecordCrossing(ctx context.Context, tenant, device string, crossing runtime.GateCrossing) error
}

// WithCrossings records every passage a crossing rule finds, whatever the rule's actions are. Without
// it passages are not recorded, which is what the rule evaluator needs.
func WithCrossings(sink CrossingSink) Option { return func(d *Dispatcher) { d.crossings = sink } }

// WithClock replaces the clock for command expiry and the loop window (time.Now by default). It exists
// for the one caller that dispatches into recording sinks in VIRTUAL time, the rule evaluator
// (internal/evaluate), where an expiry computed from the wall clock would differ on every run and a
// test of "the command expires in 15m" could never be repeated. The function is called once per
// sendCommand dispatch, so a caller may close over a value it moves between dispatches.
func WithClock(now func() time.Time) Option { return func(d *Dispatcher) { d.now = now } }

// WithLogger sends the dispatcher's fail-closed drop reports to l instead of the process logger. The
// rule evaluator passes a quiet logger: a tenant's test of a malformed rule is reported to the tenant
// in the result, not written to the service log once per evaluated edge.
func WithLogger(l zerolog.Logger) Option { return func(d *Dispatcher) { d.log = l } }

// WithDropObserver is told the reason (one of the Drop* constants) of every action the dispatcher
// skips fail-closed: a missing payload variant, an invalid stored setting, a guard, payload template
// or alarm-key template that failed, an unknown action type. Live REACT counts some of these in its
// metrics and logs all of them; the evaluator needs every one in its result, because a test that
// silently lost an action would report "no command was sent" as if the rule had decided so.
func WithDropObserver(f func(reason string)) Option { return func(d *Dispatcher) { d.onDrop = f } }

// dropped reports a fail-closed skip to the observer, when there is one.
func (d *Dispatcher) dropped(reason string) {
	if d.onDrop != nil {
		d.onDrop(reason)
	}
}

// Dispatch handles one derived event, returning whether the consumer may ack it (Done) or must let
// it redeliver (Retry). It resolves the rule that fired and attempts EVERY action, in list order,
// whatever happened to the others. A sink failure is recorded in Result.Failed and does not stop the
// loop, so one failing action cannot hold back its siblings. The event is then left for redelivery,
// which attempts every action again: the already-dispatched ones collapse on their tokens
// (command-delivery's replay, the alarm and connector streams' duplicate window). There is
// deliberately no way for one action to depend on another's success. An orphan rule never wedges
// the loop.
//
// ctx bounds every sink call. The consumer gives it the delivery's ack deadline, so an attempt
// against hung sinks ends with its delivery instead of running on into the next one. Within that
// deadline each action gets its SHARE (actionContext): the time left divided by the actions left,
// so a sink that hangs to its own timeout cannot spend the time of the actions listed after it. One
// deadline for the whole list would bring the order dependence back under hung rather than failing
// sinks: a command-delivery that answers nothing times each sendCommand out at its client's own
// limit, and a few of those listed before a raiseAlarm would use up every delivery's deadline, so
// the alarm would fail fast on an expired context on every attempt and never be raised. A share is
// a ceiling, not a reservation — an action that finishes early leaves its unused time to the ones
// after it.
//
// EDGE ROUTING (ADR-057). The detection's edge selects which side effects fire:
//   - a RAISED (rising) edge dispatches every action — raiseAlarm raises/escalates, sendCommand sends.
//   - a RESOLVED (falling) edge dispatches ONLY the paired clear for each raiseAlarm action (the
//     clearAlarm is structural, not a materialized action: a rule that declares raiseAlarm implicitly
//     clears the SAME alarm key on its falling edge). sendCommand has NO falling-edge twin — a command
//     is a one-shot side effect, so a Resolved must not re-send it (which would double-fire the LIVE
//     send-command path, slice 5b). This is the load-bearing correctness point of enabling Resolved on
//     the wire.
func (d *Dispatcher) Dispatch(ctx context.Context, ev runtime.DerivedEvent) Result {
	var res Result
	// Before the rule is read: a passage happened, whether or not the rule that found it still exists.
	if ev.Crossing != nil && d.crossings != nil {
		if err := d.crossings.RecordCrossing(ctx, ev.Tenant, ev.Series, *ev.Crossing); err != nil {
			d.log.Warn().Err(err).Str("rule", ev.RuleID).Str("gate", ev.Crossing.Gate).
				Msg("REACT: could not record a gate crossing; the event is retried.")
			res.Failed = append(res.Failed, FailedAction{Kind: "recordCrossing", Token: ev.DedupID()})
		}
	}
	rule, found, err := d.resolver.Resolve(ctx, ev.RuleID)
	if err != nil {
		// Transient store failure — retry. Dropping the actions here would silently lose every
		// side effect for a detection whenever the rule store hiccups.
		res.Outcome = Retry
		return res
	}
	if !found {
		// The rule was removed after the detection fired and before REACT resolved it. There is
		// nothing to dispatch and a retry cannot bring it back — drop (count) and ack.
		d.metrics.RecordOrphan()
		return res.settled()
	}
	for i, a := range rule.Actions {
		actx, cancel := actionContext(ctx, len(rule.Actions)-i)
		d.dispatchAction(actx, ev, rule, a, &res)
		cancel()
	}
	return res.settled()
}

// settled sets the outcome from the recorded failures, so the two cannot disagree.
func (r Result) settled() Result {
	r.Outcome = Done
	if len(r.Failed) > 0 {
		r.Outcome = Retry
	}
	return r
}

// actionContext bounds one action's sink call to its share of ctx's deadline: the time left divided
// by remaining, the number of actions not yet attempted including this one. A ctx with no deadline
// is returned as is, and so is one whose deadline has already passed, since there is nothing left
// to share and the call fails fast on it either way.
func actionContext(ctx context.Context, remaining int) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok || remaining < 1 {
		return ctx, func() {}
	}
	left := time.Until(deadline)
	if left <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, left/time.Duration(remaining))
}

// dispatchAction dispatches one action for the event's edge (see Dispatch). A sink failure is
// recorded in res.Failed and a source-gate shed in res.Shed. Everything else — a success, a disabled
// action kind (nil sink → inert, counted), an action with no effect on this edge (sendCommand on a
// Resolved), a permanent rejection, and an unknown action (unreachable for a gate-validated rule) —
// records nothing. The rule is passed so a raiseAlarm action can read the rule-level severity +
// watched metric it raises with.
func (d *Dispatcher) dispatchAction(ctx context.Context, ev runtime.DerivedEvent, rule rules.Rule, a rules.Action, res *Result) {
	resolved := ev.Edge == runtime.EdgeResolved
	switch a.Type {
	case rules.ActionSendCommand:
		// Same defensive nil-guard as the raiseAlarm branch below, and for exactly the same reason: the
		// publish gate's populatedVariants check is NOT re-run when a rule is decoded from the durable
		// projection, so a hand-edited row declaring type sendCommand with no sendCommand payload
		// reaches the bare dereference in the CommandRequest literal and nil-panics the shared consumer
		// loop into a redelivery crash-loop. Guarding one variant and not its sibling leaves the class
		// open, which is what happened here.
		if a.SendCommand == nil {
			d.log.Error().Str("rule", ev.RuleID).
				Msg("REACT: dropping a sendCommand action whose payload variant is missing (malformed/forged rule).")
			d.dropped(DropMissingVariant)
			return
		}
		if resolved {
			// A command has no falling-edge twin: the Resolved reports the condition ceased, which is
			// not a fresh trigger to re-send. Skip (no metric — it is a routine non-effect, not a drop).
			// A REPLAYED Raised is not skipped: it may be the only delivery of a command the crash
			// interrupted, and its idempotency token collapses it downstream if it was not.
			return
		}
		if d.commands == nil {
			d.metrics.RecordNotEnabled("sendCommand")
			return
		}
		if !d.guardAllows(ev, a) {
			// The action's branch guard evaluated false for this detection — a routine, deterministic
			// non-effect (like sendCommand on a Resolved). Skip and ack; a redelivery re-evaluates the
			// same guard to the same bit, so there is nothing a retry would change.
			return
		}
		// A stored rule is re-parsed here because the publish gate is not re-run on decode. An
		// out-of-range value is dropped (fail closed) rather than sent with no expiry or a clamped one.
		expiry, err := rules.ParseCommandExpiry(a.SendCommand.ExpiresAfter)
		if err != nil {
			d.log.Error().Err(err).Str("rule", ev.RuleID).
				Msg("REACT: dropping a sendCommand action with an invalid expiresAfter (malformed/forged rule).")
			d.metrics.RecordDropped(DropInvalidAction)
			d.dropped(DropInvalidAction)
			return
		}
		sentAt := d.now()
		req := CommandRequest{
			Tenant:      ev.Tenant,
			Token:       idempotencyToken(ev, a),
			DeviceToken: ev.Series,
			Command:     a.SendCommand.Command,
			Payload:     a.SendCommand.Payload,
			Cause:       d.commandCause(ev, rule),
			Unit:        sourceUnit(ev),
		}
		if expiry > 0 {
			// Wall clock at enqueue, deliberately NOT the event's time: the expiry bounds how long
			// the command waits for delivery, and that wait starts when the command is enqueued.
			req.ExpiresAt = sentAt.Add(expiry)
		}
		if code := d.commandRefusal(ev, sentAt); code != "" {
			d.metrics.RecordCommandRefused(code)
			res.Shed = append(res.Shed, ShedAction{Kind: "sendCommand", Token: req.Token, Code: code})
			// The metric counts every refusal; the consumer budgets individual dead
			// letters and summarizes excess, just like connector sheds. No per-refusal
			// log: a looping rule must not turn this into another unbounded sink.
			return
		}
		if err := d.commands.Send(ctx, req); err != nil {
			var permanent *PermanentRejection
			if errors.As(err, &permanent) {
				// command-delivery DECIDED this command is invalid, and redelivering the same
				// event produces the same deterministic request and the same verdict. Drop it
				// (ack-progress) rather than spending the consumer's whole redelivery budget
				// re-asking a question that has been answered — which is what made a deleted
				// device indistinguishable from command-delivery being down. Logged at warn
				// because a rule firing at a device that cannot accept its command is an
				// AUTHORING defect the operator has to see; the metric makes it countable.
				d.log.Warn().Str("tenant", ev.Tenant).Str("device", ev.Series).
					Str("command", a.SendCommand.Command).Str("code", permanent.Code).
					Str("reason", permanent.Reason).
					Msg("REACT send-command permanently rejected; dropping (a retry cannot change the verdict).")
				d.metrics.RecordPermanentlyRejected("sendCommand")
				return
			}
			res.Failed = append(res.Failed, FailedAction{Kind: "sendCommand", Token: req.Token})
			return
		}
		d.metrics.RecordDispatched("sendCommand")
		return
	case rules.ActionRaiseAlarm:
		// A raiseAlarm action is dispatched on BOTH edges: a Raised raises/escalates this rule's
		// contribution, a Resolved (the structural clearAlarm pairing) removes it. The alarm object
		// integrates the per-rule edges into the (device, alarmKey) lifecycle (slice 6d-pre-2c).
		action := "raiseAlarm"
		if resolved {
			action = "clearAlarm"
		}
		if d.alarms == nil {
			// No alarm sink (a test-only configuration; production always wires it since 6d).
			// Count it so its inertness is observable rather than silent.
			d.metrics.RecordNotEnabled(action)
			return
		}
		if !resolved && !d.guardAllows(ev, a) {
			// Guarded out on the RISING edge → do not raise this contribution. The guard is consulted
			// ONLY here, never on the falling edge: a raiseAlarm's Resolved is the STRUCTURAL clear of
			// the same alarm key, and gating that would strand an alarm active forever if the guard's
			// inputs changed between the raise and the resolve. Because we did not raise, no contributor
			// exists, so the always-dispatched falling-edge clear is a harmless idempotent no-op — the
			// contributor upsert removes a contribution that was never added.
			return
		}
		// The VERSION-FREE stable rule identity keys BOTH the default alarm key AND the contributor: the
		// composed rule id embeds the profile VERSION token, which rotates on EVERY publish, so keying on
		// it would fork a fresh alarm-object CONTRIBUTOR per version and strand the old one ACTIVE forever
		// (the D6 blocker). The stable identity is the correct one-logical-rule-across-versions key — the
		// new version's edges update the SAME contributor and clear it, exactly as StableRuleKey does for
		// the alarm key (ADR-041 dec 3). This is safe because a device's EVENT-driven kinds only fire for
		// its active version (the fan-out scopes by ProfileVersionToken), so old and new never race a
		// genuine event edge. The one exception is FRONTIER-triggered firings (Duration/Session timers,
		// Aggregate pane-closes) of a superseded-but-retained version, which ride the shared watermark
		// even while starved of events — those are dropped upstream at publish by the version gate
		// (processor.dropSupersededDetections / VersionSuperseded) so they can't contribute a false edge
		// (e.g. a stale unsatisfied pane-close resolving the active version's raise at the same timestamp).

		// Defensive nil-guard, mirroring the connector branch below and added for the same reason: the
		// publish gate's populatedVariants check is NOT re-run when a rule is decoded from the durable
		// projection, so a hand-edited row declaring type raiseAlarm with no raiseAlarm payload can
		// reach here and would nil-panic the shared consumer loop into a redelivery crash-loop (there is
		// no recover on it). Drop it fail-closed, exactly as the default case drops an unknown action.
		if a.RaiseAlarm == nil {
			d.log.Error().Str("rule", ev.RuleID).
				Msg("REACT: dropping a raiseAlarm action whose payload variant is missing (malformed/forged rule).")
			d.dropped(DropMissingVariant)
			return
		}

		// Resolve the key BEFORE the sink call, on BOTH edges, from the same inputs. An alarm-key
		// template reads only the series (rules/alarmkey.go), which is identical on a rule's rising and
		// falling edge, so the raise and its structural clear are guaranteed to name the same alarm —
		// the property the whole restricted vocabulary exists to buy. A resolution failure is therefore
		// also identical on both edges: it means this rule never raised anything for this device, so
		// skipping the clear too strands nothing.
		alarmKey, ok := d.resolveAlarmKey(ev, a.RaiseAlarm)
		if !ok {
			return
		}
		contributorID := stableContributorID(ev.RuleID)
		req := AlarmRequest{
			RequiresPosition:    d.requiresPosition(ev, rule),
			Tenant:              ev.Tenant,
			Token:               alarmToken(ev, a),
			DeviceToken:         ev.Series,
			AlarmKey:            alarmKey,
			MetricKey:           ruleMetric(rule),
			Severity:            string(rule.Severity),
			RuleID:              contributorID,
			Edge:                edgeOrRaised(ev.Edge),
			OccurredTime:        ev.OccurredTime,
			PreviousClearedTime: ev.PreviousClearedTime,
			Value:               ev.Value,
			DisplaySource:       alarmDisplaySource(ev, rule),
		}
		// Guards gate only the rise. Its structural clear must never invent
		// a raise that the guard might have refused.
		if resolved && a.Guard == "" {
			req.RaisedTime = ev.RaisedTime
		}
		if err := d.alarms.Dispatch(ctx, req); err != nil {
			res.Failed = append(res.Failed, FailedAction{Kind: action, Token: req.Token})
			return
		}
		d.metrics.RecordDispatched(action)
		return
	case rules.ActionHTTPCall, rules.ActionPublish:
		// A connector action (ADR-060) is a one-shot outbound side effect, exactly like sendCommand: it
		// fires ONLY on the rising edge. A Resolved reports the condition ceased — not a fresh trigger to
		// re-POST/re-publish — so it has no falling-edge twin; skip it (no metric, a routine non-effect).
		if resolved {
			return
		}
		// A malformed/forged resolved rule whose declared type has no matching payload variant would
		// otherwise nil-panic when idempotencyToken dereferences the variant below — crashing the shared
		// DETECT+REACT process into a redelivery crash-loop (there is no recover on the consumer loop).
		// The publish gate's populatedVariants check is NOT re-run when a rule is decoded from the durable
		// projection, so a hand-edited row can reach here; drop it fail-closed (log + ack) exactly as the
		// default case drops an unknown action, so a forged definition never wedges the loop.
		if (a.Type == rules.ActionHTTPCall && a.HTTPCall == nil) || (a.Type == rules.ActionPublish && a.Publish == nil) {
			d.log.Error().Str("rule", ev.RuleID).Str("action", string(a.Type)).
				Msg("REACT: dropping a connector action whose payload variant is missing (malformed/forged rule).")
			d.dropped(DropMissingVariant)
			return
		}
		kind := string(a.Type) // "httpCall" / "publish" — a fixed metric enum, never a tenant/rule value
		if d.connectors == nil {
			d.metrics.RecordNotEnabled(kind)
			return
		}
		if !d.guardAllows(ev, a) {
			// Branch guard false for this detection — a routine, deterministic non-effect. Skip and ack;
			// a redelivery re-evaluates the same guard to the same bit.
			return
		}
		payload, ok := d.renderPayload(ev, a)
		if !ok {
			// The payload template failed to build or errored at evaluation (a bug — it passed the
			// publish cost gate). Fail CLOSED: skip rather than dispatch an empty/partial body or retry
			// into a wedge (a render error is deterministic for this event, so a retry loops to poison).
			// renderPayload logs the defect.
			return
		}
		// SOURCE-side egress cost-gate (ADR-060 SD-3): charge the tenant's outbound budget immediately
		// before the publish, on the event's trigger time (see ConnectorRateGate's CLOCK), so an
		// over-quota tenant sheds at the source rather than flooding the connector-dispatch stream and
		// the downstream service. A shed skips only this connector action (ack-progress) and is reported
		// in res.Shed for the consumer to dead-letter — it is NOT a Retry (a retry would loop the whole
		// event and never drain under sustained overload) and NOT a dispatch (do not count it as one).
		// It is charged AFTER the guard
		// (a guarded-out action is a non-effect, not an emission) and AFTER renderPayload (so only an
		// action that would TRULY publish consumes a token — a deterministic render failure never burns
		// budget, keeping the only over-count the bounded sibling-redelivery one documented on
		// ConnectorRateGate), and only when a gate is configured (a nil gate leaves metering to the
		// downstream egress limiter). renderPayload is a cached compile + a cost-gated CEL eval, so
		// charging after it costs a bounded eval, not the network publish the shed actually avoids.
		token := idempotencyToken(ev, a)
		if d.connectorRate != nil && !d.connectorRate.AllowAt(ev.Tenant, ev.TriggeredAt) {
			d.metrics.RecordConnectorShed(kind)
			res.Shed = append(res.Shed, ShedAction{Kind: kind, Token: token})
			return
		}
		req := ConnectorRequest{
			Tenant:       ev.Tenant,
			DeviceToken:  ev.Series,
			RuleID:       ev.RuleID,
			Edge:         edgeOrRaised(ev.Edge),
			OccurredTime: ev.OccurredTime,
			TriggeredAt:  ev.TriggeredAt,
			Token:        token,
			Payload:      payload,
			Action:       a,
		}
		if err := d.connectors.Dispatch(ctx, req); err != nil {
			res.Failed = append(res.Failed, FailedAction{Kind: kind, Token: token})
			return
		}
		d.metrics.RecordDispatched(kind)
		return
	default:
		// The publish gate (rules.Compile) rejects unknown action types, so this is unreachable for
		// a gate-validated rule; a forged/hand-edited definition's unknown action is skipped (not a
		// wedge) — but loudly: an error log and a counted drop, so the skip is never silent.
		d.log.Error().Str("rule", ev.RuleID).Str("action", string(a.Type)).
			Msg("REACT: skipping an action of an unknown type; the rule definition carries an action this build cannot dispatch.")
		d.metrics.RecordDropped(DropUnknownKind)
		d.dropped(DropUnknownKind)
		return
	}
}

// guardAllows reports whether an action's branch guard permits it to dispatch for this detection
// (ADR-053 slice 9c). An action with no guard always dispatches (the pre-9c behaviour). A guard is a
// pure, stateless CEL boolean over the derived event's scalars (rules guard env), so a redelivery
// re-evaluates it to the same bit — safe on REACT's at-least-once path. It fails CLOSED: a guard that
// cannot be built (a bug — it passed the publish gate) or errors at evaluation (e.g. the runtime cost
// limit tripped) is treated as "do not dispatch" rather than dispatched un-gated or retried into a
// wedge, and is logged so the defect is visible. Called only on the rising edge (see dispatchAction),
// so it never gates a structural alarm clear.
func (d *Dispatcher) guardAllows(ev runtime.DerivedEvent, a rules.Action) bool {
	ok, built, err := d.evalGuard(ev, a)
	if err != nil {
		if !built {
			d.log.Error().Err(err).Str("rule", ev.RuleID).Msg("REACT: a published action guard failed to build; skipping the action (fail closed).")
		} else {
			d.log.Error().Err(err).Str("rule", ev.RuleID).Msg("REACT: an action guard errored at evaluation; skipping the action (fail closed).")
		}
		d.dropped(DropGuardError)
		return false
	}
	return ok
}

// evalGuard evaluates an action's guard with no side effect: no log and no drop report. built is
// false when the guard failed to build. guardAllows reports a failure; commandCause, which only asks
// whether a sibling raiseAlarm raises, must not report that sibling's failure a second time.
func (d *Dispatcher) evalGuard(ev runtime.DerivedEvent, a rules.Action) (ok, built bool, err error) {
	if a.Guard == "" {
		return true, true, nil
	}
	g, err := d.guardProgram(a.Guard)
	if err != nil {
		return false, false, err
	}
	ok, err = g.Eval(rules.GuardInput{Value: ev.Value, Series: ev.Series})
	if err != nil {
		return false, true, err
	}
	return ok, true, nil
}

// sourceUnit names the unit a command's detection came from. A detection with no single
// known unit says so with a zero device ID, which command-delivery judges by time; leaving
// the source out would be refused.
func sourceUnit(ev runtime.DerivedEvent) *core.SourceUnit {
	if ev.Unit != nil {
		return ev.Unit
	}
	return &core.SourceUnit{}
}

// commandCause builds the cause a sendCommand of this detection carries. It is an ALARM when some
// raiseAlarm action of the same rule RAISES on this detection — the first in list order whose
// payload is present, whose guard allows the detection and whose key resolves, which are exactly the
// conditions under which dispatchAction raises it — and a RULE otherwise. It reports nothing: the
// raiseAlarm action's own dispatch logs and reports its failures, once.
func (d *Dispatcher) commandCause(ev runtime.DerivedEvent, rule rules.Rule) *CommandCause {
	cause := &CommandCause{
		Kind:            CauseKindRule,
		RuleID:          ev.RuleID,
		DetectionKind:   ev.Kind,
		DetectedAt:      ev.OccurredTime,
		TriggeredAt:     ev.StampedAt,
		Value:           ev.Value,
		PositionDerived: d.requiresPosition(ev, rule),
	}
	// An absence with no known unit is dated by the reading that armed it, not by when it fired.
	if ev.Unit == nil && ev.ArmedAt != nil {
		cause.TriggeredAt = *ev.ArmedAt
	}
	for _, a := range rule.Actions {
		if a.Type != rules.ActionRaiseAlarm || a.RaiseAlarm == nil {
			continue
		}
		if ok, _, err := d.evalGuard(ev, a); err != nil || !ok {
			continue
		}
		key, err := d.evalAlarmKey(ev, a.RaiseAlarm)
		if err != nil {
			continue
		}
		cause.Kind = CauseKindAlarm
		cause.AlarmKey = key
		break
	}
	return cause
}

// guardProgram returns the compiled guard for a source string, building and caching it on first
// use. The cache (d.guards) is bounded by the distinct guard strings across published rules, so it
// needs no eviction. A build error is a bug (the guard passed the publish gate); it is returned to
// guardAllows, which fails closed.
func (d *Dispatcher) guardProgram(source string) (*rules.CompiledGuard, error) {
	if v, ok := d.guards.Load(source); ok {
		return v.(*rules.CompiledGuard), nil
	}
	g, err := rules.BuildGuardProgram(source)
	if err != nil {
		return nil, err
	}
	// LoadOrStore so a concurrent build of the same source resolves to one shared program.
	actual, _ := d.guards.LoadOrStore(source, g)
	return actual.(*rules.CompiledGuard), nil
}

// renderPayload renders a connector action's CEL payload template against this detection (ADR-060),
// returning the rendered body and ok=true. An action with NO template renders "" (ok=true) — an empty
// body the connectors service sends as-is. It fails CLOSED (ok=false) on a build or evaluation error:
// the template passed the publish cost gate, so a failure here is a bug (or a forged/hand-edited
// non-string template), and the caller skips the action rather than send a partial body. Like a guard,
// a template is a pure, stateless function of the derived event's scalars, so a redelivery renders the
// same bytes — safe on REACT's at-least-once path.
func (d *Dispatcher) renderPayload(ev runtime.DerivedEvent, a rules.Action) (string, bool) {
	src := actionPayloadTemplate(a)
	if src == "" {
		return "", true
	}
	prog, err := d.templateProgram(src)
	if err != nil {
		d.log.Error().Err(err).Str("rule", ev.RuleID).Msg("REACT: a published connector payload template failed to build; skipping the action (fail closed).")
		d.dropped(DropRenderError)
		return "", false
	}
	out, err := prog.Eval(rules.GuardInput{Value: ev.Value, Series: ev.Series})
	if err != nil {
		d.log.Error().Err(err).Str("rule", ev.RuleID).Msg("REACT: a connector payload template errored at evaluation; skipping the action (fail closed).")
		d.dropped(DropRenderError)
		return "", false
	}
	return out, true
}

// templateProgram returns the compiled payload template for a source string, building and caching it
// on first use (d.templates), mirroring guardProgram. The cache is bounded by the distinct template
// strings across published rules, so it needs no eviction. A build error is a bug (the template passed
// the publish gate); it is returned to renderPayload, which fails closed.
func (d *Dispatcher) templateProgram(source string) (*rules.CompiledTemplate, error) {
	if v, ok := d.templates.Load(source); ok {
		return v.(*rules.CompiledTemplate), nil
	}
	t, err := rules.BuildTemplateProgram(source)
	if err != nil {
		return nil, err
	}
	// LoadOrStore so a concurrent build of the same source resolves to one shared program.
	actual, _ := d.templates.LoadOrStore(source, t)
	return actual.(*rules.CompiledTemplate), nil
}

// actionPayloadTemplate returns the CEL payload-template source of a connector action (empty for a
// non-connector action, or a connector action that declares no body). It reads the exported action
// fields directly (react imports rules), so it stays in lockstep with the schema without a rules export.
func actionPayloadTemplate(a rules.Action) string {
	switch a.Type {
	case rules.ActionHTTPCall:
		if a.HTTPCall != nil {
			return a.HTTPCall.BodyTemplate
		}
	case rules.ActionPublish:
		if a.Publish != nil {
			return a.Publish.PayloadTemplate
		}
	}
	return ""
}

// edgeOrRaised normalizes a wire edge to an explicit token: an empty (legacy/pre-edge) value decodes
// as the EdgeRaised default, matching the DerivedEvent.Edge contract, so the alarm request always
// carries a definite "raised"/"resolved" rather than propagating an ambiguous empty downstream.
func edgeOrRaised(edge string) string {
	if edge == runtime.EdgeResolved {
		return runtime.EdgeResolved
	}
	return runtime.EdgeRaised
}

// stableContributorID returns the version-free stable identity the alarm object reference-counts a
// rule by (ADR-057 / D6): "{profileToken}/{ruleToken}", which does NOT rotate on a profile republish,
// so one logical rule maps to ONE contributor across versions rather than forking (and stranding) a
// fresh one per version. It falls back to the raw composed id only if the id does not parse into the
// minted shape (defensive — the publish path guarantees it does); an unparseable id is at least
// self-consistent, keeping the raise and its resolve on the same contributor key.
func stableContributorID(ruleID string) string {
	if stable, ok := runtime.StableRuleKey(ruleID); ok {
		return stable
	}
	return ruleID
}

// requiresPosition reports whether the rule's condition tests geofence containment, by the same
// compiler that decided it at publish (rules.CompiledRule.RequiresPosition). It fails CLOSED: a rule
// that cannot be encoded or compiled here is answered true, so the alarm it raises is withheld from a
// caller without location:read rather than shown. Such a rule was compiled at publish, so this is a
// defect path, not a routine one.
func (d *Dispatcher) requiresPosition(ev runtime.DerivedEvent, rule rules.Rule) bool {
	rule.ID = ev.RuleID
	key, err := json.Marshal(rule)
	if err != nil {
		d.log.Error().Err(err).Str("rule", ev.RuleID).
			Msg("REACT: a rule could not be encoded to judge its position dependency; treating its alarm as position-derived.")
		return true
	}
	if v, ok := d.positions.Load(string(key)); ok {
		return v.(bool)
	}
	compiled, err := rules.Compile(rule, rules.DefaultLimits())
	if err != nil {
		d.log.Error().Err(err).Str("rule", ev.RuleID).
			Msg("REACT: a rule did not compile while judging its position dependency; treating its alarm as position-derived.")
		return true
	}
	d.positions.Store(string(key), compiled.RequiresPosition)
	return compiled.RequiresPosition
}

// resolveAlarmKey returns the alarm key this raiseAlarm action files under, and ok=true. A literal
// AlarmKey (or an absent one, which defaults to the rule's stable identity) resolves without
// touching CEL — an already-published static key renders to ITSELF because nothing renders it, which
// is what makes this change invisible to every rule authored before it. An AlarmKeyTemplate is
// rendered against the detection's series and the RESULT is grammar-checked (CompiledAlarmKeyTemplate.Eval).
//
// It fails CLOSED (ok=false): a build error, an evaluation error, or a rendered key that is not a
// valid ADR-042 token skips the action rather than filing an alarm under a key the platform cannot
// store or trust. Fail-closed is the right direction here specifically because the failure is
// DETERMINISTIC for this rule — the template is a pure function of the series — so a Retry would
// loop the same event to the poison cap without ever succeeding, and a fallback to some other key
// would file the alarm somewhere the author never named and the falling edge would not find it. The
// same determinism is why skipping is safe on the falling edge: the rising edge failed identically,
// so there is no contribution left un-cleared. It mirrors renderPayload / guardAllows, which log the
// defect and skip for the same reasons.
func (d *Dispatcher) resolveAlarmKey(ev runtime.DerivedEvent, a *rules.RaiseAlarmAction) (string, bool) {
	if a.AlarmKeyTemplate == "" {
		return defaultAlarmKey(a.AlarmKey, ev.RuleID), true
	}
	prog, err := d.alarmKeyProgram(a.AlarmKeyTemplate)
	if err != nil {
		d.log.Error().Err(err).Str("rule", ev.RuleID).
			Msg("REACT: a published alarm-key template failed to build; skipping the action (fail closed).")
		d.dropped(DropAlarmKeyError)
		return "", false
	}
	key, err := prog.Eval(ev.Series)
	if err != nil {
		// Includes the grammar rejection of a rendered key, which is the expected shape of this
		// failure: the device token is what varies, so a template can pass publish and still render an
		// over-long or malformed key for some devices. Logged with the device so an operator can see
		// WHICH devices the rule is inert on rather than only that it is.
		d.log.Error().Err(err).Str("rule", ev.RuleID).Str("device", ev.Series).
			Msg("REACT: an alarm-key template did not yield a usable key; skipping the action (fail closed).")
		d.dropped(DropAlarmKeyError)
		return "", false
	}
	return key, true
}

// evalAlarmKey is resolveAlarmKey with no side effect (no log, no drop report), for commandCause.
// The same inputs give the same key, so a command's cause names the alarm its sibling raises.
func (d *Dispatcher) evalAlarmKey(ev runtime.DerivedEvent, a *rules.RaiseAlarmAction) (string, error) {
	if a.AlarmKeyTemplate == "" {
		return defaultAlarmKey(a.AlarmKey, ev.RuleID), nil
	}
	prog, err := d.alarmKeyProgram(a.AlarmKeyTemplate)
	if err != nil {
		return "", err
	}
	return prog.Eval(ev.Series)
}

// alarmKeyProgram returns the compiled alarm-key template for a source string, building and caching
// it on first use (d.alarmKeys), mirroring guardProgram / templateProgram. The cache is bounded by
// the distinct alarm-key templates across published rules, so it needs no eviction. A build error is
// a bug (the template passed the publish gate); it is returned to resolveAlarmKey, which fails closed.
func (d *Dispatcher) alarmKeyProgram(source string) (*rules.CompiledAlarmKeyTemplate, error) {
	if v, ok := d.alarmKeys.Load(source); ok {
		return v.(*rules.CompiledAlarmKeyTemplate), nil
	}
	t, err := rules.BuildAlarmKeyTemplateProgram(source)
	if err != nil {
		return nil, err
	}
	// LoadOrStore so a concurrent build of the same source resolves to one shared program.
	actual, _ := d.alarmKeys.LoadOrStore(source, t)
	return actual.(*rules.CompiledAlarmKeyTemplate), nil
}

// defaultAlarmKey returns the authored alarm key, or the rule's version-free stable identity when
// none was authored. It falls back to the raw rule id only if the id does not parse into the minted
// shape (which the publish path guarantees, so the fallback is defensive) — an empty key would be
// dropped downstream as poison.
func defaultAlarmKey(authored, ruleID string) string {
	if authored != "" {
		return authored
	}
	if stable, ok := runtime.StableRuleKey(ruleID); ok {
		return stable
	}
	return ruleID
}

// ruleMetric is the best-effort metric a raise-alarm action stamps on the alarm for context: the
// VALUE metric the rule folds (deltaRate / non-count aggregate) when present, else the leaf's gate
// metric (threshold/duration/repeating). Value-first so a deltaRate/aggregate rule gated on a
// DIFFERENT metric annotates the alarm with the metric the detection is actually about, not the gate.
// Empty for a raw-CEL, count-aggregate, or metric-less shape — the alarm is still raised, just
// without a metric annotation.
func ruleMetric(rule rules.Rule) string {
	if rule.Metric != "" {
		return rule.Metric
	}
	return rule.When.Metric
}

func alarmDisplaySource(ev runtime.DerivedEvent, rule rules.Rule) *dmcontract.AlarmDisplaySource {
	if ev.Edge == runtime.EdgeResolved || ev.TriggeredAt.IsZero() {
		return nil
	}
	tenant, rest, ok := strings.Cut(ev.RuleID, "/")
	version, _, hasRule := strings.Cut(rest, "/")
	if !ok || !hasRule || tenant != ev.Tenant {
		return nil
	}
	source := &dmcontract.AlarmDisplaySource{ProfileVersionToken: version, TriggeredAt: ev.TriggeredAt}
	if ev.Value == nil || ev.Kind != string(rule.Type) {
		return source
	}
	switch rule.Type {
	case rules.TypeThreshold, rules.TypeRepeating:
		source.ValueMetricKey, source.UsesMetricUnit = rule.When.Metric, true
	case rules.TypeDeltaRate:
		source.ValueMetricKey, source.UsesMetricUnit = rule.Metric, !rule.Rate
	case rules.TypeAggregate:
		switch rule.Agg {
		case rules.AggSum, rules.AggAvg, rules.AggMin, rules.AggMax:
			source.ValueMetricKey, source.UsesMetricUnit = rule.Metric, true
		}
	}
	return source
}

// alarmToken is the dedup key of one alarm EDGE: the action's idempotencyToken plus the edge. The
// edge is load-bearing. A Raised and a Resolved of one rule on one device can share (RuleID, Series,
// Kind, OccurredTime) — a falling edge coinciding with a fresh rising edge, the case
// runtime.DerivedEvent.Edge documents — so an edge-free key would let the broker suppress the
// resolve as a duplicate of the raise and strand the alarm ACTIVE. idempotencyToken itself is NOT
// changed: it is durable (command-delivery stores it), and commands and connector calls fire on the
// rising edge only, so they never need the edge.
//
// The token names the edge, not the request's content, so a re-send collapses even if what it
// would carry has changed: a profile republish that changes a rule's severity between two deliveries
// of one detection has the second delivery's raise dropped as a duplicate, and the alarm keeps the
// severity of the first. The window is minutes and the change is the author's, so this is accepted.
func alarmToken(ev runtime.DerivedEvent, a rules.Action) string {
	return hashToken(idempotencyToken(ev, a) + "\x00" + edgeOrRaised(ev.Edge))
}

// idempotencyToken derives the stable, deterministic command token for one detection + action. It
// is a pure function of the detection's dedup identity (RuleID, Series, Kind, OccurredTime) plus the
// action's CONTENT — NOT its list index. Content-addressing (rather than index-addressing) is what
// makes it correct when the rule's action chain is resolved fresh per attempt (react_rule_resolver):
// if an author reorders a rule's actions between a first attempt and a retry/replay, an index-keyed
// token would re-send the action now sitting at the old index under the old action's token —
// silently swallowing one action (its command-delivery token already names a different command) and
// duplicating another. Keying on content means the SAME authored action always maps to the SAME
// token regardless of position, so a reorder is a no-op and each distinct action enqueues exactly
// once. Distinctness is guaranteed by the authoring gate, which forbids two identical actions in one
// rule (rules.validateReact), so no two actions of one detection can collide to one token. The event
// time is UnixNano for a stable encoding; the result is a hex SHA-256, grammar-safe by construction
// (ADR-042: leading alphanumeric, <= 128 chars).
func idempotencyToken(ev runtime.DerivedEvent, a rules.Action) string {
	raw := fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%s",
		ev.RuleID, ev.Series, ev.Kind, ev.OccurredTime.UTC().UnixNano(), actionContentKey(a))
	return hashToken(raw)
}

// actionContentKey is a stable textual identity of an action's dispatch content — the same identity
// the authoring gate dedups on (rules.ActionDedupKey), so two actions share a key iff the gate would
// reject them as duplicates. It anchors the idempotency token to WHAT is dispatched, not WHERE the
// action sits in the chain.
func actionContentKey(a rules.Action) string {
	// The guard is part of the content identity, mirroring the authoring gate's ActionDedupKey: two
	// actions that differ only by guard are distinct dispatches (raise-if-hot vs raise-if-cold), so
	// their idempotency tokens must differ or one guarded variant would collapse onto the other's token
	// and swallow a dispatch.
	//
	// The guard segment is appended ONLY when non-empty, so an UNGUARDED action's token is byte-for-byte
	// what it was before 9c: the idempotency token is durable (command-delivery dedups on it), and a
	// blanket suffix would re-key every in-flight/replayed unguarded sendCommand at the deploy boundary,
	// minting a fresh token for an already-enqueued command and double-sending it once. This is
	// collision-safe: a validated JSON-object payload cannot contain a raw NUL, so an unguarded key can
	// never equal a guarded key (which has an extra \x00-delimited guard suffix the payload can't forge).
	guardSeg := ""
	if a.Guard != "" {
		guardSeg = "\x00" + a.Guard
	}
	// 🔴 EVERY branch below nil-guards its variant, and that is a property of this function rather
	// than of its callers. Two of the four did not, while the httpCall branch carried a comment
	// claiming the helper "can never nil-panic regardless of caller" — an invariant asserted in a
	// switch that did not hold it. A nil variant degenerates to the type string; that token is never
	// used (dispatchAction drops the malformed action before minting one), so the collision between
	// two differently-malformed actions of one type is harmless. TestActionContentKeyIsTotal pins
	// this for every variant field declared on rules.Action, so a fifth action type cannot be added
	// with a bare dereference.
	switch a.Type {
	case rules.ActionSendCommand:
		if a.SendCommand == nil {
			return string(a.Type)
		}
		return "sendCommand\x00" + a.SendCommand.Command + "\x00" + a.SendCommand.Payload + guardSeg
	case rules.ActionRaiseAlarm:
		if a.RaiseAlarm == nil {
			return string(a.Type)
		}
		// A rendered key is discriminated by the SAME exported prefix rules.ActionDedupKey uses, so the
		// gate's duplicate identity and this content key induce the one equivalence relation (the
		// lockstep the dedup-key comment describes) rather than two mirrored copies that can drift. The
		// literal case is byte-for-byte what it was before alarm-key templates existed.
		key := a.RaiseAlarm.AlarmKey
		if a.RaiseAlarm.AlarmKeyTemplate != "" {
			key = rules.AlarmKeyIdentitySeparator + a.RaiseAlarm.AlarmKeyTemplate
		}
		return "raiseAlarm\x00" + key + guardSeg
	case rules.ActionHTTPCall:
		if a.HTTPCall == nil {
			return string(a.Type)
		}
		// Mirror rules.ActionDedupKey's httpCall identity EXACTLY, reusing the SAME exported
		// normalization (rules.MethodOrPost / rules.HeaderKey) so this durable token can never drift from
		// the gate's duplicate identity — two actions that render the identical request (empty vs "POST"
		// method, header-name case) map to one token, so a redelivery/replay after a semantics-preserving
		// republish dedups downstream rather than double-executing. httpCall/publish never dispatched
		// before C2b, so there is no pre-existing token format to preserve (unlike the frozen
		// sendCommand/raiseAlarm segments above).
		h := a.HTTPCall
		return "httpCall\x00" + h.URL + "\x00" + rules.MethodOrPost(h.Method) + "\x00" + h.BodyTemplate + "\x00" + h.SecretRef + "\x00" + rules.HeaderKey(h.Headers) + rules.SigningKeySeg(h.SigningSecretRef) + guardSeg
	case rules.ActionPublish:
		if a.Publish == nil {
			return string(a.Type)
		}
		p := a.Publish
		return "publish\x00" + p.ConnectorRef + "\x00" + p.PayloadTemplate + guardSeg
	default:
		return string(a.Type)
	}
}
