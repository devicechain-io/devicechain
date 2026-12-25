// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	dispatchidentity "github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type dispatchFixture struct {
	signer  *ActivationSigner
	manager *Manager
	cluster *rsa.PrivateKey
	ctx     context.Context
	now     time.Time
	boot    controljournal.OwnerBoot
	scope   DispatchScope
}

func dispatchSetup(t *testing.T) dispatchFixture {
	t.Helper()
	return dispatchOn(t, keysTestDB(t))
}

func dispatchOn(t *testing.T, db *gorm.DB) dispatchFixture {
	t.Helper()
	manager, store := keysTestManager(t, db, rootKeyConfig(t))
	s := mintedSigner(t, &rdb.RdbManager{Database: db}, store)
	sys := registry(t.Context(), s)
	var tier iam.TenantTier
	require.NoError(t, sys.First(&tier).Error)
	tenant := iam.Tenant{Token: "acme", Enabled: true, PurgeState: iam.PurgeActive, TierID: tier.ID}
	require.NoError(t, sys.Create(&tenant).Error)
	signing, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	manager.issuerName = "um"
	manager.activeKey = signing
	cluster, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	return dispatchFixture{
		signer: s, manager: manager,
		cluster: cluster, ctx: core.WithTenant(t.Context(), tenant.Token), now: now,
		scope: DispatchScope{Tenant: tenant.Token, Incarnation: tenant.ID, Operation: handoff.OpReserve, Audience: controljournal.CommandDelivery},
		boot: controljournal.OwnerBoot{Instance: "instance", Namespace: "instance", ServiceAccount: "dispatch", AccountUID: "sa-uid",
			PodName: "cd-0", PodUID: "pod-uid", Area: controljournal.CommandDelivery, Release: "v2", ImageDigest: "sha256:cd",
			ContainerID: "container", StartedAt: now.Add(-time.Minute)},
	}
}

func (f dispatchFixture) registered(t *testing.T, boot controljournal.OwnerBoot) (DispatchGrant, DispatchCredentialRequest, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	boot.KeyID = controljournal.ActivationKeyID(public)
	body, err := controljournal.EndorseOwner(boot, public, f.now, f.now.Add(time.Minute))
	require.NoError(t, err)
	endorsement, err := f.signer.Sign(f.ctx, controljournal.PurposeKeyEndorsement, body)
	require.NoError(t, err)
	grant := DispatchGrant{DispatchScope: f.scope, Boot: boot, ProcessStartedAt: boot.StartedAt.Add(time.Millisecond),
		Endorsement: endorsement, ValidUntil: f.now.Add(45 * time.Second)}
	req := DispatchCredentialRequest{DispatchScope: f.scope, ProcessStartedAt: grant.ProcessStartedAt,
		Producer: handoff.Producer{Workload: boot.Area, Release: boot.Release, PodUID: boot.PodUID, BootID: boot.KeyID,
			KeyID: dispatchidentity.BootKeyID(public)}}
	return grant, req, private
}

func (f dispatchFixture) projection(t *testing.T, boot controljournal.OwnerBoot) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss": "cluster", "aud": []string{dispatchidentity.WorkloadAudience},
		"sub": "system:serviceaccount:" + boot.Namespace + ":" + boot.ServiceAccount,
		"iat": f.now.Unix(), "exp": f.now.Add(controljournal.OwnerLifetime).Unix(),
		"kubernetes.io": map[string]any{
			"namespace":      boot.Namespace,
			"serviceaccount": map[string]string{"name": boot.ServiceAccount, "uid": boot.AccountUID},
			"pod":            map[string]string{"name": boot.PodName, "uid": boot.PodUID},
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(f.cluster)
	require.NoError(t, err)
	return token
}

func (f dispatchFixture) issue(projection string, req DispatchCredentialRequest, grant DispatchGrant) (handoff.Certification, error) {
	return f.manager.IssueDispatchCredential(f.ctx, "cluster", &f.cluster.PublicKey, projection, req, grant)
}

