// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

// A retirement that commits while an enrollment of the same certificate waits on the pin's
// unique index must still refuse that enrollment. The enrollment cannot see the retirement before
// its insert (it is not committed yet); the insert then waits for the retirement to remove the
// old pin, and only a recheck AFTER the insert can see the retirement and roll the new pin back.
//
// The interleaving is forced: a transaction holds the retirement uncommitted, the enrollment is
// observed blocked on that transaction at its INSERT, and only then does the retirement commit.
// A check moved back before the insert, or dropped, enrolls the retired certificate here.
func TestX509EnrollmentRechecksRetirementAfterWaitingOnThePinInsert(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{
		Enabled:          dcgraphql.OptionalBoolOf(true),
		RetireOnFirstUse: dcgraphql.OptionalBoolOf(true),
	})
	require.NoError(t, err)
	f.api.SessionKicker = nil
	first := newPki(t, f.ca, pkiOpts{cn: "retired-during-enrollment", notAfter: time.Now().Add(2 * time.Hour)})
	created, err := f.registerLeaf(first)
	require.NoError(t, err)
	renewed, err := f.registerLeaf(reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName))
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, renewed.Outcome)
	fingerprint := x509trust.Fingerprint(first.cert)
	var owner Device
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("token = ?", created.DeviceToken).Take(&owner).Error)
	var predecessor DeviceCredential
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("device_id = ? AND credential_id = ?", owner.ID, fingerprint).
		Take(&predecessor).Error)
	target, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "enroll-target", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)

	// The retirement, held uncommitted with the old pin already removed.
	holder := f.api.RDB.DB(f.ctx).Begin()
	require.NoError(t, holder.Error)
	committed := false
	t.Cleanup(func() {
		if !committed {
			holder.Rollback()
		}
	})
	var holderPid int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Scan(&holderPid).Error)
	var anchor DeviceTrustAnchor
	require.NoError(t, holder.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", f.anchor.ID).Take(&anchor).Error)
	require.NoError(t, f.api.retireX509Predecessor(holder, &anchor, &owner, predecessor.ID, time.Now().UTC(), false))

	leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: first.cert.Raw}))
	anchorToken := f.anchor.Token
	done := make(chan error, 1)
	go func() {
		_, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
			Token: "pin-during-retirement", DeviceToken: target.Token, CredentialType: string(CredentialX509Certificate),
			TrustAnchorToken: &anchorToken, CertificatePem: &leafPEM, Enabled: true,
		})
		done <- err
	}()
	waitForPinInsertBlockedBy(t, f.api.RDB.DB(core.WithSystemContext(context.Background())), holderPid, done)

	require.NoError(t, holder.Commit().Error)
	committed = true
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the enrollment never finished after the retirement committed")
	}
	require.ErrorIs(t, err, ErrProvisioningRevoked, "a certificate retired while its pin insert waited was enrolled")
	var pins int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).Where("credential_id = ?", fingerprint).Count(&pins).Error)
	require.Zero(t, pins, "the retired certificate is still pinned")
}

// waitForPinInsertBlockedBy returns once a backend's INSERT into device_credentials waits on a
// lock holder holds. It fails if the enrollment finishes first: it did not reach the wait.
func waitForPinInsertBlockedBy(t *testing.T, db *gorm.DB, holder int, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("the enrollment finished without waiting on the retirement's pin delete: %v", err)
		default:
		}
		var queries []string
		require.NoError(t, db.Raw(`SELECT query FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND ? = ANY(pg_blocking_pids(pid))`, holder).
			Scan(&queries).Error)
		for _, q := range queries {
			if strings.HasPrefix(strings.TrimSpace(q), "INSERT INTO ") && strings.Contains(q, `"device_credentials"`) {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the enrollment never waited at its pin insert; the interleaving under test was never built")
}
