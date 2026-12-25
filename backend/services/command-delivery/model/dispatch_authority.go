// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto"
	"crypto/rsa"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const workloadDeviceManagement = "device-management"

// DispatchExpected is what this owner expects of one message. It comes from
// the rows locked for the operation and from local routing, never from the
// envelope being checked. Only a request UUID seen for the first time has no
// other source.
type DispatchExpected struct {
	// Workload may send this operation.
	Workload string
	// Producer is the exact process, once a stored row names one. It is zero
	// on first contact: the authority must then find this boot among the live
	// certified ones of Workload itself, and refuse an unknown one.
	Producer h.Producer
	Binding  h.Binding
	// Attempts are the stored attempts this message must repeat, in order.
	Attempts []h.Attempt
	// Intent and the parent digests are those of the stored receipts.
	Intent                          h.Intent
	SealHash, DrainedHash, SendHash h.Digest
	// Prior is the digest of the receipt this envelope would occupy, or nil.
	// An authentic envelope with that digest is an exact replay and stays
	// valid after its window: a drain can outlast the seal's, and an outbox
	// retries a stored settlement. Any other digest conflicts. Only a fresh
	// envelope needs its window. A stored decision signed again is verified as
	// a fresh envelope, with no Prior: Reopen has already matched its body.
	Prior *h.Digest
}

// DispatchAuthority is the local slice 4A boundary. Verify checks the signed
// typed envelope, UM certificate, current lifecycle, audience, workload, site
// and the caller's authority (command:claim for a holder, command:reconcile for
// the reconciler), against want at the database time read
// under the gate lock. Sign fills only the envelope metadata. Both return the
// canonical signed digest.
// ProveSettlement must exclude further sender capability for terminal reports.
// SettlementCommitted releases the proof after the transaction succeeds.
// ProveReconciliation receives the recorded send (every member and its wire hash) and
// must judge both records of a reconciliation: what became
// of the winning nonce, and that its holder can no longer deliver it.
// These methods may run under the gate lock and must use local evidence.
type DispatchAuthority interface {
	Verify(ctx context.Context, op h.Operation, envelope any, want DispatchExpected, now time.Time) (h.Digest, error)
	Sign(ctx context.Context, b h.Binding, op h.Operation, to h.Producer, envelope any) (h.Digest, error)
	ProveSettlement(context.Context, h.Envelope[h.Settlement], h.AttemptState) error
	SettlementCommitted(h.Settlement)
	ProveReconciliation(context.Context, h.Envelope[h.Reconciliation], h.Send, h.Digest, h.AttemptState) error
}

// DispatchEvidence supplies independently trusted lifecycle, boot and transport
// evidence. All methods use local evidence only. Trust must check the binding,
// operation, and registered producer at now and resolve keyID from trusted UM
// keys. A replay may use a historical boot and key; the saved digest still has
// to match and the current tenant lifecycle must still permit the operation.
// ProveReconciliation must match delivery and quiescence to the original boot,
// nonce and signed begin digest, including all members of an HTTP response.
type DispatchEvidence interface {
	Trust(ctx context.Context, b h.Binding, op h.Operation, by h.Producer, keyID string, replay bool, now time.Time) (string, *rsa.PublicKey, error)
	SigningKey(ctx context.Context, b h.Binding, op h.Operation, to h.Producer, now time.Time) (h.Certification, crypto.Signer, error)
	ProveSettlement(context.Context, h.Envelope[h.Settlement], h.AttemptState) error
	SettlementCommitted(h.Settlement)
	ProveReconciliation(context.Context, h.Envelope[h.Reconciliation], h.Send, h.Digest, h.AttemptState) error
}

type signedDispatchAuthority struct{ DispatchEvidence }

