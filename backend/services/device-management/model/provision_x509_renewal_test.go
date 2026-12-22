// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

func renewalProfileFixture(t *testing.T, retire bool, grace int32) *jitFixture {
	t.Helper()
	f := newJitFixture(t, ProvisionAllowNew, func(r *ProvisioningProfileCreateRequest) {
		r.MaxDevices = i32p(1)
	})
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
		Enabled:          dcgraphql.OptionalBoolOf(true),
		GraceSeconds:     dcgraphql.OptionalInt32Of(grace),
		RetireOnFirstUse: dcgraphql.OptionalBoolOf(retire),
	})
	require.NoError(t, err)
	return f
}

func newRenewalFixture(t *testing.T, retire bool, grace int32) (*jitFixture, *pkiNode) {
	t.Helper()
	f := renewalProfileFixture(t, retire, grace)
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

func TestX509RenewalCertificateResetPreservesOtherCredentials(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	device := f.deviceByExternal("renewing-device")
	other, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
		Token: "other-credential", DeviceToken: device.Token, CredentialType: string(CredentialAccessToken),
		CredentialId: material(1), Enabled: true,
	})
	require.NoError(t, err)
	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	removed, err := f.api.ResetDeviceCertificates(ctx, device.Token)
	require.NoError(t, err)
	require.Equal(t, 1, removed)

	next := reissueLeaf(t, f.ca, first, "renewing-device")
	got, err := f.register509("pp-x", f.registration(next))
	require.NoError(t, err)
	require.Equal(t, ProvisionAdopted, got.Outcome)
	require.Equal(t, device.Token, got.DeviceToken)
	require.Len(t, f.credentialsOf(device.Token), 2)
	stillHeld, err := f.api.DeviceCredentialsByToken(f.ctx, []string{other.Token})
	require.NoError(t, err)
	require.Len(t, stillHeld, 1)
	require.Equal(t, other.ID, stillHeld[0].ID)
}

func TestX509CertificateResetNeverRestoresARetiredPredecessor(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next, found := stageRenewal(t, f, first)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
		Enabled: dcgraphql.OptionalBoolOf(false),
	})
	require.NoError(t, err)
	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	removed, err := f.api.ResetDeviceCertificates(ctx, found.Device.Token)
	require.NoError(t, err)
	require.Positive(t, removed)

	f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(first))
	newLeaf := f.ca.leaf(t, "renewing-device")
	got, err := f.register509("pp-x", f.registration(newLeaf))
	require.NoError(t, err)
	require.Equal(t, ProvisionAdopted, got.Outcome)
}

func TestCertificateResetDeletesOnlyPinsStillOwnedByTheDevice(t *testing.T) {
	f, _ := newRenewalFixture(t, false, 0)
	source := f.deviceByExternal("renewing-device")
	target := f.device("target", "target", "dt-a", "")
	kicker := &recordingKicker{}
	f.api.SessionKicker = kicker
	query := f.api.RDB.Database.Callback().Query()
	const hook = "test:move-pin-after-selection"
	require.NoError(t, query.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		pins, ok := tx.Statement.Dest.(*[]DeviceCredential)
		if !ok || len(*pins) != 1 || (*pins)[0].DeviceId != source.ID {
			return
		}
		// Model the changed owner at the delete boundary. The Postgres race test
		// exercises the actual row locks.
		pin := (*pins)[0]
		err := tx.Session(&gorm.Session{NewDB: true}).Model(&DeviceCredential{}).
			Where("id = ?", pin.ID).UpdateColumn("device_id", target.ID).Error
		if err != nil {
			tx.AddError(err)
		}
	}))
	defer query.Remove(hook)

	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	removed, err := f.api.ResetDeviceCertificates(ctx, source.Token)
	require.NoError(t, err)
	require.Zero(t, removed)
	require.Len(t, f.credentialsOf(target.Token), 1)
	require.Empty(t, kicker.calls)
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

func confirmX509TestAdmission(context.Context) error { return nil }

