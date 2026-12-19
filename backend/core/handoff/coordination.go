// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package handoff defines the v2 ENFORCE contract for ordering a conflicting
// DeviceChain handoff before a hold commits. A device may act on it later.
// These messages are separate from activation receipts. They enable no writer
// or legacy fallback. Mixed versions stay in verified SHADOW. Staging defers.
//
// Command-delivery (CD) alone owns the durable gate and reservations. Its
// device:read access to device-management (DM) is strictly read-only. DM
// alone owns hold intents and decisions. No owner holds SQL locks over RPC.
//
// Every field is always encoded, also when it is empty or false. A receiver
// refuses an unused field that carries a value.
//
// Pattern-exempt: protocol declarations and the body rules all owners share.
package handoff

import (
	"context"
	"crypto/sha256"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// Digest covers the complete canonical value, including the signature when
// referring to a signed receipt. Slice 4A owns encoding and signing.
type Digest [sha256.Size]byte

// Binding identifies one request UUID in a tenant's dispatch gate sequence.
// Activation carries tenant, activation epoch and policy revision. Incarnation
// is the positive UM tenant row ID. As in controljournal.ActivationBinding,
// placement coordinates are known and nonnegative. Each owner's last completed
// purge is in Unix microseconds (zero initially). Never substitute one for the
// other. Recheck after asynchronous work and fence moves, purge and recreation
// against unresolved obligations.
type Binding struct {
	Activation     control.PolicyStamp
	Incarnation    uint
	PlacementGroup int32
	PlacementEpoch int64
	DMErasureEpoch int64
	CDErasureEpoch int64
	GateSequence   int64
	RequestID      string
}

// Producer identifies one certified process. A restart even on the same pod
// requires a new boot key and cannot inherit a send.
type Producer struct {
	Workload string
	Release  string
	PodUID   string
	BootID   string
	KeyID    string
}

// Operation scopes a certificate to one message type and direction. DM
// sends Intent and Decision to CD. CD returns Drained to DM. Holders send
// ReserveRequest, Send, Settlement and Binding to CD, which alone issues
// Reservation, Authorization and Status to the corresponding holder. The
// reconciler sends AttemptQuery and Reconciliation to CD and gets a Status.
// Discovery uses OpInspect and OpStatus with distinct list bodies, and an
// AttemptQuery to ReviewBegin is answered by a BeginReview under OpStatus.
type Operation string

const (
	OpSeal       Operation = "SEAL"
	OpDrained    Operation = "DRAINED"
	OpDecision   Operation = "DECISION"
	OpReserve    Operation = "RESERVE_DISPATCH"
	OpReserved   Operation = "RESERVED"
	OpBegin      Operation = "BEGIN_SEND"
	OpAuthorize  Operation = "AUTHORIZE_SEND"
	OpSettle     Operation = "SETTLE_DISPATCH"
	OpGetAttempt Operation = "GET_DISPATCH_ATTEMPT"
	OpStatus     Operation = "ATTEMPT_STATUS"
	OpInspect    Operation = "INSPECT_ATTEMPT"
	OpReconcile  Operation = "RECONCILE_ATTEMPT"
)

// WorkloadReconciler is the only workload certified for OpInspect and
// OpReconcile, and is certified for nothing else. It never sends a command.
// No sender, CD or DM process may hold it, nor a replacement of the holder.
// Its service token carries command:reconcile and nothing else. command:claim,
// the senders' authority, opens no recovery call, and the reverse.
const WorkloadReconciler = "dispatch-reconciler"

// Certification is signed by user-management's local issuer after verifying
// audience-restricted workload credentials, pod, release and tenant lifecycle.
// Neither a shared-secret subject nor a caller-supplied UID proves identity.
//
// A tenant being purged still needs its drain (see Gate). Until its fence is
// planted UM certifies the operations that close and settle: SEAL, DRAINED,
// DECISION (to finish a pending intent), SETTLE, both lookups, RECONCILE and
// STATUS. It certifies no RESERVE, BEGIN or AUTHORIZE for that tenant. Under a
// standing fence it certifies nothing.
type Certification struct {
	Issuer      string
	IssuerKeyID string
	Tenant      string
	Incarnation uint
	Producer    Producer
	PublicKey   string
	Operation   Operation
	Audience    string
	IssuedAt    time.Time
	ValidUntil  time.Time
	Signature   string
}

// Envelope binds the entire certificate, time window and typed body with
// the boot key. Verify both signatures, times, expected producer, operation,
// audience, tenant/incarnation and exact durable binding before acting. A
// value of this type alone proves nothing. Store signed receipts and digests
// by operation, sequence, phase and producer. Only identical replay is
// idempotent. Missing, conflicting, stale or unknown evidence fails closed.
type Envelope[T interface {
	Intent | Drained | Decision | ReserveRequest | Reservation | Send | Authorization | Settlement | Binding | Status |
		AttemptQuery | Reconciliation | ListUnresolvedRequest | ListUnresolvedReply | BeginReview
}] struct {
	Certificate Certification
	IssuedAt    time.Time
	ValidUntil  time.Time
	Body        T
	Signature   string
}

// GateState is durable per tenant incarnation, provisioned before activation.
type GateState string

const (
	GateOpen    GateState = "OPEN"
	GateSealed  GateState = "SEALED"
	GateDrained GateState = "DRAINED"

	// Preconditions at the serialization point, never inferred from a
	// successful earlier read. A seal excludes both forms of admission.
	ReserveRequires  = GateOpen
	BeginRequires    = GateOpen
	CommitRequires   = GateDrained
	DrainOutstanding = 0
)

// Intent is DM's SEAL payload after committing PENDING. At most one transition
// per tenant may be pending. RequestHash binds the canonical operation, scope
// (including group version), points and lease. Bind the authenticated actor and
// scope separately for retries. Pending is never a successful hold.
//
// DM stores the whole signed seal envelope with the pending intent, before it
// first sends it. Any DM pod resumes by replaying exactly those bytes. A seal
// signed afresh for the same intent is a different seal, and CD refuses it.
type Intent struct {
	Binding           Binding
	OperationSequence int64
	RequestHash       Digest
	ActorHash         Digest
	ScopeHash         Digest
	LeaseUntil        time.Time
}

// Drained is CD's durable receipt for the exact signed seal. Only DRAINED
// with zero outstanding under the gate lock permits DM final validation.
//
// CD signs one Drained per seal and never signs it again. If every copy is
// lost until its window has passed, DM cannot accept it as a first receipt.
// DM then records CANCELLED, which needs no drain, and the hold is retried as
// a new intent.
type Drained struct {
	Intent      Intent
	SealHash    Digest
	State       GateState
	Outstanding uint
}

// DecisionKind is mutually exclusive for the lifetime of the intent.
type DecisionKind string

const (
	Committed DecisionKind = "COMMITTED"
	Cancelled DecisionKind = "CANCELLED"
)

// Decision is DM's durable answer. COMMITTED includes the resulting
// generation and coverage epoch, and binds DrainedHash. ClaimToken names the
// placed claim and is empty for any other change. Generation and CoverageEpoch
// must not decrease and at least one must increase (see Advances). CANCELLED
// binds the same intent and seal even if drainage never completed, and has no
// token or coordinates.
//
// The body is immutable and there is one per intent. Once its stored envelope
// has expired DM may sign the SAME canonical body again with a new window. CD
// answers an identical body as a replay, with no second transition, and refuses
// any other body for that intent. A seal and a Drained are never signed again.
type Decision struct {
	Intent        Intent
	SealHash      Digest
	DrainedHash   Digest
	Kind          DecisionKind
	ClaimToken    string
	Generation    int64
	CoverageEpoch int64
}

// Advances reports whether a COMMITTED decision moves past the coordinates of
// the previous one. CD refuses a decision that does not.
func (d Decision) Advances(generation, coverageEpoch int64) bool {
	return d.Kind == Committed && d.Generation >= generation && d.CoverageEpoch >= coverageEpoch &&
		(d.Generation > generation || d.CoverageEpoch > coverageEpoch)
}

// PurgeHeldReason is what a purge reports while an attempt is unresolved.
const PurgeHeldReason = "DISPATCH_ATTEMPT_UNRESOLVED"

// Gate is implemented by CD. Seal and BeginSend serialize at commit on the
// same tenant row locked FOR UPDATE by every gate and reservation transition.
// A missing or mismatched row defers. Seal persists OPEN -> SEALED, bars
// reserve and begin, then conditionally revokes RESERVED. A winning begin
// must settle first. Persist DRAINED before signing. While pending return an
// error, resume the same seal on retry and never replace it with another.
// Both closed states survive crashes and timeouts.
//
// Reopen requires DM's authenticated matching decision. COMMITTED requires
// the exact drain and installs both minimum floor coordinates. CANCELLED
// may also reopen SEALED and preserves every unresolved obligation for the
// next seal. Atomically record the decision hash, invalidate old evidence,
// advance the sequence once and reopen. Require a fresh primary observation.
//
// A tenant purge drains first. DM seals with an ordinary Intent, and only
// after CD is DRAINED may any owner plant its fence. The purge sends no
// Decision: CD removes the DRAINED gate with the tenant. While an attempt is
// IN_FLIGHT or UNKNOWN the purge waits and reports PurgeHeldReason with that
// attempt. It is never skipped. Nothing settles under a standing fence. A
// tenant that never had a gate has nothing to drain.
type Gate interface {
	Seal(context.Context, Envelope[Intent]) (Envelope[Drained], error)
	Reopen(context.Context, Envelope[Decision]) error
}

// Finalizer is local to DM. FinalizeHold must revalidate and decide in ONE
// transaction. Reacquire the original device/family locks as applicable,
// then exclusive K_claims, then read database time. Verify the exact CD
// drain and pending intent ownership, lifecycle, placement, erasure epochs,
// activation, current first-party control:hold standing and scope, group
// version existence, current membership and conflict coverage, lease and
// live claim capacity. Recovery cannot supply missing caller authority.
//
// Bump the claim head, apply the change, reconcile materialization and
// coverage, and persist COMMITTED together. Evict only after commit. On
// definitive validation failure persist CANCELLED instead. On uncertainty
// return an error and recover the durable outcome. Apply this barrier also
// to lease extensions, holder loss and membership changes that can block a
// send. Retry preparation if the affected scopes changed under lock.
//
// A placement must return its claim token. DM enforces this: RequestHash is
// opaque, so CD cannot tell a placement from any other change.
type Finalizer interface {
	FinalizeHold(context.Context, Envelope[Drained]) (Envelope[Decision], error)
}
