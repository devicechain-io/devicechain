// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/controljournal"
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

func (e *signedDispatchEvidence) SigningKey(_ context.Context, _ h.Binding, op h.Operation, to h.Producer, _ time.Time) (h.Certification, crypto.Signer, error) {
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

// Only Prepare can go to the network. Each scope must be ready on entry.
type dispatchScopes struct {
	dispatchBoot
	prepared map[h.Operation]bool
}

func (d dispatchScopes) Prepare(_ context.Context, s controljournal.DispatchScope) error {
	if d.prepared[s.Operation] {
		panic("credential preparation repeated inside store")
	}
	d.prepared[s.Operation] = true
	return nil
}

func (d dispatchScopes) Local(s controljournal.DispatchScope, _ time.Time) (h.Certification, error) {
	if !d.prepared[s.Operation] {
		return h.Certification{}, controljournal.ErrOwnerProof
	}
	return d.certs[s.Operation], nil
}

func TestBrokerProofs(t *testing.T) {
	f := newDispatchFixture(t)
	exerciseBrokerProofs(t, f, f.request.Body)
}

func exerciseBrokerProofs(t *testing.T, f *dispatchFixture, r h.ReserveRequest) {
	b := r.Binding
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := identity.Certifier{Issuer: "um", Key: key, ClusterIssuer: "cluster", ClusterKey: &key.PublicKey}
	const cd = controljournal.CommandDelivery
	boot := certifyDispatchBoot(t, issuer, b, cd, cd, "holder", h.OpReserve, h.OpReserved, h.OpBegin, h.OpAuthorize, h.OpSettle, h.OpStatus)
	d := dispatchScopes{boot, map[h.Operation]bool{}}
	keys := auth.NewValidator(&key.PublicKey)
	p := &BrokerProofs{client: d, signer: boot.key, issuer: func() string { return issuer.Issuer }, key: keys.CachedKey}
	f.Authority = NewSignedDispatchAuthority(p)
	_, err = p.local(b, h.OpReserve, time.Now())
	require.Error(t, err)
	for _, site := range []h.Site{h.SiteHTTPPull, h.SiteLPWAN, h.SiteLwM2MLive, h.SiteSparkplugLive, h.SiteSparkplugWake, h.SiteLwM2MWake} {
		other := r
		other.Site = site
		_, err = p.SignReserve(f.ctx, other)
		require.Error(t, err)
	}
	require.Empty(t, d.prepared, "excluded site requested credentials")
	in, err := p.SignReserve(f.ctx, r)
	require.NoError(t, err)
	require.Len(t, d.prepared, 6)
	clear(d.prepared)
	_, err = f.ReserveDispatch(f.ctx, in)
	require.Error(t, err)
	require.Empty(t, d.prepared)
	in, err = p.SignReserve(f.ctx, r)
	require.NoError(t, err)
	_, err = p.local(b, h.OpReserve, in.Certificate.ValidUntil)
	require.Error(t, err)
	next := b
	next.Incarnation++
	_, err = p.local(next, h.OpReserve, time.Now())
	require.Error(t, err)
	keys.SetKeys(map[string]*rsa.PublicKey{"unrelated": &key.PublicKey})
	_, err = p.local(b, h.OpReserve, time.Now())
	require.Error(t, err)
	_, err = f.ReserveDispatch(f.ctx, in)
	require.Error(t, err)
	keys.SetKeys(map[string]*rsa.PublicKey{in.Certificate.IssuerKeyID: &key.PublicKey})
	out, err := f.ReserveDispatch(f.ctx, in)
	require.NoError(t, err)
	require.NoError(t, p.VerifyReservation(f.ctx, out, in))
	require.Error(t, p.ProveReconciliation(f.ctx, h.Envelope[h.Reconciliation]{}, h.Send{}, h.Digest{}, h.Unknown))
	attempt := out.Body.Attempt
	send, _, err := p.SignBegin(f.ctx, h.Send{Attempts: []h.Attempt{attempt}, WireHash: h.Digest{1}})
	require.NoError(t, err)
	right, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	require.NoError(t, p.VerifyAuthorization(f.ctx, right.Authorization(), send))
	report := h.Settlement{Attempt: attempt, Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}, SendHash: right.Authorization().Body.SendHash}
	require.Error(t, p.ProveSettlement(f.ctx, h.Envelope[h.Settlement]{Body: report, Certificate: in.Certificate}, h.Unknown))
	f.primaryGeneration++
	require.Error(t, right.Consume(func(time.Time) error { t.Fatal("changed generation reached wire"); return nil }))
}

