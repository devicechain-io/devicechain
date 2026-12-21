// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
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
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20DMWarmPolicyAndLegacyWriter(t *testing.T) {
	api, ctx, tenant := controlPGOn(t, postgresRdbManagerWithMigrations(t, "dcclaimsbridge", schema.Migrations))
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)
	require.NoError(t, schema.NewControlHoldIntentSchema().Migrate(db))
	require.NoError(t, schema.NewControlHoldIntentSchema().Migrate(db))
	require.NoError(t, schema.CheckControlGuardV20(db))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DROP INDEX "device-management".control_hold_outstanding`).Error; err != nil {
			return err
		}
		require.Error(t, schema.CheckControlGuardV20(tx))
		return tx.Exec(`CREATE UNIQUE INDEX control_hold_outstanding ON "device-management".control_hold_intents (tenant_id) WHERE NOT reopened`).Error
	}))
	row := holdIntent{TenantId: tenant, RequestID: "00000000-0000-4000-8000-000000000001", StartedAt: time.Now(), Phase: holdPending, Request: []byte("request"), Seal: []byte("seal")}
	require.NoError(t, api.RDB.DB(ctx).Create(&row).Error)
	// controlPG seeded pre-existing SHARED rows using the previous release's protocol.
	// The hold commits between that write and the writes by both generations of worker.
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	var original string
	require.NoError(t, db.Raw(`SELECT prosrc FROM pg_catalog.pg_proc WHERE oid = '"device-management".dc_require_attr_protocol()'::regprocedure`).Scan(&original).Error)
	// Reconstruct the exact bridge inside the isolated fixture, then warm
	// its whole-row query on the same connection across upgrade and replay.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec(restoreBridgeSQL).Error)
		state, err := schema.DeviceGuardV118().Inspect(conn)
		require.NoError(t, err)
		require.Equal(t, controljournal.GuardArmed, state)
		const warmed = `SELECT * FROM "device-management".control_admission_policies LIMIT 1`
		for range 3 {
			rows, err := conn.Raw(warmed).Rows()
			require.NoError(t, err)
			require.NoError(t, rows.Close())
			require.NoError(t, schema.NewControlGuardV20Schema().Migrate(conn))
			assertDeviceControlGuardCatalog(t, conn)
		}
		return nil
	}))
	var staged int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".control_activation_stages WHERE tenant_id=?`, tenant).Scan(&staged).Error)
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
	var direct bool
	for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
		if entry.Table.Schema == "device-management" && entry.Table.Name == "control_hold_intents" && entry.Column == "tenant_id" {
			direct = true
		}
	}
	require.True(t, direct)
	attrprotocol.RegisterPurge(plan)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, time.Now().UTC(), nil)
	require.NoError(t, err)
	var left int64
	require.NoError(t, db.Model(&holdIntent{}).Where("tenant_id = ?", tenant).Count(&left).Error)
	require.Zero(t, left)
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".entity_attributes WHERE tenant_id = ?`, tenant).Scan(&left).Error)
	require.Zero(t, left)
	assertDeviceControlGuardCatalog(t, db)
}

func TestClaimsV20DMStageOldAndNewTenant(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	assertDeviceControlGuardCatalog(t, db)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	tx := db.Begin()
	defer tx.Rollback()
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

	require.Equal(t, "DCC01", rdb.SQLState(marked("", func(tx *gorm.DB) error {
		return tx.Exec(`UPDATE "device-management".entity_attributes SET tenant_id=? WHERE tenant_id='other-shadow' AND entity_id=?`, tenant, fixtureID).Error
	})))
	for _, epoch := range []any{nil, 0, -1} {
		err := tx.Transaction(func(tx *gorm.DB) error {
			return tx.Exec(`UPDATE "device-management".control_admission_policies SET activation_epoch=? WHERE tenant_id=?`, epoch, tenant).Error
		})
		require.Equal(t, "23514", rdb.SQLState(err))
	}
}