func TestX509RenewalRetiresOnlyAfterGrant(t *testing.T) {
	for _, retire := range []bool{false, true} {
		name := "at expiry"
		if retire {
			name = "after first use"
		}
		t.Run(name, func(t *testing.T) {
			f, first := newRenewalFixture(t, retire, 0)
			kicker := &recordingKicker{}
			f.api.SessionKicker = kicker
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
			require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, now, nil, confirmX509TestAdmission))
			require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, now.Add(time.Second), nil, confirmX509TestAdmission),
				ErrCredentialRevoked, "a stale attempt cannot reuse the old generation")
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
			require.NoError(t, f.api.RDB.DB(f.ctx).Model(&PendingCertificateRetirementKick{}).
				Where("tenant_id = ? AND device_token = ?", found.Device.TenantId, found.Device.Token).Count(&queued).Error)
			if retire {
				require.EqualValues(t, 1, queued, "early retirement queues a device session sweep")
				_, err := f.api.DrainSessionKicks(f.ctx, 10)
				require.NoError(t, err)
				require.Empty(t, kicker.calls, "retirement never sends a device-wide kick")
				var debt PendingCertificateRetirementKick
				require.NoError(t, f.api.RDB.DB(f.ctx).Take(&debt).Error)
				require.NotNil(t, debt.CredentialId)
				require.Equal(t, history[0].PredecessorCredentialId, *debt.CredentialId)
			} else {
				require.Zero(t, queued)
			}
		})
	}
}

func TestX509RenewalUnconfirmedBrokerReplyKeepsPredecessor(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next, found := stageRenewal(t, f, first)
	lost := errors.New("broker did not acknowledge the reply")
	admission := &X509Admission{Server: "broker", Connection: 42}
	require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), admission,
		func(context.Context) error { return lost }), lost)
	_, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(first.cert), time.Now())
	require.NoError(t, err)
	replacement, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	require.True(t, replacement.RenewalPending)
	var debt PendingCertificateRetirementKick
	require.NoError(t, f.api.RDB.DB(f.ctx).Take(&debt).Error)
	require.Equal(t, &admission.Connection, debt.ConnectionId)
	require.Equal(t, &admission.Server, debt.ServerId)
	require.Nil(t, debt.CredentialId)
}

func TestX509RenewalRefusesStaleDeviceGeneration(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	for _, enabled := range []bool{false, true} {
		_, err := f.api.UpdateDevice(f.ctx, found.Device.Token, &DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(enabled)})
		require.NoError(t, err)
	}
	sent := false
	err := f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, func(context.Context) error {
		sent = true
		return nil
	})
	require.ErrorIs(t, err, ErrCredentialRevoked)
	require.False(t, sent)
	current, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, current, next.Verified, time.Now(), nil, confirmX509TestAdmission))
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
	err = f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission)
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
	kicker := &recordingKicker{}
	f.api.SessionKicker = kicker
	second := reissueLeaf(t, f.ca, first, "renewing-device")
	reg := f.registration(second)
	_, err := f.register509("pp-x", reg)
	require.NoError(t, err)
	found, err := f.api.ResolveX509Connect(f.ctx, reg.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, reg.Verified, time.Now(), nil, confirmX509TestAdmission))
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
	require.True(t, history[1].RetiredAt.Valid)
	var retirements int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&rdb.AuditEvent{}).
		Where("category = ? AND operation = ? AND entity_label = ?", rdb.AuditCategoryAuth, "device.certificate.retired", found.Device.Token).
		Count(&retirements).Error)
	require.EqualValues(t, 1, retirements)
	_, err = f.api.DrainSessionKicks(f.ctx, 10)
	require.NoError(t, err)
	require.Empty(t, kicker.calls, "natural expiry does not disconnect a healthy successor")
	var owed int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&PendingCertificateRetirementKick{}).
		Where("tenant_id = ?", found.Device.TenantId).Count(&owed).Error)
	require.Zero(t, owed, "an expired predecessor cannot race a second grant")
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

func stageRenewal(t *testing.T, f *jitFixture, first *pkiNode) (*X509Registration, *X509Connect) {
	t.Helper()
	next := f.registration(reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName))
	_, err := f.register509("pp-x", next)
	require.NoError(t, err)
	found, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	return next, found
}

