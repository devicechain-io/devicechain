// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoff

import (
	"strings"
	"time"
)

// DispositionKind qualifies the durable state. The empty value is invalid.
type DispositionKind string

const (
	// NoHandoff applies to every state except HANDED_OFF. It proves no negative.
	NoHandoff DispositionKind = "NONE"
	// Confirmed records completion at the transport boundary only.
	Confirmed DispositionKind = "CONFIRMED"
	// HolderStopped spends the attempt with delivery unknown. DecisionHash
	// identifies the evidence that this boot can no longer send.
	HolderStopped DispositionKind = "HOLDER_STOPPED"
	// OperatorAssumed spends the attempt despite a gap in delivery evidence.
	// It proves neither delivery nor failure and never permits a retry.
	OperatorAssumed DispositionKind = "OPERATOR_ASSUMED"
)

// QuiescenceKind names the basis for excluding further transmission by the
// exact holder pod and boot. Neither form recalls bytes already released.
type QuiescenceKind string

const (
	// NodeConfirmedTermination requires node confirmation through Kubernetes
	// that the pod's containers terminated. Pod deletion or NodeLost won't do.
	NodeConfirmedTermination QuiescenceKind = "NODE_CONFIRMED_TERMINATION"
	// NodeOffOrIsolated is the operator's reasoned assertion that the node
	// is powered off or isolated. Silence and elapsed time do not qualify.
	NodeOffOrIsolated QuiescenceKind = "NODE_OFF_OR_ISOLATED"
)

// Disposition carries only the decision reference in a status. DecisionHash
// identifies the boot proof or covers the signed UM envelope. CD keeps
// the original operator decision for audit until tenant erasure.
type Disposition struct {
	Kind         DispositionKind
	DecisionID   string
	Quiescence   QuiescenceKind
	DecisionHash Digest
}

// Valid checks state and disposition together. Only CD can attest to the
// record behind an assumed status. A reference alone cannot settle an attempt.
func (s Status) Valid() bool {
	d := s.Disposition
	switch s.State {
	case Reserved, InFlight, Unknown, NotSent:
		return d == (Disposition{Kind: NoHandoff})
	case HandedOff:
		if d.Kind == HolderStopped {
			return d.DecisionHash != (Digest{}) && d == (Disposition{Kind: HolderStopped, DecisionHash: d.DecisionHash})
		}
		return s.MayFollow() || d.Kind == OperatorAssumed && strings.TrimSpace(d.DecisionID) != "" &&
			d.DecisionHash != (Digest{}) && (d.Quiescence == NodeConfirmedTermination || d.Quiescence == NodeOffOrIsolated)
	}
	return false
}

// MayFollow reports whether a verified status can serve as the predecessor
// of a downstream step. The next send still needs its own reservation and begin.
func (s Status) MayFollow() bool {
	return s.State == HandedOff && s.Disposition == (Disposition{Kind: Confirmed})
}

// BeginReview is CD's record of the signed begin that covers one attempt, for
// the reconciler only. A receipt or an operator decision names that begin, and
// Status has neither its digest nor the other commands sent with it. SendHash
// is the digest of the holder's signed Send envelope, WireHash that of its
// bytes, and Attempts its members in the signed order. It shows what CD
// authorized, never what left the holder.
type BeginReview struct {
	Query    AttemptQuery
	SendHash Digest
	WireHash Digest
	Attempts []Attempt
}

// Answers reports whether this review was made for exactly this read and
// covers the attempt it asked about.
func (r BeginReview) Answers(q AttemptQuery) bool {
	if !q.Valid() || r.Query != q || r.SendHash == (Digest{}) || r.WireHash == (Digest{}) || len(r.Attempts) > MaxPullBatch {
		return false
	}
	for _, a := range r.Attempts {
		if a.Request.Binding == q.Binding {
			return true
		}
	}
	return false
}