func TestDispatchCredentialScope(t *testing.T) {
	f := dispatchSetup(t)
	grant, req, _ := f.registered(t, f.boot)
	projection := f.projection(t, f.boot)
	c, err := f.issue(projection, req, grant)
	require.NoError(t, err)
	require.Equal(t, req.Producer, c.Producer)
	require.Equal(t, req.Tenant, c.Tenant)
	require.Equal(t, req.Incarnation, c.Incarnation)
	require.Equal(t, req.Audience, c.Audience)
	require.Equal(t, req.Operation, c.Operation)
	require.Equal(t, grant.ValidUntil, c.ValidUntil)

	for name, change := range map[string]func(*DispatchCredentialRequest){
		"WrongTenant":       func(r *DispatchCredentialRequest) { r.Tenant = "other" },
		"WrongIncarnation":  func(r *DispatchCredentialRequest) { r.Incarnation++ },
		"WrongAudience":     func(r *DispatchCredentialRequest) { r.Audience = controljournal.DeviceManagement },
		"WrongOperation":    func(r *DispatchCredentialRequest) { r.Operation = handoff.OpBegin },
		"WrongProcessStart": func(r *DispatchCredentialRequest) { r.ProcessStartedAt = r.ProcessStartedAt.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := req
			change(&bad)
			c, err := f.issue(projection, bad, grant)
			require.ErrorIs(t, err, dispatchidentity.ErrWorkload)
			require.Zero(t, c)
		})
	}
	t.Run("WrongServiceAccount", func(t *testing.T) {
		wrong := f.boot
		wrong.ServiceAccount, wrong.AccountUID = "other-dispatch", "other-uid"
		_, err := f.issue(f.projection(t, wrong), req, grant)
		require.ErrorIs(t, err, dispatchidentity.ErrWorkload)
	})
	t.Run("ExpiredGrant", func(t *testing.T) {
		expired := grant
		expired.ValidUntil = f.now.Add(-time.Second)
		_, err := f.issue(projection, req, expired)
		require.ErrorIs(t, err, dispatchidentity.ErrWorkload)
	})
	t.Run("TenantPurging", func(t *testing.T) {
		sys := registry(t.Context(), f.signer)
		require.NoError(t, sys.Model(&iam.Tenant{}).Where("id = ?", req.Incarnation).Update("purge_state", iam.PurgePurging).Error)
		_, err := f.issue(projection, req, grant)
		require.ErrorIs(t, err, dispatchidentity.ErrWorkload)
	})
}

func TestDispatchCredentialRestartAndExpiry(t *testing.T) {
	f := dispatchSetup(t)
	grant, req, key := f.registered(t, f.boot)
	projection := f.projection(t, f.boot)
	c, err := f.issue(projection, req, grant)
	require.NoError(t, err)
	binding := handoff.Binding{Activation: control.PolicyStamp{Tenant: c.Tenant, Epoch: 1, Revision: 1}, Incarnation: c.Incarnation,
		GateSequence: 1, RequestID: "66de1d64-1640-4000-8800-55efeada196c"}
	body := handoff.ReserveRequest{Binding: binding, CommandToken: "command", Transport: handoff.MQTT, Site: handoff.SiteMQTT}
	want := dispatchidentity.Expected{Issuer: c.Issuer, Key: &f.manager.activeKey.PublicKey, Producer: req.Producer, Audience: c.Audience, Binding: binding}
	envelope, err := dispatchidentity.Sign(key, c, body, c.IssuedAt, c.ValidUntil)
	require.NoError(t, err)
	_, err = dispatchidentity.Verify(f.ctx, envelope, want, c.IssuedAt, nil)
	require.NoError(t, err)
	t.Run("Expired", func(t *testing.T) {
		_, err := dispatchidentity.Verify(f.ctx, envelope, want, c.ValidUntil, nil)
		require.ErrorIs(t, err, dispatchidentity.ErrEnvelope)
	})
	t.Run("Restart", func(t *testing.T) {
		boot := f.boot
		boot.ContainerID = "replacement-container"
		boot.StartedAt = boot.StartedAt.Add(time.Second)
		nextGrant, nextReq, nextKey := f.registered(t, boot)
		oldProducer := nextReq
		oldProducer.Producer = req.Producer
		_, err := f.issue(projection, oldProducer, nextGrant)
		require.ErrorIs(t, err, dispatchidentity.ErrWorkload)
		next, err := f.issue(projection, nextReq, nextGrant)
		require.NoError(t, err)
		want.Producer = nextReq.Producer
		_, err = dispatchidentity.Verify(f.ctx, envelope, want, next.IssuedAt, nil)
		require.ErrorIs(t, err, dispatchidentity.ErrBinding)
		nextEnvelope, err := dispatchidentity.Sign(nextKey, next, body, next.IssuedAt, next.ValidUntil)
		require.NoError(t, err)
		_, err = dispatchidentity.Verify(f.ctx, nextEnvelope, want, next.IssuedAt, nil)
		require.NoError(t, err)
	})
}

func TestDispatchCredentialRedactsPrivateKey(t *testing.T) {
	f := dispatchSetup(t)
	grant, req, key := f.registered(t, f.boot)
	private := base64.StdEncoding.EncodeToString(key)
	db := f.signer.db.Database
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:dispatch-error", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Table == (iam.Tenant{}).TableName() {
			_ = tx.AddError(errors.New(private))
		}
	}))
	logs := logSink.Capture(t)
	c, err := f.issue(f.projection(t, f.boot), req, grant)
	require.Error(t, err)
	require.False(t, strings.Contains(err.Error(), private), "issuance error contains private key material")
	require.False(t, strings.Contains(logs.String(), private), "issuance log contains private key material")
	require.ErrorIs(t, err, errDispatchIssuance)
	require.Zero(t, c)
}