func TestCompleteX509RenewalRechecksPredecessor(t *testing.T) {
	for _, failure := range []string{"deleted by old pod", "disabled", "revocation path missing"} {
		t.Run(failure, func(t *testing.T) {
			f, first := newRenewalFixture(t, false, 0)
			next, found := stageRenewal(t, f, first)
			pin := x509trust.Fingerprint(first.cert)
			switch failure {
			case "deleted by old pod":
				f.sql("DELETE FROM device_credentials WHERE credential_id = ?", pin)
			case "disabled":
				f.sql("UPDATE device_credentials SET enabled = ? WHERE credential_id = ?", false, pin)
			case "revocation path missing":
				f.sql("DELETE FROM device_credential_chain_links WHERE fingerprint = ?", pin)
			}
			require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission), ErrCredentialRevoked)
			_, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
			require.ErrorIs(t, err, ErrCredentialRevoked, "the refusal persists the replacement disable")
			history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.False(t, history[0].FirstUsedAt.Valid)
		})
	}
}

func TestX509RenewalDeleteInvalidatesPendingDescendants(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	deleted, err := f.api.DeleteDeviceCredential(f.ctx, history[0].PredecessorToken)
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.ErrorIs(t, err, ErrCredentialRevoked)
	history, err = f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.True(t, history[0].SupersededAt.Valid)
}

func TestX509RenewalRetainsPendingDescendantsWhenDeleteRollsBack(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	blocked := errors.New("credential delete failed")
	hooks := f.api.RDB.Database.Callback().Delete()
	const hook = "test:fail-predecessor-delete"
	require.NoError(t, hooks.Before("gorm:delete").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Table == "device_credentials" {
			tx.AddError(blocked)
		}
	}))
	t.Cleanup(func() { require.NoError(t, hooks.Remove(hook)) })
	deleted, err := f.api.DeleteDeviceCredential(f.ctx, history[0].PredecessorToken)
	require.ErrorIs(t, err, blocked)
	require.False(t, deleted)
	replacement, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	require.True(t, replacement.RenewalPending)
}

func TestX509RenewalDeletedPinNeedsAnOperator(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
	history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.Len(t, history, 1)
	deleted, err := f.api.DeleteDeviceCredential(f.ctx, history[0].ReplacementToken)
	require.NoError(t, err)
	require.True(t, deleted)
	f.refused509(ErrProvisioningRevoked, "pp-x", next)
	_, err = f.api.CreateDeviceCredential(f.ctx, x509Create("operator", found.Device.Token,
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: next.Leaf.Raw})), "maker"))
	require.NoError(t, err)
	_, err = f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
}

func TestX509RenewalKeepsNewerPendingPin(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	second := reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)
	third := reissueLeaf(t, f.ca, second, first.cert.Subject.CommonName)
	newer := f.registration(third)
	_, err := f.register509("pp-x", newer)
	require.NoError(t, err)
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.registration(second))
	tmpl := *third.cert
	tmpl.SerialNumber = new(big.Int).Add(tmpl.SerialNumber, big.NewInt(1))
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, f.ca.cert, &third.key.PublicKey, f.ca.key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.registration(&pkiNode{cert: cert, key: third.key}))
	_, err = f.api.ResolveX509Connect(f.ctx, newer.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
}

func TestX509RenewalStagingIsDisabledForOldCallouts(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	_, found := stageRenewal(t, f, first)
	var enabled bool
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).
		Where("id = ?", found.CredentialId).Pluck("enabled", &enabled).Error)
	require.False(t, enabled, "v1.11 consults enabled and does not see the pending flag")
}

func TestX509RenewalChecksArchivedIntermediateSerial(t *testing.T) {
	f := renewalProfileFixture(t, false, 600)
	issuer := newPki(t, f.ca, pkiOpts{cn: "old issuer", ca: true})
	other := newPki(t, f.ca, pkiOpts{cn: "new issuer", ca: true})
	first := newPki(t, issuer, pkiOpts{cn: "renewing-device", notAfter: time.Now().Add(time.Hour)})
	_, err := f.register509("pp-x", f.registration(first, issuer))
	require.NoError(t, err)
	for _, spec := range []crlSpec{
		{number: big.NewInt(1), revoked: revokedSerials(issuer.cert.SerialNumber)},
		{number: big.NewInt(2)},
	} {
		_, err := f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: f.ca.crl(t, spec)})
		require.NoError(t, err)
	}
	f.sql("UPDATE device_credentials SET expires_at = ? WHERE credential_id = ?", time.Now().Add(-time.Minute), x509trust.Fingerprint(first.cert))
	next := reissueLeaf(t, other, first, first.cert.Subject.CommonName)
	f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(next, other))
}

