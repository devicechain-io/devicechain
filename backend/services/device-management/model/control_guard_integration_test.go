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
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresControlGuardShadowRollAndReplay(t *testing.T) {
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
	state, err := schema.DeviceGuardV118().Inspect(db)
	require.NoError(t, err)
	require.Equal(t, controljournal.GuardDormant, state)
	// Use one physical connection across the arm, as a pod with a
	// cached whole-row policy query does. A lost migration marker replays.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		const warmed = `SELECT * FROM "device-management".control_admission_policies LIMIT 1`
		for range 2 {
			rows, err := conn.Raw(warmed).Rows()
			require.NoError(t, err)
			require.NoError(t, rows.Close())
			require.NoError(t, schema.NewControlGuardArmSchema().Migrate(conn))
			assertDeviceControlGuardCatalog(t, conn)
		}
		return nil
	}))
	var staged int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".control_activation_stages`).Scan(&staged).Error)
	require.Zero(t, staged)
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
	require.NoError(t, api.FlushControlObservations(ctx))
	deleted, err := api.DeleteDevice(ctx, "d-humid")
	require.NoError(t, err)
	require.True(t, deleted)
	seedDevice(t, api, ctx, "old-orphan")
	setSharedClimate(t, api, ctx, "old-orphan", "legacy")
	orphan := controlDeviceID(t, api, ctx, "old-orphan")
	require.NoError(t, db.Exec("DELETE FROM devices WHERE id = ? AND tenant_id = ?", orphan, tenant).Error)
	require.NoError(t, api.SweepDeviceAttributeOrphans(ctx))
	remaining, err := api.CountOrphanedDeviceAttributes(ctx)
	require.NoError(t, err)
	require.Zero(t, remaining)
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
	tx := enforcingGuardTx(t, db, tenant)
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
	require.Equal(t, "DCC01", rdb.SQLState(marked("", insertActive)))
	require.Equal(t, "DCC01", rdb.SQLState(marked("16:3:"+tenant, insertActive)))
	require.Equal(t, "DCC01", rdb.SQLState(marked("17:2:"+tenant, insertActive)))
	require.Equal(t, "DCC01", rdb.SQLState(marked("17:3:other", insertActive)))
	require.NoError(t, marked("17:3:"+tenant, insertActive))
	// A successful nested GORM transaction keeps its local settings until the outer
	// transaction ends. Reset explicitly to emulate the next writer's transaction.
	require.NoError(t, tx.Exec(`SELECT set_config('devicechain.control_write', '', true)`).Error)
	require.Equal(t, "DCC01", rdb.SQLState(marked("", update)))
	require.Equal(t, "DCC01", rdb.SQLState(marked("", deleteRow)))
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
	require.Equal(t, "DCC01", rdb.SQLState(marked("", insertActive)), "purge covers DELETE only")

	// An ENFORCE projection with no valid stamp refuses every write, even
	// one whose marker formats exactly from that stamp, and nothing persists.
	for _, stamp := range []struct {
		epoch    any
		revision int64
		marker   string
	}{
		{nil, 3, ":3:"}, {int64(0), 3, "0:3:"}, {int64(-1), 3, "-1:3:"},
		{int64(17), 0, "17:0:"}, // revision CHECK (>= 0) leaves no negative revision to plant
	} {
		require.NoError(t, tx.Exec(`UPDATE "device-management".control_admission_policies
SET activation_epoch = ?, revision = ? WHERE tenant_id = ?`, stamp.epoch, stamp.revision, tenant).Error)
		require.Equal(t, "DCC01", rdb.SQLState(marked(stamp.marker+tenant, insertActive)), "%+v", stamp)
		var rows int64
		require.NoError(t, tx.Raw(`SELECT count(*) FROM "device-management".entity_attributes
WHERE tenant_id = ? AND entity_id = ?`, tenant, fixtureID).Scan(&rows).Error)
		require.Zero(t, rows, "%+v", stamp)
	}
}