const restoreBridgeSQL = `ALTER TABLE "device-management".control_admission_policies
 DROP CONSTRAINT control_policy_stamp_v20,
 DROP CONSTRAINT control_admission_policies_requested_check,
 DROP CONSTRAINT control_admission_policies_effective_check,
 ADD CONSTRAINT control_admission_policies_requested_check CHECK(requested IN ('INHERIT','SHADOW')),
 ADD CONSTRAINT control_admission_policies_effective_check CHECK(effective='SHADOW'),
 ADD CONSTRAINT control_guard_shadow_only CHECK(activation_epoch IS NULL);
 CREATE OR REPLACE FUNCTION "device-management".dc_require_control_write() RETURNS trigger
 LANGUAGE plpgsql AS $control$` + schema.DeviceControlGuardArmSource + `$control$;`

func TestClaimsV20DMExactPredecessorAndReplay(t *testing.T) {
	api, ctx, _ := controlPGOn(t, postgresRdbManagerWithMigrations(t, "dcclaimsbridge", schema.Migrations))
	db := api.RDB.DB(core.WithSystemContext(ctx))
	for range 2 {
		require.NoError(t, schema.NewControlIdentityV20Schema().Migrate(db))
		require.NoError(t, schema.NewControlGuardV20Schema().Migrate(db))
	}
	for _, plant := range []string{
		restoreBridgeSQL + `CREATE OR REPLACE FUNCTION "device-management".dc_require_control_write() RETURNS trigger LANGUAGE plpgsql AS $control$ ` + schema.DeviceControlGuardArmSource + `$control$`,
		`ALTER TABLE "device-management".entity_attributes DISABLE TRIGGER dc_enforce_attr_protocol`,
		`SELECT set_config('devicechain.control_write','17:3:acme',true)`,
		`ALTER TABLE "device-management".control_activation_releases ADD COLUMN unknown text`,
	} {
		tx := db.Begin()
		require.NoError(t, tx.Exec(plant).Error)
		require.Error(t, schema.NewControlGuardV20Schema().Migrate(tx))
		require.NoError(t, tx.Rollback().Error)
	}
}