func TestX509RenewalSupersedesUnusedReplacement(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	newer := f.registration(reissueLeaf(t, f.ca, reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName), first.cert.Subject.CommonName))
	result, err := f.register509("pp-x", newer)
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, result.Outcome)
	_, err = f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.ErrorIs(t, err, ErrCredentialNotResolved)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, history[1].PredecessorFingerprint, history[0].PredecessorFingerprint)
	require.False(t, history[1].FirstUsedAt.Valid)
	require.True(t, history[1].SupersededAt.Valid)
	require.Len(t, f.credentialsOf(found.Device.Token), 2)
}

func TestX509RenewalRequiresDerivedDeviceToken(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	f.sql("UPDATE devices SET token = ? WHERE external_id = ?", "operator-token", first.cert.Subject.CommonName)
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.registration(reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)))
}

func TestX509RenewalWithdrawsSuccessors(t *testing.T) {
	for _, action := range []string{"fingerprint", "CRL", "disable"} {
		for _, used := range []bool{false, true} {
			name := "pending"
			if used {
				name = "used"
			}
			t.Run(action+"/"+name, func(t *testing.T) {
				f, first := newRenewalFixture(t, false, 0)
				next, found := stageRenewal(t, f, first)
				if used {
					require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
				}
				pin := x509trust.Fingerprint(first.cert)
				switch action {
				case "fingerprint":
					_, err := f.api.RevokeDeviceCertificate(f.ctx, &DeviceCertificateRevokeRequest{AnchorToken: "maker", FingerprintSha256: &pin})
					require.NoError(t, err)
				case "CRL":
					crl := f.ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(first.cert.SerialNumber)})
					_, err := f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: crl})
					require.NoError(t, err)
				case "disable":
					history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
					require.NoError(t, err)
					require.Len(t, history, 1)
					_, err = f.api.UpdateDeviceCredential(f.ctx, history[0].PredecessorToken,
						&DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
					require.NoError(t, err)
				}
				_, err := f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
				require.ErrorIs(t, err, ErrCredentialRevoked)
			})
		}
	}
}

func TestX509RenewalCRLRevocationSticksThroughGrace(t *testing.T) {
	for _, pinBeforeCRL := range []bool{true, false} {
		name := "pin after CRL replacement"
		if pinBeforeCRL {
			name = "pin before CRL upload"
		}
		t.Run(name, func(t *testing.T) {
			f := renewalProfileFixture(t, false, 600)
			first := newPki(t, f.ca, pkiOpts{cn: "renewing-device", notAfter: time.Now().Add(time.Hour)})
			if pinBeforeCRL {
				_, err := f.register509("pp-x", f.registration(first))
				require.NoError(t, err)
			}
			for _, spec := range []crlSpec{
				{number: big.NewInt(1), revoked: revokedSerials(first.cert.SerialNumber)},
				{number: big.NewInt(2)},
			} {
				_, err := f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: f.ca.crl(t, spec)})
				require.NoError(t, err)
			}
			if !pinBeforeCRL {
				_, err := f.register509("pp-x", f.registration(first))
				require.NoError(t, err)
			}
			pin := x509trust.Fingerprint(first.cert)
			f.sql("UPDATE device_credentials SET expires_at = ? WHERE credential_id = ?", time.Now().Add(-time.Minute), pin)
			f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)))
		})
	}
}

func TestX509RenewalRefusesOCSPAnchor(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	f.sql("UPDATE device_trust_anchors SET ocsp_mode = ? WHERE id = ?", string(x509trust.OCSPEnforceKnown), f.anchor.ID)
	f.refused509(ErrProvisioningRenewalOCSP, "pp-x", f.registration(reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)))
}

func TestCompleteX509RenewalRefusesAnAnchorThatEnabledOCSP(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	f.sql("UPDATE device_trust_anchors SET ocsp_mode = ? WHERE id = ?", string(x509trust.OCSPEnforceKnown), f.anchor.ID)
	require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission), ErrProvisioningRenewalOCSP)
}

