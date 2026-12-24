// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

type fixture struct {
	issuer  Certifier
	cluster *rsa.PrivateKey
	now     time.Time
	binding h.Binding
	ctx     context.Context
}

func setup(t *testing.T) fixture {
	t.Helper()
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	cluster, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	return fixture{
		issuer:  Certifier{"um", key, "cluster", &cluster.PublicKey},
		cluster: cluster,
		now:     time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		binding: h.Binding{
			Activation:     control.PolicyStamp{Tenant: "acme", Epoch: 7, Revision: 12},
			Incarnation:    31,
			DMErasureEpoch: 41,
			CDErasureEpoch: 82,
			PlacementGroup: 2,
			PlacementEpoch: 9,
			GateSequence:   3,
			RequestID:      "66de1d64-1640-4000-8800-55efeada196c",
		},
		ctx: core.WithTenant(t.Context(), "acme"),
	}
}

func (f fixture) grant(t *testing.T, from, to string, op h.Operation) (Grant, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return Grant{
		Namespace:      "instance",
		ServiceAccount: "dc-" + from,
		AccountUID:     "sa-" + from,
		PodName:        from + "-1",
		Producer:       h.Producer{Workload: from, Release: "v2", PodUID: from + "-uid", BootID: "boot", KeyID: BootKeyID(pub)},
		PublicKey:      pub,
		Tenant:         "acme",
		Incarnation:    31,
		Lifecycle:      TenantActive,
		Operation:      op,
		Audience:       to,
		ValidUntil:     f.now.Add(time.Minute),
	}, key
}

