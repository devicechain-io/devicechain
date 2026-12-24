// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func beforePolicyCheck(t *testing.T) (*gorm.DB, func() error) {
	t.Helper()
	end := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270405000103" })
	require.Positive(t, end)
	_, db, _ := claimsStoreThrough(t, end)
	return db, func() error {
		// The system handle's context carries the instance scope a migration
		// runs under; deriving from t.Context() would drop it.
		// Shorter than the helper's quiet period. A probe that counts
		// ordinary writers as blockers cannot pass the replay.
		ctx, cancel := context.WithTimeout(db.Statement.Context, 2*time.Second)
		defer cancel()
		return gormigrate.New(db.WithContext(ctx), rdb.MigrationOptions("user-management"), schema.Migrations[:end+1]).Migrate()
	}
}

func policyCheckState(t *testing.T, db *gorm.DB, validated, recorded bool) int64 {
	t.Helper()
	var oid int64
	var valid, marked bool
	require.NoError(t, db.Raw(`SELECT oid, convalidated,
		EXISTS (SELECT FROM user_management_migrations WHERE id = '20270405000103')
		FROM pg_constraint WHERE conrelid = 'iam_control_admission_policy_revisions'::regclass
		AND conname = 'iam_control_admission_policy_revisions_requested_check'`).Row().Scan(&oid, &valid, &marked))
	require.Equal(t, validated, valid, "CHECK validation")
	require.Equal(t, recorded, marked, "migration marker")
	return oid
}

func TestClaimsV20PolicyCheckValidationLock(t *testing.T) {
	db, migrate := beforePolicyCheck(t)
	seen := false
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:validation", func(tx *gorm.DB) {
		if tx.Error != nil || !strings.Contains(tx.Statement.SQL.String(), "VALIDATE CONSTRAINT iam_control_admission_policy_revisions_requested_check") {
			return
		}
		// The scan has completed and its transaction still owns every
		// lock. An old writer must be able to commit before it releases.
		var modes []string
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Raw(`SELECT mode FROM pg_locks
			WHERE pid=pg_backend_pid() AND granted AND locktype='relation'
			AND relation='iam_control_admission_policy_revisions'::regclass`).Scan(&modes).Error)
		require.Contains(t, modes, "ShareUpdateExclusiveLock")
		ctx, cancel := context.WithTimeout(db.Statement.Context, time.Second)
		defer cancel()
		require.NoError(t, v118InstancePolicy(db.WithContext(ctx)))
		seen = true
	}))
	err := migrate()
	require.NoError(t, db.Callback().Raw().Remove("test:validation"))
	require.NoError(t, err)
	require.True(t, seen)
	policyCheckState(t, db, true, true)
}

func TestClaimsV20PolicyCheckRefusesInvalidHistory(t *testing.T) {
	db, migrate := beforePolicyCheck(t)
	// Legal under the v1.18.0 CHECK, though never emitted by its setter.
	require.NoError(t, v118AppendMode(db, "", "INHERIT"))
	for range 2 {
		err := migrate()
		require.Equal(t, "23514", rdb.SQLState(err))
		policyCheckState(t, db, false, false)
		var mode string
		require.NoError(t, db.Raw(`SELECT requested FROM iam_control_admission_policy_revisions
			WHERE tenant_id='' AND revision=1`).Row().Scan(&mode))
		require.Equal(t, "INHERIT", mode)
	}
	// Another unvalidated CHECK of the same name is not resumable.
	require.NoError(t, db.Exec(`ALTER TABLE iam_control_admission_policy_revisions
		DROP CONSTRAINT iam_control_admission_policy_revisions_requested_check,
		ADD CONSTRAINT iam_control_admission_policy_revisions_requested_check CHECK (requested <> '') NOT VALID`).Error)
	require.ErrorContains(t, migrate(), "unexpected journal catalog")
	policyCheckState(t, db, false, false)
}

func TestClaimsV20PolicyCheckProviderTransaction(t *testing.T) {
	db, _ := beforePolicyCheck(t)
	old := policyCheckState(t, db, true, false)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, schema.NewControlPolicyV20().Migrate(tx))
	require.NotEqual(t, old, policyCheckState(t, tx, true, false))
	require.NoError(t, tx.Rollback().Error)
	require.Equal(t, old, policyCheckState(t, db, true, false))
}

// A conflicting lock held past the 5 s lock timeout fails the validation, and the failed run
// leaves nothing half done: the CHECK is staged but unvalidated and the marker is not
// written. Once the holder is gone the next run finishes it.
func TestClaimsV20PolicyCheckLockTimeoutResumes(t *testing.T) {
	db, _ := beforePolicyCheck(t)
	end := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270405000103" })
	migrate := func() error {
		// Longer than the 5 s lock timeout, which is what this test waits out.
		ctx, cancel := context.WithTimeout(db.Statement.Context, 30*time.Second)
		defer cancel()
		return gormigrate.New(db.WithContext(ctx), rdb.MigrationOptions("user-management"), schema.Migrations[:end+1]).Migrate()
	}
	var holder *gorm.DB
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:hold_validation_lock", func(tx *gorm.DB) {
		if holder == nil && tx.Error == nil && strings.Contains(tx.Statement.SQL.String(), "VALIDATE CONSTRAINT") {
			holder = db.Session(&gorm.Session{NewDB: true}).Begin()
			// SHARE UPDATE EXCLUSIVE conflicts with itself, so validation has to queue.
			tx.AddError(holder.Exec("LOCK TABLE iam_control_admission_policy_revisions IN SHARE UPDATE EXCLUSIVE MODE").Error)
		}
	}))
	started := time.Now()
	err := migrate()
	require.NoError(t, db.Callback().Raw().Remove("test:hold_validation_lock"))
	require.NotNil(t, holder)
	require.NoError(t, holder.Rollback().Error)
	require.Error(t, err)
	require.Equal(t, "55P03", rdb.SQLState(err), "validation did not fail with lock_not_available: %v", err)
	require.GreaterOrEqual(t, time.Since(started), 5*time.Second, "the failure came before the lock timeout")
	policyCheckState(t, db, false, false)

	require.NoError(t, migrate())
	policyCheckState(t, db, true, true)
}
