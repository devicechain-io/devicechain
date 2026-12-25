// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto"
	"crypto/rsa"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

// DispatchCredentials is what Live needs of a DispatchClient.
type DispatchCredentials interface {
	Prepare(context.Context, cj.DispatchTenant, ...h.Operation) error
	Local(cj.DispatchScope, time.Time) (h.Certification, error)
}

// ServiceTokens is a service's own token, the one it holds from user-management for its calls.
type ServiceTokens interface {
	CachedToken() string
	Warm(context.Context) error
}

// Live is one owner process's own dispatch credentials and the keys it trusts.
type Live struct {
	Client DispatchCredentials
	Signer crypto.Signer
	Issuer func() string // user-management's own name for itself; "" until known
	Warm   func(context.Context) error
	Key    func(string) *rsa.PublicKey // never refreshes, so it is safe under a lock
}

func NewLive(ms *core.Microservice, owner *cj.OwnerProcess, svc ServiceTokens) *Live {
	if !control.Enforced || owner == nil || svc == nil {
		return nil
	}
	keys := ms.Readiness.Validator
	issuer := ServiceIssuer(svc, func() *auth.Validator { return keys() })
	client := NewDispatchClient(owner, issuer, func(id string) *rsa.PublicKey {
		if v := keys(); v != nil {
			return v.VerificationKey(id)
		}
		return nil
	})
	return &Live{Client: client, Signer: cj.DispatchSigner{Owner: owner}, Issuer: issuer, Warm: svc.Warm, Key: func(id string) *rsa.PublicKey { return keys().CachedKey(id) }}
}

// ServiceIssuer is the issuer of a service's own current service token,
// checked against the trusted keys. That is the name user-management signs with
// now: it moves once, when auth.issuerUrl is switched on and this token renews,
// and a caller's older token with the previous name cannot change it. Empty
// means unknown, and every dispatch credential check then refuses.
func ServiceIssuer(svc ServiceTokens, validator func() *auth.Validator) func() string {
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

// Prepare uses the network: call it outside every lock.
func (l *Live) Prepare(ctx context.Context, t cj.DispatchTenant, ops ...h.Operation) error {
	if tenant, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) || tenant != t.Tenant {
		return core.ErrNoTenant
	}
	// The expected issuer comes from the service token, so it must be current
	// before a certificate is fetched and checked against it.
	if l.Warm != nil {
		if err := l.Warm(ctx); err != nil {
			return err
		}
	}
	return l.Client.Prepare(ctx, t, ops...)
}

// renewTimeout leaves most of a settlement's five seconds for its commit.
const renewTimeout = 2 * time.Second

// Renew fetches only the credentials this boot cannot use as they are, so a
// stalled user-management cannot delay a send or a settlement that needs nothing
// from it. It uses the network: call it outside every lock.
func (l *Live) Renew(ctx context.Context, t cj.DispatchTenant, ops ...h.Operation) error {
	ctx, cancel := context.WithTimeout(ctx, renewTimeout)
	defer cancel()
	missing := slices.DeleteFunc(ops, func(op h.Operation) bool { _, err := l.Local(t, op, time.Now()); return err == nil })
	if len(missing) == 0 {
		return nil
	}
	return l.Prepare(ctx, t, missing...)
}

// Local is this boot's own usable credential, checked against the trusted keys. It does no I/O.
func (l *Live) Local(t cj.DispatchTenant, op h.Operation, now time.Time) (h.Certification, error) {
	s := t.Scope(op)
	c, err := l.Client.Local(s, now)
	want := s.Expected(c.Producer)
	want.Issuer = l.Issuer()
	if err != nil || want.Issuer == "" || now.Before(c.IssuedAt) || VerifyDispatch(c, want, l.Key(c.IssuerKeyID), now.Add(cj.OwnerClockSkew)) != nil {
		return h.Certification{}, cj.ErrOwnerProof
	}
	return c, nil
}

// Issued is the issuer and the trusted key a certificate must verify against. It vouches for
// nothing in the certificate: the caller still verifies the envelope with them.
func (l *Live) Issued(kid string) (string, *rsa.PublicKey, error) {
	issuer, key := l.Issuer(), l.Key(kid)
	if issuer == "" || key == nil || kid == "" {
		return "", nil, cj.ErrOwnerProof
	}
	return issuer, key, nil
}
