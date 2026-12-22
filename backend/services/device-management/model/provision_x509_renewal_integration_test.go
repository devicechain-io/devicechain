// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCertificateResetPostgresLeavesAConcurrentlyMovedPin(t *testing.T) {
	f := newPgCertFixture(t)
	leaf := f.ca.leaf(t, "reset-race")
	result, err := f.registerLeaf(leaf)
	require.NoError(t, err)
	source, err := f.api.DevicesByToken(f.ctx, []string{result.DeviceToken})
	require.NoError(t, err)
	require.Len(t, source, 1)
	target, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "reset-target", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	kicker := &recordingKicker{}
	f.api.SessionKicker = kicker

	// The move takes the destination device and then the pin, in that order.
	// Its new owner is invisible until commit. Reset must yield on the pin.
	move := f.api.RDB.DB(ctx).Begin()
	require.NoError(t, move.Error)
	defer move.Rollback()
	require.NoError(t, lockDeviceRow(move, target.ID))
	moved := move.Model(&DeviceCredential{}).Where("device_id = ? AND credential_type = ?",
		source[0].ID, CredentialX509Certificate).UpdateColumn("device_id", target.ID)
	require.NoError(t, moved.Error)
	require.EqualValues(t, 1, moved.RowsAffected)
	type outcome struct {
		removed int
		err     error
	}
	refused, resume := parkUnitRefusal(t, f.api, "device_credentials")
	defer resume()
	done := make(chan outcome, 1)
	go func() {
		removed, err := f.api.ResetDeviceCertificates(ctx, source[0].Token)
		done <- outcome{removed: removed, err: err}
	}()
	awaitSignal(t, refused, "reset to yield on the pin")
	require.NoError(t, move.Commit().Error)
	resume()
	reset := <-done
	require.NoError(t, reset.err)
	require.Zero(t, reset.removed)
	var pin DeviceCredential
	require.NoError(t, f.api.RDB.DB(ctx).Where("device_id = ? AND credential_type = ?",
		target.ID, CredentialX509Certificate).Take(&pin).Error)
	require.Empty(t, kicker.calls)
}

func TestX509RenewalPostgresSerializesTwoCandidates(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{Enabled: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err)
	first := newPki(t, f.ca, pkiOpts{cn: "renew-postgres", notAfter: time.Now().Add(time.Hour)})
	_, err = f.registerLeaf(first)
	require.NoError(t, err)
	older := reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)
	newer := reissueLeaf(t, f.ca, older, first.cert.Subject.CommonName)

	written := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	create := f.mgr.Database.Callback().Create()
	const hook = "test:pause-renewal-history-write"
	pause := sync.OnceFunc(func() { close(written); <-release })
	require.NoError(t, create.After("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && strings.HasSuffix(tx.Statement.Schema.Table, "device_certificate_renewals") {
			pause()
		}
	}))
	defer create.Remove(hook)
	firstResult := make(chan error, 1)
	delayedResult := make(chan error, 1)
	go func() {
		_, err := f.registerLeaf(newer)
		firstResult <- err
	}()
	select {
	case <-written:
	case <-time.After(10 * time.Second):
		t.Fatal("the first renewal did not stage its credential")
	}
	go func() {
		_, err := f.registerLeaf(older)
		delayedResult <- err
	}()
	waitForBlockedBackends(t, f.mgr.Database.WithContext(core.WithSystemContext(f.ctx)), 1)
	unblock()
	require.NoError(t, <-firstResult)
	require.ErrorIs(t, <-delayedResult, ErrProvisioningAlreadyProvisioned)
	found, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(newer.cert), time.Now())
	require.NoError(t, err)
	require.True(t, found.RenewalPending)
	var legacyEnabled bool
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).
		Where("id = ?", found.CredentialId).Pluck("enabled", &legacyEnabled).Error)
	require.False(t, legacyEnabled, "v1.11 only reads the enabled flag")
}