// The successor guard refuses any SHARED write outside READ COMMITTED, for a
// SHADOW tenant too. A server whose default is raised must therefore stop the
// upgrade, naming the setting, while the previous guard and its writers go on.
func TestClaimsV20DMRequiresReadCommitted(t *testing.T) {
	guard := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270405000105" })
	require.Positive(t, guard)
	name := fmt.Sprintf("dcclaimsiso%d", time.Now().UnixNano())
	ctx := core.WithSystemContext(context.Background())
	db := postgresRdbManagerWithMigrations(t, name, schema.Migrations[:guard]).DB(ctx)
	require.NoError(t, db.Exec(`CREATE ROLE `+name+`_rt LOGIN`).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec(`DROP OWNED BY `+name+`_rt`).Error)
		require.NoError(t, db.Exec(`DROP ROLE `+name+`_rt`).Error)
	})
	entity := 0
	write := func(level sql.IsolationLevel) error {
		entity++
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		return protocolTx(t, tx, true, func(tx *gorm.DB) error {
			return tx.Exec(protocolInsert, "shadow", "device", entity, "SHARED", "fixture").Error
		})
	}
	source := func() string {
		var src string
		require.NoError(t, db.Raw(`SELECT prosrc FROM pg_catalog.pg_proc WHERE oid='"device-management".dc_require_control_write()'::regprocedure`).Scan(&src).Error)
		return src
	}
	for _, tc := range []struct{ name, raise, reset, login string }{
		{"database", `ALTER DATABASE ` + name + ` SET default_transaction_isolation='repeatable read'`,
			`ALTER DATABASE ` + name + ` RESET default_transaction_isolation`, "postgres"},
		{"service login", `GRANT USAGE ON SCHEMA "device-management" TO ` + name + `_rt;
 GRANT INSERT ON "device-management".entity_attributes TO ` + name + `_rt;
 ALTER ROLE ` + name + `_rt SET default_transaction_isolation='repeatable read'`,
			`ALTER ROLE ` + name + `_rt RESET default_transaction_isolation`, name + "_rt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec(tc.raise).Error)
			err := postgresRdbManagerUnstarted(t, name, schema.Migrations).ExecuteInitialize(context.Background())
			require.ErrorContains(t, err, `default_transaction_isolation is "repeatable read" for login "`+tc.login+`"`)
			require.ErrorContains(t, err, `need "read committed"`)
			require.Equal(t, schema.DeviceControlGuardArmSource, source())
			require.Error(t, schema.CheckControlGuardV20(db))
			// The previous release's writers keep working on the raised default.
			require.NoError(t, write(sql.LevelRepeatableRead))
			require.NoError(t, db.Exec(tc.reset).Error)
		})
	}
	// Exercise the real migration inside a rollback-only transaction. ALTER
	// ROLE ALL is cluster-wide, so never commit this fixture, even on failure.
	t.Run("membership defaults", func(t *testing.T) {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		run := func(q string) {
			t.Helper()
			require.NoError(t, tx.Exec(q).Error)
		}
		member, group := name+"_member", name+"_group"
		run("CREATE ROLE " + group + " NOLOGIN")
		run("CREATE ROLE " + member + " LOGIN")
		run(`GRANT UPDATE ON "device-management".entity_attributes TO ` + group)
		run(`GRANT USAGE ON SCHEMA "device-management" TO ` + group)
		run("GRANT " + group + " TO " + member)
		run("ALTER ROLE CURRENT_USER IN DATABASE " + name + " SET default_transaction_isolation='read committed'")
		run("ALTER ROLE " + name + "_rt SET default_transaction_isolation='read committed'")
		check := func(level, reset string) {
			t.Helper()
			err := schema.NewControlGuardV20Schema().Migrate(tx)
			require.ErrorContains(t, err, `default_transaction_isolation is "`+level+`" for login "`+member+`"`)
			require.ErrorContains(t, err, reset+" RESET default_transaction_isolation;")
		}
		run("ALTER ROLE ALL SET default_transaction_isolation='serializable'")
		check("serializable", "ALTER ROLE ALL")
		run("ALTER DATABASE " + name + " SET default_transaction_isolation='repeatable read'")
		check("repeatable read", "ALTER DATABASE "+name)
		run("GRANT " + group + " TO " + member + " WITH INHERIT FALSE")
		run("ALTER ROLE " + member + " SET default_transaction_isolation='serializable'")
		check("serializable", "ALTER ROLE "+member)
		run("ALTER ROLE " + member + " IN DATABASE " + name + " SET default_transaction_isolation='read uncommitted'")
		check("read uncommitted", "ALTER ROLE "+member+" IN DATABASE "+name)
	})
	// ALTER DATABASE does not repair an existing bridge pod's pool.
	require.NoError(t, db.Exec("ALTER DATABASE "+name+" SET default_transaction_isolation='repeatable read'").Error)
	old := postgresRdbManagerWithMigrations(t, name, schema.Migrations[:guard]).DB(ctx)
	require.NoError(t, old.Connection(func(session *gorm.DB) error {
		require.NoError(t, db.Exec("ALTER DATABASE "+name+" RESET default_transaction_isolation").Error)
		var level string
		require.NoError(t, session.Raw("SHOW default_transaction_isolation").Scan(&level).Error)
		require.Equal(t, "repeatable read", level)
		return protocolTx(t, session, true, func(tx *gorm.DB) error {
			return tx.Exec(protocolInsert, "shadow", "device", 99, "SHARED", "legacy").Error
		})
	}))
	// dcctl rolls the previous release before Helm runs the guard migration.
	pool, err := old.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	bridge := postgresRdbManagerWithMigrations(t, name, schema.Migrations[:guard]).DB(ctx)

	// Role-in-database wins in both directions.
	role := name + "_rt"
	require.NoError(t, db.Exec("ALTER ROLE "+role+" SET default_transaction_isolation='read committed'").Error)
	require.NoError(t, db.Exec("ALTER ROLE "+role+" IN DATABASE "+name+" SET default_transaction_isolation='serializable'").Error)
	require.ErrorContains(t, schema.NewControlGuardV20Schema().Migrate(db), "serializable")
	require.NoError(t, db.Exec("ALTER ROLE "+role+" SET default_transaction_isolation='repeatable read'").Error)
	require.NoError(t, db.Exec("ALTER ROLE "+role+" IN DATABASE "+name+" SET default_transaction_isolation='read committed'").Error)
	require.NoError(t, postgresRdbManagerUnstarted(t, name, schema.Migrations).ExecuteInitialize(context.Background()))
	assertDeviceControlGuardCatalog(t, db)
	require.NoError(t, protocolTx(t, bridge, true, func(tx *gorm.DB) error {
		return tx.Exec(protocolInsert, "shadow", "device", 100, "SHARED", "legacy").Error
	}))
	require.NoError(t, write(sql.LevelReadCommitted))
	for _, level := range []sql.IsolationLevel{sql.LevelRepeatableRead, sql.LevelSerializable} {
		err := write(level)
		require.Equal(t, "DCC01", rdb.SQLState(err))
		require.ErrorContains(t, err, "need READ COMMITTED transactions, this one is "+strings.ToUpper(level.String()))
	}
}

