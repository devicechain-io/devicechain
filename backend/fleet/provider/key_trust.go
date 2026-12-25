// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
	"k8s.io/apimachinery/pkg/util/wait"
)

const (
	keyRefreshInterval = 30 * time.Second
	keyHardAge         = 5 * time.Minute
	keyFetchDeadline   = 2 * time.Second
	keyRefreshLimit    = time.Second
)

var (
	errKeyTrustPin  = errors.New("provider key trust pin failed")
	errKeyThrottled = errors.New("provider key refresh rate limited")
	errKeyUnknown   = errors.New("unknown provider verification key")
)

// ManagedKeyTrust is an authoritative denylist snapshot from Fleet's managed
// instance inventory. Fingerprints are auth.Thumbprint values, independent of kid.
type ManagedKeyTrust struct {
	Issuers      map[string]struct{}
	Fingerprints map[string]struct{}
}

// KeyTrustConfig selects the legacy single-PEM verifier or pinned JWKS. The
// managed snapshot function must honor the refresh context and return read-only maps.
type KeyTrustConfig struct {
	PEM      []byte
	Builtin  *IssuerPins
	External *IssuerPins
	Managed  func(context.Context) (ManagedKeyTrust, error)
}

// Nothing constructs a KeyTrust yet: it needs a dedicated security review before anything does.
//
// KeyTrust holds independent issuer snapshots and transports. A single lock
// makes rejecting shared signing material and installing a snapshot atomic.
type KeyTrust struct {
	legacy  *auth.Validator
	issuers map[IdentityIssuerMode]*issuerKeyTrust
	managed func(context.Context) (ManagedKeyTrust, error)
	now     func() time.Time
	mu      sync.Mutex
}

type keySnapshot struct {
	keys         map[string]*rsa.PublicKey
	fingerprints map[string]struct{}
	validator    *auth.Validator
}

type keyRefresh struct {
	done chan struct{}
	err  error
}

// NewKeyTrust checks the installed configuration. Each configured issuer starts
// cold. Refresh can check provisioning synchronously and Run keeps it current.
func NewKeyTrust(cfg KeyTrustConfig) (*KeyTrust, error) {
	t := &KeyTrust{now: time.Now, managed: cfg.Managed, issuers: make(map[IdentityIssuerMode]*issuerKeyTrust)}
	if len(cfg.PEM) != 0 {
		if cfg.Builtin != nil || cfg.External != nil {
			return nil, errors.New("provider single PEM and JWKS pins are mutually exclusive")
		}
		var err error
		t.legacy, err = auth.NewValidatorFromPEM(cfg.PEM)
		if err != nil {
			return nil, err
		}
		return t, nil
	}
	if cfg.Builtin == nil || cfg.Managed == nil {
		return nil, errors.New("provider builtin pins and a managed identity denylist are required")
	}
	if cfg.External != nil && cfg.Builtin.Issuer == cfg.External.Issuer {
		return nil, errors.New("provider builtin and external issuers must be distinct")
	}
	for mode, pins := range map[IdentityIssuerMode]*IssuerPins{
		IdentityIssuerBuiltin: cfg.Builtin, IdentityIssuerExternal: cfg.External,
	} {
		if pins == nil {
			continue
		}
		issuer, err := newIssuerKeyTrust(*pins, mode)
		if err != nil {
			return nil, fmt.Errorf("%s issuer: %w", mode, err)
		}
		t.issuers[mode] = issuer
	}
	return t, nil
}

// Refresh checks a single configured issuer, including its discovery and
// managed-instance pins. Concurrent refreshes of the same issuer share one result.
func (t *KeyTrust) Refresh(ctx context.Context, mode IdentityIssuerMode) error {
	issuer := t.issuers[mode]
	if issuer == nil {
		return fmt.Errorf("provider issuer mode %q has no JWKS configuration", mode)
	}
	return t.refresh(ctx, issuer, false)
}

