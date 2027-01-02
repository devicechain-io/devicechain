// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func diagnosticQuotaFixture(t *testing.T) (*Api, *gorm.DB, uint) {
	t.Helper()
	api := newDeleteEmitTestApi(t)
	db := api.RDB.DB(core.WithTenant(t.Context(), "sample"))
	require.NoError(t, api.RDB.Database.AutoMigrate(&DiagnosticQuota{}, &DiagnosticRequest{}, &DiagnosticAttempt{}, &DiagnosticDeletion{}, &rdb.PurgedTenant{}, &secrets.Secret{}))
	device := &Device{}
	device.Token = "sample-device"
	require.NoError(t, db.Create(device).Error)
	return api, db, device.ID
}

func reserveDiagnostic(db *gorm.DB, r DiagnosticRequest, a DiagnosticAttempt) error {
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	if err != nil {
		return err
	}
	return ReserveDiagnostic(db, r, &a, secrets.NewStore(db, kp))
}

func diagnosticInput(id uint, key string) (DiagnosticRequest, DiagnosticAttempt) {
	size, digest := int64(10), strings.Repeat("a", 64)
	r := DiagnosticRequest{DeviceID: id, RequestID: key, RetryID: key, Kind: "crash", SizeBytes: &size,
		SHA256: &digest, ExpiresAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	a := DiagnosticAttempt{TenantId: "sample", DeviceID: id, RequestID: key, AttemptID: key, ObjectRef: key, SecretName: key}
	return r, a
}

func TestDiagnosticPendingDeletionKeepsCharge(t *testing.T) {
	_, db, id := diagnosticQuotaFixture(t)
	r, a := diagnosticInput(id, "first")
	require.NoError(t, db.Create(&DiagnosticQuota{ChargedFiles: 99, ChargedBytes: diagnosticCapacity - 38}).Error)
	require.NoError(t, reserveDiagnostic(db, r, a))
	require.NoError(t, finishDiagnostic(db, a, releaseDiagnostic))
	var charged DiagnosticQuota
	require.NoError(t, db.Take(&charged).Error)
	require.EqualValues(t, 100, charged.ChargedFiles)
	require.EqualValues(t, diagnosticCapacity, charged.ChargedBytes)
	next, b := diagnosticInput(id, "second")
	require.ErrorIs(t, reserveDiagnostic(db, next, b), errDiagnosticLimit)
	var job DiagnosticDeletion
	require.NoError(t, db.Take(&job).Error)
	require.EqualValues(t, 38, job.ChargedBytes)
	require.NoError(t, ConfirmDiagnosticDeletion(db, job))
	require.Error(t, ConfirmDiagnosticDeletion(db, job))
	require.NoError(t, reserveDiagnostic(db, next, b))
}

func TestDiagnosticDatabaseExpiry(t *testing.T) {
	_, db, id := diagnosticQuotaFixture(t)
	// WallNow uses this database fixture clock only on SQLite.
	now := time.Date(2038, 1, 2, 0, 0, 0, 0, time.UTC)
	db = db.Session(&gorm.Session{NowFunc: func() time.Time { return now }})
	r, a := diagnosticInput(id, "lease")
	r.ExpiresAt = now.Add(time.Minute)
	require.NoError(t, reserveDiagnostic(db, r, a))
	require.ErrorIs(t, finishDiagnostic(db, a, expireDiagnostic), errDiagnosticStale)
	now = r.ExpiresAt
	require.ErrorIs(t, finishDiagnostic(db, a, confirmDiagnostic), errDiagnosticStale)
	require.NoError(t, finishDiagnostic(db, a, expireDiagnostic))
}

func TestDiagnosticRetryDescription(t *testing.T) {
	_, db, id := diagnosticQuotaFixture(t)
	r, a := diagnosticInput(id, "offer")
	require.NoError(t, reserveDiagnostic(db, r, a))
	require.NoError(t, finishDiagnostic(db, a, releaseDiagnostic))
	_, b := diagnosticInput(id, "retry")
	b.RequestID = r.RequestID
	other := strings.Repeat("b", 64)
	r.SHA256 = &other
	require.ErrorIs(t, reserveDiagnostic(db, r, b), errDiagnosticStale)
	r, _ = diagnosticInput(id, "offer")
	require.NoError(t, reserveDiagnostic(db, r, b))
	require.Error(t, finishDiagnostic(db, a, confirmDiagnostic))
	require.NoError(t, finishDiagnostic(db, b, confirmDiagnostic))
	require.Error(t, finishDiagnostic(db, b, releaseDiagnostic))
}

func TestDiagnosticDeviceErasure(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		api, db, id := diagnosticQuotaFixture(t)
		r, a := diagnosticInput(id, "erase")
		require.NoError(t, reserveDiagnostic(db, r, a))
		if legacy {
			require.NoError(t, db.Unscoped().Delete(&Device{}, id).Error)
			require.NoError(t, reconcileDiagnosticDevice(db))
		} else {
			ok, err := api.DeleteDevice(db.Statement.Context, "sample-device")
			require.NoError(t, err)
			require.True(t, ok)
		}
		for _, table := range []any{&DiagnosticAttempt{}, &DiagnosticRequest{}, &secrets.Secret{}} {
			var n int64
			require.NoError(t, db.Unscoped().Model(table).Count(&n).Error)
			require.Zero(t, n)
		}
		var job DiagnosticDeletion
		require.NoError(t, db.Take(&job).Error)
		require.Equal(t, a.ObjectRef, job.ObjectRef)
		require.Error(t, finishDiagnostic(db, a, confirmDiagnostic))
	}
}