func TestClaimsV20DMFirstPrepareContentionAndPurge(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, protocolTx(t, writer, true, func(tx *gorm.DB) error {
		out := tx.Exec(`UPDATE "device-management".entity_attributes SET value='old' WHERE tenant_id=? AND scope='SHARED'`, tenant)
		require.Positive(t, out.RowsAffected)
		return out.Error
	}))
	prepare := db.Begin()
	defer prepare.Rollback()
	var acquired bool
	for _, who := range []string{tenant, tenant + "-peer"} {
		require.NoError(t, prepare.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", who).Scan(&acquired).Error)
		require.Equal(t, who != tenant, acquired)
	}
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	err := ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.Equal(t, "55P03", rdb.SQLState(err))
	require.NoError(t, writer.Rollback().Error)
	require.NoError(t, prepare.Rollback().Error)
	err = ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.NoError(t, err)
	sys := core.WithSystemContext(ctx)
	db = api.RDB.DB(sys)
	require.Equal(t, "DCC01", rdb.SQLState(protocolTx(t, db, true, func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('devicechain.control_write',?,true)", "17:3:"+tenant).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE "device-management".entity_attributes SET tenant_id='other' WHERE tenant_id=? AND scope='SHARED'`, tenant).Error
	})))
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	epoch, err := controlClaimNow(db)
	require.NoError(t, err)
	_, err = tenantpurge.PlantFence(sys, db, plan, tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, epoch, nil)
	require.NoError(t, err)
	completed, err := controlClaimNow(db)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, tenant, completed, nil))
	err = ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.ErrorIs(t, err, errControlDeferred)
	// A new UM incarnation and the actual local erasure epoch must work
	// even when the recreated tenant reuses the old request and epoch.
	erased := epoch.UnixMicro()
	op.Incarnation++
	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	discovered, err := owner.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, err)
	require.Equal(t, erased, discovered)
	var stages int64
	require.NoError(t, db.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant).Count(&stages).Error)
	require.Zero(t, stages)
	op.ErasureEpoch = &erased
	err = ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.NoError(t, err)
}

