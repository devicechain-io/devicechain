// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"testing"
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
