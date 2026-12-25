// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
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

func (*signedDispatchEvidence) SettlementCommitted(h.Settlement) {}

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

func (d dispatchScopes) Prepare(_ context.Context, _ controljournal.DispatchTenant, ops ...h.Operation) error {
	for _, op := range ops {
		d.prepared[op] = true
	}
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

func brokerBoot(t *testing.T, f *dispatchFixture, b h.Binding) (*BrokerProofs, dispatchScopes, *auth.Validator, *rsa.PrivateKey) {
	t.Helper()
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := identity.Certifier{Issuer: "um", Key: key, ClusterIssuer: "cluster", ClusterKey: &key.PublicKey}
	const cd = controljournal.CommandDelivery
	boot := certifyDispatchBoot(t, issuer, b, cd, cd, "holder", h.OpReserve, h.OpReserved, h.OpBegin, h.OpAuthorize, h.OpSettle, h.OpStatus)
	d := dispatchScopes{boot, map[h.Operation]bool{}}
	keys := auth.NewValidator(&key.PublicKey)
	p := &BrokerProofs{Live: identity.Live{Client: d, Signer: boot.key, Issuer: func() string { return issuer.Issuer }, Key: keys.CachedKey}}
	f.Authority = NewSignedDispatchAuthority(p)
	return p, d, keys, key
}

func exerciseBrokerProofs(t *testing.T, f *dispatchFixture, r h.ReserveRequest) {
	b := r.Binding
	p, d, keys, key := brokerBoot(t, f, b)
	_, err := p.local(b, h.OpReserve, time.Now())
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
	return &BrokerProofs{Live: identity.Live{Client: dispatchScopes{boot, prepared}, Signer: boot.key, Issuer: func() string { return trusted }, Key: keys.CachedKey}}, boot, &trusted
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
	issuer := identity.ServiceIssuer(svc, func() *auth.Validator { return validator })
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
	require.Empty(t, identity.ServiceIssuer(svc, func() *auth.Validator { return nil })(), "no trusted keys yet")
}

// Hold the exact signed report between publication and the first commit.
type interruptedBrokerOutbox struct {
	BrokerSettlementOutbox
	report h.Envelope[h.Settlement]
}

func (o *interruptedBrokerOutbox) Save(_ context.Context, in h.Envelope[h.Settlement]) error {
	o.report = in
	return context.DeadlineExceeded
}

func TestBrokerSettlementProof(t *testing.T) {
	for _, outcome := range []h.Outcome{h.ConfirmedHandoff, h.DefinitiveNoSend, h.Indeterminate} {
		t.Run(string(outcome), func(t *testing.T) {
			f := newDispatchFixture(t)
			exerciseBrokerSettlement(t, f, f.request.Body, outcome)
		})
	}
}

func exerciseBrokerSettlement(t *testing.T, f *dispatchFixture, request h.ReserveRequest, outcome h.Outcome) {
	t.Helper()
	ctx := f.ctx
	p, scopes, _, _ := brokerBoot(t, f, request.Binding)
	box := &interruptedBrokerOutbox{BrokerSettlementOutbox: BrokerSettlementOutbox{Store: f.DispatchStore}}
	client, err := cmddownlink.NewReservationClient(f.DispatchStore, p, box)
	require.NoError(t, err)
	reserved, err := client.Reserve(ctx, request)
	require.NoError(t, err)
	a := reserved.Attempt()
	wire, evidence := h.Digest{1}, h.Digest{2}
	// Fill the boot's budget with abandoned results from other attempts.
	p.finished = make(map[string]h.Settlement)
	for i := range maxBrokerResults {
		p.finished[strconv.Itoa(i)] = h.Settlement{}
	}
	publishes := 0
	publish := func(time.Time) (h.Outcome, h.Digest, error) {
		publishes++
		r, err := storedAttempt(f.db, request.Binding)
		require.NoError(t, err)
		require.Equal(t, h.Unknown, r.State)
		early, err := p.SignSettlement(ctx, h.Settlement{Attempt: a, SendHash: h.Digest(r.SendHash),
			Outcome: h.ConfirmedHandoff, EvidenceHash: evidence})
		require.NoError(t, err)
		_, err = f.SettleDispatch(ctx, early)
		require.ErrorIs(t, err, errControlDeferred, "publish is still running")
		// "Could not tell" is no more believable than a result while the publish runs.
		unsure, err := p.SignSettlement(ctx, h.Settlement{Attempt: a, SendHash: h.Digest(r.SendHash),
			Outcome: h.Indeterminate, EvidenceHash: evidence})
		require.NoError(t, err)
		_, err = f.SettleDispatch(ctx, unsure)
		require.ErrorIs(t, err, errControlDeferred, "publish is still running, so nothing is indeterminate yet")
		return outcome, evidence, nil
	}
	require.ErrorIs(t, reserved.Send(ctx, wire, publish), context.DeadlineExceeded)
	report := box.report
	require.Equal(t, outcome, report.Body.Outcome)
	require.LessOrEqual(t, len(p.finished), maxBrokerResults)

	// A hold can seal while the answer is pending. Use the fixture's DM
	// authority for the hold only.
	gate := *f.DispatchStore
	gate.Authority = f
	_, err = gate.Seal(ctx, f.seal)
	var pending *DrainPending
	require.ErrorAs(t, err, &pending)
	require.Equal(t, []h.Binding{request.Binding}, pending.Attempts)
	if outcome == h.Indeterminate {
		require.NotContains(t, p.finished, a.WinningNonce)
		require.NoError(t, box.BrokerSettlementOutbox.Save(ctx, report))
		_, err = gate.Seal(ctx, f.seal)
		require.ErrorAs(t, err, &pending)
		return
	}

	require.NoError(t, p.ProveSettlement(ctx, report, h.Unknown))
	require.Error(t, new(BrokerProofs).ProveSettlement(ctx, report, h.Unknown), "restart")
	if outcome == h.DefinitiveNoSend {
		require.NoError(t, p.ProveSettlement(ctx, report, h.InFlight), "a send that never left IN_FLIGHT may be answered NOT_SENT")
	} else {
		require.Error(t, p.ProveSettlement(ctx, report, h.InFlight), "a handoff is only believed once the attempt is UNKNOWN")
	}
	// "Could not tell" never replaces this boot's own definite record.
	unsure := report.Body
	unsure.Outcome = h.Indeterminate
	unsureSigned, err := p.SignSettlement(ctx, unsure)
	require.NoError(t, err)
	_, err = f.SettleDispatch(ctx, unsureSigned)
	require.ErrorIs(t, err, errControlDeferred, "a definite result is held")
	p.SettlementCommitted(unsure)
	require.Contains(t, p.finished, a.WinningNonce, "an indeterminate commit cannot erase the record")
	// Even a freshly signed conflicting answer from this boot cannot take
	// the place of the returned broker evidence.
	bad := report.Body
	bad.EvidenceHash[0]++
	conflict, err := p.SignSettlement(ctx, bad)
	require.NoError(t, err)
	_, err = f.SettleDispatch(ctx, conflict)
	require.ErrorIs(t, err, errControlDeferred)
	for name, change := range map[string]func(*h.Settlement){
		"nonce":    func(s *h.Settlement) { s.Attempt.WinningNonce = uuid.NewString() },
		"send":     func(s *h.Settlement) { s.SendHash[0] ^= 1 },
		"evidence": func(s *h.Settlement) { s.EvidenceHash[0] ^= 1 },
		"boot":     func(s *h.Settlement) { s.Attempt.Holder.BootID = "other" },
		"outcome": func(s *h.Settlement) {
			if s.Outcome == h.ConfirmedHandoff {
				s.Outcome = h.DefinitiveNoSend
			} else {
				s.Outcome = h.ConfirmedHandoff
			}
		},
	} {
		other := report
		change(&other.Body)
		require.True(t, other.Body.Valid(), name)
		other.Certificate.Producer = other.Body.Attempt.Holder
		require.Error(t, p.ProveSettlement(ctx, other, h.Unknown), name)
	}
	// Roll back after proof and discharge, when status signing fails.
	delete(scopes.prepared, h.OpStatus)
	_, err = f.SettleDispatch(ctx, report)
	require.Error(t, err)
	scopes.prepared[h.OpStatus] = true
	require.NoError(t, p.ProveSettlement(ctx, report, h.Unknown))
	require.NoError(t, box.BrokerSettlementOutbox.Save(ctx, report))
	require.NotContains(t, p.finished, a.WinningNonce)
	require.Error(t, p.ProveSettlement(ctx, report, h.Unknown))
	delete(scopes.prepared, h.OpStatus)
	require.Error(t, client.ReplaySettlement(ctx, report), "lost status after commit")
	scopes.prepared[h.OpStatus] = true
	require.NoError(t, client.ReplaySettlement(ctx, report))
	require.Error(t, client.ReplaySettlement(ctx, conflict))
	_, err = gate.Seal(ctx, f.seal)
	require.NoError(t, err)
	require.Error(t, reserved.Send(ctx, wire, publish))
	send, _, err := p.SignBegin(ctx, h.Send{Attempts: []h.Attempt{a}, WireHash: wire})
	require.NoError(t, err)
	_, err = f.BeginSend(ctx, send)
	require.Error(t, err, "committed result cannot reopen the nonce")
	require.Equal(t, 1, publishes)
}

// A proofs wrapper that changes the device after the begin was granted and
// verified, which is when the send right's own checks run.
type changesDeviceAfterBegin struct {
	*BrokerProofs
	f *dispatchFixture
}

func (c changesDeviceAfterBegin) VerifyAuthorization(ctx context.Context, out h.Envelope[h.Authorization], in h.Envelope[h.Send]) error {
	c.f.primaryGeneration++
	return c.BrokerProofs.VerifyAuthorization(ctx, out, in)
}

// A send stopped after begin and before the wire never published, and only this
// boot can say so: its own send path records it as the right closes, so the
// attempt can leave IN_FLIGHT as NOT_SENT instead of waiting for recovery.
func TestBrokerSendStoppedBeforeTheWireSettlesNotSent(t *testing.T) {
	f := newDispatchFixture(t)
	exerciseBrokerStoppedBeforeWire(t, f, f.request.Body)
}

func exerciseBrokerStoppedBeforeWire(t *testing.T, f *dispatchFixture, request h.ReserveRequest) {
	t.Helper()
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	box := &interruptedBrokerOutbox{BrokerSettlementOutbox: BrokerSettlementOutbox{Store: f.DispatchStore}}
	client, err := cmddownlink.NewReservationClient(f.DispatchStore, changesDeviceAfterBegin{p, f}, box)
	require.NoError(t, err)
	reserved, err := client.Reserve(f.ctx, request)
	require.NoError(t, err)
	published := false
	err = reserved.Send(f.ctx, h.Digest{1}, func(time.Time) (h.Outcome, h.Digest, error) {
		published = true
		return h.ConfirmedHandoff, h.Digest{2}, nil
	})
	require.Error(t, err)
	require.False(t, published, "the changed device must not reach the wire")
	report := box.report
	require.Equal(t, h.DefinitiveNoSend, report.Body.Outcome)
	before, err := storedAttempt(f.db, request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.InFlight, before.State, "the right never entered the publisher")
	require.Contains(t, p.finished, report.Body.Attempt.WinningNonce)
	_, err = f.SettleDispatch(f.ctx, report)
	require.NoError(t, err, "this boot's own record answers NOT_SENT")
	after, err := storedAttempt(f.db, request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.NotSent, after.State)
	require.NotContains(t, p.finished, report.Body.Attempt.WinningNonce)
}

// A publish that fails after claiming a handoff confirms nothing: the boot keeps
// no definite record, and the answer it sends is "could not tell".
func TestBrokerPublishErrorKeepsNoDefiniteRecord(t *testing.T) {
	f := newDispatchFixture(t)
	request := f.request.Body
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	box := &interruptedBrokerOutbox{BrokerSettlementOutbox: BrokerSettlementOutbox{Store: f.DispatchStore}}
	client, err := cmddownlink.NewReservationClient(f.DispatchStore, p, box)
	require.NoError(t, err)
	reserved, err := client.Reserve(f.ctx, request)
	require.NoError(t, err)
	nonce := reserved.Attempt().WinningNonce
	err = reserved.Send(f.ctx, h.Digest{1}, func(time.Time) (h.Outcome, h.Digest, error) {
		require.Contains(t, p.running, nonce, "the publish is marked running")
		return h.ConfirmedHandoff, h.Digest{2}, errors.New("broker connection lost")
	})
	require.Error(t, err)
	require.Equal(t, h.Indeterminate, box.report.Body.Outcome)
	require.NotContains(t, p.finished, nonce)
	require.NotContains(t, p.running, nonce, "the mark ends when the publish returns")
	_, err = f.SettleDispatch(f.ctx, box.report)
	require.NoError(t, err, "no definite record and nothing running, so UNKNOWN stands")
}

// Only this site, this holder and an unrejected, valid answer can be proven.
func TestBrokerProveSettlementRefusals(t *testing.T) {
	f := newDispatchFixture(t)
	request := f.request.Body
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	in, err := p.SignReserve(f.ctx, request)
	require.NoError(t, err)
	out, err := f.ReserveDispatch(f.ctx, in)
	require.NoError(t, err)
	a := out.Body.Attempt
	good := h.Settlement{Attempt: a, Outcome: h.DefinitiveNoSend, EvidenceHash: h.Digest{1}}
	env := h.Envelope[h.Settlement]{Body: good, Certificate: h.Certification{Producer: a.Holder}}
	require.NoError(t, p.ProveSettlement(f.ctx, env, h.Reserved), "the control: a cancel before begin stands")
	for name, change := range map[string]func(*h.Envelope[h.Settlement]){
		"another site":       func(e *h.Envelope[h.Settlement]) { e.Body.Attempt.Request.Site = h.SiteHTTPPull },
		"another transport":  func(e *h.Envelope[h.Settlement]) { e.Body.Attempt.Request.Transport = h.HTTPPull },
		"rejected":           func(e *h.Envelope[h.Settlement]) { e.Body.Rejected = true },
		"not a valid answer": func(e *h.Envelope[h.Settlement]) { e.Body.EvidenceHash = h.Digest{} },
		"another holder":     func(e *h.Envelope[h.Settlement]) { e.Certificate.Producer.PodUID = "someone else" },
	} {
		bad := env
		change(&bad)
		require.ErrorIs(t, p.ProveSettlement(f.ctx, bad, h.Reserved), errControlDeferred, name)
	}
}

// Refuses the begin's authorization after the store granted it.
type refusesAuthorization struct{ *BrokerProofs }

func (refusesAuthorization) VerifyAuthorization(context.Context, h.Envelope[h.Authorization], h.Envelope[h.Send]) error {
	return errors.New("authorization does not verify")
}

// Keeps the right BeginSend granted, to prove the store refuses it once settled.
type keepsGrant struct {
	*DispatchStore
	grant h.SendOnce
}

func (k *keepsGrant) BeginSend(ctx context.Context, in h.Envelope[h.Send]) (h.SendOnce, error) {
	g, err := k.DispatchStore.BeginSend(ctx, in)
	k.grant = g
	return g, err
}

// A begin whose authorization the sender refuses leaves the right unused, and
// the sender drops it: its own record answers NOT_SENT, so the attempt does not
// wait for recovery, and once settled the store refuses the right.
func TestBrokerRefusedAuthorizationSettlesNotSent(t *testing.T) {
	f := newDispatchFixture(t)
	exerciseBrokerRefusedAuthorization(t, f, f.request.Body)
}

func exerciseBrokerRefusedAuthorization(t *testing.T, f *dispatchFixture, request h.ReserveRequest) {
	t.Helper()
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	box := &interruptedBrokerOutbox{BrokerSettlementOutbox: BrokerSettlementOutbox{Store: f.DispatchStore}}
	keep := &keepsGrant{DispatchStore: f.DispatchStore}
	client, err := cmddownlink.NewReservationClient(keep, refusesAuthorization{p}, box)
	require.NoError(t, err)
	reserved, err := client.Reserve(f.ctx, request)
	require.NoError(t, err)
	err = reserved.Send(f.ctx, h.Digest{1}, func(time.Time) (h.Outcome, h.Digest, error) {
		t.Fatal("a refused authorization reached the wire")
		return h.Indeterminate, h.Digest{}, nil
	})
	require.Error(t, err)
	require.NotNil(t, keep.grant)
	report := box.report
	require.Equal(t, h.DefinitiveNoSend, report.Body.Outcome)
	_, err = f.SettleDispatch(f.ctx, report)
	require.NoError(t, err, "this boot's own record answers NOT_SENT")
	after, err := storedAttempt(f.db, request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.NotSent, after.State)
	require.ErrorIs(t, keep.grant.Consume(func(time.Time) error { t.Fatal("a settled right reached the wire"); return nil }), errControlDeferred)
}

// A publish that panics leaves nothing known: the running mark is cleared, no
// definite record is kept, and this boot can still answer "could not tell".
func TestBrokerPublishPanicClearsTheRunningMark(t *testing.T) {
	f := newDispatchFixture(t)
	request := f.request.Body
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	box := &interruptedBrokerOutbox{BrokerSettlementOutbox: BrokerSettlementOutbox{Store: f.DispatchStore}}
	client, err := cmddownlink.NewReservationClient(f.DispatchStore, p, box)
	require.NoError(t, err)
	reserved, err := client.Reserve(f.ctx, request)
	require.NoError(t, err)
	a := reserved.Attempt()
	require.Panics(t, func() {
		_ = reserved.Send(f.ctx, h.Digest{1}, func(time.Time) (h.Outcome, h.Digest, error) { panic("broker client") })
	})
	require.NotContains(t, p.running, a.WinningNonce)
	require.NotContains(t, p.finished, a.WinningNonce)
	r, err := storedAttempt(f.db, request.Binding)
	require.NoError(t, err)
	unsure, err := p.SignSettlement(f.ctx, h.Settlement{Attempt: a, SendHash: h.Digest(r.SendHash),
		Outcome: h.Indeterminate, EvidenceHash: h.Digest{2}})
	require.NoError(t, err)
	_, err = f.SettleDispatch(f.ctx, unsure)
	require.NoError(t, err)
}

// renewingScopes answers Local with a cert that has run out until Prepare renews it.
type renewingScopes struct {
	stale, fresh h.Certification
	prepared     map[h.Operation]int
}

func (r *renewingScopes) Prepare(_ context.Context, _ controljournal.DispatchTenant, ops ...h.Operation) error {
	for _, op := range ops {
		r.prepared[op]++
	}
	return nil
}

func (r *renewingScopes) Local(s controljournal.DispatchScope, _ time.Time) (h.Certification, error) {
	if r.prepared[s.Operation] == 0 {
		return r.stale, nil
	}
	return r.fresh, nil
}

// A replay only reads back what an earlier credential did, so it must still be
// answered after that credential ended or its key rotated out of use for new work.
func TestBrokerProofsTrustAReplayAfterTheCredentialEnds(t *testing.T) {
	f := newDispatchFixture(t)
	b := f.request.Body.Binding
	p, _, _ := newBrokerProofsForIssuer(t, f, "um", []h.Operation{h.OpReserve}, h.OpReserve)
	c, err := p.local(b, h.OpReserve, time.Now())
	require.NoError(t, err)
	after := c.ValidUntil.Add(time.Hour)
	_, _, err = p.Trust(f.ctx, b, h.OpReserve, c.Producer, c.IssuerKeyID, false, after)
	require.ErrorIs(t, err, controljournal.ErrOwnerProof, "a new message needs a live credential")
	issuer, key, err := p.Trust(f.ctx, b, h.OpReserve, c.Producer, c.IssuerKeyID, true, after)
	require.NoError(t, err, "a replay does not")
	require.Equal(t, "um", issuer)
	require.NotNil(t, key)
	// An older boot's producer is read back the same way.
	old := c.Producer
	old.BootID = "an earlier boot"
	_, _, err = p.Trust(f.ctx, b, h.OpReserve, old, c.IssuerKeyID, true, after)
	require.NoError(t, err)
	p.Key = func(string) *rsa.PublicKey { return nil }
	_, _, err = p.Trust(f.ctx, b, h.OpReserve, c.Producer, c.IssuerKeyID, true, after)
	require.ErrorIs(t, err, controljournal.ErrOwnerProof, "a key this process no longer trusts")
}

// The settle credential was prepared before the publish. By the time the answer
// is signed it may have run out, so signing renews it first.
func TestBrokerSettlementRenewsANearlyExpiredCredential(t *testing.T) {
	f := newDispatchFixture(t)
	request := f.request.Body
	b := request.Binding
	p, boot, _ := newBrokerProofsForIssuer(t, f, "um", nil, h.OpReserve, h.OpReserved, h.OpBegin, h.OpAuthorize, h.OpSettle, h.OpStatus)
	f.Authority = NewSignedDispatchAuthority(p)
	in, err := p.SignReserve(f.ctx, request)
	require.NoError(t, err)
	out, err := f.ReserveDispatch(f.ctx, in)
	require.NoError(t, err)
	settlement := h.Settlement{Attempt: out.Body.Attempt, Outcome: h.DefinitiveNoSend, EvidenceHash: h.Digest{1}}

	fresh := boot.certs[h.OpSettle]
	stale := fresh
	stale.ValidUntil = time.Now().Add(time.Second) // inside the clock-skew margin
	_, err = p.local(b, h.OpSettle, time.Now())
	require.NoError(t, err)
	r := &renewingScopes{stale: stale, fresh: fresh, prepared: map[h.Operation]int{}}
	p.Client = r
	_, err = p.local(b, h.OpSettle, time.Now())
	require.ErrorIs(t, err, controljournal.ErrOwnerProof, "the credential in hand has run out")
	_, err = p.SignSettlement(f.ctx, settlement)
	require.NoError(t, err)
	require.Equal(t, 1, r.prepared[h.OpSettle], "the credential was renewed before signing")

	// A credential that is still good is used as it is.
	r2 := &renewingScopes{stale: fresh, fresh: fresh, prepared: map[h.Operation]int{}}
	p.Client = r2
	_, err = p.SignSettlement(f.ctx, settlement)
	require.NoError(t, err)
	require.Zero(t, r2.prepared[h.OpSettle])
}