// An older pod mints a configuration revision at a sync or a repair with a plain insert. It
// may go on doing so until the tenant is enforced, and not after: only a transaction that
// passed admission carries the marker.
func TestClaimsV20DMConfigurationRevisionGuard(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	device := controlDeviceID(t, api, ctx, "d-arid")
	const revisions = `"device-management".device_configuration_revisions`
	revision := 1000
	oldPod := func(tx *gorm.DB, tenant string) error {
		revision++
		return tx.Exec(`INSERT INTO `+revisions+`
 (created_at, tenant_id, device_id, revision, document, digest, actor) VALUES (now(), ?, ?, ?, '{}', 'old', 'device-sync')`,
			tenant, device, revision).Error
	}
	rewrite := func(tx *gorm.DB) error {
		return tx.Exec(`UPDATE `+revisions+` SET document='{"forged":1}' WHERE tenant_id=?`, tenant).Error
	}
	insert := func(tx *gorm.DB) error { return oldPod(tx, tenant) }
	// run sets the marker and the given settings in a transaction of their own.
	run := func(marker string, write func(*gorm.DB) error, settings ...string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			for _, setting := range settings {
				require.NoError(t, tx.Exec(setting).Error, setting)
			}
			if marker != "" {
				require.NoError(t, tx.Exec(`SELECT pg_catalog.set_config('devicechain.control_write', ?, true)`, marker).Error)
			}
			return write(tx)
		})
	}
	const (
		repeatable = `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ`
		replica    = `SET LOCAL session_replication_role = replica`
	)
	offPasses := func(state string) {
		t.Helper()
		require.NoError(t, run("", insert), state)
		require.NoError(t, run("", insert, repeatable), "%s, a raised isolation level", state)
		require.NoError(t, run("", rewrite), "%s, an update", state)
	}
	refused := func(err error, why string) {
		t.Helper()
		require.Equal(t, "DCC01", rdb.SQLState(err), why)
	}

	offPasses("never activated")
	require.NoError(t, run("", func(tx *gorm.DB) error { return oldPod(tx, "other-shadow") }))
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	marker := "17:3:" + tenant
	require.NoError(t, run(marker, insert))
	for _, bad := range []string{"", "16:3:" + tenant, "17:2:" + tenant, "17:3:other"} {
		refused(run(bad, insert), "marker "+bad)
	}
	refused(run("", insert, replica), "a replication session")
	refused(run(marker, insert, repeatable), "an old snapshot could miss the activation")
	refused(run(marker, rewrite), "a stored revision is immutable")
	for from, to := range map[string]string{tenant: "other-shadow", "other-shadow": tenant} {
		refused(run(marker, func(tx *gorm.DB) error {
			return tx.Exec(`UPDATE `+revisions+` SET tenant_id=? WHERE tenant_id=?`, to, from).Error
		}), "a revision moved from "+from)
	}
	require.NoError(t, run("", func(tx *gorm.DB) error { return oldPod(tx, "other-shadow") }))
	require.NoError(t, run("", func(tx *gorm.DB) error {
		return tx.Exec(`UPDATE ` + revisions + ` SET digest='new' WHERE tenant_id='other-shadow'`).Error
	}), "an update beside an enforced tenant")

	// A writer that puts its own functions first in the search path gains nothing.
	require.NoError(t, db.Exec(`CREATE SCHEMA shadowed`).Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION shadowed.current_setting(text, boolean) RETURNS text LANGUAGE sql AS $$ SELECT '`+marker+`' $$`).Error)
	const shadowed = `SET LOCAL search_path = shadowed, pg_catalog`
	refused(run("", insert, shadowed), "a shadowed built-in function")
	require.NoError(t, run(marker, insert, shadowed))

	// A transition holds the tenant's fence exclusively, and leaves a stage between steps.
	fence := db.Begin()
	require.NoError(t, fence.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))`, tenant).Error)
	refused(run(marker, insert), "a transition in progress")
	require.NoError(t, fence.Rollback().Error)
	err := ownerStep(api, ctx, controljournal.ReceiptStaged, ownerFixture(ctx, 18, 4, control.ModeShadow))
	require.NoError(t, err)
	refused(run(marker, insert), "a staged transition")
	activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
	offPasses("returned to SHADOW")
	// A stage alone is a transition too, whatever the identity still says.
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: tenant, PreparedEpoch: 19, PreparedRevision: 5}).Error)
	refused(run("", insert), "a stage without its identity")
}