// Run refreshes one issuer immediately and then at jittered 30-second intervals
// until ctx is canceled. Call once per configured issuer.
func (t *KeyTrust) Run(ctx context.Context, mode IdentityIssuerMode) error {
	issuer := t.issuers[mode]
	if issuer == nil {
		return fmt.Errorf("provider issuer mode %q has no JWKS configuration", mode)
	}
	defer issuer.client.CloseIdleConnections()
	for ctx.Err() == nil {
		if err := t.refresh(ctx, issuer, false); err != nil && ctx.Err() == nil {
			log.Printf("provider %s key refresh: %v", mode, err)
		}
		timer := time.NewTimer(wait.Jitter(keyRefreshInterval, 0.1))
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (t *KeyTrust) refresh(ctx context.Context, issuer *issuerKeyTrust, onDemand bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t.mu.Lock()
	if active := issuer.inflight; active != nil {
		t.mu.Unlock()
		select {
		case <-active.done:
			return active.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if !issuer.lastAttempt.IsZero() && t.now().Sub(issuer.lastAttempt) < keyRefreshLimit {
		t.mu.Unlock()
		return errKeyThrottled
	}
	active := &keyRefresh{done: make(chan struct{})}
	issuer.inflight = active
	t.mu.Unlock()

	if onDemand {
		// The request that started the shared fetch does not own its lifetime.
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, keyFetchDeadline)
	defer cancel()
	snapshot, err := t.load(ctx, issuer)
	if err == nil {
		err = ctx.Err()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		for _, peer := range t.issuers {
			if peer != issuer && peer.snapshot != nil && shareKey(snapshot.fingerprints, peer.snapshot.fingerprints) {
				err = fmt.Errorf("%w: shared signing key across provider issuers", errKeyTrustPin)
				break
			}
		}
	}
	now := t.now()
	switch {
	case err == nil:
		issuer.snapshot, issuer.freshAt, issuer.blocked = snapshot, now, nil
	case errors.Is(err, errKeyTrustPin):
		issuer.blocked = err
	}
	issuer.lastAttempt, issuer.inflight = now, nil
	active.err = err
	close(active.done)
	return err
}

func (t *KeyTrust) load(ctx context.Context, issuer *issuerKeyTrust) (*keySnapshot, error) {
	managed, err := t.managed(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading managed identity denylist: %w", err)
	}
	if _, ok := managed.Issuers[issuer.pins.Issuer]; ok {
		return nil, fmt.Errorf("%w: managed instance issuer", errKeyTrustPin)
	}
	t.mu.Lock()
	if issuer.snapshot != nil && shareKey(issuer.snapshot.fingerprints, managed.Fingerprints) {
		issuer.blocked = fmt.Errorf("%w: cached key belongs to a managed instance", errKeyTrustPin)
	}
	t.mu.Unlock()
	snapshot, err := issuer.fetch(ctx)
	if err != nil {
		return nil, err
	}
	if shareKey(snapshot.fingerprints, managed.Fingerprints) {
		return nil, fmt.Errorf("%w: fetched key belongs to a managed instance", errKeyTrustPin)
	}
	return snapshot, nil
}

func shareKey(a, b map[string]struct{}) bool {
	for fingerprint := range a {
		if _, ok := b[fingerprint]; ok {
			return true
		}
	}
	return false
}

// Ready requires usable, fresh keys for the built-in issuer. An outage of the external issuer
// refuses external sign-in only: it must not take the console away from built-in accounts.
func (t *KeyTrust) Ready() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	issuer := t.issuers[IdentityIssuerBuiltin]
	return issuer != nil && issuer.blocked == nil && issuer.snapshot != nil && t.now().Sub(issuer.freshAt) < keyHardAge
}

func (t *KeyTrust) lookup(issuer *issuerKeyTrust, kid string) (*keySnapshot, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if issuer.blocked != nil {
		return nil, issuer.blocked
	}
	if issuer.snapshot == nil || t.now().Sub(issuer.freshAt) >= keyHardAge {
		return nil, errors.New("provider has no fresh verification keys for this issuer")
	}
	if issuer.snapshot.keys[kid] == nil {
		return nil, errKeyUnknown
	}
	return issuer.snapshot, nil
}

func (t *KeyTrust) keysForToken(ctx context.Context, issuer *issuerKeyTrust, token *jwt.Token) (*keySnapshot, error) {
	kid, _ := token.Header["kid"].(string)
	if kid == "" || token.Method != jwt.SigningMethodRS256 {
		return nil, errors.New("provider token requires RS256 and a key ID")
	}
	keys, err := t.lookup(issuer, kid)
	if !errors.Is(err, errKeyUnknown) {
		return keys, err
	}
	_ = t.refresh(ctx, issuer, true)
	return t.lookup(issuer, kid)
}

// VerifyIDTokenClaims verifies the signature, issuer, configured client audience
// and expiry using the route-selected issuer. The login flow owns the nonce and
// any additional claim checks before these claims can establish a session.
func (t *KeyTrust) VerifyIDTokenClaims(ctx context.Context, mode IdentityIssuerMode, raw string, claims jwt.Claims) error {
	issuer := t.issuers[mode]
	if issuer == nil {
		return fmt.Errorf("provider issuer mode %q has no JWKS configuration", mode)
	}
	_, err := issuer.parser.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		keys, err := t.keysForToken(ctx, issuer, token)
		if err != nil {
			return nil, err
		}
		return keys.keys[token.Header["kid"].(string)], nil
	})
	return err
}

// ValidateIdentity verifies API identity bearers through the existing core
// verifier. Only the built-in JWKS is eligible. PEM keeps the original verifier
// contract, including issuer checking by the Fleet API's actor projection.
func (t *KeyTrust) ValidateIdentity(ctx context.Context, raw string) (*auth.Claims, error) {
	if t.legacy != nil {
		return t.legacy.ValidateIdentity(raw)
	}
	issuer := t.issuers[IdentityIssuerBuiltin]
	token, _, err := issuer.parser.ParseUnverified(raw, &auth.Claims{})
	if err != nil {
		return nil, err
	}
	keys, err := t.keysForToken(ctx, issuer, token)
	if err != nil {
		return nil, err
	}
	claims, err := keys.validator.ValidateIdentity(raw)
	if err != nil {
		return nil, err
	}
	if claims.Issuer != issuer.pins.Issuer {
		return nil, jwt.ErrTokenInvalidIssuer
	}
	return claims, nil
}
