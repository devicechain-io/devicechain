// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type dispatchBoot struct {
	key   ed25519.PrivateKey
	certs map[h.Operation]h.Certification
}

func certifyDispatchBoot(t *testing.T, issuer identity.Certifier, b h.Binding, from, to, boot string, ops ...h.Operation) dispatchBoot {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now().UTC().Add(-time.Second)
	until := now.Add(time.Minute)
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": issuer.ClusterIssuer, "aud": identity.WorkloadAudience,
		"sub": "system:serviceaccount:instance:" + from, "iat": now.Unix(), "exp": until.Unix(),
		"kubernetes.io": map[string]any{"namespace": "instance",
			"serviceaccount": map[string]string{"name": from, "uid": from},
			"pod":            map[string]string{"name": boot, "uid": boot}},
	}).SignedString(issuer.Key)
	require.NoError(t, err)
	f := dispatchBoot{key: key, certs: make(map[h.Operation]h.Certification)}
	for _, op := range ops {
		f.certs[op], err = issuer.Certify(token, identity.Grant{
			Namespace: "instance", ServiceAccount: from, AccountUID: from, PodName: boot,
			Producer:  h.Producer{Workload: from, Release: "v2", PodUID: boot, BootID: boot, KeyID: identity.BootKeyID(pub)},
			PublicKey: pub, Tenant: b.Activation.Tenant, Incarnation: b.Incarnation,
			Lifecycle: identity.TenantActive, Operation: op, Audience: to, ValidUntil: until,
		}, now)
		require.NoError(t, err)
	}
	return f
}

func signedRequest[T dispatchRequest](t *testing.T, boot dispatchBoot, op h.Operation, body T) h.Envelope[T] {
	t.Helper()
	cert := boot.certs[op]
	in, err := identity.Sign(boot.key, cert, body, time.Now().UTC(), cert.ValidUntil)
	require.NoError(t, err)
	return in
}

type signedDispatchEvidence struct {
	issuer     identity.Certifier
	registered map[h.Producer]bool
	replies    map[string]dispatchBoot
	stopProof  h.Digest
	lostReply  bool
	proofs     int
}

func (e *signedDispatchEvidence) Trust(_ context.Context, _ h.Binding, _ h.Operation, by h.Producer, _ string, replay bool, _ time.Time) (string, *rsa.PublicKey, error) {
	active, known := e.registered[by]
	if !known || !active && !replay {
		return "", nil, errControlDeferred
	}
	return e.issuer.Issuer, &e.issuer.Key.PublicKey, nil
}

func (e *signedDispatchEvidence) SigningKey(_ context.Context, _ h.Binding, op h.Operation, to h.Producer, _ time.Time) (h.Certification, ed25519.PrivateKey, error) {
	if e.lostReply {
		return h.Certification{}, nil, errControlDeferred
	}
	boot := e.replies[to.Workload]
	return boot.certs[op], boot.key, nil
}

func (*signedDispatchEvidence) ProveSettlement(context.Context, h.Envelope[h.Settlement], h.AttemptState) error {
	return nil
}

func (e *signedDispatchEvidence) ProveReconciliation(_ context.Context, _ h.Envelope[h.Reconciliation], _ h.Send, begin h.Digest, state h.AttemptState) error {
	e.proofs++
	if state != h.Unknown || begin != e.stopProof {
		return errControlDeferred
	}
	return nil
}

