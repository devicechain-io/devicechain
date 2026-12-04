// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresControlGuardShadowRollAndRollback(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)
	// controlPG seeded pre-existing SHARED rows using the previous release's protocol.
	// The hold commits between that write and the writes by both generations of worker.
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	var original string
	require.NoError(t, db.Raw(`SELECT prosrc FROM pg_catalog.pg_proc WHERE oid = '"device-management".dc_require_attr_protocol()'::regprocedure`).Scan(&original).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`DROP TRIGGER dc_enforce_control_write ON "device-management".entity_attributes`).Error)
		require.NoError(t, tx.Exec(`ALTER TABLE "device-management".control_admission_policies DROP COLUMN activation_epoch`).Error)
		require.NoError(t, schema.NewControlGuardSchema().Migrate(tx))
		return schema.NewControlGuardSchema().Migrate(tx)
	}))
	assertDeviceControlGuardCatalog(t, db)
	var after string
	require.NoError(t, db.Raw(`SELECT prosrc FROM pg_catalog.pg_proc WHERE oid = '"device-management".dc_require_attr_protocol()'::regprocedure`).Scan(&after).Error)
	require.Equal(t, schema.AttributeWriterProtocolFunctionSource, original)
	require.Equal(t, original, after)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".control_admission_policies
(tenant_id, requested, effective, revision) VALUES (?, 'INHERIT', 'SHADOW', 1)`, tenant).Error)
	require.Error(t, db.Exec(`UPDATE "device-management".control_admission_policies SET activation_epoch = 17 WHERE tenant_id = ?`, tenant).Error)

	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec(`LOCK TABLE "device-management".control_admission_policies IN ACCESS EXCLUSIVE MODE`).Error)
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	oldWorkerWrite := func(value string) {
		t.Helper()
		require.NoError(t, protocolTx(t, db.WithContext(bounded), true, func(tx *gorm.DB) error {
			out := tx.Exec(`UPDATE "device-management".entity_attributes SET value = ?
WHERE tenant_id = ? AND entity_type = 'device' AND scope = 'SHARED' AND attr_key = 'climate'`, value, tenant)
			require.Greater(t, out.RowsAffected, int64(0))
			return out.Error
		}))
	}
	oldWorkerWrite("legacy-mixed")
	setSharedClimate(t, api, bounded, "d-arid", "v112-mixed")
	oldWorkerWrite("legacy-rollback")
	require.NoError(t, lock.Rollback().Error)
	require.NoError(t, api.FlushControlObservations(ctx))
	require.NoError(t, api.ControlJournal.Close(ctx))
	require.False(t, control.Enforced)
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, time.Now().UTC(), nil)
	require.NoError(t, err)
	var left int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".entity_attributes WHERE tenant_id = ?`, tenant).Scan(&left).Error)
	require.Zero(t, left)
	assertDeviceControlGuardCatalog(t, db)
}

func TestPostgresControlGuardEnforcingFixture(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	assertDeviceControlGuardCatalog(t, db)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { _ = tx.Rollback().Error })
	// Only this rolled-back fixture may remove the v1.12 constraints and arm a tenant.
	require.NoError(t, tx.Exec(`ALTER TABLE "device-management".control_admission_policies
DROP CONSTRAINT control_guard_shadow_only, DROP CONSTRAINT control_admission_policies_effective_check`).Error)
	require.NoError(t, tx.Exec(`ALTER TABLE "device-management".entity_attributes ENABLE ALWAYS TRIGGER dc_enforce_control_write`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "device-management".control_admission_policies
(tenant_id, requested, effective, revision, activation_epoch) VALUES (?, 'SHADOW', 'ENFORCE', 3, 17)`, tenant).Error)
	const fixtureID = 322211100
	insert := func(tx *gorm.DB, tenant string) error {
		return tx.Exec(protocolInsert, tenant, "device", fixtureID, "SHARED", "fixture").Error
	}
	update := func(tx *gorm.DB) error {
		return tx.Exec(`UPDATE "device-management".entity_attributes SET scope = 'SERVER'
WHERE tenant_id = ? AND entity_id = ?`, tenant, fixtureID).Error
	}
	deleteRow := func(tx *gorm.DB) error {
		return tx.Exec(`DELETE FROM "device-management".entity_attributes WHERE tenant_id = ? AND entity_id = ?`, tenant, fixtureID).Error
	}
	marked := func(marker string, operation func(*gorm.DB) error) error {
		return protocolTx(t, tx, true, func(tx *gorm.DB) error {
			if marker != "" {
				if err := tx.Exec(`SELECT set_config('devicechain.control_write', ?, true)`, marker).Error; err != nil {
					return err
				}
			}
			return operation(tx)
		})
	}
	insertActive := func(tx *gorm.DB) error { return insert(tx, tenant) }
	require.Equal(t, "DCC01", attributeSQLState(marked("", insertActive)))
	require.Equal(t, "DCC01", attributeSQLState(marked("16:3:"+tenant, insertActive)))
	require.Equal(t, "DCC01", attributeSQLState(marked("17:2:"+tenant, insertActive)))
	require.Equal(t, "DCC01", attributeSQLState(marked("17:3:other", insertActive)))
	require.NoError(t, marked("17:3:"+tenant, insertActive))
	// A successful nested GORM transaction keeps its local settings until the outer
	// transaction ends. Reset explicitly to emulate the next writer's transaction.
	require.NoError(t, tx.Exec(`SELECT set_config('devicechain.control_write', '', true)`).Error)
	require.Equal(t, "DCC01", attributeSQLState(marked("", update)))
	require.Equal(t, "DCC01", attributeSQLState(marked("", deleteRow)))
	require.NoError(t, marked("17:3:"+tenant, update))
	require.NoError(t, marked("17:3:"+tenant, func(tx *gorm.DB) error {
		return tx.Exec(`UPDATE "device-management".entity_attributes SET scope = 'SHARED'
WHERE tenant_id = ? AND entity_id = ?`, tenant, fixtureID).Error
	}))
	require.NoError(t, tx.Exec(`SELECT set_config('devicechain.control_write', '', true)`).Error)
	require.NoError(t, marked("", func(tx *gorm.DB) error { return insert(tx, "other-shadow") }))
	plan, err := tenantpurge.Classify(core.WithSystemContext(context.Background()), tx)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	require.NoError(t, plan.BeforeDelete(tx, tenant))
	require.NoError(t, deleteRow(tx), "purge must work while the activation record still exists")
	require.Equal(t, "DCC01", attributeSQLState(marked("", insertActive)), "purge covers DELETE only")
}

func assertDeviceControlGuardCatalog(t *testing.T, db *gorm.DB) {
	t.Helper()
	var matches int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
WHERE t.tgrelid = '"device-management".entity_attributes'::regclass AND t.tgname = 'dc_enforce_control_write'
  AND NOT t.tgisinternal AND t.tgtype = 31 AND t.tgenabled = 'D' AND t.tgqual IS NULL
  AND p.oid = '"device-management".dc_require_control_write()'::regprocedure AND p.prosrc = ?`, schema.DeviceControlGuardFunctionSource).Scan(&matches).Error)
	require.Equal(t, 1, matches)
}