func TestX509RenewalPostgresMigrationReplayAndLegacyWrites(t *testing.T) {
	f := newPgCertFixture(t)
	leaf := f.ca.leaf(t, "migration-replay")
	result, err := f.registerLeaf(leaf)
	require.NoError(t, err)
	db := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		for range 2 {
			require.NoError(t, schema.NewX509RenewalSchema().Migrate(tx))
			require.NoError(t, schema.NewX509RenewalAdmissionSchema().Migrate(tx))
		}
		var selectors int64
		require.NoError(t, tx.Raw(`SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = 'device-management' AND table_name = 'pending_certificate_retirement_kicks'
			AND column_name IN ('credential_id', 'server_id', 'connection_id') AND is_nullable = 'YES'`).Scan(&selectors).Error)
		require.EqualValues(t, 3, selectors)

		// The previous writer's insert omits all four renewal columns.
		var profile ProvisioningProfile
		require.NoError(t, tx.Raw(`INSERT INTO "device-management".provisioning_profiles
			(tenant_id, token, provision_key, provision_secret, strategy, device_type_id, credential_type, enabled)
			SELECT tenant_id, 'legacy-profile', ?, provision_secret, strategy, device_type_id, credential_type, enabled
			FROM "device-management".provisioning_profiles WHERE tenant_id = ? AND token = 'pp-x'
			RETURNING id, x509_renewal_enabled, x509_renewal_grace_seconds, x509_retire_on_first_use`,
			fmt.Sprintf("legacy-%s", f.tenant), f.tenant).Scan(&profile).Error)
		require.NotZero(t, profile.ID)
		require.False(t, profile.X509RenewalEnabled)
		require.Zero(t, profile.X509RenewalGraceSeconds)
		require.False(t, profile.X509RetireOnFirstUse)
		var pin DeviceCredential
		require.NoError(t, tx.Raw(`INSERT INTO "device-management".device_credentials
			(tenant_id, token, device_id, credential_type, credential_id, enabled)
			SELECT tenant_id, 'legacy-pin', id, 'ACCESS_TOKEN', 'legacy-credential', true
			FROM "device-management".devices WHERE tenant_id = ? AND token = ?
			RETURNING id, certificate_renewal_pending`, f.tenant, result.DeviceToken).Scan(&pin).Error)
		require.NotZero(t, pin.ID)
		require.False(t, pin.CertificateRenewalPending)
		var oldKick PendingCertificateRetirementKick
		require.NoError(t, tx.Raw(`INSERT INTO "device-management".pending_certificate_retirement_kicks
			(tenant_id, device_token, origin, generation, requested_at) VALUES (?, ?, 0, 1, now())
			RETURNING generation, credential_id, server_id, connection_id`, f.tenant, result.DeviceToken).Scan(&oldKick).Error)
		require.EqualValues(t, 1, oldKick.Generation)
		require.Nil(t, oldKick.CredentialId)
		require.Nil(t, oldKick.ServerId)
		require.Nil(t, oldKick.ConnectionId)
		return nil
	}))
}

func TestX509RenewalPostgresWithdrawalIsTenantLocal(t *testing.T) {
	f := newPgCertFixture(t)
	policy := X509RenewalPolicyInput{Enabled: dcgraphql.OptionalBoolOf(true)}
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", policy)
	require.NoError(t, err)
	first := newPki(t, f.ca, pkiOpts{cn: "shared-common-name", notAfter: time.Now().Add(time.Hour)})
	_, err = f.registerLeaf(first)
	require.NoError(t, err)
	next := reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)
	issued, err := f.registerLeaf(next)
	require.NoError(t, err)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, issued.DeviceToken, nil, 1)
	require.NoError(t, err)
	require.Len(t, history, 1)
	_, err = f.api.DeleteDeviceCredential(f.ctx, history[0].ReplacementToken)
	require.NoError(t, err)
	_, err = f.registerLeaf(next)
	require.ErrorIs(t, err, ErrProvisioningRevoked)

	otherTenant := f.tenant + "-other"
	otherCtx := core.WithTenant(f.ctx, otherTenant)
	_, err = f.api.CreateDeviceType(otherCtx, &DeviceTypeCreateRequest{Token: "dt-a"})
	require.NoError(t, err)
	anchor, err := f.api.CreateDeviceTrustAnchor(otherCtx, &DeviceTrustAnchorCreateRequest{Token: "maker", CertificatePem: f.ca.pem()})
	require.NoError(t, err)
	anchorToken := anchor.Token
	_, err = f.api.CreateProvisioningProfile(otherCtx, &ProvisioningProfileCreateRequest{
		Token: "pp-x", ProvisionKey: "key-" + otherTenant, Strategy: string(ProvisionAllowNew),
		DeviceTypeToken: "dt-a", Enabled: true, TrustAnchorToken: &anchorToken,
	})
	require.NoError(t, err)
	_, err = f.api.SetProvisioningProfileRenewal(otherCtx, "pp-x", policy)
	require.NoError(t, err)
	other := &pgCertFixture{pgFixture: &pgFixture{ctx: otherCtx, api: f.api}, ca: f.ca, anchor: anchor}
	_, err = other.registerLeaf(first)
	require.NoError(t, err)
	renewal, err := other.registerLeaf(next)
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, renewal.Outcome)
}

func TestX509RenewalPostgresChecksArchivedIntermediate(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
		Enabled:      dcgraphql.OptionalBoolOf(true),
		GraceSeconds: dcgraphql.OptionalInt32Of(600),
	})
	require.NoError(t, err)
	issuer := newPki(t, f.ca, pkiOpts{cn: "old issuer", ca: true})
	other := newPki(t, f.ca, pkiOpts{cn: "new issuer", ca: true})
	first := newPki(t, issuer, pkiOpts{cn: "archive-postgres", notAfter: time.Now().Add(time.Hour)})
	_, err = f.registerLeaf(first, issuer)
	require.NoError(t, err)
	for _, spec := range []crlSpec{
		{number: big.NewInt(1), revoked: revokedSerials(issuer.cert.SerialNumber)},
		{number: big.NewInt(2)},
	} {
		_, err = f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: f.ca.crl(t, spec)})
		require.NoError(t, err)
	}
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).
		Where("credential_id = ?", x509trust.Fingerprint(first.cert)).
		UpdateColumn("expires_at", time.Now().Add(-time.Minute)).Error)
	next := reissueLeaf(t, other, first, first.cert.Subject.CommonName)
	_, err = f.registerLeaf(next, other)
	require.ErrorIs(t, err, ErrProvisioningRevoked)
}