func TestSignedDispatchRecoverySurvivesTakeoverAndLostReplies(t *testing.T) {
	f := newDispatchFixture(t)
	b := f.request.Body.Binding
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := identity.Certifier{Issuer: "um", Key: key, ClusterIssuer: "cluster", ClusterKey: &key.PublicKey}
	const cd = "command-delivery"
	holder := certifyDispatchBoot(t, issuer, b, cd, cd, "holder", h.OpReserve, h.OpBegin, h.OpSettle, h.OpReserved, h.OpAuthorize)
	dm := certifyDispatchBoot(t, issuer, b, workloadDeviceManagement, cd, "owner", h.OpSeal, h.OpDecision)
	reconciler := certifyDispatchBoot(t, issuer, b, h.WorkloadReconciler, cd, "recovery", h.OpInspect, h.OpReconcile)
	evidence := &signedDispatchEvidence{issuer: issuer, registered: map[h.Producer]bool{
		holder.certs[h.OpBegin].Producer: true, dm.certs[h.OpSeal].Producer: true,
	}, replies: map[string]dispatchBoot{cd: holder}}
	f.Authority = NewSignedDispatchAuthority(evidence)
	res, err := f.ReserveDispatch(f.ctx, signedRequest(t, holder, h.OpReserve, f.request.Body))
	require.NoError(t, err)
	a := res.Body.Attempt
	send := signedRequest(t, holder, h.OpBegin, h.Send{Attempts: []h.Attempt{a}, WireHash: h.Digest{1}})
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	sends := 0
	require.ErrorIs(t, right.Consume(func(time.Time) error {
		sends++
		return context.DeadlineExceeded
	}), context.DeadlineExceeded)

	seal := signedRequest(t, dm, h.OpSeal, f.seal.Body)
	forged := seal
	forged.Signature = "forged"
	_, err = f.Seal(f.ctx, forged)
	require.ErrorIs(t, err, identity.ErrEnvelope, "a forged seal cannot close the gate")
	_, err = f.Seal(f.ctx, seal)
	var pending *DrainPending
	require.ErrorAs(t, err, &pending)
	require.Equal(t, []h.Binding{b}, pending.Attempts)

	begin, err := identity.Digest(send)
	require.NoError(t, err)
	settlement := signedRequest(t, holder, h.OpSettle, h.Settlement{
		Attempt: a, SendHash: begin, Outcome: h.Indeterminate, EvidenceHash: h.Digest{2},
	})
	require.NoError(t, (BrokerSettlementOutbox{Store: f.DispatchStore}).Save(f.ctx, settlement))

	// A successor has its own signing key and the original attempt stays put.
	for to, ops := range map[string][]h.Operation{
		cd: {h.OpStatus}, h.WorkloadReconciler: {h.OpStatus}, workloadDeviceManagement: {h.OpDrained},
	} {
		// Certificates addressed to different workloads use the same named
		// recovery service here; each fixture has an independently certified boot.
		evidence.replies[to] = certifyDispatchBoot(t, issuer, b, cd, to, "successor-"+to, ops...)
	}
	evidence.registered[a.Holder] = false
	takeover := DispatchStore{API: f.API, Authority: NewSignedDispatchAuthority(evidence), Primary: f}
	require.NoError(t, takeover.RecoverExpired(f.ctx, b))
	status, err := takeover.SettleDispatch(f.ctx, settlement)
	require.NoError(t, err)
	require.Equal(t, h.Unknown, status.Body.State)
	require.Equal(t, 1, sends, "settlement replay does zero wire sends")

	ctx := auth.WithClaims(f.ctx, &auth.Claims{TokenType: auth.TokenTypeService,
		RegisteredClaims: jwt.RegisteredClaims{Subject: h.WorkloadReconciler},
		Authorities:      []string{string(auth.CommandReconcile)}})
	q := h.AttemptQuery{Binding: b, Nonce: uuid.NewString()}
	inspect := signedRequest(t, reconciler, h.OpInspect, q)
	_, err = takeover.InspectAttempt(ctx, inspect)
	require.ErrorIs(t, err, errControlDeferred, "a certificate alone cannot register a recovery boot")
	evidence.registered[inspect.Certificate.Producer] = true
	status, err = takeover.InspectAttempt(ctx, inspect)
	require.NoError(t, err)
	require.True(t, status.Body.Answers(q))
	require.Equal(t, a, status.Body.Attempt)
	require.Equal(t, h.Unknown, status.Body.State)
	_, err = takeover.Seal(f.ctx, seal)
	require.ErrorIs(t, err, ErrDrainPending)

	report := signedRequest(t, reconciler, h.OpReconcile, reconciled(a, h.ConfirmedHandoff).Body)
	_, err = takeover.ReconcileAttempt(ctx, report)
	require.ErrorIs(t, err, errControlDeferred, "a signed assertion alone cannot settle the attempt")
	evidence.stopProof = begin
	evidence.lostReply = true
	_, err = takeover.ReconcileAttempt(ctx, report)
	require.ErrorIs(t, err, errControlDeferred)
	row, err := storedAttempt(f.db, b)
	require.NoError(t, err)
	require.Equal(t, h.HandedOff, row.State, "recovery commits before a reply can fail")

	evidence.lostReply = false
	status, err = takeover.ReconcileAttempt(ctx, report)
	require.NoError(t, err)
	require.True(t, status.Body.MayFollow())
	require.Equal(t, 2, evidence.proofs, "an exact replay need not re-observe the stopped holder")
	require.Equal(t, 1, sends)

	drain, err := takeover.Seal(f.ctx, seal)
	require.NoError(t, err)
	sealHash, err := identity.Digest(seal)
	require.NoError(t, err)
	drainHash, err := identity.Verify(f.ctx, drain, identity.Expected{
		Issuer: issuer.Issuer, Key: &key.PublicKey, Producer: evidence.replies[workloadDeviceManagement].certs[h.OpDrained].Producer,
		Audience: workloadDeviceManagement, Binding: seal.Body.Binding, Intent: seal.Body, SealHash: sealHash,
	}, time.Now(), nil)
	require.NoError(t, err)
	decision := signedRequest(t, dm, h.OpDecision, h.Decision{Intent: seal.Body, Kind: h.Committed,
		SealHash: sealHash, DrainedHash: drainHash, CoverageEpoch: 1})
	require.NoError(t, takeover.Reopen(f.ctx, decision)) // Caller loses this reply.
	require.NoError(t, f.Reopen(f.ctx, decision))
	receipt, err := receiptAt(f.db, seal.Body.Binding, string(h.OpDecision))
	require.NoError(t, err)
	digest, err := identity.Digest(decision)
	require.NoError(t, err)
	require.Equal(t, digest[:], receipt.Digest)
	var gate dispatchGate
	require.NoError(t, f.db.Take(&gate).Error)
	require.Equal(t, b.GateSequence+1, gate.Sequence)
}

// A boot that was retired is refused on a fresh request. Only the exact replay of
// a receipt it already holds is judged after the retirement.
func TestRetiredBootIsRefusedOnAFreshRequest(t *testing.T) {
	f := newDispatchFixture(t)
	b := f.request.Body.Binding
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := identity.Certifier{Issuer: "um", Key: key, ClusterIssuer: "cluster", ClusterKey: &key.PublicKey}
	const cd = "command-delivery"
	holder := certifyDispatchBoot(t, issuer, b, cd, cd, "holder", h.OpReserve)
	by := holder.certs[h.OpReserve].Producer
	evidence := &signedDispatchEvidence{issuer: issuer, registered: map[h.Producer]bool{by: true}}
	authority := NewSignedDispatchAuthority(evidence)
	in := signedRequest(t, holder, h.OpReserve, f.request.Body)
	want := DispatchExpected{Workload: cd, Binding: b}
	_, err = authority.Verify(f.ctx, h.OpReserve, in, want, time.Now())
	require.NoError(t, err, "the live boot is trusted")
	evidence.registered[by] = false
	_, err = authority.Verify(f.ctx, h.OpReserve, in, want, time.Now())
	require.ErrorIs(t, err, errControlDeferred, "a retired boot cannot begin anything new")
}
