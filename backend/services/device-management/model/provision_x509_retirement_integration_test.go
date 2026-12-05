// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"crypto/x509"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestX509RetirementPostgresSurvivesDeviceDeleteAndQuarantine(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
		Enabled:          dcgraphql.OptionalBoolOf(true),
		RetireOnFirstUse: dcgraphql.OptionalBoolOf(true),
	})
	require.NoError(t, err)
	const window = time.Hour
	f.api.SessionKicker = nil
	f.api.TokenQuarantine = &quarantineTestBroker{window: window}
	first := newPki(t, f.ca, pkiOpts{cn: "retirement-after-delete", notAfter: time.Now().Add(2 * time.Hour)})
	created, err := f.registerLeaf(first)
	require.NoError(t, err)
	next := reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)
	renewed, err := f.registerLeaf(next)
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, renewed.Outcome)
	found, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(next.cert), time.Now())
	require.NoError(t, err)
	verified, err := x509trust.VerifyClientChain(f.ca.cert, []*x509.Certificate{next.cert}, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, verified, time.Now(), nil, confirmX509TestAdmission))

	deleted, err := f.api.DeleteDevice(f.ctx, created.DeviceToken)
	require.NoError(t, err)
	require.True(t, deleted)
	systemCtx := core.WithSystemContext(f.ctx)
	for range 2 {
		require.NoError(t, schema.NewX509RetirementSchema().Migrate(f.mgr.Database.WithContext(systemCtx)))
	}
	var retained int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceCertificateRenewal{}).
		Where("predecessor_fingerprint = ? AND device_id IS NULL AND retired_at IS NOT NULL", x509trust.Fingerprint(first.cert)).
		Count(&retained).Error)
	require.EqualValues(t, 1, retained)

	_, err = f.registerLeaf(first)
	var refusal *ProvisioningRefusal
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, TokenQuarantinedCode, refusal.Code)
	var tombstone DeviceTokenTombstone
	require.NoError(t, f.api.RDB.DB(f.ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDeviceToken(tx, f.tenant, created.DeviceToken); err != nil {
			return err
		}
		if err := tokenTombstone(tx, f.tenant, created.DeviceToken).Take(&tombstone).Error; err != nil {
			return err
		}
		return f.api.advanceTokenDrain(tx, &tombstone, true)
	}))
	require.NotNil(t, tombstone.DrainedAt)
	_, quarantined, err := f.api.DeviceTokenQuarantine(f.ctx, created.DeviceToken)
	require.NoError(t, err)
	require.True(t, quarantined)

	// Reuse requires the prune pass to remove the tombstone after both timestamps age out.
	expiredAt := time.Now().UTC().Add(-2 * window)
	require.NoError(t, tokenTombstone(f.api.RDB.DB(f.ctx).Model(&DeviceTokenTombstone{}), f.tenant, created.DeviceToken).
		UpdateColumns(map[string]any{"deleted_at": expiredAt, "drained_at": expiredAt}).Error)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(systemCtx))

	_, err = f.registerLeaf(first)
	require.ErrorIs(t, err, ErrProvisioningRevoked)
	recreated, err := f.registerLeaf(next)
	require.NoError(t, err)
	require.Equal(t, ProvisionCreated, recreated.Outcome)
	require.Equal(t, created.DeviceToken, recreated.DeviceToken)
}
