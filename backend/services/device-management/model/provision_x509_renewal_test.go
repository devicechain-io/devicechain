// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/rand"
	"crypto/x509"
	"math/big"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

func reissueLeaf(t *testing.T, ca, old *pkiNode, cn string) *pkiNode {
	t.Helper()
	template := *old.cert
	template.Subject.CommonName = cn
	template.RawSubject = nil
	template.SerialNumber = new(big.Int).Add(old.cert.SerialNumber, big.NewInt(1))
	template.NotAfter = old.cert.NotAfter.Add(2 * time.Hour)
	der, err := x509.CreateCertificate(rand.Reader, &template, ca.cert, &old.key.PublicKey, ca.key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &pkiNode{cert: cert, key: old.key}
}

func newRenewalFixture(t *testing.T, retire bool, grace int32) (*jitFixture, *pkiNode) {
	t.Helper()
	enabled := true
	f := newJitFixture(t, ProvisionAllowNew, func(r *ProvisioningProfileCreateRequest) {
		r.X509RenewalEnabled = &enabled
		r.X509RenewalGraceSeconds = &grace
		r.X509RetireOnFirstUse = &retire
		r.MaxDevices = i32p(1)
	})
	require.NoError(t, f.api.RDB.Database.AutoMigrate(&DeviceCertificateRenewal{}))
	first := newPki(t, f.ca, pkiOpts{cn: "renewing-device", notAfter: time.Now().Add(time.Hour)})
	_, err := f.register509("pp-x", f.registration(first))
	require.NoError(t, err)
	return f, first
}

func TestX509RenewalPinsReissuedCertificate(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)

	next := reissueLeaf(t, f.ca, first, "renewing-device")
	result, err := f.register509("pp-x", f.registration(next))
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, result.Outcome)
	require.Len(t, f.credentialsOf(result.DeviceToken), 2)
	n, err := f.api.ProvisionedDeviceCount(f.ctx, f.profileID("pp-x"))
	require.NoError(t, err)
	require.EqualValues(t, 1, n, "renewing a device works at the profile's device cap")

	res, err := f.register509("pp-x", f.registration(next))
	require.NoError(t, err)
	require.Equal(t, ProvisionReplayed, res.Outcome)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, result.DeviceToken, nil, 1)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.Equal(t, x509trust.Fingerprint(first.cert), history[0].PredecessorFingerprint)
	require.Equal(t, x509trust.Fingerprint(next.cert), history[0].ReplacementFingerprint)
	require.False(t, history[0].FirstUsedAt.Valid)
	other, err := f.api.DeviceCertificateRenewals(core.WithTenant(f.ctx, "another-tenant"), result.DeviceToken, nil, 1)
	require.NoError(t, err)
	require.Empty(t, other)
	older, err := f.api.DeviceCertificateRenewals(f.ctx, result.DeviceToken, &history[0].ID, 1)
	require.NoError(t, err)
	require.Empty(t, older)

	var events int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&rdb.AuditEvent{}).
		Where("operation = ? AND actor = ? AND entity_label = ?", "device.provision.renewed", "provisioning-profile:pp-x", result.DeviceToken).
		Count(&events).Error)
	require.EqualValues(t, 1, events)
}

func TestX509RenewalRequiresOriginalIdentity(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	lookalike := f.ca.leaf(t, first.cert.Subject.CommonName)
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.registration(lookalike))

	// Moving the original pin or renaming a device must not authorize a new name on it.
	f.sql("UPDATE devices SET external_id = ?, token = ? WHERE external_id = ?", "another-device",
		DeriveX509DeviceToken("another-device"), "renewing-device")
	renamed := reissueLeaf(t, f.ca, first, "another-device")
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.registration(renamed))
}

func TestX509RenewalRefusesRevokedPredecessor(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	_, err := f.api.RevokeProvisionedDevices(f.ctx, "pp-x")
	require.NoError(t, err)
	f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(reissueLeaf(t, f.ca, first, "renewing-device")))
}

func TestX509RenewalChecksBothCertificatesAgainstRevocation(t *testing.T) {
	for _, source := range []string{"manual", "CRL"} {
		for _, predecessor := range []bool{false, true} {
			target := "replacement"
			if predecessor {
				target = "predecessor"
			}
			t.Run(source+"/"+target, func(t *testing.T) {
				f, first := newRenewalFixture(t, false, 0)
				next := reissueLeaf(t, f.ca, first, "renewing-device")
				cert := next.cert
				if predecessor {
					cert = first.cert
				}
				if source == "manual" {
					pin := x509trust.Fingerprint(cert)
					_, err := f.api.RevokeDeviceCertificate(f.ctx, &DeviceCertificateRevokeRequest{
						AnchorToken: "maker", FingerprintSha256: &pin,
					})
					require.NoError(t, err)
				} else {
					crl := f.ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(cert.SerialNumber)})
					_, err := f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: crl})
					require.NoError(t, err)
				}
				if predecessor {
					f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(next))
				} else {
					_, err := f.register509("pp-x", f.registration(next))
					require.Equal(t, x509trust.ReasonRevoked, x509trust.ReasonOf(err))
				}
				require.Len(t, f.credentialsOf(DeriveX509DeviceToken("renewing-device")), 1)
			})
		}
	}
}

