// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto"
	"crypto/rsa"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity"
)

type dispatchCredentials interface {
	Prepare(context.Context, cj.DispatchScope) error
	Local(cj.DispatchScope, time.Time) (h.Certification, error)
}

// serviceTokens is command-delivery's own service token, the one it holds from
// user-management for its evidence calls.
type serviceTokens interface {
	CachedToken() string
	Warm(context.Context) error
}

// BrokerProofs authenticates both ends of the local MQTT exchange.
type BrokerProofs struct {
	client dispatchCredentials
	signer crypto.Signer
	issuer func() string // user-management's own name for itself; "" until known
	warm   func(context.Context) error
	key    func(string) *rsa.PublicKey

	mu       sync.Mutex
	finished map[string]h.Settlement // nonce -> the definite result this boot saw
	running  map[string]struct{}     // nonces whose publish this boot has entered and not left
}

func NewBrokerProofs(ms *core.Microservice, owner *cj.OwnerProcess, svc serviceTokens) *BrokerProofs {
	if !control.Enforced || owner == nil || svc == nil {
		return nil
	}
	keys := ms.Readiness.Validator
	issuer := serviceIssuer(svc, func() *auth.Validator { return keys() })
	client := identity.NewDispatchClient(owner, issuer, func(id string) *rsa.PublicKey {
		if v := keys(); v != nil {
			return v.VerificationKey(id)
		}
		return nil
	})
	return &BrokerProofs{client: client, signer: cj.DispatchSigner{Owner: owner}, issuer: issuer, warm: svc.Warm, key: func(id string) *rsa.PublicKey { return keys().CachedKey(id) }}
}

// serviceIssuer is the issuer of command-delivery's own current service token,
// checked against the trusted keys. That is the name user-management signs with
// now: it moves once, when auth.issuerUrl is switched on and this token renews,
// and a caller's older token with the previous name cannot change it. Empty
// means unknown, and every dispatch credential check then refuses.
func serviceIssuer(svc serviceTokens, validator func() *auth.Validator) func() string {
	var mu sync.Mutex
	var seen, name string
	return func() string {
		tok := svc.CachedToken()
		v := validator()
		if tok == "" || v == nil {
			return ""
		}
		mu.Lock()
		defer mu.Unlock()
		if tok == seen {
			return name
		}
		claims, err := v.ValidateService(tok)
		if err != nil {
			return ""
		}
		seen, name = tok, claims.Issuer
		return name
	}
}

func dispatchScope(b h.Binding, op h.Operation) cj.DispatchScope {
	return cj.DispatchScope{Tenant: b.Activation.Tenant, Incarnation: b.Incarnation, Operation: op, Audience: cj.CommandDelivery}
}

func (p *BrokerProofs) prepare(ctx context.Context, b h.Binding, ops ...h.Operation) error {
	if tenant, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) || tenant != b.Activation.Tenant {
		return core.ErrNoTenant
	}
	// The expected issuer comes from the service token, so it must be current
	// before a certificate is fetched and checked against it.
	if p.warm != nil {
		if err := p.warm(ctx); err != nil {
			return err
		}
	}
	for _, op := range ops {
		if err := p.client.Prepare(ctx, dispatchScope(b, op)); err != nil {
			return err
		}
	}
	return nil
}

func (p *BrokerProofs) local(b h.Binding, op h.Operation, now time.Time) (h.Certification, error) {
	s := dispatchScope(b, op)
	c, err := p.client.Local(s, now)
	want := s.Expected(c.Producer)
	want.Issuer = p.issuer()
	if err != nil || want.Issuer == "" || now.Before(c.IssuedAt) || identity.VerifyDispatch(c, want, p.key(c.IssuerKeyID), now.Add(cj.OwnerClockSkew)) != nil {
		return h.Certification{}, cj.ErrOwnerProof
	}
	return c, nil
}

func (p *BrokerProofs) Trust(_ context.Context, b h.Binding, op h.Operation, by h.Producer, kid string, _ bool, now time.Time) (string, *rsa.PublicKey, error) {
	c, err := p.local(b, op, now)
	key := p.key(kid)
	if err != nil || key == nil || c.Producer != by || c.IssuerKeyID != kid || by.Workload != cj.CommandDelivery {
		return "", nil, cj.ErrOwnerProof
	}
	return p.issuer(), key, nil
}

func (p *BrokerProofs) SigningKey(_ context.Context, b h.Binding, op h.Operation, to h.Producer, now time.Time) (h.Certification, crypto.Signer, error) {
	c, err := p.local(b, op, now)
	if err != nil || c.Producer != to {
		return h.Certification{}, nil, cj.ErrOwnerProof
	}
	return c, p.signer, nil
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
		out, err = identity.Sign(p.signer, c, body, now, c.ValidUntil)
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

func (p *BrokerProofs) SignBegin(_ context.Context, s h.Send) (in h.Envelope[h.Send], d h.Digest, err error) {
	if len(s.Attempts) != 1 {
		return h.Envelope[h.Send]{}, h.Digest{}, errControlDeferred
	}
	in, err = signBroker(p, s.Attempts[0].Request.Binding, h.OpBegin, s)
	if err == nil {
		d, err = identity.Digest(in)
	}
	return in, d, err
}

func (p *BrokerProofs) SignSettlement(_ context.Context, s h.Settlement) (h.Envelope[h.Settlement], error) {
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
	want.Issuer, want.Key, want.Producer, want.Audience = p.issuer(), p.key(c.IssuerKeyID), c.Producer, cj.CommandDelivery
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