func enforcingGuardTx(t *testing.T, db *gorm.DB, tenant string) *gorm.DB {
	t.Helper()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { _ = tx.Rollback().Error })
	// Only this rolled-back fixture may remove the constraints and force a tenant.
	require.NoError(t, tx.Exec(`ALTER TABLE "device-management".control_admission_policies
DROP CONSTRAINT control_guard_shadow_only, DROP CONSTRAINT control_admission_policies_effective_check`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "device-management".control_admission_policies
(tenant_id, requested, effective, revision, activation_epoch) VALUES (?, 'SHADOW', 'ENFORCE', 3, 17)`, tenant).Error)
	return tx
}

func TestClaimsFirstPrepareWaitsForWriterOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(ctx)
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	active, err := attributeActivation(writer)
	require.NoError(t, err)
	require.False(t, active.Verified)
	prepare := db.Begin()
	require.NoError(t, prepare.Error)
	defer prepare.Rollback()
	require.NoError(t, prepare.Exec("SET LOCAL lock_timeout = '250ms'").Error)
	stage := &controljournal.ActivationStage{TenantId: tenant, PreparedEpoch: 17, PreparedRevision: 3}
	require.Equal(t, "55P03", rdb.SQLState(prepare.Create(stage).Error))
	require.NoError(t, writer.Rollback().Error)
	retry := db.Begin()
	require.NoError(t, retry.Error)
	defer retry.Rollback()
	require.NoError(t, retry.Create(stage).Error)
}

func TestClaimsWriterAndCleanupOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	id := controlDeviceID(t, api, ctx, "d-arid")
	orphan := controlDeviceID(t, api, ctx, "d-humid")
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	tx := asRunnerTx(enforcingGuardTx(t, db, tenant).WithContext(ctx))
	write := func(kind control.Kind) error {
		value := "changed"
		_, err := api.applyAttributePatchTx(ctx, tx, "device", id, AttributePatch{
			{Scope: "SHARED", Key: "climate", ValueType: "STRING", Value: &value, LastUpdated: time.Now()},
		}, attributeStampFor(ctx), attributeControlAttempt{kind: kind})
		return err
	}
	var refusal *ConfigurationRefusal
	require.ErrorAs(t, write(control.KindBulk), &refusal)
	require.Equal(t, control.CodeControlHold, refusal.Code)
	require.NoError(t, write(control.KindDirect))
	var acquired bool
	require.NoError(t, db.Raw("SELECT pg_try_advisory_xact_lock(?)", controlClaimsKey(tenant)).Scan(&acquired).Error)
	require.False(t, acquired, "an exclusive claim writer must wait for the effect transaction")

	// The outer transaction keeps local settings. Clear the admitted write's
	// marker before each cleanup so neither can borrow another writer's stamp.
	const clearMarker = "SELECT set_config('devicechain.control_write', '', true)"
	require.NoError(t, tx.Exec(clearMarker).Error)
	require.NoError(t, tx.Exec("DELETE FROM devices WHERE id = ? AND tenant_id = ?", orphan, tenant).Error)
	require.NoError(t, markAttributeOrphanSweep(tx))
	n, err := deleteAttributeOrphanBatch(tx, "entity_attributes")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, tx.Exec(clearMarker).Error)
	require.NoError(t, refuseDeleteOfGateway(tx, id))
	require.NoError(t, deleteEntityAttributesOnTx(tx, entity.TypeDevice, id))
	var left int64
	require.NoError(t, tx.Unscoped().Model(&EntityAttribute{}).Where("entity_id IN ?", []uint{id, orphan}).Count(&left).Error)
	require.Zero(t, left)
}

func assertDeviceControlGuardCatalog(t *testing.T, db *gorm.DB) {
	t.Helper()
	state, err := schema.DeviceGuardV118().Inspect(db)
	require.NoError(t, err)
	require.Equal(t, controljournal.GuardArmed, state)
}