// OperatorDecision instructs CD to treat one attempt as possibly delivered.
// Attempt includes tenant, incarnation, winning nonce, pod UID and boot.
// SendHash binds the signed begin including all HTTP batch members.
// Reason explains the decision and, for NodeOffOrIsolated, the isolation.
// Termination holds the node-confirmed Kubernetes record only in the other case.
// The signature's domain fixes what kind of decision this is. Another kind needs
// its own type and domain, never a reading of this one.
type OperatorDecision struct {
	DecisionID      string
	Attempt         Attempt
	SendHash        Digest
	Quiescence      QuiescenceKind
	Termination     Proof
	Actor           string
	Reason          string
	Incident        string
	EvidenceChecked string
}

// Valid checks required evidence fields only. UM must establish that the
// proof concerns this exact pod and boot and that its connections are safe.
func (d OperatorDecision) Valid() bool {
	if strings.TrimSpace(d.DecisionID) == "" || d.SendHash == (Digest{}) ||
		strings.TrimSpace(d.Attempt.Holder.PodUID) == "" || strings.TrimSpace(d.Attempt.Holder.BootID) == "" ||
		strings.TrimSpace(d.Actor) == "" || strings.TrimSpace(d.Reason) == "" ||
		strings.TrimSpace(d.Incident) == "" || strings.TrimSpace(d.EvidenceChecked) == "" {
		return false
	}
	switch d.Quiescence {
	case NodeConfirmedTermination:
		return d.Termination.valid()
	case NodeOffOrIsolated:
		return d.Termination == (Proof{})
	}
	return false
}

// MaxDecisionAge bounds how long after IssuedAt CD may first accept an operator
// decision. The proof that the holder stopped can go stale, so a later
// acceptance needs a new decision.
const MaxDecisionAge = 15 * time.Minute

// SignedOperatorDecision is UM's attestation to CD. It has no workload key,
// grants no send and requires verification independently of the reconciler.
// It expires at ValidUntil or MaxDecisionAge after IssuedAt, whichever is
// first. A decision CD has already recorded replays at any time.
type SignedOperatorDecision struct {
	Issuer      string
	IssuerKeyID string
	Audience    string
	IssuedAt    time.Time
	ValidUntil  time.Time
	Body        OperatorDecision
	Signature   string
}

const (
	MaxUnresolvedAttempts = MaxPerTenant
	MaxCursorBytes        = 512
)

// ListUnresolvedRequest is an OpInspect read of one tenant incarnation.
// Binding.RequestID is fresh for each page. Cursor is an opaque CD keyset
// cursor, empty on the first page. CD checks its scope and ordering.
type ListUnresolvedRequest struct {
	Binding Binding
	Cursor  string
	Limit   int
}

// Valid bounds the requested work before CD reads any reservations.
func (q ListUnresolvedRequest) Valid() bool {
	return q.Binding.RequestID != "" && q.Limit > 0 && q.Limit <= MaxUnresolvedAttempts &&
		len(q.Cursor) <= MaxCursorBytes && (q.Cursor == "" || strings.TrimSpace(q.Cursor) != "")
}

// ListUnresolvedReply is CD's OpStatus reply. References identify candidates
// only, possibly from earlier gate sequences. Each requires a fresh InspectAttempt.
// NextCursor advances past unresolved rows even when recovery can't settle them.
// Empty ends this pass. A page proves neither current state nor drainage.
type ListUnresolvedReply struct {
	Request    ListUnresolvedRequest
	References []Binding
	NextCursor string
}

// Answers checks page correlation, bounds and tenant isolation. CD owns
// cursor interpretation and must reject a cursor from a different scan scope.
func (p ListUnresolvedReply) Answers(q ListUnresolvedRequest) bool {
	if !q.Valid() || p.Request != q || len(p.References) > q.Limit || len(p.NextCursor) > MaxCursorBytes ||
		(p.NextCursor != "" && (strings.TrimSpace(p.NextCursor) == "" || p.NextCursor == q.Cursor)) {
		return false
	}
	for _, b := range p.References {
		if b.Activation.Tenant != q.Binding.Activation.Tenant || b.Incarnation != q.Binding.Incarnation || b.RequestID == "" {
			return false
		}
	}
	return true
}