// newBrokerProofsForIssuer certifies ops. Those in ready are already prepared.
func newBrokerProofsForIssuer(t *testing.T, f *dispatchFixture, name string, ready []h.Operation, ops ...h.Operation) (*BrokerProofs, dispatchBoot, *string) {
	t.Helper()
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := identity.Certifier{Issuer: name, Key: key, ClusterIssuer: "cluster", ClusterKey: &key.PublicKey}
	const cd = controljournal.CommandDelivery
	boot := certifyDispatchBoot(t, issuer, f.request.Body.Binding, cd, cd, "holder", ops...)
	prepared := map[h.Operation]bool{}
	for _, op := range ready {
		prepared[op] = true
	}
	trusted := name
	keys := auth.NewValidator(&key.PublicKey)
	return &BrokerProofs{client: dispatchScopes{boot, prepared}, signer: boot.key, issuer: func() string { return trusted }, key: keys.CachedKey}, boot, &trusted
}

// With auth.issuerUrl set, user-management signs with that URL, not the instance
// default. The trusted name is what the server itself signs with, so a
// certificate naming any other issuer is refused, and so is not knowing the name.
func TestBrokerProofsFollowTheServersIssuerName(t *testing.T) {
	f := newDispatchFixture(t)
	b := f.request.Body.Binding
	const url = "https://um.example/api/user-management"
	p, boot, trusted := newBrokerProofsForIssuer(t, f, url, []h.Operation{h.OpReserve}, h.OpReserve)
	c, err := p.local(b, h.OpReserve, time.Now())
	require.NoError(t, err, "an OAuth instance's issuer URL is accepted")
	by := c.Producer
	issuer, _, err := p.Trust(f.ctx, b, h.OpReserve, by, c.IssuerKeyID, false, time.Now())
	require.NoError(t, err)
	require.Equal(t, url, issuer)
	_, _, err = p.SigningKey(f.ctx, b, h.OpReserve, by, time.Now())
	require.NoError(t, err)

	for _, other := range []string{"", "dc-user-management:instance"} {
		*trusted = other
		_, err = p.local(b, h.OpReserve, time.Now())
		require.ErrorIs(t, err, controljournal.ErrOwnerProof, "trusted issuer %q", other)
		issuer, _, err = p.Trust(f.ctx, b, h.OpReserve, by, c.IssuerKeyID, true, time.Now())
		if other == "" {
			require.ErrorIs(t, err, controljournal.ErrOwnerProof, "a replay with no trusted issuer")
		} else {
			require.NotEqual(t, c.Issuer, issuer, "the certificate's own claim is never what is trusted")
		}
		_, _, err = p.SigningKey(f.ctx, b, h.OpReserve, by, time.Now())
		require.ErrorIs(t, err, controljournal.ErrOwnerProof)
	}
	require.NotEmpty(t, boot.certs)
}

