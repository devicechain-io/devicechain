// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto"
	"crypto/rsa"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity"
)

// BrokerProofs authenticates both ends of the local MQTT exchange.
type BrokerProofs struct {
	identity.Live

	mu       sync.Mutex
	finished map[string]h.Settlement // nonce -> the definite result this boot saw
	running  map[string]struct{}     // nonces whose publish this boot has entered and not left
}

func NewBrokerProofs(ms *core.Microservice, owner *cj.OwnerProcess, svc identity.ServiceTokens) *BrokerProofs {
	if live := identity.NewLive(ms, owner, svc); live != nil {
		return &BrokerProofs{Live: *live}
	}
	return nil
}

func dispatchTenant(b h.Binding) cj.DispatchTenant {
	return cj.DispatchTenant{Tenant: b.Activation.Tenant, Incarnation: b.Incarnation, Audience: cj.CommandDelivery}
}

// tenantFor is the credentials one operation belongs to. The drain proof is read by
// device-management, so it is certified for that audience; everything else stays here.
func tenantFor(b h.Binding, op h.Operation) cj.DispatchTenant {
	t := dispatchTenant(b)
	if op == h.OpDrained {
		t.Audience = cj.DeviceManagement
	}
	return t
}

// Callers of prepare and renew never mix audiences.
func (p *BrokerProofs) prepare(ctx context.Context, b h.Binding, ops ...h.Operation) error {
	return p.Prepare(ctx, tenantFor(b, ops[0]), ops...)
}

func (p *BrokerProofs) renew(ctx context.Context, b h.Binding, ops ...h.Operation) error {
	return p.Renew(ctx, tenantFor(b, ops[0]), ops...)
}

func (p *BrokerProofs) local(b h.Binding, op h.Operation, now time.Time) (h.Certification, error) {
	return p.Local(tenantFor(b, op), op, now)
}

// Trust names the issuer and key that signed a certificate. A new message needs
// this boot's own live credential for the scope. A replay only reads back what an
// earlier boot or credential already did, so it needs no live credential, which
// may have expired or been rotated since: the saved digest still has to match.
func (p *BrokerProofs) Trust(_ context.Context, b h.Binding, op h.Operation, by h.Producer, kid string, replay bool, now time.Time) (string, *rsa.PublicKey, error) {
	issuer, key, err := p.Issued(kid)
	if err != nil {
		return "", nil, err
	}
	// device-management's seal and decision. This process holds no credential to compare them with:
	// user-management certifies only a live, reviewed pod, and the certificate is verified by the caller.
	if by.Workload == cj.DeviceManagement && (op == h.OpSeal || op == h.OpDecision) {
		return issuer, key, nil
	}
	if by.Workload != cj.CommandDelivery {
		return "", nil, cj.ErrOwnerProof
	}
	if replay {
		return issuer, key, nil
	}
	if c, err := p.local(b, op, now); err != nil || c.Producer != by || c.IssuerKeyID != kid {
		return "", nil, cj.ErrOwnerProof
	}
	return issuer, key, nil
}

func (p *BrokerProofs) SigningKey(_ context.Context, b h.Binding, op h.Operation, to h.Producer, now time.Time) (h.Certification, crypto.Signer, error) {
	c, err := p.local(b, op, now)
	// The drain proof goes to device-management; every other answer goes back to this process.
	addressed := c.Producer == to
	if op == h.OpDrained {
		addressed = to.Workload == cj.DeviceManagement
	}
	if err != nil || !addressed {
		return h.Certification{}, nil, cj.ErrOwnerProof
	}
	return c, p.Signer, nil
}

// PrepareDecision fetches this process's own service token if it has none. The issuer that a seal or
// decision is checked against comes from it, and a closed gate may be the first thing asked of a
// restarted process. It uses the network: call it outside every lock.
func (p *BrokerProofs) PrepareDecision(ctx context.Context) error {
	if p.Warm == nil {
		return nil
	}
	if err := p.Warm(ctx); err != nil {
		return errors.Join(cj.ErrStoreUnavailable, err)
	}
	return nil
}

