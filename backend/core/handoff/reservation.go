// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoff

import (
	"context"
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

// SendOnce is the local transport client's one-shot wrapper around a
// verified Envelope[Authorization]. Consume must reject reuse and expiry
// before invoking the wire operation with its remaining start budget.
// Disable automatic retries. Check the budget before each nested CoAP
// operation and keep the attempt outstanding through the last one.
type SendOnce interface {
	Consume(send func(time.Duration) error) error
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
// Only definitive outcomes discharge an obligation.
type Outcome string

const (
	DefinitiveNoSend Outcome = Outcome(NotSent)
	ConfirmedHandoff Outcome = Outcome(HandedOff)
	Indeterminate    Outcome = Outcome(Unknown)
)

// Settlement reports one attempt. NOT_SENT requires verified cancellation
// before begin or definitive pre-wire failure. HANDED_OFF requires confirmed
// completion at the transport boundary with no sender-side retry remaining
// (broker PubAck, CoAP completion, Sparkplug publish, network-server enqueue
// or complete HTTP write and flush). Device acknowledgement is separate.
//
// An indeterminate send, including lost ACK or partial HTTP write, is UNKNOWN
// for every affected member. IN_FLIGHT and UNKNOWN block drainage indefinitely.
// Expiry, cancellation, nonce rotation, silence, pod loss and command status
// cannot discharge them. Independent authenticated reconciliation must prove
// non-transmission or completed handoff and exclude further transmission.
// Only proven pre-send cancellation matching CD's saved image and nonce may
// compensate an attempt. Never restore a usable old grant.
type Settlement struct {
	Attempt      Attempt
	SendHash     Digest
	Outcome      Outcome
	EvidenceHash Digest
}

// Status is durable information only. No status grants a send.
type Status struct {
	Attempt Attempt
	State   AttemptState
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
	// uncertain and never permission to send or retry.
	BeginSend(context.Context, Envelope[Send]) (SendOnce, error)

	// SettleDispatch persists the signed evidence before success. Retry
	// identical receipts via durable outbox. Reject conflicts. Settlement
	// remains possible while sealed and across cancellation of a hold.
	SettleDispatch(context.Context, Envelope[Settlement]) (Envelope[Status], error)

	// GetDispatchAttempt looks up the original request even after a lost reply.
	GetDispatchAttempt(context.Context, Envelope[Binding]) (Envelope[Status], error)
}