func TestX509RenewalRetiresOnlyAfterGrant(t *testing.T) {
	for _, retire := range []bool{false, true} {
		name := "at expiry"
		if retire {
			name = "after first use"
		}
		t.Run(name, func(t *testing.T) {
			f, first := newRenewalFixture(t, retire, 0)
			f.api.SessionKicker = &recordingKicker{}
			next := f.registration(reissueLeaf(t, f.ca, first, "renewing-device"))
			_, err := f.register509("pp-x", next)
			require.NoError(t, err)
			firstPin := x509trust.Fingerprint(first.cert)
			_, err = f.api.ResolveX509Connect(f.ctx, firstPin, time.Now())
			require.NoError(t, err, "staging keeps the predecessor usable")
			found, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
			require.NoError(t, err)
			require.True(t, found.RenewalPending)
			now := time.Now()
			require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, now))
			require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, now.Add(time.Second)), "stale retry is idempotent")
			_, err = f.api.ResolveX509Connect(f.ctx, firstPin, now)
			if retire {
				require.ErrorIs(t, err, ErrCredentialNotResolved)
			} else {
				require.NoError(t, err)
				_, err := f.api.ResolveX509Connect(f.ctx, firstPin, first.cert.NotAfter.Add(time.Second))
				require.ErrorIs(t, err, ErrCredentialExpired)
			}
			history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.True(t, history[0].FirstUsedAt.Valid)
			require.WithinDuration(t, now, history[0].FirstUsedAt.Time, time.Millisecond)
			require.Equal(t, retire, history[0].RetiredAt.Valid)
			var queued int64
			require.NoError(t, f.api.RDB.DB(f.ctx).Model(&PendingRevocationKick{}).
				Where("tenant_id = ? AND device_token = ?", found.Device.TenantId, found.Device.Token).Count(&queued).Error)
			if retire {
				require.EqualValues(t, 1, queued, "early retirement queues a device session sweep")
			} else {
				require.Zero(t, queued)
			}
		})
	}
}

func TestX509RenewalGraceDoesNotExtendAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name  string
		grace int32
	}{
		{name: "no grace"},
		{name: "with grace", grace: 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, first := newRenewalFixture(t, false, tc.grace)
			pin := x509trust.Fingerprint(first.cert)
			f.sql("UPDATE device_credentials SET expires_at = ? WHERE credential_id = ?", time.Now().Add(-time.Minute), pin)
			_, err := f.api.ResolveX509Connect(f.ctx, pin, time.Now())
			require.ErrorIs(t, err, ErrCredentialExpired)
			next := f.registration(reissueLeaf(t, f.ca, first, "renewing-device"))
			if tc.grace == 0 {
				f.refused509(ErrProvisioningRevoked, "pp-x", next)
			} else {
				res, err := f.register509("pp-x", next)
				require.NoError(t, err)
				require.Equal(t, ProvisionRenewed, res.Outcome)
			}
		})
	}
}

func TestX509RenewalRefusesGrantIfReplacementWasRevokedAfterPinning(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next := f.registration(reissueLeaf(t, f.ca, first, "renewing-device"))
	_, err := f.register509("pp-x", next)
	require.NoError(t, err)
	pin := next.Verified.Fingerprint
	found, err := f.api.ResolveX509Connect(f.ctx, pin, time.Now())
	require.NoError(t, err)
	_, err = f.api.RevokeDeviceCertificate(f.ctx, &DeviceCertificateRevokeRequest{AnchorToken: "maker", FingerprintSha256: &pin})
	require.NoError(t, err)
	err = f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now())
	require.Equal(t, x509trust.ReasonRevoked, x509trust.ReasonOf(err))
	_, err = f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(first.cert), time.Now())
	require.NoError(t, err)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	require.False(t, history[0].FirstUsedAt.Valid)
}

func TestX509RenewalReclaimsExpiredOverlapAndKeepsHistory(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	second := reissueLeaf(t, f.ca, first, "renewing-device")
	reg := f.registration(second)
	_, err := f.register509("pp-x", reg)
	require.NoError(t, err)
	found, err := f.api.ResolveX509Connect(f.ctx, reg.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, reg.Verified, time.Now()))
	f.sql("UPDATE device_credentials SET expires_at = ? WHERE credential_id = ?", time.Now().Add(-time.Second), x509trust.Fingerprint(first.cert))

	third := f.registration(reissueLeaf(t, f.ca, second, "renewing-device"))
	res, err := f.register509("pp-x", third)
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, res.Outcome)
	require.Len(t, f.credentialsOf(found.Device.Token), 2)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, third.Verified.Fingerprint, history[0].ReplacementFingerprint)
	require.Equal(t, x509trust.Fingerprint(first.cert), history[1].PredecessorFingerprint)
}

func TestX509RenewalRespectsCredentialCeiling(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	token := DeriveX509DeviceToken("renewing-device")
	for _, name := range []string{"manual-one", "manual-two"} {
		_, err := f.api.CreateDeviceCredential(f.ctx, x509Create(name, token, f.ca.leaf(t, name).pem(), "maker"))
		require.NoError(t, err)
	}
	f.refused509(ErrProvisioningLimitExceeded, "pp-x", f.registration(reissueLeaf(t, f.ca, first, "renewing-device")))
}