// NewSignedDispatchAuthority adapts the shared handoff protocol to the local
// dispatch store. The caller supplies evidence from the serving boot.
func NewSignedDispatchAuthority(evidence DispatchEvidence) DispatchAuthority {
	if evidence == nil {
		return nil
	}
	return signedDispatchAuthority{evidence}
}

// PrepareDrain forwards to evidence that has to fetch before it can sign a drain proof.
func (a signedDispatchAuthority) PrepareDrain(ctx context.Context, in h.Envelope[h.Intent]) error {
	if p, ok := a.DispatchEvidence.(gatePreparer); ok {
		return p.PrepareDrain(ctx, in)
	}
	return nil
}

// PrepareDecision forwards to evidence that has to fetch before it can check a decision.
func (a signedDispatchAuthority) PrepareDecision(ctx context.Context) error {
	if p, ok := a.DispatchEvidence.(gatePreparer); ok {
		return p.PrepareDecision(ctx)
	}
	return nil
}

type gatePreparer interface {
	PrepareDrain(context.Context, h.Envelope[h.Intent]) error
	PrepareDecision(context.Context) error
}

type dispatchRequest interface {
	h.Intent | h.Decision | h.ReserveRequest | h.Send | h.Settlement | h.Binding |
		h.AttemptQuery | h.ListUnresolvedRequest | h.Reconciliation
}

func verifyDispatch[T dispatchRequest](ctx context.Context, a signedDispatchAuthority, op h.Operation, in h.Envelope[T], want DispatchExpected, now time.Time) (h.Digest, error) {
	cert := in.Certificate
	by := cert.Producer
	if cert.Operation != op || by.Workload != want.Workload || want.Producer != (h.Producer{}) && by != want.Producer {
		return h.Digest{}, errControlDeferred
	}
	issuer, key, err := a.Trust(ctx, want.Binding, op, by, cert.IssuerKeyID, want.Prior != nil, now)
	if err != nil {
		return h.Digest{}, err
	}
	digest, err := identity.Verify(ctx, in, identity.Expected{
		Issuer: issuer, Key: key, Producer: by, Audience: "command-delivery", Binding: want.Binding,
		Attempts: want.Attempts, Intent: want.Intent, SealHash: want.SealHash, DrainedHash: want.DrainedHash, SendHash: want.SendHash,
	}, now, want.Prior)
	if want.Prior != nil && errors.Is(err, identity.ErrReplay) {
		return *want.Prior, nil
	}
	return digest, err
}

func (a signedDispatchAuthority) Verify(ctx context.Context, op h.Operation, envelope any, want DispatchExpected, now time.Time) (h.Digest, error) {
	switch in := envelope.(type) {
	case h.Envelope[h.Intent]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.Decision]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.ReserveRequest]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.Send]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.Settlement]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.Binding]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.AttemptQuery]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.ListUnresolvedRequest]:
		return verifyDispatch(ctx, a, op, in, want, now)
	case h.Envelope[h.Reconciliation]:
		return verifyDispatch(ctx, a, op, in, want, now)
	default:
		return h.Digest{}, errControlDeferred
	}
}

type dispatchReply interface {
	h.Drained | h.Reservation | h.Authorization | h.Status | h.BeginReview | h.ListUnresolvedReply
}

func signDispatch[T dispatchReply](out *h.Envelope[T], cert h.Certification, key crypto.Signer, now time.Time) (h.Digest, error) {
	signed, err := identity.Sign(key, cert, out.Body, now, cert.ValidUntil)
	if err != nil {
		return h.Digest{}, err
	}
	*out = signed
	return identity.Digest(signed)
}

