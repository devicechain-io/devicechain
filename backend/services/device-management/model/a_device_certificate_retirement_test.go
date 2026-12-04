// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/pem"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

func TestX509EnrollmentRefusesRetiredPredecessorWithoutOriginalDevice(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next, found := stageRenewal(t, f, first)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))

	detachRenewalTestDevice(f, found.Device.ID)

	f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(first))
	result, err := f.register509("pp-x", next)
	require.NoError(t, err)
	require.Equal(t, ProvisionCreated, result.Outcome)
	require.Equal(t, found.Device.Token, result.DeviceToken)

	// Model a pin already restored by a legacy writer. JIT must refuse a replay
	// even when the matching credential is enabled on the recreated device.
	f.sql("UPDATE device_credentials SET credential_id = ? WHERE device_id = ?",
		x509trust.Fingerprint(first.cert), f.deviceByExternal(first.cert.Subject.CommonName).ID)
	f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(first))

	// Use a system connection to verify the retirement lookup explicitly
	// selects the tenant even without the automatic tenant predicate.
	db := f.api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, refuseRetiredCertificate(db, "other-tenant", x509trust.Fingerprint(first.cert)))
}

func TestManualX509EnrollmentRefusesRetiredPredecessor(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next, found := stageRenewal(t, f, first)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
	detachRenewalTestDevice(f, found.Device.ID)
	target := f.device("target", "target", "dt-a", "")

	leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: first.cert.Raw}))
	anchor := "maker"
	_, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
		Token: "manual-pin", DeviceToken: target.Token, CredentialType: string(CredentialX509Certificate),
		TrustAnchorToken: &anchor, CertificatePem: &leafPEM, Enabled: true,
	})
	require.ErrorIs(t, err, ErrProvisioningRevoked)
	require.Empty(t, f.credentialsOf(target.Token))
}

func TestX509EnrollmentAllowsUnretiredPredecessorAfterDeviceDelete(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	_, found := stageRenewal(t, f, first)
	detachRenewalTestDevice(f, found.Device.ID)
	result, err := f.register509("pp-x", f.registration(first))
	require.NoError(t, err)
	require.Equal(t, ProvisionCreated, result.Outcome)
}

// SQLite models the retained renewal row. The PostgreSQL test exercises the
// actual delete with the foreign key and token quarantine enabled.
func detachRenewalTestDevice(f *jitFixture, deviceID uint) {
	f.sql("UPDATE device_certificate_renewals SET device_id = NULL WHERE device_id = ?", deviceID)
	f.sql("DELETE FROM device_credentials WHERE device_id = ?", deviceID)
	f.sql("DELETE FROM devices WHERE id = ?", deviceID)
}

// A v1.12 pod mid-rollout can pin a retired certificate to another live device. Connection
// admission must refuse it on the retained retirement record.
func TestResolveX509ConnectRefusesRetiredCertificatePinnedByOldPod(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next, found := stageRenewal(t, f, first)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
	detachRenewalTestDevice(f, found.Device.ID)

	// The pin written directly, as the old pod would: the live device's credential now
	// carries the retired certificate's fingerprint.
	result, err := f.register509("pp-x", next)
	require.NoError(t, err)
	live := f.deviceByExternal(first.cert.Subject.CommonName)
	require.Equal(t, result.DeviceToken, live.Token)
	pin := x509trust.Fingerprint(first.cert)
	f.sql("UPDATE device_credentials SET credential_id = ? WHERE device_id = ?", pin, live.ID)

	_, err = f.api.ResolveX509Connect(f.ctx, pin, time.Now())
	require.ErrorIs(t, err, ErrCredentialRevoked)
}