// The migration stops before it installs the guard where the default isolation level is
// raised, and a raised default later keeps every tenant from being activated.
func TestClaimsV20DMConfigurationGuardMigration(t *testing.T) {
	api, ctx, _ := controlPG(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	const revisions = `"device-management".device_configuration_revisions`
	for range 2 {
		require.NoError(t, schema.NewControlConfigurationGuardSchema().Migrate(db))
	}
	const raised = `SET LOCAL default_transaction_isolation='repeatable read'`
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`DROP TRIGGER dc_enforce_configuration_control ON `+revisions).Error)
	require.NoError(t, tx.Exec(raised).Error)
	require.ErrorContains(t, schema.NewControlConfigurationGuardSchema().Migrate(tx), `default_transaction_isolation is "repeatable read"`)
	var installed int64
	require.NoError(t, tx.Raw(`SELECT count(*) FROM pg_catalog.pg_trigger WHERE tgname='dc_enforce_configuration_control'`).Scan(&installed).Error)
	require.Zero(t, installed)
	require.NoError(t, tx.Rollback().Error)

	for _, plant := range []string{
		raised,
		`CREATE RULE reroute AS ON INSERT TO ` + revisions + ` DO ALSO NOTHING`,
		`CREATE TABLE "device-management".revision_child () INHERITS (` + revisions + `)`,
		`ALTER TABLE ` + revisions + ` DISABLE TRIGGER dc_enforce_configuration_control`,
		`DROP TRIGGER dc_enforce_configuration_control ON ` + revisions,
	} {
		tx := db.Begin()
		require.NoError(t, schema.CheckControlGuardV20(tx))
		require.NoError(t, tx.Exec(plant).Error, plant)
		require.Error(t, schema.CheckControlGuardV20(tx), plant)
		require.NoError(t, tx.Rollback().Error)
	}
}

func TestClaimsV20DMReleaseProofAndProjectionLoss(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	for _, table := range []string{"control_activation_releases", "control_admission_policies", "control_activation_identities", ""} {
		tx := db.Begin()
		if table != "" {
			require.NoError(t, tx.Exec(`DELETE FROM "device-management".`+table+` WHERE tenant_id=?`, tenant).Error)
			require.NoError(t, tx.Exec("SELECT set_config('devicechain.control_write',?,true)", "17:3:"+tenant).Error)
		}
		require.Equal(t, "DCC01", rdb.SQLState(protocolTx(t, tx, true, func(tx *gorm.DB) error {
			return tx.Exec(`UPDATE "device-management".entity_attributes SET value='old' WHERE tenant_id=? AND scope='SHARED'`, tenant).Error
		})))
		require.NoError(t, tx.Rollback().Error)
	}
}

func TestClaimsWriterAndCleanupOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	id := controlDeviceID(t, api, ctx, "d-arid")
	orphan := controlDeviceID(t, api, ctx, "d-humid")
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	raw := db.Begin()
	defer raw.Rollback()
	tx := asRunnerTx(raw.WithContext(ctx))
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
	n, err := deleteAttributeOrphanBatch(tx, api.RDB.EvidencePlacementOf(ctx), "entity_attributes")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, tx.Exec(clearMarker).Error)
	require.NoError(t, refuseDeleteOfGateway(tx, id))
	require.NoError(t, deleteEntityAttributesOnTx(tx, api.RDB.EvidencePlacementOf(ctx), entity.TypeDevice, id))
	var left int64
	require.NoError(t, tx.Unscoped().Model(&EntityAttribute{}).Where("entity_id IN ?", []uint{id, orphan}).Count(&left).Error)
	require.Zero(t, left)
}

func assertDeviceControlGuardCatalog(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, schema.CheckControlGuardV20(db))
}

