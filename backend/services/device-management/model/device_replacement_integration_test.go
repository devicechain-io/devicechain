// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Concurrent attempts now compete for the same outgoing generation.
// Force twenty retries of one prepared operation. Only one can commit.
func TestReplaceDeviceConcurrentOnPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.api.SessionKicker = nil
	f.api.Replacement = testBoundary{}
	ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
	defer cancel()
	d := seedReplacementDevice(t, f.api, ctx, "replacement-race")
	seedCredential(t, f.api, ctx, d.Token, "original", "original-bearer-0123456789abcdefghij", true, nil)
	op, err := f.api.prepareUnit(ctx, d, "operator", nil)
	require.NoError(t, err)
	require.NoError(t, f.api.exchangeUnit(ctx, op))
	pool, err := f.mgr.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(25)
	tx, waiting := holdDeviceRow(t, f.api, ctx, d.ID)
	const writers = 20
	errs := make(chan error, writers)
	for range writers {
		go func() {
			_, err := f.api.ResumeReplacement(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now(), op.binding())
			errs <- err
		}()
	}
	waiting()
	require.NoError(t, tx.Commit().Error)
	wins := 0
	for range writers {
		err := <-errs
		if err == nil {
			wins++
		} else {
			require.ErrorIs(t, err, unitswap.ErrBlocked)
		}
	}
	require.Equal(t, 1, wins)
	var journal []DeviceReplacement
	db := f.api.RDB.DB(ctx)
	require.NoError(t, db.Where("device_id = ?", d.ID).Find(&journal).Error)
	require.Len(t, journal, 1)
	require.Equal(t, []string{"original"}, journal[0].RetiredCredentialTokenList())
	var live []DeviceCredential
	require.NoError(t, db.Where("device_id = ? AND enabled", d.ID).Find(&live).Error)
	require.Len(t, live, 1)
	require.Equal(t, journal[0].NewCredentialToken, live[0].Token)
}

func TestReplacementOldWriterVetoPostgres(t *testing.T) {
	mgr := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcunit%d", time.Now().UnixNano()), schema.Migrations)
	api := NewApi(mgr)
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	ctx := core.WithTenant(t.Context(), "one")
	d := seedReplacementDevice(t, api, ctx, "old")
	seedCredential(t, api, ctx, d.Token, "original", "original-bearer-0123456789abcdefghij", true, nil)
	db := mgr.DB(ctx)
	op, err := api.prepareUnit(ctx, d, "operator", nil)
	require.NoError(t, err)
	sys := mgr.Database.WithContext(core.WithSystemContext(ctx))
	for range 2 {
		require.NoError(t, schema.NewUnitReplacementSchema().Migrate(sys))
	}
	// A legacy transaction retires the credential then journals. Even a
	// guessed operation name and transaction stamp cannot replace owner ACKs.
	attempt := func(name, stamp bool) {
		t.Helper()
		err := db.Transaction(func(tx *gorm.DB) error {
			if _, err := rdb.LockPinned[Device](tx, d.ID, "UPDATE"); err != nil {
				return err
			}
			if name {
				require.NoError(t, tx.Exec("SELECT set_config('devicechain.replacement_operation', ?, true)", op.Operation).Error)
			}
			if stamp {
				require.NoError(t, operationRow(tx, op.binding()).Update("qualified_xid", gorm.Expr("pg_current_xact_id()::text")).Error)
			}
			require.NoError(t, tx.Model(&DeviceCredential{}).Where("device_id = ?", d.ID).Update("enabled", false).Error)
			return tx.Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES (?, ?, clock_timestamp(),'[]','incoming','ACCESS_TOKEN')`, d.TenantId, d.ID).Error
		})
		require.Equal(t, "23514", rdb.SQLState(err), "legacy credential change committed or failed for the wrong reason: %v", err)
		var cred DeviceCredential
		require.NoError(t, db.Where("device_id = ?", d.ID).Take(&cred).Error)
		require.True(t, cred.Enabled)
	}
	attempt(false, false)
	// A session that switches ordinary triggers off (replication role replica) is still vetoed.
	replica := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("SET LOCAL session_replication_role = replica").Error)
		require.NoError(t, tx.Model(&DeviceCredential{}).Where("device_id = ?", d.ID).Update("enabled", false).Error)
		return tx.Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES (?, ?, clock_timestamp(),'[]','incoming','ACCESS_TOKEN')`, d.TenantId, d.ID).Error
	})
	require.Equal(t, "23514", rdb.SQLState(replica), "a replica-role writer bypassed the veto: %v", replica)
	require.NoError(t, schema.CheckUnitVeto(sys))
	for _, weaker := range []string{"DISABLE TRIGGER", "ENABLE TRIGGER", "ENABLE REPLICA TRIGGER"} {
		require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`ALTER TABLE "device-management".device_replacements ` + weaker + ` block_unprepared_replacement`).Error; err != nil {
				return err
			}
			require.Error(t, schema.CheckUnitVeto(tx), weaker)
			return tx.Exec(`ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement`).Error
		}))
	}
	// Drift ENABLE ALWAYS cannot repair: another event, or the function gone. The check answers
	// with the repair (never a regprocedure cast error), and the documented repair, deleting the
	// one migration row and re-running the chain, restores the veto.
	for _, drift := range []string{
		`CREATE OR REPLACE TRIGGER block_unprepared_replacement BEFORE UPDATE ON "device-management".device_replacements
 FOR EACH ROW EXECUTE FUNCTION "device-management".block_unprepared_replacement()`,
		`DROP FUNCTION "device-management".block_unprepared_replacement() CASCADE`,
	} {
		require.NoError(t, sys.Exec(drift).Error)
		err := schema.CheckUnitVeto(sys)
		require.Error(t, err, drift)
		require.Contains(t, err.Error(), `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033'`)
		deleted := sys.Exec(`DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033'`)
		require.NoError(t, deleted.Error)
		require.EqualValues(t, 1, deleted.RowsAffected)
		require.NoError(t, mgr.ExecuteInitialize(context.Background()))
		require.NoError(t, schema.CheckUnitVeto(sys), "the repair did not restore the veto after %s", drift)
	}
	attempt(true, true)
	require.NoError(t, api.exchangeUnit(ctx, op))
	attempt(false, false)
	attempt(true, false)
	attempt(false, true)
	result, err := api.ResumeReplacement(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now(), op.binding())
	require.NoError(t, err)
	var saved UnitReplacement
	require.NoError(t, operationRow(db, op.binding()).Take(&saved).Error)
	require.Equal(t, result.Replacement.ID, *saved.Generation)
	require.NotNil(t, saved.CommandsReleased)
	require.NotNil(t, saved.UpdatesReleased)
	attemptReplay := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("SELECT set_config('devicechain.replacement_operation', ?, true)", op.Operation).Error)
		require.NoError(t, operationRow(tx, op.binding()).Update("qualified_xid", gorm.Expr("pg_current_xact_id()::text")).Error)
		return tx.Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES (?, ?, clock_timestamp(),'[]','next','ACCESS_TOKEN')`, d.TenantId, d.ID).Error
	})
	require.Equal(t, "23514", rdb.SQLState(attemptReplay))
}
