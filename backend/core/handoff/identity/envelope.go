// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
)

var (
	ErrEnvelope = errors.New("handoff: invalid envelope")
	ErrBinding  = errors.New("handoff: unexpected identity or operation binding")
	ErrReplay   = errors.New("handoff: identical replay, return stored status only")
	ErrConflict = errors.New("handoff: conflicting receipt")
)

type message interface {
	h.Intent | h.Drained | h.Decision | h.ReserveRequest | h.Reservation |
		h.Send | h.Authorization | h.Settlement | h.Binding | h.Status |
		h.AttemptQuery | h.Reconciliation | h.ListUnresolvedRequest | h.ListUnresolvedReply |
		h.BeginReview
}

// Expected comes from local trust, the addressed workload and locked owner
// state. Never populate it from the envelope being checked. Binding is the
// first request in an ordered batch. Attempts pins every begin or settlement.
// Replies must name the local Holder. Parent hashes are of signed envelopes.
// Send is the local signed begin being answered by an Authorization. Query is
// the local read being answered by a Status or BeginReview. Without one no nonce is accepted.
// List pins the exact outstanding discovery request. For an assumption,
// SendHash is the locked begin digest and PriorDecision is the signed decision
// digest already stored for this attempt (nil only on confirmed absence).
type Expected struct {
	Issuer        string
	Key           *rsa.PublicKey
	Producer      h.Producer
	Audience      string
	Binding       h.Binding
	Holder        h.Producer
	Attempts      []h.Attempt
	Intent        h.Intent
	SealHash      h.Digest
	DrainedHash   h.Digest
	SendHash      h.Digest
	Send          *h.Envelope[h.Send]
	Query         *h.AttemptQuery
	List          *h.ListUnresolvedRequest
	PriorDecision *h.Digest
}

// The v2 canonical form is compact Go JSON of the frozen structs, in declared
// order, with UTC timestamps and unpadded base64url keys and signatures.
// Reject lossy encodings (including invalid UTF-8) before signing or hashing.
func canonical[T any](value T) ([]byte, error) {
	data, err := workload.Canonical(value)
	if err != nil {
		return nil, ErrEnvelope
	}
	return data, nil
}

func signingInput[T message](e h.Envelope[T]) ([]byte, error) {
	e.Signature = ""
	data, err := canonical(e)
	if err != nil {
		return nil, err
	}
	return append([]byte("devicechain/handoff/v2/envelope\x00"), data...), nil
}

// Digest includes both signatures. Computing it alone establishes no trust.
func Digest[T message](e h.Envelope[T]) (h.Digest, error) {
	return signedDigest(e)
}

func signedDigest[T any](e T) (h.Digest, error) {
	data, err := canonical(e)
	if err != nil {
		return h.Digest{}, err
	}
	return sha256.Sum256(data), nil
}

func validWindow[T message](e h.Envelope[T], now time.Time) bool {
	c := e.Certificate
	for _, t := range []time.Time{now, c.IssuedAt, c.ValidUntil, e.IssuedAt, e.ValidUntil} {
		if t.IsZero() {
			return false
		}
	}
	return !e.IssuedAt.Before(c.IssuedAt) &&
		!now.Before(e.IssuedAt) && now.Before(e.ValidUntil) && !e.ValidUntil.After(c.ValidUntil)
}

