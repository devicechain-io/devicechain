// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The origin guard is the second half of the writer-protocol guard: readiness and the activation
// check need it, with the first, in exactly the shape the migration ships.
func TestTheActivationCheckNeedsTheOriginGuard(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	db := api.RDB.Database
	const table = `"device-management".entity_attributes`
	const trigger = FleetOperationOriginTrigger
	const fn = `"device-management".` + FleetOperationOriginFunction
	errRollback := errors.New("rollback")
	for _, tc := range []struct {
		name, state string
		ddl         []string
	}{
		{"dropped", "NOT_INSTALLED", []string{`DROP TRIGGER ` + trigger + ` ON ` + table}},
		{"disabled", "DISABLED", []string{`ALTER TABLE ` + table + ` DISABLE TRIGGER ` + trigger}},
		{"enabled but not ALWAYS", "DISABLED", []string{`ALTER TABLE ` + table + ` ENABLE TRIGGER ` + trigger}},
		{"right name, silenced body", "NOT_INSTALLED", []string{
			`CREATE OR REPLACE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END; $$`}},
		{"silenced by a function setting", "NOT_INSTALLED", []string{
			`ALTER FUNCTION ` + fn + `() SET devicechain.attr_protocol = '1'`}},
		{"conditional", "NOT_INSTALLED", []string{
			`DROP TRIGGER ` + trigger + ` ON ` + table,
			`CREATE TRIGGER ` + trigger + ` BEFORE INSERT OR UPDATE OR DELETE ON ` + table + ` FOR EACH ROW WHEN (false) EXECUTE FUNCTION ` + fn + `()`,
			`ALTER TABLE ` + table + ` ENABLE ALWAYS TRIGGER ` + trigger}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := db.Transaction(func(tx *gorm.DB) error {
				for _, stmt := range tc.ddl {
					require.NoError(t, tx.Exec(stmt).Error, stmt)
				}
				require.ErrorIs(t, CheckFleetOperationActivation(tx), ErrFleetOperationNotActivated)
				require.Equal(t, tc.state, fleetOperationEnforcement(func() ([]string, error) { return fleetOperationEnforcementStates(tx) }))
				return errRollback
			})
			require.Equal(t, errRollback, err)
		})
	}
	// The negative control: both guards as shipped pass the same checks.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return CheckFleetOperationActivation(tx) }))
	require.Equal(t, "ENFORCED", api.FleetOperationEnforcement(core.WithTenant(context.Background(), "dcaporigin")))
}

// The migration is individually re-runnable and repairs what a failed or tampered earlier run left,
// and refuses loudly a trigger of its name with another shape.
func TestTheWriterOriginMigrationReplaysAndRepairs(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	db := api.RDB.Database
	migration := schema.NewAttributeWriterOriginSchema()
	const table = `"device-management".entity_attributes`
	const trigger = FleetOperationOriginTrigger
	errRollback := errors.New("rollback")
	for name, ddl := range map[string][]string{
		"as shipped":            nil,
		"trigger disabled":      {`ALTER TABLE ` + table + ` DISABLE TRIGGER ` + trigger},
		"trigger dropped":       {`DROP TRIGGER ` + trigger + ` ON ` + table},
		"function body changed": {`CREATE OR REPLACE FUNCTION "device-management".dc_require_attr_protocol_origin() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END; $$`},
	} {
		t.Run(name, func(t *testing.T) {
			err := db.Transaction(func(tx *gorm.DB) error {
				for _, stmt := range ddl {
					require.NoError(t, tx.Exec(stmt).Error, stmt)
				}
				require.NoError(t, migration.Migrate(tx))
				require.NoError(t, migration.Migrate(tx), "a second replay changes nothing")
				require.Equal(t, "ENFORCED", fleetOperationEnforcement(func() ([]string, error) { return fleetOperationEnforcementStates(tx) }))
				return errRollback
			})
			require.Equal(t, errRollback, err)
		})
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`DROP TRIGGER `+trigger+` ON `+table).Error)
		require.NoError(t, tx.Exec(`CREATE TRIGGER `+trigger+` AFTER INSERT ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION "device-management".dc_require_attr_protocol_origin()`).Error)
		require.ErrorContains(t, migration.Migrate(tx), "another shape")
		return errRollback
	})
	require.Equal(t, errRollback, err)
}

// The origin guard's subtransaction undoes only its own probe: a protocol writer's mark is still in
// place after the guard has run, for the next row of the same transaction, and an unrelated row
// (not a device SHARED one) is not probed at all.
func TestTheOriginGuardLeavesTheWritersMarkInPlace(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	db := api.RDB.Database
	tenant := "dcaporiginmark"
	t.Cleanup(func() {
		require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`DELETE FROM "device-management".entity_attributes WHERE tenant_id = ?`, tenant).Error
		}))
	})
	require.NoError(t, protocolTx(t, db, true, func(tx *gorm.DB) error {
		for i, scope := range []string{"SHARED", "SERVER", "SHARED"} {
			if err := tx.Exec(protocolInsert, tenant, "device", 920000000+i, scope, "k").Error; err != nil {
				return err
			}
			var marker string
			if err := tx.Raw(`SELECT current_setting('devicechain.attr_protocol', true)`).Scan(&marker).Error; err != nil {
				return err
			}
			require.Equal(t, "1", marker, "after row %d the writer's mark must still be set", i)
		}
		return nil
	}))
}
