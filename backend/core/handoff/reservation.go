// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoff

import (
	"context"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// Transport uses the readiness vocabulary.
type Transport string

// Site distinguishes the seven handoff paths. Each wake claim and HTTP
// re-pull needs a fresh reservation and winning nonce.
type Site string

const (
	MQTT      Transport = "mqtt"
	LwM2M     Transport = "lwm2m"
	Sparkplug Transport = "sparkplug"
	LPWAN     Transport = "lpwan"
	HTTPPull  Transport = "http_pull"

	SiteMQTT          Site = "MQTT"
	SiteLwM2MLive     Site = "LWM2M_LIVE"
	SiteLwM2MWake     Site = "LWM2M_WAKE"
	SiteSparkplugLive Site = "SPARKPLUG_LIVE"
	SiteSparkplugWake Site = "SPARKPLUG_WAKE"
	SiteLPWAN         Site = "LPWAN"
	SiteHTTPPull      Site = "HTTP_PULL"

	MaxPerTenant = 64
	MaxPerDevice = 16
	MaxPullBatch = 16
	MaxPullBytes = 768 * 1024

	// MaxProofBytes bounds each Proof record. CD stores the whole envelope.
	MaxProofBytes = 16 * 1024
)

// ReserveRequest identifies the candidate. PreviousNonce is empty only
// for an absent nonce. CD verifies the exact command image and site against
// the authenticated caller. A live adapter confirms the broker nonce and
// wins a separate reservation only after the broker handoff is resolved.
type ReserveRequest struct {
	Binding       Binding
	CommandToken  string
	PreviousNonce string
	Transport     Transport
	Site          Site
}

// Admission is immutable primary evidence. Generation and FloorCoverageEpoch
// are tenant-wide. DeviceCoverage and CoverageEpoch bind the independent
// membership inputs and resolved coverage. Do not infer one from another.
type Admission struct {
	Generation         int64
	FloorCoverageEpoch int64
	DeviceCoverage     control.DeviceCoverageVersion
	CoverageEpoch      string
	Result             control.Outcome
	ClaimToken         string
	ObservedAt         time.Time
	ValidUntil         time.Time
}

// Attempt is the complete value identity CD fixes at reservation commit.
// Use UTC database timestamps at microsecond precision. Effect binds class,
// writer and kind. Holder is the authenticated producer of ReserveRequest.
// ReservationID and RequestID are distinct UUIDs. Enforce uniqueness per
// tenant incarnation on request and winning command nonce, with at most one
// unresolved final attempt per command. A retry cannot extend StartBefore.
//
// DeviceID is the device incarnation. If the command row has none, CD resolves
// it at reservation and signs it here. Every holder uses the signed value. It
// never resolves a missing one itself, and refuses one that differs from its row.
type Attempt struct {
	Request        ReserveRequest
	ReservationID  string
	Number         int64
	Holder         Producer
	CommandID      uint
	CreatedAt      time.Time
	DeviceID       uint64
	DeviceToken    string
	Point          string
	Effect         control.Effect
	PayloadHash    Digest
	PreviousStatus string
	WinningNonce   string
	Admission      Admission
	StartBefore    time.Time
}

// Reservation confers no send right. Remaining is the conservative start
// budget at CD, bounded by command expiry, DM ValidUntil, floor and verdict
// freshness and transport limit. Read CD database time after locking. Deduct
// elapsed RPC time and clock uncertainty, count down monotonically, and deny
// exhausted or unverifiable budgets. Skew tolerance never adds lease time.
type Reservation struct {
	Attempt   Attempt
	Remaining time.Duration
}

// Send binds one attempt or the entire ordered HTTP response to its exact
// encoded bytes. All members must share tenant, gate, holder, device and site.
// Preserve earlier pull winners on a later candidate failure. Before begin
// revoke unsendable members and rebuild. Authorize atomically against the
// earliest deadline. Keep the 60s ACK horizon and attempt limits on re-pull.
type Send struct {
	Attempts []Attempt
	WireHash Digest
}

// Authorization is CD's signed answer to one fresh begin, bound to the
// signed Send envelope. Only the initiating process may consume it once.
type Authorization struct {
	SendHash  Digest
	Holder    Producer
	Remaining time.Duration
}

// Grants reports whether this answers the holder's own signed begin with time
// left. It does not replace verification of the signed envelope.
func (a Authorization) Grants(begin Digest, holder Producer) bool {
	return begin != (Digest{}) && a.SendHash == begin &&
		holder != (Producer{}) && a.Holder == holder && a.Remaining > 0
}

// SendOnce is the local transport client's one-shot wrapper around a
// verified Envelope[Authorization]. Consume must reject reuse and expiry
// before invoking the wire operation with its start deadline: the absolute
// time by which the transport must START the send. It bounds the start, not
// the end; an acknowledgement wait after the start has its own budget. Every
// layer passes that instant on, or an earlier one of its own, and never turns
// it back into a duration, so a pause between layers cannot extend it.
// Disable automatic retries. Check the budget before each nested CoAP
// operation and keep the attempt outstanding through the last one.
// command-delivery's in-process implementation also checks the activation
// and any hold again before the write. A remote implementation, one whose
// right crosses a process boundary, would not: it must make the same check
// at the store before it may stand in for this one. It would fix the start
// deadline on its own clock, so no clock but its own is ever compared with
// that instant, and it would fix it conservatively, under the rule Reservation
// states for Remaining: from the moment it SENT the begin, not the moment the
// reply arrived, minus the clock uncertainty it can bound, and refusing a
// reply it cannot bound. A deadline taken from the reply's arrival would add
// the reply's transit time to the budget.
type SendOnce interface {
	// Authorization returns CD's signed answer and grants nothing. The holder
	// verifies the envelope and Grants before Consume. If either fails it does
	// not send, and settles NOT_SENT with the digest of its begin.
	Authorization() Envelope[Authorization]
	// Consume runs send at most once and returns only after send has returned
	// (or without running it). Callers read what send recorded as soon as
	// Consume returns, so an implementation must not run it in the background.
	Consume(send func(startBy time.Time) error) error
}

// AttemptState is independent of command status and authorization expiry.
type AttemptState string

const (
	Reserved  AttemptState = "RESERVED"
	InFlight  AttemptState = "IN_FLIGHT"
	Unknown   AttemptState = "UNKNOWN"
	NotSent   AttemptState = "NOT_SENT"
	HandedOff AttemptState = "HANDED_OFF"
)

// Outcome restricts settlement reports to the three possible observations.
// AssumedHandoff is exclusive to Reconciliation, never a holder report.
type Outcome string

const (
	DefinitiveNoSend Outcome = Outcome(NotSent)
	ConfirmedHandoff Outcome = Outcome(HandedOff)
	Indeterminate    Outcome = Outcome(Unknown)
	AssumedHandoff   Outcome = "OPERATOR_ASSUMED"
)

// Settlement reports one attempt. NOT_SENT requires verified cancellation
// before begin, definitive pre-wire failure, or a documented refusal by the
// receiving server that proves nothing was queued. Only that last case sets
// Rejected, and a device's own answer never does. HANDED_OFF requires confirmed
// completion at the transport boundary with no sender-side retry remaining
// (broker PubAck, CoAP completion, Sparkplug publish, network-server enqueue
// or complete HTTP write and flush). Device acknowledgement is separate.
//
// An indeterminate send, including lost ACK or partial HTTP write, is UNKNOWN
// for every affected member. IN_FLIGHT and UNKNOWN block drainage indefinitely.
// Expiry, cancellation, nonce rotation, silence, pod loss and command status
// cannot discharge them. Independent reconciliation requires quiescence and
// either an exact receipt or a signed operator decision.
// Only proven pre-send cancellation matching CD's saved image and nonce may
// compensate an attempt. Never restore a usable old grant.
//
// Only a NOT_SENT proven before the wire returns the command to the queue. A
// Rejected one discharges the attempt and leaves the command for its failure
// answer. If that never comes, the command's own timeout ends it.
type Settlement struct {
	Attempt      Attempt
	SendHash     Digest
	Outcome      Outcome
	Rejected     bool
	EvidenceHash Digest
}

// Valid checks the report's own shape. CD must still prove it. Only a
// cancellation before begin has no signed send to name.
func (s Settlement) Valid() bool {
	begun := s.SendHash != (Digest{})
	switch s.Outcome {
	case DefinitiveNoSend:
		return s.EvidenceHash != (Digest{}) && (begun || !s.Rejected)
	case ConfirmedHandoff, Indeterminate:
		return s.EvidenceHash != (Digest{}) && begun && !s.Rejected
	}
	return false
}

// Status is durable information only. No status grants a send. Nonce echoes
// the AttemptQuery being answered and is empty in every other reply.
type Status struct {
	Attempt     Attempt
	State       AttemptState
	Nonce       string
	Disposition Disposition
}

// AttemptQuery is the reconciler's read of an attempt it does not hold. Nonce
// is a fresh UUID for each read, distinct from the attempt's own RequestID.
type AttemptQuery struct {
	Binding Binding
	Nonce   string
}

// Valid requires the nonce which separates this answer from an older one.
func (q AttemptQuery) Valid() bool {
	return q.Binding.RequestID != "" && q.Nonce != "" && q.Nonce != q.Binding.RequestID
}

// Answers reports whether this status was made for exactly this read.
func (s Status) Answers(q AttemptQuery) bool {
	return s.Valid() && q.Valid() && s.Nonce == q.Nonce && s.Attempt.Request.Binding == q.Binding
}

// Proof is one record, kept exactly as its source returned it. ReadAt is the
// reconciler's own clock when it read the record. Time passing is not a Proof,
// and neither are silence, an expiry or a lost pod.
type Proof struct {
	Source string
	Record string
	ReadAt time.Time
}

func (p Proof) valid() bool {
	return strings.TrimSpace(p.Source) != "" && strings.TrimSpace(p.Record) != "" &&
		len(p.Source)+len(p.Record) <= MaxProofBytes && !p.ReadAt.IsZero()
}

// Reconciliation discharges a lost holder's attempt. For an exact receipt,
// Delivery records the winning nonce's outcome and HolderStopped shows the
// process and its connections can no longer deliver. Rejected follows Settlement.
// For AssumedHandoff only the signed operator decision supplies the evidence.
// Never count this as confirmation or use it for resend, re-pull or continuation.
type Reconciliation struct {
	Attempt       Attempt
	Outcome       Outcome
	Rejected      bool
	Delivery      Proof
	HolderStopped Proof
	Disposition   Disposition
	Decision      *SignedOperatorDecision
}

// FinalState maps both forms of discharge at the handoff boundary to HANDED_OFF.
// Use only after verification and persist Disposition alongside this state. An
// outcome without exactly its own disposition has no final state.
func (r Reconciliation) FinalState() AttemptState {
	var s Status
	var kind DispositionKind
	switch r.Outcome {
	case ConfirmedHandoff:
		s.State, kind = HandedOff, Confirmed
	case AssumedHandoff:
		s.State, kind = HandedOff, OperatorAssumed
	case DefinitiveNoSend:
		s.State, kind = NotSent, NoHandoff
	}
	s.Disposition = r.Disposition
	if r.Disposition.Kind != kind || !s.Valid() {
		return ""
	}
	return s.State
}

// Valid checks shape only. Verify UM's signature, signed decision digest and
// begin binding before acceptance. CD must judge the evidence under lock.
// Absence read while the holder could still send proves nothing.
func (r Reconciliation) Valid(by Producer) bool {
	if by.Workload != WorkloadReconciler || r.Attempt.Holder.Workload == WorkloadReconciler ||
		r.FinalState() == "" {
		return false
	}
	if r.Outcome == AssumedHandoff {
		if r.Decision == nil || r.Decision.Signature == "" {
			return false
		}
		d := r.Decision.Body
		return !r.Rejected && r.Delivery == (Proof{}) && r.HolderStopped == (Proof{}) &&
			d.Valid() && d.Attempt == r.Attempt &&
			d.DecisionID == r.Disposition.DecisionID && d.Quiescence == r.Disposition.Quiescence
	}
	if r.Decision != nil || !r.Delivery.valid() || !r.HolderStopped.valid() {
		return false
	}
	switch r.Outcome {
	case DefinitiveNoSend:
		return r.HolderStopped.ReadAt.Before(r.Delivery.ReadAt)
	case ConfirmedHandoff:
		return !r.Rejected
	}
	return false
}

// Reservations is the common CD client contract for all seven sites, MQTT
// included in-process. Require command:claim for external callers plus an
// independently certified holder for the operation and site. Fail closed
// on any error. No holder can release or inherit another's attempt.
type Reservations interface {
	// ReserveDispatch observes OPEN, then fetches fresh primary DM evidence
	// including pending intents on every path. Pending or unverifiable defers.
	// Lock gate -> command -> device coverage. Recheck sequence, activation,
	// command eligibility, durable floor/verdict, peers and interlocks. Retain
	// MANUAL_OVER_HOLD and equal-class bulk refusal. Enforce both caps under
	// the gate lock. Commit RESERVED with SENT or nonce rotation, or neither.
	ReserveDispatch(context.Context, Envelope[ReserveRequest]) (Envelope[Reservation], error)

	// BeginSend immediately precedes irreversible I/O after local checks.
	// Require OPEN, same sequence, holder, winning nonce, valid command and
	// fresh admission under lock. Commit RESERVED -> IN_FLIGHT before reply.
	// Replays return no right (read status only). An unanswered begin is
	// uncertain and never permission to send or retry. The returned SendOnce
	// is always unused, so a right whose callback never ran sent nothing.
	BeginSend(context.Context, Envelope[Send]) (SendOnce, error)

	// SettleDispatch persists the signed evidence before success. Retry
	// identical receipts via durable outbox. Reject conflicts. Settlement
	// remains possible while sealed and across cancellation of a hold.
	SettleDispatch(context.Context, Envelope[Settlement]) (Envelope[Status], error)

	// GetDispatchAttempt looks up the original request even after a lost reply.
	GetDispatchAttempt(context.Context, Envelope[Binding]) (Envelope[Status], error)
}

// Reconciler is CD's separate entry for attempts with a lost holder. Only
// WorkloadReconciler may call it, and it is not part of the sender's client.
type Reconciler interface {
	// ListUnresolvedAttempts pages IN_FLIGHT and UNKNOWN across OPEN and SEALED
	// gates, prioritizing blocked holds and pre-fence purges. Age schedules work
	// only. Recheck state, binding and fence under lock before any transition.
	//
	// A pass is complete only on a SEALED gate. While the gate is OPEN an attempt
	// can begin behind the cursor, and that pass misses it. Start every pass from
	// an empty cursor, and never read the end of an OPEN pass as "nothing left".
	ListUnresolvedAttempts(context.Context, Envelope[ListUnresolvedRequest]) (Envelope[ListUnresolvedReply], error)

	// InspectAttempt returns a Status that echoes the nonce.
	InspectAttempt(context.Context, Envelope[AttemptQuery]) (Envelope[Status], error)

	// ReviewBegin returns the stored begin that covers the attempt. An attempt
	// that never began has none and is refused, as is a record CD cannot match
	// to its own row. It changes nothing.
	ReviewBegin(context.Context, Envelope[AttemptQuery]) (Envelope[BeginReview], error)

	// ReconcileAttempt accepts IN_FLIGHT or UNKNOWN and ends in NOT_SENT or
	// HANDED_OFF. It verifies the evidence or UM decision and stores the signed
	// envelope in one transaction with the transition, under the gate lock.
	// It answers only identical replays after that, grants no send, and treats
	// a proven receipt as Settlement does. An assumption spends the nonce and
	// pull attempt, preserves any answer and otherwise leaves SENT for timeout.
	// Without quiescence refuse and identify the pod and boot to stop.
	ReconcileAttempt(context.Context, Envelope[Reconciliation]) (Envelope[Status], error)
}