// unusableSigner is a nil interface or a nil pointer inside one: calling it would panic.
func unusableSigner(key crypto.Signer) bool {
	if key == nil {
		return true
	}
	v := reflect.ValueOf(key)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// Sign uses only the certified boot key. The owner must authorize the body
// against its own durable state before calling this local operation.
func Sign[T message](key crypto.Signer, c h.Certification, body T, now, until time.Time) (h.Envelope[T], error) {
	e := h.Envelope[T]{Certificate: c, IssuedAt: now.UTC(), ValidUntil: until.UTC(), Body: body}
	if k, ok := key.(ed25519.PrivateKey); unusableSigner(key) || ok && len(k) != ed25519.PrivateKeySize {
		return h.Envelope[T]{}, ErrEnvelope
	}
	pub, ok := key.Public().(ed25519.PublicKey)
	if !ok || !validScope(c) || c.Signature == "" ||
		!validWindow(e, now) || !matchesOperation(c, body) ||
		c.PublicKey != base64.RawURLEncoding.EncodeToString(pub) {
		return h.Envelope[T]{}, ErrEnvelope
	}
	input, err := signingInput(e)
	if err != nil {
		return h.Envelope[T]{}, err
	}
	sig, err := key.Sign(rand.Reader, input, crypto.Hash(0))
	if err != nil {
		return h.Envelope[T]{}, err
	}
	e.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return e, nil
}

// Verify authenticates one typed message at the receiver's trusted time.
// Pass the prior digest from the locked receipt slot (nil only on confirmed
// absence). Persist a fresh digest atomically with the transition. ErrReplay
// permits a status lookup only, never another transition or send. Verification
// does not replace the owner's lifecycle, evidence and state-machine checks.
func Verify[T message](ctx context.Context, e h.Envelope[T], want Expected, now time.Time, prior *h.Digest) (h.Digest, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || tenant != want.Binding.Activation.Tenant {
		return h.Digest{}, core.ErrNoTenant
	}
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return h.Digest{}, auth.ErrScopeUnsupported
	}
	c := e.Certificate
	pub, err := verifyCertificate(c, want.Issuer, want.Key)
	if err != nil {
		return h.Digest{}, err
	}
	if !matchesOperation(c, e.Body) {
		return h.Digest{}, ErrEnvelope
	}
	input, err := signingInput(e)
	if err != nil || !ed25519.Verify(pub, input, decode(e.Signature, ed25519.SignatureSize)) {
		return h.Digest{}, ErrEnvelope
	}
	if c.Producer != want.Producer || c.Audience != want.Audience ||
		c.Tenant != tenant || c.Incarnation != want.Binding.Incarnation ||
		!validBinding(want.Binding) || !want.matches(e.Body) {
		return h.Digest{}, ErrBinding
	}
	// Every caller of CD but its own process and DM needs its own service token.
	// Recovery has its own authority, so neither kind of token does both jobs.
	if c.Audience == cd && c.Producer.Workload != cd && c.Producer.Workload != dm {
		required := auth.CommandClaim
		if c.Producer.Workload == h.WorkloadReconciler {
			required = auth.CommandReconcile
		}
		claims, ok := auth.ClaimsFromContext(ctx)
		if !ok || claims.TokenType != auth.TokenTypeService || claims.Subject != c.Producer.Workload ||
			auth.IsAgentOrigin(claims) || auth.Authorize(ctx, required) != nil {
			return h.Digest{}, auth.ErrForbidden
		}
	}
	digest, err := Digest(e)
	if err != nil {
		return h.Digest{}, err
	}
	if r, ok := any(e.Body).(h.Reconciliation); ok {
		err := verifyDecision(r, want, now, prior != nil)
		// A recorded decision has no window left to keep, but a new wrapper
		// around it is a fresh message and must be inside its own.
		if errors.Is(err, ErrReplay) && (prior == nil || *prior != digest) && !validWindow(e, now) {
			return h.Digest{}, ErrEnvelope
		}
		if err != nil {
			return h.Digest{}, err
		}
	}
	// An identical replay of a stored receipt only reads status, so it is
	// answered even after its window. A durable outbox or a long drain must
	// still be able to collect the outcome of the action it already took.
	// Only a fresh envelope can authorize a new action, inside its window.
	if prior != nil {
		if *prior != digest {
			return h.Digest{}, ErrConflict
		}
		return h.Digest{}, ErrReplay
	}
	if !validWindow(e, now) {
		return h.Digest{}, ErrEnvelope
	}
	return digest, nil
}
