// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

// OperatorAuthority is UM's local check that the authenticated person holds
// tenant:write on the platform and a sign-in that still stands, and that the
// tenant and the quiescence evidence fit this exact attempt. Never take this
// check from a caller. A missing check refuses issuance. No route calls this
// yet: the sends of a stopped command-delivery process are decided per process
// (controljournal.PublisherDecision), so this remains for other holders.
type OperatorAuthority func(context.Context, h.OperatorDecision) error

// SignOperatorDecision runs only in UM after live standing, lifecycle and
// quiescence checks. Use verified admin claims and the inspected attempt.
// The actor is taken from the identity session, never from form data.
func (i Certifier) SignOperatorDecision(ctx context.Context, authorize OperatorAuthority, d h.OperatorDecision, now, until time.Time) (h.SignedOperatorDecision, error) {
	c, ok := auth.ClaimsFromContext(ctx)
	if !ok || c.TokenType != auth.TokenTypeIdentity || c.Tenant != "" || c.SessionID == "" ||
		c.Subject == "" || c.Subject != c.Username || strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) ||
		auth.IsAgentOrigin(c) || authorize == nil {
		return h.SignedOperatorDecision{}, auth.ErrForbidden
	}
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return h.SignedOperatorDecision{}, auth.ErrScopeUnsupported
	}
	d.Actor = c.Subject
	b := d.Attempt.Request.Binding
	if i.Key == nil || !validRSA(&i.Key.PublicKey) || i.Issuer == "" || now.IsZero() || until.IsZero() || !until.After(now) || until.Sub(now) > h.MaxDecisionAge ||
		!d.Valid() || !validAttempt(d.Attempt, d.Attempt.Holder) || strings.TrimSpace(b.Activation.Tenant) == "" || b.Incarnation == 0 {
		return h.SignedOperatorDecision{}, ErrEnvelope
	}
	if err := authorize(ctx, d); err != nil {
		return h.SignedOperatorDecision{}, err
	}
	e := h.SignedOperatorDecision{
		Issuer: i.Issuer, IssuerKeyID: auth.Thumbprint(&i.Key.PublicKey), Audience: cd,
		IssuedAt: now.UTC(), ValidUntil: until.UTC(), Body: d,
	}
	hash, err := decisionHash(e)
	if err != nil {
		return h.SignedOperatorDecision{}, err
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.Key, crypto.SHA256, hash[:])
	if err != nil {
		return h.SignedOperatorDecision{}, err
	}
	e.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return e, nil
}

func decisionHash(e h.SignedOperatorDecision) (h.Digest, error) {
	e.Signature = ""
	data, err := canonical(e)
	if err != nil {
		return h.Digest{}, err
	}
	return sha256.Sum256(append([]byte("devicechain/handoff/v2/operator-decision\x00"), data...)), nil
}

// DecisionDisposition derives the reference for Reconciliation and Status.
// It authenticates nothing. Verify the enclosing reconciliation before use.
func DecisionDisposition(e h.SignedOperatorDecision) (h.Disposition, error) {
	hash, err := signedDigest(e)
	if err != nil {
		return h.Disposition{}, err
	}
	return h.Disposition{
		Kind: h.OperatorAssumed, DecisionID: e.Body.DecisionID,
		Quiescence: e.Body.Quiescence, DecisionHash: hash,
	}, nil
}

// Verify has already matched the complete inner and outer attempts to CD's
// locked image. A new wrapper cannot change the decision or renew its window.
// The window limits first acceptance only. With a receipt already stored there
// is none left to make: this message can only be its replay or a conflict.
func verifyDecision(r h.Reconciliation, w Expected, now time.Time, stored bool) error {
	if r.Decision == nil {
		if w.PriorDecision != nil {
			return ErrConflict
		}
		return nil
	}
	e := *r.Decision
	if e.Issuer != w.Issuer || e.IssuerKeyID != auth.Thumbprint(w.Key) || e.Audience != cd ||
		e.Body.SendHash != w.SendHash {
		return ErrBinding
	}
	hash, err := decisionHash(e)
	if err != nil || rsa.VerifyPKCS1v15(w.Key, crypto.SHA256, hash[:], decode(e.Signature, w.Key.Size())) != nil {
		return ErrEnvelope
	}
	d, err := DecisionDisposition(e)
	if err != nil || d != r.Disposition {
		return ErrBinding
	}
	if w.PriorDecision != nil {
		if *w.PriorDecision != d.DecisionHash {
			return ErrConflict
		}
		return ErrReplay
	}
	// The cap holds whatever the signer wrote, so it is not read from the envelope.
	if !stored && (now.IsZero() || e.IssuedAt.IsZero() || e.ValidUntil.IsZero() || now.Before(e.IssuedAt) || !now.Before(e.ValidUntil) ||
		!now.Before(e.IssuedAt.Add(h.MaxDecisionAge))) {
		return ErrEnvelope
	}
	return nil
}
