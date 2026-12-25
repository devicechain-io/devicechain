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
	"encoding/json"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

func operator() auth.Claims {
	return auth.Claims{
		TokenType: auth.TokenTypeIdentity, Username: "person", SessionID: "session",
		RegisteredClaims: jwt.RegisteredClaims{Subject: "person"},
	}
}

func TestOperatorDecision(t *testing.T) {
	f := setup(t)
	holder, _ := f.grant(t, lpwan, cd, h.OpBegin)
	a := f.attempt(holder.Producer)
	body := h.OperatorDecision{
		DecisionID: "decision", Attempt: a, SendHash: h.Digest{1}, Quiescence: h.NodeOffOrIsolated,
		Reason: "isolated node", Actor: "spoof", Incident: "INC-9", EvidenceChecked: "receipt unavailable",
	}
	allow := func(_ context.Context, d h.OperatorDecision) error {
		require.Equal(t, "person", d.Actor)
		return nil
	}
	for name, change := range map[string]func(*auth.Claims){
		"service":         func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"tenant":          func(c *auth.Claims) { c.TokenType = auth.TokenTypeAccess },
		"agent":           func(c *auth.Claims) { c.ClientId = "agent" },
		"timer":           func(c *auth.Claims) { c.SessionID = "" },
		"in a tenant":     func(c *auth.Claims) { c.Tenant = "acme" },
		"nobody":          func(c *auth.Claims) { c.Subject, c.Username = "", "" },
		"another person":  func(c *auth.Claims) { c.Username = "other" },
		"service account": func(c *auth.Claims) { c.Subject = auth.ServiceAccountSubjectPrefix + "x"; c.Username = c.Subject },
	} {
		c := operator()
		change(&c)
		_, err := f.issuer.SignOperatorDecision(auth.WithClaims(t.Context(), &c), allow, body, f.now, f.now.Add(time.Second))
		require.ErrorIs(t, err, auth.ErrForbidden, name)
	}
	c := operator()
	admin := auth.WithClaims(t.Context(), &c)
	c.Authorities = []string{"*"}
	deny := func(_ context.Context, d h.OperatorDecision) error {
		expected := body
		expected.Actor = c.Subject
		require.Equal(t, expected, d)
		return auth.ErrForbidden
	}
	for _, check := range []OperatorAuthority{nil, deny} {
		_, err := f.issuer.SignOperatorDecision(admin, check, body, f.now, f.now.Add(time.Second))
		require.ErrorIs(t, err, auth.ErrForbidden)
	}
	c.Authorities = nil
	ctx, _ := f.service(t, reconciler, auth.CommandReconcile)
	g, key := f.grant(t, reconciler, cd, h.OpReconcile)
	cert, want := f.certify(t, g)
	want.Attempts, want.SendHash = []h.Attempt{a}, body.SendHash
	issue := func(d h.OperatorDecision) h.SignedOperatorDecision {
		e, err := f.issuer.SignOperatorDecision(admin, allow, d, f.now, f.now.Add(time.Millisecond))
		require.NoError(t, err)
		require.Equal(t, c.Subject, e.Body.Actor)
		return e
	}
	report := func(e h.SignedOperatorDecision) h.Reconciliation {
		d, err := DecisionDisposition(e)
		require.NoError(t, err)
		data, err := json.Marshal(e)
		require.NoError(t, err)
		require.Equal(t, h.Digest(sha256.Sum256(data)), d.DecisionHash)
		return h.Reconciliation{Attempt: a, Decision: &e, Disposition: d, Outcome: h.AssumedHandoff}
	}
	decision := issue(body)
	r := report(decision)
	envelope, prior := roundTrip(t, ctx, f, g, key, r, want)
	// The outer window is still open when the decision expires.
	_, err := Verify(ctx, envelope, want, decision.ValidUntil, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	_, err = Verify(ctx, envelope, want, decision.ValidUntil, &prior)
	require.ErrorIs(t, err, ErrReplay)
	stored := want
	stored.PriorDecision = &r.Disposition.DecisionHash
	_, err = Verify(ctx, envelope, stored, f.now, nil)
	require.ErrorIs(t, err, ErrReplay)
	// A new wrapper around the recorded decision is a fresh message, so its own
	// window counts. The original one is read back at any time.
	for _, recorded := range []*h.Digest{nil, &prior} {
		late := envelope
		late.ValidUntil = late.ValidUntil.Add(-time.Millisecond)
		fresh, err := Verify(ctx, resign(t, key, late), stored, f.now, recorded)
		require.ErrorIs(t, err, ErrReplay, "inside its window")
		require.Zero(t, fresh)
		for _, at := range []time.Time{late.IssuedAt.Add(-time.Nanosecond), late.ValidUntil, f.now.Add(48 * time.Hour)} {
			_, err = Verify(ctx, resign(t, key, late), stored, at, recorded)
			require.ErrorIs(t, err, ErrEnvelope, "wrapper at %s", at)
		}
	}
	_, err = Verify(ctx, envelope, stored, f.now.Add(48*time.Hour), &prior)
	require.ErrorIs(t, err, ErrReplay)
	changed := body
	changed.Reason = "different explanation"
	conflict := envelope
	conflict.Body = report(issue(changed))
	_, err = Verify(ctx, resign(t, key, conflict), stored, f.now, nil)
	require.ErrorIs(t, err, ErrConflict)
	for _, at := range []time.Time{f.now, decision.ValidUntil} {
		_, err = Verify(ctx, resign(t, key, conflict), want, at, &prior)
		require.ErrorIs(t, err, ErrConflict, "another receipt is stored, whether or not the decision expired")
	}

	for name, change := range map[string]func(*h.OperatorDecision){
		"attempt":     func(d *h.OperatorDecision) { d.Attempt.WinningNonce = "other" },
		"tenant":      func(d *h.OperatorDecision) { d.Attempt.Request.Binding.Activation.Tenant = "other" },
		"incarnation": func(d *h.OperatorDecision) { d.Attempt.Request.Binding.Incarnation++ },
		"boot":        func(d *h.OperatorDecision) { d.Attempt.Holder.BootID = "new" },
		"pod":         func(d *h.OperatorDecision) { d.Attempt.Holder.PodUID = "other" },
		"begin":       func(d *h.OperatorDecision) { d.SendHash[0]++ },
		"device":      func(d *h.OperatorDecision) { d.Attempt.DeviceToken = "other" },
		"device life": func(d *h.OperatorDecision) { d.Attempt.DeviceID++ },
	} {
		t.Run(name, func(t *testing.T) {
			d := body
			change(&d)
			bad := envelope
			bad.Body = report(issue(d))
			_, err := Verify(ctx, resign(t, key, bad), want, f.now, nil)
			require.Error(t, err)
		})
	}
	for name, change := range map[string]func(*h.SignedOperatorDecision){
		"reason":   func(e *h.SignedOperatorDecision) { e.Body.Reason = "forged" },
		"audience": func(e *h.SignedOperatorDecision) { e.Audience = dm },
		"issuer":   func(e *h.SignedOperatorDecision) { e.Issuer = "other" },
		"window":   func(e *h.SignedOperatorDecision) { e.ValidUntil = cert.ValidUntil },
	} {
		inner, bad := decision, envelope
		change(&inner)
		bad.Body = report(inner)
		_, err := Verify(ctx, resign(t, key, bad), want, f.now, nil)
		require.Error(t, err, name)
	}
	bad := envelope
	bad.Body.Disposition.DecisionHash[0]++
	_, err = Verify(ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	bad = envelope
	bad.Body.Decision = nil
	_, err = Verify(ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	body.Quiescence = h.NodeConfirmedTermination
	body.Termination = h.Proof{Source: "kubernetes", Record: "node confirmed all containers terminated", ReadAt: f.now}
	roundTrip(t, ctx, f, g, key, report(issue(body)), want)
}

// The stop proof behind a decision goes stale. The verifier caps its life even when the
// signer wrote a longer one, and an identical decision already recorded still replays.
func TestOperatorDecisionLife(t *testing.T) {
	f := setup(t)
	holder, _ := f.grant(t, lpwan, cd, h.OpBegin)
	a := f.attempt(holder.Producer)
	body := h.OperatorDecision{
		DecisionID: "decision", Attempt: a, SendHash: h.Digest{1}, Quiescence: h.NodeOffOrIsolated,
		Reason: "isolated node", Incident: "INC-9", EvidenceChecked: "receipt unavailable",
	}
	c := operator()
	admin := auth.WithClaims(t.Context(), &c)
	allow := func(context.Context, h.OperatorDecision) error { return nil }
	_, err := f.issuer.SignOperatorDecision(admin, allow, body, f.now, f.now.Add(h.MaxDecisionAge+time.Nanosecond))
	require.ErrorIs(t, err, ErrEnvelope)
	signed, err := f.issuer.SignOperatorDecision(admin, allow, body, f.now, f.now.Add(h.MaxDecisionAge))
	require.NoError(t, err)
	require.Equal(t, 15*time.Minute, h.MaxDecisionAge)

	// Signs with UM's key but without the signer's own checks.
	report := func(e h.SignedOperatorDecision) h.Reconciliation {
		hash, err := decisionHash(e)
		require.NoError(t, err)
		sig, err := rsa.SignPKCS1v15(rand.Reader, f.issuer.Key, crypto.SHA256, hash[:])
		require.NoError(t, err)
		e.Signature = base64.RawURLEncoding.EncodeToString(sig)
		d, err := DecisionDisposition(e)
		require.NoError(t, err)
		return h.Reconciliation{Attempt: a, Decision: &e, Disposition: d, Outcome: h.AssumedHandoff}
	}
	// A signer that does not know the limit writes a day.
	signed.ValidUntil = f.now.Add(24 * time.Hour)
	r := report(signed)
	want := Expected{Issuer: f.issuer.Issuer, Key: &f.issuer.Key.PublicKey, SendHash: body.SendHash}
	expired := f.now.Add(h.MaxDecisionAge)
	require.NoError(t, verifyDecision(r, want, f.now, false))
	require.NoError(t, verifyDecision(r, want, expired.Add(-time.Nanosecond), false))
	require.ErrorIs(t, verifyDecision(r, want, expired, false), ErrEnvelope)
	require.ErrorIs(t, verifyDecision(r, want, f.now.Add(-time.Nanosecond), false), ErrEnvelope)
	for name, at := range map[string][3]time.Time{
		"now":    {time.Date(0, 12, 31, 23, 55, 0, 0, time.UTC), time.Date(1, 1, 1, 0, 5, 0, 0, time.UTC), {}},
		"issued": {{}, time.Date(1, 1, 1, 0, 5, 0, 0, time.UTC), time.Date(1, 1, 1, 0, 1, 0, 0, time.UTC)},
		"until":  {time.Date(0, 12, 31, 23, 55, 0, 0, time.UTC), {}, time.Date(0, 12, 31, 23, 56, 0, 0, time.UTC)},
	} {
		unset := signed
		unset.IssuedAt, unset.ValidUntil = at[0], at[1]
		require.ErrorIs(t, verifyDecision(report(unset), want, at[2], false), ErrEnvelope, "zero %s", name)
	}
	_, err = f.issuer.SignOperatorDecision(admin, allow, body, time.Date(0, 12, 31, 23, 55, 0, 0, time.UTC), time.Time{})
	require.ErrorIs(t, err, ErrEnvelope, "a decision with no end")
	// Another key cannot decide, whatever key it claims.
	stranger := f.issuer
	stranger.Key = f.cluster
	other, err := stranger.SignOperatorDecision(admin, allow, body, f.now, f.now.Add(time.Minute))
	require.NoError(t, err)
	for _, kid := range []string{other.IssuerKeyID, signed.IssuerKeyID} {
		other.IssuerKeyID = kid
		d, err := DecisionDisposition(other)
		require.NoError(t, err)
		require.Error(t, verifyDecision(h.Reconciliation{Attempt: a, Decision: &other, Disposition: d, Outcome: h.AssumedHandoff}, want, f.now, false))
	}
	misaddressed := signed
	misaddressed.Audience = dm
	require.ErrorIs(t, verifyDecision(report(misaddressed), want, f.now, false), ErrBinding, "validly signed, for another service")

	// The same envelope again, or the same decision in a new one, long after the window.
	later := f.now.Add(48 * time.Hour)
	require.NoError(t, verifyDecision(r, want, later, true), "Verify answers this one with ErrReplay")
	want.PriorDecision = &r.Disposition.DecisionHash
	require.ErrorIs(t, verifyDecision(r, want, later, false), ErrReplay)
	want.PriorDecision = &h.Digest{9}
	require.ErrorIs(t, verifyDecision(r, want, later, false), ErrConflict)
	require.ErrorIs(t, verifyDecision(h.Reconciliation{Attempt: a}, want, later, false), ErrConflict, "a receipt cannot replace a recorded decision")
}

func TestSignedAssumedStatus(t *testing.T) {
	f := setup(t)
	holder, _ := f.grant(t, lpwan, cd, h.OpBegin)
	g, key := f.grant(t, cd, reconciler, h.OpStatus)
	_, want := f.certify(t, g)
	want.Query = &h.AttemptQuery{Binding: f.binding, Nonce: "2a3b1c6d-85fb-4b36-9d7a-0c5f3b1f9a11"}
	s := h.Status{Attempt: f.attempt(holder.Producer), State: h.HandedOff, Nonce: want.Query.Nonce,
		Disposition: h.Disposition{Kind: h.OperatorAssumed, DecisionID: "decision", DecisionHash: h.Digest{1}, Quiescence: h.NodeOffOrIsolated}}
	reply, _ := roundTrip(t, f.ctx, f, g, key, s, want)
	next := *want.Query
	next.Nonce = "f0e1d2c3-85fb-4b36-9d7a-0c5f3b1f9a11"
	later := want
	later.Query = &next
	_, err := Verify(f.ctx, reply, later, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	reply.Body.Disposition = h.Disposition{}
	_, err = Verify(f.ctx, resign(t, key, reply), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
}

func TestSignedDiscovery(t *testing.T) {
	f := setup(t)
	ctx, _ := f.service(t, reconciler, auth.CommandReconcile)
	g, key := f.grant(t, reconciler, cd, h.OpInspect)
	_, want := f.certify(t, g)
	q := h.ListUnresolvedRequest{Binding: f.binding, Cursor: "first", Limit: 1}
	request, _ := roundTrip(t, ctx, f, g, key, q, want)
	sender, _ := f.service(t, lpwan, auth.CommandClaim)
	_, err := Verify(sender, request, want, f.now, nil)
	require.ErrorIs(t, err, auth.ErrForbidden)
	request.Body.Limit = h.MaxUnresolvedAttempts + 1
	_, err = Verify(ctx, resign(t, key, request), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	gate, gateKey := f.grant(t, cd, reconciler, h.OpStatus)
	_, expected := f.certify(t, gate)
	expected.List = &q
	ref := f.binding
	ref.RequestID = "2a3b1c6d-85fb-4b36-9d7a-0c5f3b1f9a11"
	ref.GateSequence--
	p := h.ListUnresolvedReply{Request: q, References: []h.Binding{ref}, NextCursor: "next"}
	reply, _ := roundTrip(t, f.ctx, f, gate, gateKey, p, expected)
	next := q
	next.Cursor = "next"
	other := expected
	other.List = &next
	_, err = Verify(f.ctx, reply, other, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	for _, change := range []func(*h.Binding){
		func(b *h.Binding) { b.Activation.Tenant = "other" },
		func(b *h.Binding) { b.Incarnation++ },
		func(b *h.Binding) { b.RequestID = "invalid" },
	} {
		bad := reply
		bad.Body.References = []h.Binding{ref}
		change(&bad.Body.References[0])
		_, err = Verify(f.ctx, resign(t, gateKey, bad), expected, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope)
	}
	gate.Audience = lpwan
	cert, _ := f.certify(t, gate)
	_, err = Sign(gateKey, cert, p, f.now, cert.ValidUntil)
	require.ErrorIs(t, err, ErrEnvelope)
}

// A valid projection for one pod cannot be used to mint the other role.
func TestReconcilerCredentialSeparation(t *testing.T) {
	f := setup(t)
	g, _ := f.grant(t, reconciler, cd, h.OpReconcile)
	for _, sender := range []string{cd, lwm, spark, lpwan, pull} {
		holder, _ := f.grant(t, sender, cd, h.OpBegin)
		for _, op := range []h.Operation{h.OpInspect, h.OpReconcile} {
			g.Operation = op
			_, err := f.issuer.Certify(f.projection(t, holder), g, f.now)
			require.ErrorIs(t, err, ErrWorkload, sender)
		}
		_, err := f.issuer.Certify(f.projection(t, g), holder, f.now)
		require.ErrorIs(t, err, ErrWorkload, sender)
	}
}