func (a signedDispatchAuthority) Sign(ctx context.Context, b h.Binding, op h.Operation, to h.Producer, envelope any) (h.Digest, error) {
	now := time.Now().UTC()
	cert, key, err := a.SigningKey(ctx, b, op, to, now)
	if err != nil || cert.Operation != op || cert.Audience != to.Workload || cert.Producer.Workload != "command-delivery" ||
		cert.Tenant != b.Activation.Tenant || cert.Incarnation != b.Incarnation {
		return h.Digest{}, errors.Join(errControlDeferred, err)
	}
	switch out := envelope.(type) {
	case *h.Envelope[h.Drained]:
		return signDispatch(out, cert, key, now)
	case *h.Envelope[h.Reservation]:
		return signDispatch(out, cert, key, now)
	case *h.Envelope[h.Authorization]:
		return signDispatch(out, cert, key, now)
	case *h.Envelope[h.Status]:
		return signDispatch(out, cert, key, now)
	case *h.Envelope[h.BeginReview]:
		return signDispatch(out, cert, key, now)
	case *h.Envelope[h.ListUnresolvedReply]:
		return signDispatch(out, cert, key, now)
	default:
		return h.Digest{}, errControlDeferred
	}
}

// siteWorkload is the one workload that may hold an attempt for a site.
func siteWorkload(site h.Site) string {
	switch site {
	case h.SiteMQTT:
		return "command-delivery"
	case h.SiteLwM2MLive, h.SiteLwM2MWake:
		return "lwm2m-ingest"
	case h.SiteSparkplugLive, h.SiteSparkplugWake:
		return "sparkplug-ingest"
	case h.SiteLPWAN:
		return "outbound-connectors"
	case h.SiteHTTPPull:
		return "event-sources"
	}
	return ""
}

func expectHolder(attempts ...h.Attempt) DispatchExpected {
	first := attempts[0]
	return DispatchExpected{Workload: siteWorkload(first.Request.Site), Producer: first.Holder,
		Binding: first.Request.Binding, Attempts: attempts}
}

// addressed refuses a request that does not name this tenant and one request
// UUID before anything is locked for it.
func (s *DispatchStore) addressed(ctx context.Context, b h.Binding) error {
	tenant, ok := core.TenantFromContext(ctx)
	id, err := uuid.Parse(b.RequestID)
	if s == nil || s.API == nil || s.Authority == nil || !s.API.checksControl() || !ok || tenant == "" || tenant != b.Activation.Tenant || core.IsSystemContext(ctx) ||
		err != nil || id == uuid.Nil || id.String() != b.RequestID || b.Incarnation == 0 || b.GateSequence <= 0 || b.DMErasureEpoch < 0 || b.CDErasureEpoch < 0 {
		return errControlDeferred
	}
	return nil
}

// verify authenticates a message under the gate lock. phase names the receipt
// whose exact replay may be answered, or none.
func (s *DispatchStore) verify(tx *gorm.DB, op h.Operation, phase string, envelope any, want DispatchExpected) (h.Digest, error) {
	if phase != "" {
		r, err := receiptAt(tx, want.Binding, phase)
		if err == nil {
			prior := h.Digest(r.Digest)
			want.Prior = &prior
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return h.Digest{}, errors.Join(errControlDeferred, err)
		}
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return h.Digest{}, errors.Join(errControlDeferred, err)
	}
	d, err := s.Authority.Verify(tx.Statement.Context, op, envelope, want, now)
	if err != nil || d == (h.Digest{}) || want.Prior != nil && d != *want.Prior {
		return h.Digest{}, errors.Join(errControlDeferred, err)
	}
	return d, nil
}

var ErrDrainPending = errors.New("dispatch gate sealed with outstanding handoffs")

// DrainPending names the attempts a closed gate still waits for, so a held
// purge can report them and a reconciler can look them up.
type DrainPending struct {
	Attempts []h.Binding
}

func (e *DrainPending) Error() string {
	first := e.Attempts[0]
	return fmt.Sprintf("%s: %v: %d outstanding, first is request %s of gate sequence %d",
		h.PurgeHeldReason, ErrDrainPending, len(e.Attempts), first.RequestID, first.GateSequence)
}

func (e *DrainPending) Unwrap() error { return ErrDrainPending }