func TestX509RenewalChecksExistingSuccessor(t *testing.T) {
	for _, state := range []string{"used", "deleted"} {
		t.Run(state, func(t *testing.T) {
			f, first := newRenewalFixture(t, false, 0)
			next, found := stageRenewal(t, f, first)
			if state == "used" {
				// Put a deliberately inconsistent pending flag on an already
				// used credential to exercise the authoritative history guard.
				require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
				f.sql("UPDATE device_credentials SET certificate_renewal_pending = ? WHERE id = ?", true, found.CredentialId)
			} else {
				f.sql("DELETE FROM device_credentials WHERE id = ?", found.CredentialId)
			}
			newer := f.registration(reissueLeaf(t, f.ca, reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName), first.cert.Subject.CommonName))
			if state == "used" {
				f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", newer)
			} else {
				result, err := f.register509("pp-x", newer)
				require.NoError(t, err)
				require.Equal(t, ProvisionRenewed, result.Outcome)
			}
		})
	}
}

func TestCompleteX509RenewalRefusesChangedAuthority(t *testing.T) {
	for _, failure := range []string{"anchor disabled", "anchor fingerprint", "device disabled", "replacement disabled", "replacement fingerprint"} {
		t.Run(failure, func(t *testing.T) {
			f, first := newRenewalFixture(t, true, 0)
			next, found := stageRenewal(t, f, first)
			switch failure {
			case "anchor disabled":
				f.sql("UPDATE device_trust_anchors SET enabled = ? WHERE id = ?", false, f.anchor.ID)
			case "anchor fingerprint":
				f.sql("UPDATE device_trust_anchors SET fingerprint_sha256 = ? WHERE id = ?", "another-fingerprint", f.anchor.ID)
			case "device disabled":
				f.sql("UPDATE devices SET disabled_at = ? WHERE id = ?", time.Now(), found.Device.ID)
			case "replacement disabled":
				f.sql("UPDATE device_credentials SET enabled = false, certificate_renewal_pending = false WHERE id = ?", found.CredentialId)
			case "replacement fingerprint":
				f.sql("UPDATE device_credentials SET credential_id = ? WHERE id = ?", "another-fingerprint", found.CredentialId)
			}
			require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission), ErrCredentialRevoked)
			history, err := f.api.DeviceCertificateRenewals(f.ctx, found.Device.Token, nil, 10)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.False(t, history[0].FirstUsedAt.Valid)
			require.False(t, history[0].RetiredAt.Valid)
		})
	}
}

func TestCompleteX509RenewalYieldsOnDeviceLockContention(t *testing.T) {
	f, first := newRenewalFixture(t, true, 0)
	next, found := stageRenewal(t, f, first)
	db := f.api.RDB.Database
	queries := db.Callback().Query()
	require.NoError(t, queries.Before("gorm:query").Register("test:busy-renewal-device", func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Table != "devices" {
			return
		}
		require.Equal(t, clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"}, tx.Statement.Clauses["FOR"].Expression)
		tx.AddError(&pgconn.PgError{Code: "55P03"})
	}))
	require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission), ErrX509RenewalBusy)
	require.NoError(t, queries.Remove("test:busy-renewal-device"))
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, next.Verified, time.Now(), nil, confirmX509TestAdmission))
}

func TestX509RenewalRefusesChangedProfileAnchor(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	other := newRootCA(t, "New Maker")
	f.anchor = f.provFixture.anchor("new-maker", other)
	f.ca = other
	f.sql("UPDATE provisioning_profiles SET trust_anchor_id = ? WHERE token = ?", f.anchor.ID, "pp-x")
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.registration(reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)))
}

