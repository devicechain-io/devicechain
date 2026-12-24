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
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

// A certified process can still sign an invalid statement. Exercise the
// receiver independently of Sign's checks.
func resign[T message](t *testing.T, key ed25519.PrivateKey, e h.Envelope[T]) h.Envelope[T] {
	t.Helper()
	input, err := signingInput(e)
	require.NoError(t, err)
	e.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, input))
	return e
}

func roundTrip[T message](t *testing.T, ctx context.Context, f fixture, g Grant, key ed25519.PrivateKey, body T, want Expected) (h.Envelope[T], h.Digest) {
	t.Helper()
	c, _ := f.certify(t, g)
	e, err := Sign(key, c, body, f.now, f.now.Add(time.Second))
	require.NoError(t, err)
	data, err := json.Marshal(e)
	require.NoError(t, err)
	var wire h.Envelope[T]
	require.NoError(t, json.Unmarshal(data, &wire))
	d, err := Verify(ctx, wire, want, f.now, nil)
	require.NoError(t, err)
	require.Equal(t, h.Digest(sha256.Sum256(data)), d)
	_, err = Verify(ctx, wire, want, f.now, &d)
	require.ErrorIs(t, err, ErrReplay)
	return wire, d
}

func intent(f fixture) h.Intent {
	return h.Intent{
		Binding: f.binding, OperationSequence: 4, LeaseUntil: f.now.Add(time.Hour),
		RequestHash: h.Digest{1}, ActorHash: h.Digest{2}, ScopeHash: h.Digest{3},
	}
}