func (f fixture) projection(t *testing.T, g Grant, audiences ...string) string {
	t.Helper()
	if len(audiences) == 0 {
		audiences = []string{WorkloadAudience}
	}
	claims := jwt.MapClaims{
		"iss": "cluster",
		"aud": audiences,
		"sub": "system:serviceaccount:" + g.Namespace + ":" + g.ServiceAccount,
		"iat": f.now.Unix(),
		"exp": f.now.Add(2 * time.Minute).Unix(),
		"kubernetes.io": map[string]any{
			"namespace":      g.Namespace,
			"serviceaccount": map[string]string{"name": g.ServiceAccount, "uid": g.AccountUID},
			"pod":            map[string]string{"name": g.PodName, "uid": g.Producer.PodUID},
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(f.cluster)
	require.NoError(t, err)
	return token
}

func (f fixture) certify(t *testing.T, g Grant) (h.Certification, Expected) {
	t.Helper()
	c, err := f.issuer.Certify(f.projection(t, g), g, f.now)
	require.NoError(t, err)
	return c, Expected{
		Issuer: "um", Key: &f.issuer.Key.PublicKey, Producer: g.Producer, Audience: g.Audience, Binding: f.binding,
	}
}

func (f fixture) service(t *testing.T, name string, authority auth.Authority) (context.Context, string) {
	t.Helper()
	mint := auth.NewIssuer(f.issuer.Key, "um", 0, 0)
	token, err := mint.IssueService(name, []string{string(authority)}, "id")
	require.NoError(t, err)
	claims, err := auth.NewValidator(&f.issuer.Key.PublicKey).ValidateService(token.Token)
	require.NoError(t, err)
	return auth.WithClaims(f.ctx, claims), token.Token
}

func TestOldMintCannotCertifyOrCoordinate(t *testing.T) {
	f := setup(t)
	ctx, token := f.service(t, cd, auth.DeviceRead)
	require.NoError(t, auth.Authorize(ctx, auth.DeviceRead))
	require.Error(t, auth.Authorize(ctx, auth.CommandClaim))
	require.Equal(t, auth.CeilingOver, auth.CheckServiceCeiling(cd, []string{string(auth.CommandClaim)}).Verdict)
	for _, name := range []string{lwm, spark, lpwan, pull} {
		require.Equal(t, auth.CeilingWithin, auth.CheckServiceCeiling(name, []string{string(auth.CommandClaim)}).Verdict)
	}

	g, _ := f.grant(t, cd, dm, h.OpDrained)
	_, err := f.issuer.Certify(token, g, f.now)
	require.ErrorIs(t, err, ErrWorkload)
	_, want := f.certify(t, g)
	_, err = Verify(ctx, h.Envelope[h.Drained]{}, want, f.now, nil)
	require.ErrorIs(t, err, ErrCertificate)

	t.Setenv("DC_POD_UID", "writer")
	spoof, _ := f.service(t, auth.ReadinessCaller, auth.TenantRead)
	_, err = controljournal.AuthorizeReadinessEvidence(spoof, dm)
	require.ErrorIs(t, err, auth.ErrForbidden)
	mint := auth.NewIssuer(f.issuer.Key, "um", 0, 0)
	local, err := mint.IssueReadinessEvidence("acme", dm, "writer", "local")
	require.NoError(t, err)
	claims, err := auth.NewValidator(&f.issuer.Key.PublicKey).ValidateService(local.Token)
	require.NoError(t, err)
	_, err = controljournal.AuthorizeReadinessEvidence(auth.WithClaims(f.ctx, claims), dm)
	require.NoError(t, err)
	_, err = f.issuer.Certify(local.Token, g, f.now)
	require.ErrorIs(t, err, ErrWorkload)
	require.False(t, controljournal.ReadinessProbe("acme").CanEnforce)
}

func TestWorkloadBinding(t *testing.T) {
	f := setup(t)
	g, _ := f.grant(t, dm, cd, h.OpSeal)
	token := f.projection(t, g)
	for name, mutate := range map[string]func(*Grant){
		"pod":         func(g *Grant) { g.Producer.PodUID += "-replaced" },
		"account":     func(g *Grant) { g.AccountUID += "-replaced" },
		"namespace":   func(g *Grant) { g.Namespace = "other" },
		"lifecycle":   func(g *Grant) { g.Lifecycle = "" },
		"boot key":    func(g *Grant) { g.Producer.KeyID = "other" },
		"release":     func(g *Grant) { g.Producer.Release = "" },
		"expired":     func(g *Grant) { g.ValidUntil = f.now },
		"wrong owner": func(g *Grant) { g.Operation, g.Audience = h.OpDrained, dm },
		"unknown":     func(g *Grant) { g.Operation = "ACTIVATION_RELEASE" },
		"audience":    func(g *Grant) { g.Audience = dm },
	} {
		t.Run(name, func(t *testing.T) {
			changed := g
			mutate(&changed)
			_, err := f.issuer.Certify(token, changed, f.now)
			require.ErrorIs(t, err, ErrWorkload)
		})
	}
	for _, bad := range []string{"", f.projection(t, g, "other"), f.projection(t, g, WorkloadAudience, "other")} {
		_, err := f.issuer.Certify(bad, g, f.now)
		require.ErrorIs(t, err, ErrWorkload)
	}
	g.ValidUntil = f.now.Add(time.Hour)
	c, err := f.issuer.Certify(token, g, f.now)
	require.NoError(t, err)
	require.Equal(t, f.now.Add(2*time.Minute), c.ValidUntil)
	_, err = f.issuer.Certify(token, g, c.ValidUntil)
	require.ErrorIs(t, err, ErrWorkload)
	f.issuer.ClusterKey = &f.issuer.Key.PublicKey
	_, err = f.issuer.Certify(token, g, f.now)
	require.ErrorIs(t, err, ErrWorkload)
}

func TestDispatchClient(t *testing.T) {
	f := setup(t)
	g, _ := f.grant(t, cd, cd, h.OpReserve)
	lookup := func(string) *rsa.PublicKey { return &f.issuer.Key.PublicKey }
	require.Nil(t, NewDispatchClient(&controljournal.OwnerProcess{}, func() string { return "um" }, lookup))
	synctest.Test(t, func(t *testing.T) {
		b := controljournal.OwnerBoot{Area: cd, PodUID: g.Producer.PodUID, Release: g.Producer.Release, KeyID: g.Producer.BootID}
		s := controljournal.DispatchScope{Tenant: g.Tenant, Incarnation: g.Incarnation, Operation: g.Operation, Audience: g.Audience}
		g.ValidUntil = time.Now().UTC().Add(time.Minute)
		issue := func() h.Certification {
			c, err := f.issuer.CertifyReviewed(g, time.Now(), g.ValidUntil)
			require.NoError(t, err)
			return c
		}
		c := issue()
		d := &DispatchClient{issuer: func() string { return f.issuer.Issuer }, key: lookup, scopes: make(map[controljournal.DispatchScope]*dispatchEntry),
			boot: func(time.Time) (controljournal.OwnerBoot, ed25519.PublicKey, error) { return b, g.PublicKey, nil }}
		var calls atomic.Int32
		release := make(chan struct{})
		d.fetch = func(context.Context, controljournal.DispatchScope, h.Producer) (h.Certification, error) {
			switch calls.Add(1) {
			case 1:
				return h.Certification{}, errors.New("unreachable")
			case 2:
				return h.Certification{}, controljournal.ErrOwnerProof
			case 3:
				<-release
			}
			return c, nil
		}
		for range 2 {
			require.Error(t, d.Prepare(t.Context(), s))
		}
		done := make(chan error, 8)
		for range cap(done) {
			go func() { done <- d.Prepare(t.Context(), s) }()
		}
		synctest.Wait()
		_, err := d.Local(s, time.Now())
		require.Error(t, err)
		close(release)
		for range cap(done) {
			require.NoError(t, <-done)
		}
		require.EqualValues(t, 3, calls.Load())
		got, err := d.Local(s, time.Now())
		require.NoError(t, err)
		require.Equal(t, c, got)
		_, err = d.Local(s, c.ValidUntil.Add(-time.Second))
		require.Error(t, err)
		for name, change := range map[string]func(*h.Certification){
			"issuer":    func(x *h.Certification) { x.Issuer = "other" },
			"tenant":    func(x *h.Certification) { x.Tenant = "other" },
			"audience":  func(x *h.Certification) { x.Audience = dm },
			"producer":  func(x *h.Certification) { x.Producer.PodUID = "different" },
			"operation": func(x *h.Certification) { x.Operation = h.OpReserved },
		} {
			wrong := c
			change(&wrong)
			require.Error(t, VerifyDispatch(c, wrong, lookup(""), time.Now()), name)
		}
		next := s
		next.Incarnation++
		require.Error(t, d.Prepare(t.Context(), next), "replayed answer")
		_, err = d.Local(s, time.Now())
		require.Error(t, err)
		g.Incarnation++
		c = issue()
		require.NoError(t, d.Prepare(t.Context(), next))
		b.KeyID = "new process"
		_, err = d.Local(next, time.Now())
		require.Error(t, err)
		b.KeyID = g.Producer.BootID
		for j := range maxDispatchScopes - 1 {
			k := next
			k.Tenant = strconv.Itoa(j)
			d.scopes[k] = &dispatchEntry{ready: make(chan struct{})}
		}
		s.Tenant = "overflow"
		// Full, and every other entry is being fetched: nothing may be evicted.
		d.scopes[next].ready = make(chan struct{})
		require.Error(t, d.Prepare(t.Context(), s), "full")
		require.EqualValues(t, 5, calls.Load())
		require.Len(t, d.scopes, maxDispatchScopes)
		// Full of in-flight entries plus one idle one: the idle one makes room.
		d.scopes[next].ready = nil
		require.Error(t, d.Prepare(t.Context(), s), "the fetched answer is for another tenant")
		require.EqualValues(t, 6, calls.Load(), "the new scope was fetched")
		require.NotContains(t, d.scopes, next)
		require.Len(t, d.scopes, maxDispatchScopes-1)
	})
}

// A full table drops the idle entry used longest ago, not the newest, and never
// one being fetched, so the 43rd active tenant is served instead of refused.
func TestDispatchClientEvictsTheOldestIdleScope(t *testing.T) {
	d := &DispatchClient{scopes: make(map[controljournal.DispatchScope]*dispatchEntry)}
	scope := func(i int) controljournal.DispatchScope { return controljournal.DispatchScope{Tenant: strconv.Itoa(i)} }
	for i := range maxDispatchScopes {
		d.seq++
		d.scopes[scope(i)] = &dispatchEntry{used: d.seq}
	}
	d.scopes[scope(0)].used = d.seq + 1 // recently used: no longer the oldest
	d.scopes[scope(1)].ready = make(chan struct{})
	d.scopes[scope(1)].used = 0 // oldest of all, but being fetched
	require.True(t, d.evictOldestIdle())
	require.NotContains(t, d.scopes, scope(2))
	require.Contains(t, d.scopes, scope(0))
	require.Contains(t, d.scopes, scope(1))
	for _, e := range d.scopes {
		e.ready = make(chan struct{})
	}
	require.False(t, d.evictOldestIdle())
	require.Len(t, d.scopes, maxDispatchScopes-1)
}

// The issuer is read when it is needed: unknown means refuse, and a later answer is used.
func TestDispatchClientPrepareNeedsAKnownIssuer(t *testing.T) {
	var name string
	d := &DispatchClient{issuer: func() string { return name }, scopes: make(map[controljournal.DispatchScope]*dispatchEntry),
		boot: func(time.Time) (controljournal.OwnerBoot, ed25519.PublicKey, error) {
			return controljournal.OwnerBoot{Area: cd}, make(ed25519.PublicKey, ed25519.PublicKeySize), nil
		},
		fetch: func(context.Context, controljournal.DispatchScope, h.Producer) (h.Certification, error) {
			t.Fatal("fetched without a known issuer")
			return h.Certification{}, nil
		}}
	require.ErrorIs(t, d.Prepare(t.Context(), controljournal.DispatchScope{Tenant: "t"}), controljournal.ErrOwnerProof)
}