// PrepareDrain fetches the credential that signs the drain proof, before the gate takes its locks,
// and only for a seal device-management really signed. The store verifies it again under its locks.
func (p *BrokerProofs) PrepareDrain(ctx context.Context, in h.Envelope[h.Intent]) error {
	if err := p.PrepareDecision(ctx); err != nil {
		return err
	}
	issuer, key, err := p.Issued(in.Certificate.IssuerKeyID)
	if err != nil {
		return err
	}
	if in.Certificate.Producer.Workload != cj.DeviceManagement {
		return cj.ErrOwnerProof
	}
	if _, err := identity.Verify(ctx, in, identity.Expected{Issuer: issuer, Key: key, Producer: in.Certificate.Producer,
		Audience: cj.CommandDelivery, Binding: in.Body.Binding}, time.Now(), nil); err != nil {
		return err
	}
	return p.renew(ctx, in.Body.Binding, h.OpDrained)
}

// The durable RESERVED -> IN_FLIGHT transition grants one sendRight for the
// nonce. Consume spends it before entering the publisher. Eviction or commit
// can therefore forget the result without ever reopening the right.
const maxBrokerResults = 4096

// PublicationStarted marks the nonce's publish as running, so no answer for it
// can be taken as final until it returns.
func (p *BrokerProofs) PublicationStarted(a h.Attempt) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running == nil {
		p.running = make(map[string]struct{})
	}
	p.running[a.WinningNonce] = struct{}{}
}

// RecordPublication keeps what the transport definitely did, and ends the
// running mark. An indeterminate result keeps nothing and never replaces a
// definite one.
func (p *BrokerProofs) RecordPublication(pub cmddownlink.Publication) {
	s := pub.Result()
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.running, s.Attempt.WinningNonce)
	if !s.Valid() || s.Outcome == h.Indeterminate {
		return
	}
	if p.finished == nil {
		p.finished = make(map[string]h.Settlement)
	}
	// Failed settlements can accumulate across tenants. Losing a proof
	// leaves the durable UNKNOWN for recovery.
	if _, held := p.finished[s.Attempt.WinningNonce]; !held && len(p.finished) >= maxBrokerResults {
		for nonce := range p.finished {
			delete(p.finished, nonce)
			break
		}
	}
	p.finished[s.Attempt.WinningNonce] = s
}

// SettlementCommitted forgets the record the committed settlement used, and
// only that one: another result for the nonce is not this settlement's to erase.
func (p *BrokerProofs) SettlementCommitted(s h.Settlement) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished[s.Attempt.WinningNonce] == s {
		delete(p.finished, s.Attempt.WinningNonce)
	}
}

func (p *BrokerProofs) ProveSettlement(_ context.Context, in h.Envelope[h.Settlement], state h.AttemptState) error {
	s := in.Body
	if s.Attempt.Request.Site != h.SiteMQTT || s.Attempt.Request.Transport != h.MQTT || s.Rejected || !s.Valid() ||
		in.Certificate.Producer != s.Attempt.Holder {
		return errControlDeferred
	}
	if (state == h.Reserved || state == h.NotSent) && s.SendHash == (h.Digest{}) {
		return nil
	}
	nonce := s.Attempt.WinningNonce
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.Outcome == h.Indeterminate {
		// "Could not tell" is only believable from a boot that holds no better
		// answer: not while the publish runs, and not over a definite result.
		if _, running := p.running[nonce]; running {
			return errControlDeferred
		}
		if _, definite := p.finished[nonce]; definite {
			return errControlDeferred
		}
		return nil
	}
	// A publish that returned leaves the attempt UNKNOWN. A send that stopped
	// before the wire never left IN_FLIGHT, and only a "never sent" answer fits.
	if p.finished[nonce] == s && (state == h.Unknown || state == h.InFlight && s.Outcome == h.DefinitiveNoSend) {
		return nil
	}
	return errControlDeferred
}

func (*BrokerProofs) ProveReconciliation(context.Context, h.Envelope[h.Reconciliation], h.Send, h.Digest, h.AttemptState) error {
	return errControlDeferred
}

func signBroker[T h.ReserveRequest | h.Send | h.Settlement | h.Binding](p *BrokerProofs, b h.Binding, op h.Operation, body T) (out h.Envelope[T], err error) {
	now := time.Now().UTC()
	c, err := p.local(b, op, now)
	if err == nil {
		out, err = identity.Sign(p.Signer, c, body, now, c.ValidUntil)
	}
	return out, err
}