// Trust and SigningKey refuse what they were not issued for.
func TestBrokerProofsRefuseAnotherProducerOperationAndKey(t *testing.T) {
	f := newDispatchFixture(t)
	b := f.request.Body.Binding
	p, _, _ := newBrokerProofsForIssuer(t, f, "um", []h.Operation{h.OpReserve}, h.OpReserve)
	c, err := p.local(b, h.OpReserve, time.Now())
	require.NoError(t, err)
	_, _, err = p.Trust(f.ctx, b, h.OpReserve, c.Producer, c.IssuerKeyID, false, time.Now())
	require.NoError(t, err)
	other := c.Producer
	other.PodUID = "another pod"
	for name, call := range map[string]func() error{
		"another producer": func() error {
			_, _, err := p.Trust(f.ctx, b, h.OpReserve, other, c.IssuerKeyID, false, time.Now())
			return err
		},
		"another operation": func() error {
			_, _, err := p.Trust(f.ctx, b, h.OpSettle, c.Producer, c.IssuerKeyID, false, time.Now())
			return err
		},
		"an unknown key": func() error {
			_, _, err := p.Trust(f.ctx, b, h.OpReserve, c.Producer, "unknown", false, time.Now())
			return err
		},
		"no key": func() error {
			_, _, err := p.Trust(f.ctx, b, h.OpReserve, c.Producer, "", true, time.Now())
			return err
		},
		"a non-CD workload": func() error {
			w := c.Producer
			w.Workload = "device-management"
			_, _, err := p.Trust(f.ctx, b, h.OpReserve, w, c.IssuerKeyID, true, time.Now())
			return err
		},
		"signing for another": func() error { _, _, err := p.SigningKey(f.ctx, b, h.OpReserve, other, time.Now()); return err },
		"signing, no scope":   func() error { _, _, err := p.SigningKey(f.ctx, b, h.OpSettle, c.Producer, time.Now()); return err },
		"after the cert ends": func() error { _, _, err := p.SigningKey(f.ctx, b, h.OpReserve, c.Producer, c.ValidUntil); return err },
	} {
		require.ErrorIs(t, call(), controljournal.ErrOwnerProof, name)
	}
}

type fakeServiceTokens struct{ token string }

func (f *fakeServiceTokens) CachedToken() string        { return f.token }
func (f *fakeServiceTokens) Warm(context.Context) error { return nil }

// The expected issuer is the issuer of command-delivery's own current service
// token, verified against the trusted keys: a caller's older token naming the
// previous issuer cannot move it, it moves once when the service token renews,
// and an unusable or unverifiable token means empty, which every check refuses.
func TestServiceIssuerFollowsTheOwnServiceToken(t *testing.T) {
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	other, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	validator := auth.NewValidator(&key.PublicKey)
	mint := func(k *rsa.PrivateKey, issuer, jti string) string {
		tok, err := auth.NewIssuer(k, issuer, time.Minute, time.Hour).IssueService("command-delivery", []string{"tenant:read"}, jti)
		require.NoError(t, err)
		return tok.Token
	}
	const old, current = "dc-user-management:instance", "https://um.example/api/user-management"
	svc := &fakeServiceTokens{}
	issuer := serviceIssuer(svc, func() *auth.Validator { return validator })
	require.Empty(t, issuer(), "no service token yet: unknown")

	svc.token = mint(key, old, "j1")
	require.Equal(t, old, issuer())
	// A user's still-valid token with another issuer is checked by the same
	// validator, and changes nothing.
	caller, err := auth.NewIssuer(key, current, time.Minute, time.Hour).IssueAccess("tenant-a", "alice", nil, nil, "j2")
	require.NoError(t, err)
	_, err = validator.Validate(caller.Token)
	require.NoError(t, err)
	require.Equal(t, old, issuer(), "a caller's token does not move the expected issuer")

	svc.token = mint(key, current, "j3")
	require.Equal(t, current, issuer(), "the service token renewed under the new issuer")
	older, err := auth.NewIssuer(key, old, time.Minute, time.Hour).IssueAccess("tenant-a", "bob", nil, nil, "j4")
	require.NoError(t, err)
	_, err = validator.Validate(older.Token)
	require.NoError(t, err)
	require.Equal(t, current, issuer(), "and an old token does not move it back")

	svc.token = mint(other, "https://evil.example", "j5")
	require.Empty(t, issuer(), "a token the trusted keys did not sign names nothing")
	svc.token = "not a token"
	require.Empty(t, issuer())
	require.Empty(t, serviceIssuer(svc, func() *auth.Validator { return nil })(), "no trusted keys yet")
}