func TestReviewedDispatch(t *testing.T) {
	f := dispatchSetup(t)
	grant, req, _ := f.registered(t, f.boot)
	q := controljournal.DispatchRequest{DispatchTenant: controljournal.DispatchTenant{Tenant: f.scope.Tenant, Incarnation: f.scope.Incarnation, Audience: f.scope.Audience}, Operations: []handoff.Operation{f.scope.Operation}, Producer: req.Producer, Endorsement: grant.Endorsement}
	boot := grant.Boot
	issue := func(q controljournal.DispatchRequest) error {
		_, err := f.manager.IssueReviewedDispatch(t.Context(), q, boot, grant.ValidUntil)
		return err
	}
	require.NoError(t, issue(q))
	all := q
	all.Operations = []handoff.Operation{handoff.OpReserve, handoff.OpReserved, handoff.OpBegin, handoff.OpAuthorize, handoff.OpSettle, handoff.OpStatus}
	issued, err := f.manager.IssueReviewedDispatch(t.Context(), all, boot, grant.ValidUntil)
	require.NoError(t, err)
	require.Len(t, issued, len(all.Operations))
	for i, c := range issued {
		want := all.Scope(all.Operations[i]).Expected(q.Producer)
		want.Issuer = c.Issuer
		require.NoError(t, dispatchidentity.VerifyDispatch(c, want, &f.manager.activeKey.PublicKey, c.IssuedAt))
	}
	// One operation this owner may not have refuses all of them.
	all.Operations[5] = handoff.OpSeal
	issued, err = f.manager.IssueReviewedDispatch(t.Context(), all, boot, grant.ValidUntil)
	require.Error(t, err)
	require.Empty(t, issued)
	for _, change := range []func(*controljournal.DispatchRequest){
		func(x *controljournal.DispatchRequest) { x.Tenant = "other" },
		func(x *controljournal.DispatchRequest) { x.Incarnation++ },
		func(x *controljournal.DispatchRequest) { x.Operations = nil },
		func(x *controljournal.DispatchRequest) { x.Operations = append(x.Operations, x.Operations[0]) },
		func(x *controljournal.DispatchRequest) { x.Operations = []handoff.Operation{handoff.OpSeal} },
	} {
		bad := q
		change(&bad)
		require.Error(t, issue(bad))
	}
	bad := q
	bad.Operations = []handoff.Operation{handoff.OpReserved}
	for _, bad.Audience = range []string{"lwm2m-ingest", "event-sources"} {
		require.Error(t, issue(bad), bad.Audience)
	}
	boot.ContainerID = "replaced"
	require.Error(t, issue(q))
	boot = grant.Boot
	old := f
	old.now = f.now.Add(-3 * time.Minute)
	old.boot.StartedAt = old.now.Add(-time.Minute)
	expired, req, _ := old.registered(t, old.boot)
	bad = q
	boot, bad.Endorsement, bad.Producer = expired.Boot, expired.Endorsement, req.Producer
	require.Error(t, issue(bad))
	boot = grant.Boot
	db := registry(t.Context(), f.signer).Model(&iam.Tenant{}).Where("id = ?", q.Incarnation)
	require.NoError(t, db.Update("enabled", false).Error)
	require.Error(t, issue(q))
	require.NoError(t, db.Updates(map[string]any{"enabled": true, "purge_state": iam.PurgePurging}).Error)
	require.Error(t, issue(q))
	ended := q
	ended.Operations = []handoff.Operation{handoff.OpSettle, handoff.OpStatus}
	require.NoError(t, issue(ended), "a tenant in deletion can still say how a send ended")
	ended.Operations = append(ended.Operations, handoff.OpBegin)
	require.Error(t, issue(ended))
}

// A request that names one boot but carries another live boot's endorsement is refused, both
// ways round, with a fixture of its own so no earlier assertion can be what refuses it.
func TestReviewedDispatchRefusesAnotherBootsEndorsement(t *testing.T) {
	f := dispatchSetup(t)
	grant, req, _ := f.registered(t, f.boot)
	peer := f.boot
	peer.PodName, peer.PodUID, peer.ContainerID = "cd-1", "pod-uid-1", "container-1"
	other, otherReq, _ := f.registered(t, peer)
	q := controljournal.DispatchRequest{DispatchTenant: controljournal.DispatchTenant{Tenant: f.scope.Tenant, Incarnation: f.scope.Incarnation, Audience: f.scope.Audience}, Operations: []handoff.Operation{f.scope.Operation}, Producer: req.Producer, Endorsement: grant.Endorsement}
	issue := func(q controljournal.DispatchRequest, boot controljournal.OwnerBoot) error {
		_, err := f.manager.IssueReviewedDispatch(t.Context(), q, boot, grant.ValidUntil)
		return err
	}
	require.NoError(t, issue(q, grant.Boot), "each boot is accepted with its own endorsement")
	require.NoError(t, issue(controljournal.DispatchRequest{DispatchTenant: controljournal.DispatchTenant{Tenant: f.scope.Tenant, Incarnation: f.scope.Incarnation, Audience: f.scope.Audience}, Operations: []handoff.Operation{f.scope.Operation}, Producer: otherReq.Producer, Endorsement: other.Endorsement}, other.Boot))
	mixed := q
	mixed.Endorsement, mixed.Producer = other.Endorsement, otherReq.Producer
	require.Error(t, issue(mixed, grant.Boot), "the hello names this boot, the endorsement is another's")
	require.Error(t, issue(q, other.Boot), "the endorsement is this boot's, the hello names another")
}
