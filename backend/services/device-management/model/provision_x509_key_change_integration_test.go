// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"crypto/x509"
	"strings"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A key change removes a pin of the old key under ANOTHER trust anchor. A revocation there holds
// that anchor's row, and works out from the pins whose sessions to end: the removal must not go
// past it, and must not wait for it either, since it waits for credential rows held here.
func TestX509KeyChangePostgresYieldsToARevocationUnderAnotherAnchor(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
		Enabled: dcgraphql.OptionalBoolOf(true), AllowKeyChange: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err)
	first := newPki(t, f.ca, pkiOpts{cn: keyChangeDevice, notAfter: time.Now().Add(time.Hour)})
	registered, err := f.registerLeaf(first)
	require.NoError(t, err)

	other := newRootCA(t, "Other Root")
	anchor, err := f.api.CreateDeviceTrustAnchor(f.ctx, &DeviceTrustAnchorCreateRequest{Token: "other", CertificatePem: other.pem()})
	require.NoError(t, err)
	byHand := reissueLeaf(t, other, first, keyChangeDevice)
	_, err = f.api.CreateDeviceCredential(f.ctx, x509Create("by-hand", registered.DeviceToken, byHand.pem(), "other"))
	require.NoError(t, err)
	pinned := func() bool {
		_, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(byHand.cert), time.Now())
		return err == nil
	}
	require.True(t, pinned())

	next := newPki(t, f.ca, pkiOpts{cn: keyChangeDevice, notAfter: time.Now().Add(8 * time.Hour)})
	change := func() error {
		profiles, err := f.api.X509ProfileAnchors(f.ctx)
		require.NoError(t, err)
		reg := &X509Registration{Leaf: next.cert, NotAfter: next.cert.NotAfter, AnchorId: f.anchor.ID,
			AnchorFingerprint: f.anchor.FingerprintSha256, KeyChangeProof: keyChangeProof(t, f.tenant, first, first, next)}
		reg.Verified, err = x509trust.VerifyClientChain(f.ca.cert, []*x509.Certificate{next.cert}, time.Now())
		require.NoError(t, err)
		_, err = f.api.ProvisionDevice(f.ctx, &ProvisionRequest{Profile: profiles[0].Profile, Certificate: reg})
		return err
	}

	revocation := f.api.RDB.DB(f.ctx).Begin()
	require.NoError(t, revocation.Error)
	defer revocation.Rollback()
	require.NoError(t, revocation.Exec("SELECT id FROM device_trust_anchors WHERE id = ? FOR UPDATE", anchor.ID).Error)
	require.ErrorIs(t, change(), ErrProvisioningBusy)
	require.True(t, pinned(), "nothing is removed past the revocation")
	require.NoError(t, revocation.Commit().Error)

	// The other order: once the removal has the anchor, a revocation waits for its commit.
	const hook = "test:probe-second-anchor"
	var probed error
	probes := 0
	remove := f.mgr.Database.Callback().Delete()
	require.NoError(t, remove.After("gorm:delete").Register(hook, func(tx *gorm.DB) {
		if !strings.HasSuffix(tx.Statement.Table, "device_credentials") || probes > 0 {
			return
		}
		probes++
		probed = f.api.RDB.DB(f.ctx).Session(&gorm.Session{NewDB: true}).
			Exec("SELECT id FROM device_trust_anchors WHERE id = ? FOR UPDATE NOWAIT", anchor.ID).Error
	}))
	defer remove.Remove(hook)
	require.NoError(t, change())
	require.Equal(t, 1, probes)
	require.ErrorContains(t, probed, "55P03")
	require.False(t, pinned(), "the old key's pin is gone")
}
