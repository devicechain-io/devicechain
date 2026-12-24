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

// brokerRenewTimeout leaves most of a settlement's five seconds for its commit.
const brokerRenewTimeout = 2 * time.Second

// renew fetches only the credentials this boot cannot use as they are, so a
// stalled user-management cannot delay a send or a settlement that needs nothing
// from it. It uses the network: call it outside every gate lock.
func (p *BrokerProofs) renew(ctx context.Context, b h.Binding, ops ...h.Operation) error {
	ctx, cancel := context.WithTimeout(ctx, brokerRenewTimeout)
	defer cancel()
	for _, op := range ops {
		if _, err := p.local(b, op, time.Now()); err == nil {
			continue
		}
		if err := p.prepare(ctx, b, op); err != nil {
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

// Trust names the issuer and key that signed a certificate. A new message needs
// this boot's own live credential for the scope. A replay only reads back what an
// earlier boot or credential already did, so it needs no live credential, which
// may have expired or been rotated since: the saved digest still has to match.
func (p *BrokerProofs) Trust(_ context.Context, b h.Binding, op h.Operation, by h.Producer, kid string, replay bool, now time.Time) (string, *rsa.PublicKey, error) {
	issuer, key := p.issuer(), p.key(kid)
	if issuer == "" || key == nil || kid == "" || by.Workload != cj.CommandDelivery {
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