func TestX509RenewalRefusesIncompletePredecessorRevocation(t *testing.T) {
	for _, failure := range []string{"missing links", "missing leaf", "leaf fingerprint", "missing intermediate", "missing issuer key",
		"no current CRL", "stale CRL", "missing serial"} {
		t.Run(failure, func(t *testing.T) {
			f, first := newRenewalFixture(t, false, 0)
			db := f.api.RDB.DB(f.ctx)
			var predecessor DeviceCredential
			pin := x509trust.Fingerprint(first.cert)
			require.NoError(t, db.Where("credential_id = ?", pin).Take(&predecessor).Error)
			now := time.Now()
			leaf, clear, err := f.api.predecessorRevocationClear(db, f.anchor, &predecessor, now)
			require.NoError(t, err)
			require.True(t, clear)
			switch failure {
			case "missing links":
				f.sql("DELETE FROM device_credential_chain_links WHERE fingerprint = ?", pin)
			case "missing leaf":
				f.sql("UPDATE device_credential_chain_links SET depth = 1 WHERE fingerprint = ?", pin)
			case "leaf fingerprint":
				f.sql("UPDATE device_credential_chain_links SET fingerprint = ? WHERE fingerprint = ?", "another-fingerprint", pin)
			case "missing intermediate":
				leaf.Depth = 2
				require.NoError(t, db.Create(&leaf).Error)
			case "missing issuer key":
				f.sql("UPDATE device_credential_chain_links SET issuer_key = NULL WHERE fingerprint = ?", pin)
			default:
				f.sql("UPDATE device_trust_anchors SET revocation_mode = ? WHERE id = ?", string(x509trust.ModeRequireCurrent), f.anchor.ID)
				if failure != "no current CRL" {
					crl := f.ca.crl(t, crlSpec{number: big.NewInt(1)})
					_, err := f.api.PutDeviceRevocationList(f.ctx, &RevocationListPutRequest{AnchorToken: "maker", Crl: crl})
					require.NoError(t, err)
					if failure == "stale CRL" {
						f.sql("UPDATE device_revocation_lists SET next_update = ?", now.Add(-48*time.Hour))
					} else {
						f.sql("UPDATE device_credential_chain_links SET serial = '' WHERE fingerprint = ?", pin)
					}
				}
			}
			anchor, err := f.api.trustAnchorByToken(f.ctx, "maker")
			require.NoError(t, err)
			_, clear, err = f.api.predecessorRevocationClear(db, anchor, &predecessor, now)
			require.NoError(t, err)
			require.False(t, clear)
		})
	}
}

func TestX509RenewalPolicyRejectsInvalidSettings(t *testing.T) {
	f := newJitFixture(t, ProvisionAllowNew)
	for _, grace := range []int32{-1, maxX509RenewalGraceSeconds + 1} {
		var settings *ProvisioningRefusal
		_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
			GraceSeconds: dcgraphql.OptionalInt32Of(grace),
		})
		require.ErrorAs(t, err, &settings)
		require.Equal(t, ProvisioningCodeInvalid, settings.Code)
		require.ErrorContains(t, err, "graceSeconds")
	}

	f.profile("secret-profile", ProvisionAllowNew)
	for _, policy := range []X509RenewalPolicyInput{
		{Enabled: dcgraphql.OptionalBoolOf(true)},
		{GraceSeconds: dcgraphql.OptionalInt32Of(60)},
		{RetireOnFirstUse: dcgraphql.OptionalBoolOf(true)},
	} {
		_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "secret-profile", policy)
		require.ErrorContains(t, err, "require a certificate provisioning profile")
	}
}

func TestX509RenewalClearsExpiredPendingPinFromCap(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	next, found := stageRenewal(t, f, first)
	f.sql("UPDATE device_credentials SET expires_at = ? WHERE id = ?", time.Now().Add(-time.Minute), found.CredentialId)
	// The pending pin belongs to an older renewal chain whose predecessor
	// has been removed. It is not a successor of the current pin.
	f.sql("UPDATE device_certificate_renewals SET predecessor_credential_id = ? WHERE id = ?", 9001, found.CredentialId)
	_, err := f.api.CreateDeviceCredential(f.ctx, x509Create("manual", found.Device.Token, f.ca.leaf(t, "manual").pem(), "maker"))
	require.NoError(t, err)
	newer := f.registration(reissueLeaf(t, f.ca, reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName), first.cert.Subject.CommonName))
	result, err := f.register509("pp-x", newer)
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, result.Outcome)
	_, err = f.api.ResolveX509Connect(f.ctx, next.Verified.Fingerprint, time.Now())
	require.ErrorIs(t, err, ErrCredentialNotResolved)
	require.Len(t, f.credentialsOf(found.Device.Token), 3)
}