func TestSealDrainDecision(t *testing.T) {
	f := setup(t)
	owner, key := f.grant(t, dm, cd, h.OpSeal)
	_, sealWant := f.certify(t, owner)
	i := intent(f)
	seal, sealHash := roundTrip(t, f.ctx, f, owner, key, i, sealWant)

	gate, gateKey := f.grant(t, cd, dm, h.OpDrained)
	_, want := f.certify(t, gate)
	want.Intent, want.SealHash = i, sealHash
	drain := h.Drained{Intent: i, SealHash: sealHash, State: h.GateDrained}
	receipt, drainHash := roundTrip(t, f.ctx, f, gate, gateKey, drain, want)
	for name, mutate := range map[string]func(*Expected){
		"wrong boot":   func(w *Expected) { w.Producer.BootID = "restart" },
		"wrong pod":    func(w *Expected) { w.Producer.PodUID = "replacement" },
		"release":      func(w *Expected) { w.Producer.Release = "v1" },
		"key":          func(w *Expected) { w.Producer.KeyID = owner.Producer.KeyID },
		"audience":     func(w *Expected) { w.Audience = cd },
		"incarnation":  func(w *Expected) { w.Binding.Incarnation++ },
		"gate":         func(w *Expected) { w.Binding.GateSequence++ },
		"epoch":        func(w *Expected) { w.Binding.Activation.Epoch++ },
		"revision":     func(w *Expected) { w.Binding.Activation.Revision++ },
		"DM erasure":   func(w *Expected) { w.Binding.DMErasureEpoch++ },
		"CD erasure":   func(w *Expected) { w.Binding.CDErasureEpoch++ },
		"placement":    func(w *Expected) { w.Binding.PlacementEpoch++ },
		"group":        func(w *Expected) { w.Binding.PlacementGroup++ },
		"request":      func(w *Expected) { w.Binding.RequestID = "4392bbc2-edc9-4c93-beb3-fc5d01f7d7df" },
		"pending hold": func(w *Expected) { w.Intent.ActorHash[0]++ },
		"seal":         func(w *Expected) { w.SealHash[0]++ },
	} {
		t.Run(name, func(t *testing.T) {
			w := want
			mutate(&w)
			_, err := Verify(f.ctx, receipt, w, f.now, nil)
			require.ErrorIs(t, err, ErrBinding)
		})
	}
	t.Run("another tenant receipt", func(t *testing.T) {
		_, err := Verify(core.WithTenant(f.ctx, "other"), receipt, want, f.now, nil)
		require.Error(t, err)
		other := want
		other.Binding.Activation.Tenant = "other"
		_, err = Verify(core.WithTenant(f.ctx, "other"), receipt, other, f.now, nil)
		require.ErrorIs(t, err, ErrBinding)
	})
	for _, ctx := range []context.Context{t.Context(), core.WithSystemContext(f.ctx)} {
		_, err := Verify(ctx, receipt, want, f.now, nil)
		require.ErrorIs(t, err, core.ErrNoTenant)
	}
	bad := receipt
	bad.Body.Outstanding = 1
	_, err := Verify(f.ctx, resign(t, gateKey, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	bad = receipt
	bad.Body.State = h.GateSealed
	_, err = Verify(f.ctx, resign(t, gateKey, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)

	owner.Operation = h.OpDecision
	decision := h.Decision{Intent: i, SealHash: sealHash, DrainedHash: drainHash, Kind: h.Committed,
		ClaimToken: "claim", Generation: 55, CoverageEpoch: 22}
	decisionWant := sealWant
	decisionWant.Intent, decisionWant.SealHash, decisionWant.DrainedHash = i, sealHash, drainHash
	reply, _ := roundTrip(t, f.ctx, f, owner, key, decision, decisionWant)
	decisionWant.DrainedHash = h.Digest{}
	_, err = Verify(f.ctx, reply, decisionWant, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	decision = h.Decision{Intent: i, SealHash: sealHash, Kind: h.Cancelled}
	cancelled, _ := roundTrip(t, f.ctx, f, owner, key, decision, decisionWant)
	// A cancellation installs no claim.
	for name, mutate := range map[string]func(*h.Decision){
		"cancel claim":       func(d *h.Decision) { d.ClaimToken = "claim" },
		"cancel generation":  func(d *h.Decision) { d.Generation = 55 },
		"cancel coverage":    func(d *h.Decision) { d.CoverageEpoch = 22 },
		"no intent sequence": func(d *h.Decision) { d.Intent.OperationSequence = 0 },
		"no request hash":    func(d *h.Decision) { d.Intent.RequestHash = h.Digest{} },
	} {
		bad := cancelled
		mutate(&bad.Body)
		_, err = Verify(f.ctx, resign(t, key, bad), decisionWant, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, name)
	}
	decisionWant.DrainedHash = drainHash
	reply.Certificate = seal.Certificate
	_, err = Verify(f.ctx, resign(t, key, reply), decisionWant, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
}

// Go's zero time is a real instant in year 1, so a year-0 window can contain it.
// A zero time means nobody set it, and is refused wherever it appears.
func TestWindowRefusesZeroTimes(t *testing.T) {
	before, zero, after := time.Date(0, 12, 31, 23, 55, 0, 0, time.UTC), time.Time{}, time.Date(1, 1, 1, 0, 5, 0, 0, time.UTC)
	window := func(issued, until time.Time) h.Envelope[h.Intent] {
		return h.Envelope[h.Intent]{Certificate: h.Certification{IssuedAt: before, ValidUntil: after}, IssuedAt: issued, ValidUntil: until}
	}
	require.True(t, validWindow(window(before, after), before.Add(time.Minute)), "the window itself is good")
	require.False(t, validWindow(window(before, after), zero), "now")
	require.False(t, validWindow(window(zero, after), zero.Add(time.Minute)), "issued")
	require.False(t, validWindow(window(before, zero), before.Add(time.Minute)), "until")
	e := window(before, before.Add(2*time.Minute))
	e.Certificate.ValidUntil = zero
	require.False(t, validWindow(e, before.Add(time.Minute)), "certificate until")
	e = window(zero.Add(time.Minute), after)
	e.Certificate.IssuedAt = zero
	require.False(t, validWindow(e, zero.Add(2*time.Minute)), "certificate issued")
}

func TestSignaturesWindowAndConflict(t *testing.T) {
	f := setup(t)
	g, key := f.grant(t, dm, cd, h.OpSeal)
	c, want := f.certify(t, g)
	require.Equal(t, g.ValidUntil, c.ValidUntil)
	e, prior := roundTrip(t, f.ctx, f, g, key, intent(f), want)
	for _, now := range []time.Time{{}, f.now.Add(-time.Microsecond), e.ValidUntil, c.ValidUntil} {
		_, err := Verify(f.ctx, e, want, now, nil)
		require.ErrorIs(t, err, ErrEnvelope)
	}
	// Past its window an identical stored receipt can still be read back as
	// a replay, which authorizes nothing new. A changed or forged one cannot.
	for _, now := range []time.Time{e.ValidUntil, c.ValidUntil} {
		_, err := Verify(f.ctx, e, want, now, &prior)
		require.ErrorIs(t, err, ErrReplay)
		changed := e
		changed.Body.ScopeHash[4]++
		_, err = Verify(f.ctx, resign(t, key, changed), want, now, &prior)
		require.ErrorIs(t, err, ErrConflict)
		forged := e
		forged.Signature = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
		_, err = Verify(f.ctx, forged, want, now, &prior)
		require.ErrorIs(t, err, ErrEnvelope)
	}
	bad := e
	bad.Body.ActorHash[9]++
	_, err := Verify(f.ctx, bad, want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	_, err = Verify(f.ctx, resign(t, key, bad), want, f.now, &prior)
	require.ErrorIs(t, err, ErrConflict)
	bad = e
	bad.ValidUntil = c.ValidUntil
	_, err = Verify(f.ctx, bad, want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	bad.ValidUntil = c.ValidUntil.Add(time.Microsecond)
	_, err = Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	bad = e
	bad.IssuedAt = c.IssuedAt.Add(-time.Microsecond)
	_, err = Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	bad = e
	bad.Certificate.ValidUntil = c.ValidUntil.Add(time.Second)
	_, err = Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrCertificate)
	bad = e
	bad.Certificate.Signature = ""
	_, err = Verify(f.ctx, resign(t, key, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrCertificate)
	bad = e
	bad.Signature += "\n"
	_, err = Verify(f.ctx, bad, want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	other, wrongKey := f.grant(t, dm, cd, h.OpSeal)
	_, err = Sign(wrongKey, c, e.Body, f.now, e.ValidUntil)
	require.Error(t, err)
	_, err = Verify(f.ctx, resign(t, wrongKey, e), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	bad.Certificate, _ = f.certify(t, other)
	_, err = Verify(f.ctx, resign(t, wrongKey, bad), want, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	want.Key = &f.cluster.PublicKey
	_, err = Verify(f.ctx, e, want, f.now, nil)
	require.ErrorIs(t, err, ErrCertificate)
}

// A signer that is missing or of the wrong kind is refused, never a panic, and the
// right one still signs.
func TestSignRefusesAnUnusableSigner(t *testing.T) {
	f := setup(t)
	g, key := f.grant(t, dm, cd, h.OpSeal)
	c, _ := f.certify(t, g)
	body := intent(f)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	for name, signer := range map[string]crypto.Signer{
		"nil":                nil,
		"empty ed25519":      ed25519.PrivateKey(nil),
		"short ed25519":      key[:ed25519.PrivateKeySize-1],
		"another key family": rsaKey,
		"typed nil pointer":  (*rsa.PrivateKey)(nil),
	} {
		require.NotPanics(t, func() {
			_, err := Sign(signer, c, body, f.now, f.now.Add(time.Second))
			require.ErrorIs(t, err, ErrEnvelope, name)
		}, name)
	}
	_, err = Sign(key, c, body, f.now, f.now.Add(time.Second))
	require.NoError(t, err)
}