// Readiness reports a damaged guard as a state beside the rest of the owner's
// evidence, and an absent trigger as MISSING. The activation rig plants the
// first two defects in a live instance.
func TestClaimsV20DMReadinessNamesTheGuard(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	const table = `"device-management".entity_attributes`
	const revisions = `"device-management".device_configuration_revisions`
	var installed []string
	require.NoError(t, db.Raw(`SELECT tgname FROM pg_catalog.pg_trigger WHERE tgrelid IN ('`+table+`'::regclass, '`+revisions+`'::regclass) AND NOT tgisinternal`).Scan(&installed).Error)
	// The route inventory remains independent of the new statement guards.
	require.NoError(t, schema.CheckControlWriterAdmission(db))
	want := append([]string(nil), deviceGuardTriggers...)
	for range 2 {
		want = append(want, "dc_admit_control_writer")
	}
	require.ElementsMatch(t, installed, want)
	for _, tc := range []struct{ plant, restore, want string }{
		{"", "", controljournal.GuardArmed},
		{`ALTER TRIGGER dc_enforce_control_write ON ` + table + ` RENAME TO renamed`,
			`ALTER TRIGGER renamed ON ` + table + ` RENAME TO dc_enforce_control_write`, controljournal.GuardMissing},
		{`ALTER TABLE ` + table + ` ENABLE TRIGGER dc_enforce_control_write`,
			`ALTER TABLE ` + table + ` ENABLE ALWAYS TRIGGER dc_enforce_control_write`, controljournal.GuardIncorrect},
		{`ALTER TRIGGER dc_enforce_configuration_control ON ` + revisions + ` RENAME TO renamed`,
			`ALTER TRIGGER renamed ON ` + revisions + ` RENAME TO dc_enforce_configuration_control`, controljournal.GuardMissing},
		{`ALTER TABLE ` + revisions + ` ENABLE TRIGGER dc_enforce_configuration_control`,
			`ALTER TABLE ` + revisions + ` ENABLE ALWAYS TRIGGER dc_enforce_configuration_control`, controljournal.GuardIncorrect},
		{`ALTER TABLE "device-management".control_activation_releases ALTER COLUMN binding_hash DROP NOT NULL`,
			`ALTER TABLE "device-management".control_activation_releases ALTER COLUMN binding_hash SET NOT NULL`, controljournal.GuardIncorrect},
	} {
		if tc.plant != "" {
			require.NoError(t, db.Exec(tc.plant).Error)
		}
		// A new journal carries no spacing from the previous read.
		api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
		got, err := api.ControlReadiness(ctx, tenant)
		if tc.restore != "" {
			require.NoError(t, db.Exec(tc.restore).Error)
		}
		require.NoError(t, err, tc.plant)
		require.Equal(t, tc.want, got.Guard, tc.plant)
		require.NotEmpty(t, got.Floor, "the evidence read after the guard is kept")
	}
}

// A database failure during the inspection stays an error, which the census
// reports as unavailable store evidence. It must never read as a damaged guard.
func TestClaimsV20DMReadinessKeepsDatabaseFailures(t *testing.T) {
	api, ctx, _ := controlPG(t)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	role := fmt.Sprintf("dcready%d", time.Now().UnixNano())
	require.NoError(t, db.Exec(`CREATE ROLE `+role).Error)
	t.Cleanup(func() { require.NoError(t, db.Exec(`DROP ROLE `+role).Error) })
	for _, tc := range []struct {
		name, state string
		plant       func(*gorm.DB) error
	}{
		{"permission denied", "42501", func(tx *gorm.DB) error {
			require.NoError(t, tx.Exec(`SET LOCAL ROLE `+role).Error)
			return schema.CheckControlGuardV20(tx)
		}},
		{"statement timeout", "57014", func(tx *gorm.DB) error {
			require.NoError(t, tx.Exec(`SET LOCAL statement_timeout = 20`).Error)
			return tx.Exec(`SELECT pg_sleep(5)`).Error
		}},
		{"connection lost", "", func(tx *gorm.DB) error {
			var pid int
			require.NoError(t, tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error)
			require.NoError(t, db.Exec(`SELECT pg_terminate_backend(?, 5000)`, pid).Error)
			return schema.CheckControlGuardV20(tx)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			failed := tc.plant(tx)
			require.Error(t, failed)
			if tc.state != "" {
				require.Equal(t, tc.state, rdb.SQLState(failed))
			}
			state, err := controljournal.SuccessorGuardState(tx, controljournal.DeviceManagement, deviceGuardTriggers, failed)
			require.ErrorIs(t, err, failed)
			require.Empty(t, state)
		})
	}
}