// Prepare every request and reply scope before ReserveDispatch takes the gate.
func (p *BrokerProofs) SignReserve(ctx context.Context, r h.ReserveRequest) (h.Envelope[h.ReserveRequest], error) {
	if r.Site != h.SiteMQTT || r.Transport != h.MQTT {
		return h.Envelope[h.ReserveRequest]{}, errControlDeferred
	}
	if err := p.prepare(ctx, r.Binding, h.OpReserve, h.OpReserved, h.OpBegin, h.OpAuthorize, h.OpSettle, h.OpStatus); err != nil {
		return h.Envelope[h.ReserveRequest]{}, err
	}
	return signBroker(p, r.Binding, h.OpReserve, r)
}

// SignBegin renews the reply's credential too. Another tenant can have evicted
// either one since the reserve. Refused here, the sender still cancels cleanly;
// refused inside BeginSend, the attempt would stay RESERVED.
func (p *BrokerProofs) SignBegin(ctx context.Context, s h.Send) (in h.Envelope[h.Send], d h.Digest, err error) {
	if len(s.Attempts) != 1 {
		return h.Envelope[h.Send]{}, h.Digest{}, errControlDeferred
	}
	b := s.Attempts[0].Request.Binding
	if err := p.renew(ctx, b, h.OpBegin, h.OpAuthorize); err != nil {
		return h.Envelope[h.Send]{}, h.Digest{}, err
	}
	in, err = signBroker(p, b, h.OpBegin, s)
	if err == nil {
		d, err = identity.Digest(in)
	}
	return in, d, err
}

// SignSettlement runs after the publish, long after the reserve that prepared
// its credential, which may have run out or been evicted since.
func (p *BrokerProofs) SignSettlement(ctx context.Context, s h.Settlement) (h.Envelope[h.Settlement], error) {
	if err := p.renew(ctx, s.Attempt.Request.Binding, h.OpSettle); err != nil {
		return h.Envelope[h.Settlement]{}, err
	}
	return signBroker(p, s.Attempt.Request.Binding, h.OpSettle, s)
}

func (p *BrokerProofs) SignStatusQuery(ctx context.Context, b h.Binding) (h.Envelope[h.Binding], error) {
	if err := p.prepare(ctx, b, h.OpGetAttempt, h.OpStatus); err != nil {
		return h.Envelope[h.Binding]{}, err
	}
	return signBroker(p, b, h.OpGetAttempt, b)
}

func verifyBroker[T h.Reservation | h.Authorization | h.Status](ctx context.Context, p *BrokerProofs, op h.Operation, in h.Envelope[T], want identity.Expected) error {
	now := time.Now()
	c, err := p.local(want.Binding, op, now)
	if err != nil || c != in.Certificate || c.Producer != want.Holder {
		return cj.ErrOwnerProof
	}
	want.Issuer, want.Key, want.Producer, want.Audience = p.Issuer(), p.Key(c.IssuerKeyID), c.Producer, cj.CommandDelivery
	_, err = identity.Verify(ctx, in, want, now, nil)
	return err
}

func (p *BrokerProofs) VerifyReservation(ctx context.Context, out h.Envelope[h.Reservation], in h.Envelope[h.ReserveRequest]) error {
	if out.Body.Attempt.Request != in.Body {
		return identity.ErrBinding
	}
	return verifyBroker(ctx, p, h.OpReserved, out, identity.Expected{Binding: in.Body.Binding, Holder: in.Certificate.Producer})
}

func (p *BrokerProofs) VerifyAuthorization(ctx context.Context, out h.Envelope[h.Authorization], in h.Envelope[h.Send]) error {
	if len(in.Body.Attempts) != 1 {
		return identity.ErrBinding
	}
	return verifyBroker(ctx, p, h.OpAuthorize, out, identity.Expected{Binding: in.Body.Attempts[0].Request.Binding, Holder: in.Certificate.Producer, Send: &in})
}

func (p *BrokerProofs) VerifyStatus(ctx context.Context, out h.Envelope[h.Status], b h.Binding) error {
	return verifyBroker(ctx, p, h.OpStatus, out, identity.Expected{Binding: b, Holder: out.Certificate.Producer})
}