// Every step of a served operation is dated and judged by the database, and refuses
// without the guard. The database's clock is three seconds ahead of this process.
func TestClaimsV20DMApplyControlOperationPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE SCHEMA IF NOT EXISTS skew;
		CREATE OR REPLACE FUNCTION skew.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS
		$fn$SELECT pg_catalog.clock_timestamp() + interval '3 seconds'$fn$;
		SET search_path = skew, "device-management", pg_catalog`).Error)
	now := time.Now().UTC().Truncate(time.Microsecond)
	const guard = `ALTER TABLE "device-management".entity_attributes %s TRIGGER dc_enforce_attr_protocol`
	for _, target := range []control.Mode{control.ModeEnforce, control.ModeShadow} {
		op := ownerFixture(ctx, 18, 4, target)
		if target == control.ModeShadow {
			op = ownerFixture(ctx, 19, 5, target)
		}
		apply := func(kind controljournal.ReceiptKind) error {
			r := op
			r.Action = kind
			if kind == controljournal.ReceiptReleased {
				r.Release = ownerRelease(op.ActivationProof, "issuer")
			}
			at, err := ownerqual.Apply(t, api, ctx, r)
			if err == nil {
				require.True(t, at.After(now.Add(2*time.Second)), "%s was dated by this pod: %s", kind, at)
			}
			return err
		}
		// The deadline is still ahead on this pod, already past in the database.
		op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(time.Second)
		require.ErrorIs(t, apply(controljournal.ReceiptStaged), errControlDeferred, "past its deadline")
		op.Deadline = now.Add(2 * time.Hour)
		for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
			require.NoError(t, db.Exec(fmt.Sprintf(guard, "DISABLE")).Error)
			require.Error(t, apply(kind), "%s %s without the write guard", target, kind)
			require.NoError(t, db.Exec(fmt.Sprintf(guard, "ENABLE ALWAYS")).Error)
			for range 2 {
				require.NoError(t, apply(kind), "%s %s", target, kind)
			}
		}
		require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			active, err := attributeActivation(tx, api.RDB.EvidencePlacementOf(ctx))
			require.Equal(t, target == control.ModeEnforce, active.Verified)
			return err
		}))
	}
}

func TestClaimsV20DMRecoveryPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)

	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	_, probeErr := owner.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, probeErr)
	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Error)
	probeErr = owner.WaitForExpiry(t, api, ctx, op.ActivationProof, func() { waitForLockWait(t, db) }, func() error { return blocker.Rollback().Error })
	require.ErrorIs(t, probeErr, errControlDeferred)

	for range 2 {
		require.NoError(t, schema.NewControlRecoverySchema().Migrate(db))
	}
	// A lost marker can be replayed, a changed catalog cannot.
	tx := db.Begin()
	require.NoError(t, tx.Exec(`ALTER TABLE "device-management".control_activation_undo ALTER COLUMN previous DROP NOT NULL`).Error)
	require.Error(t, schema.CheckControlRecovery(tx))
	require.NoError(t, tx.Rollback().Error)
	for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, op, kind))
	}
	op.Epoch++
	op.Revision++
	op.RequestID = "cancel"
	op.Target = control.ModeShadow
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	abort := abortRequest(t, op, "change")
	for range 2 {
		_, err := ownerqual.Apply(t, api, ctx, abort)
		require.NoError(t, err)
	}
	require.Error(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	op.Epoch++
	op.RequestID = "hold"
	exerciseDeliveryHold(t, api, ctx, op)
	op.PlacementEpoch++
	op.Epoch += 2
	op.Revision += 2
	op.RequestID = "erased"
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(sys, db, plan, tenant, now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, tenant, now, nil))
	for _, row := range []any{&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}} {
		var n int64
		require.NoError(t, db.Model(row).Where("tenant_id = ?", tenant).Count(&n).Error)
		require.Zero(t, n)
	}
	_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "late"))
	require.Error(t, err)
	op.Incarnation++
	*op.ErasureEpoch = now.UnixMicro()
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "new"))
	require.NoError(t, err)
}
