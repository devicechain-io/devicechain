// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20DMWriterCompatibility(t *testing.T) {
	instance := fmt.Sprintf("dcdmwarm%d", time.Now().UnixNano())
	id := schema.NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:end]).DB(core.WithSystemContext(t.Context()))
	}
	db := open(n)
	writeradmission.Compatibility(t, db, func() { open(n + 1) }, func(conn *gorm.DB, n int) {
		require.NoError(t, protocolTx(t, conn, true, func(tx *gorm.DB) error {
			return tx.Exec(protocolInsert, "peer", "device", n, "SHARED", "climate").Error
		}))
	}, "device-management", "entity_attributes", "control_admission_policies")
}

func TestClaimsV20DMWriterCatalog(t *testing.T) {
	db := postgresRdbManagerWithMigrations(t, "dcdmadmit", schema.Migrations).DB(core.WithSystemContext(t.Context()))
	writeradmission.Catalog(t, db, schema.CheckControlWriterAdmission, schema.CheckControlGuardV20)
}

func TestClaimsV20DMWriterRaceAndReplay(t *testing.T) {
	instance := fmt.Sprintf("dcdmraise%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations).DB(core.WithSystemContext(t.Context()))
	}
	db := open()
	writeradmission.Race(t, db, func() {
		id := schema.NewControlWriterAdmissionSchema().ID
		lost := db.Exec("DELETE FROM device_management_migrations WHERE id=?", id)
		require.NoError(t, lost.Error)
		require.EqualValues(t, 1, lost.RowsAffected)
		restarted := open()
		require.NoError(t, schema.CheckControlWriterAdmission(restarted))
		var marker string
		require.NoError(t, restarted.Raw("SELECT id FROM device_management_migrations WHERE id=?", id).Row().Scan(&marker))
		require.Equal(t, id, marker)
	}, []string{"entity_attributes", "device_configuration_revisions", "control_hold_intents", "control_route_exclusions"})
}

func TestClaimsV20DMWriterSnapshotBeforeInstall(t *testing.T) {
	instance := fmt.Sprintf("dcdmsnap%d", time.Now().UnixNano())
	id := schema.NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:end]).DB(core.WithSystemContext(t.Context()))
	}
	writeradmission.SnapshotBeforeInstall(t, open(n), func() { open(n + 1) })
}

// dmBeforeInterlock returns a new database one migration short of the interlock, and
// that migration's index.
func dmBeforeInterlock(t *testing.T) (db *gorm.DB, instance string, n int) {
	instance = fmt.Sprintf("dcdmpre%d", time.Now().UnixNano())
	id := schema.NewControlWriterAdmissionSchema().ID
	n = slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	return postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:n]).DB(core.WithSystemContext(t.Context())), instance, n
}

func TestClaimsV20DMWriterFirstRaiseDrains(t *testing.T) {
	writeradmission.FirstRaiseDrains(t, func(t *testing.T) (*gorm.DB, func()) {
		db, instance, n := dmBeforeInterlock(t)
		return db, func() { postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:n+1]) }
	})
}

// A hold placement writes the tenant's claim head, then its claim. A purge deletes
// control_activation_stages before control_admission_policies. The installer must
// never wait while it holds a lock, whatever order it takes them in.
func TestClaimsV20DMWriterInstallOverlaps(t *testing.T) {
	writeradmission.InstallOverlaps(t, func(t *testing.T) (*gorm.DB, func(*gorm.DB) error) {
		db, _, _ := dmBeforeInterlock(t)
		return db, schema.NewControlWriterAdmissionSchema().Migrate
	}, schema.ControlWriterRelations(), schema.CheckControlWriterAdmission, func(t *testing.T, db *gorm.DB) []writeradmission.Overlap {
		return []writeradmission.Overlap{
			{
				Name: "first hold",
				Before: []string{`INSERT INTO control_claim_heads(tenant_id,generation,required_protocol,updated_at)
 VALUES ('peer',1,1,clock_timestamp())`},
				After: []string{`INSERT INTO control_claims(tenant_id,token,holder_kind,holder_ref,purpose,class,scope_kind,scope_ref,
 points,reason,acquired_at,lease_until,max_until,acquired_generation,created_by)
 VALUES ('peer','hold','USER','operator','HOLD','MANUAL','DEVICE','pump','[]','witness',now(),now()+interval '1 hour',now()+interval '1 day',1,'operator')`},
				Waiting: []string{"control_claims", "control_claim_heads"},
			},
			writeradmission.PurgeOverlap(t, db, "device-management", "control_activation_stages",
				[]string{"control_admission_policies", "control_activation_stages"}),
		}
	})
}

// Bulk attribute writers overlap all the time, beside single writes and first holds.
func TestClaimsV20DMWriterInstallUnderTraffic(t *testing.T) {
	db, _, _ := dmBeforeInterlock(t)
	chunks := writeradmission.Chunks()
	write := func(tx *gorm.DB, device string, writer, n, rows int) error {
		return tx.Exec(`INSERT INTO entity_attributes(created_at,updated_at,tenant_id,entity_type,entity_id,scope,attr_key,value_type,value,last_updated)
 SELECT now(),now(),?,'device',?*100000+i,'SERVER','climate','STRING','v'||CAST(? AS integer),now() FROM generate_series(1,?) i
 ON CONFLICT DO NOTHING`, device, writer, n, rows).Error
	}
	writeradmission.InstallUnderTraffic(t, db, func() error { return schema.NewControlWriterAdmissionSchema().Migrate(db) },
		schema.CheckControlWriterAdmission, []string{"entity_attributes"}, []writeradmission.Traffic{
			{Name: "bulk attributes", Writers: 4, Write: func(tx *gorm.DB, writer, n int) error {
				for chunk := range chunks {
					if err := write(tx, fmt.Sprintf("bulk-%d-%d", n, chunk), writer, n, 500); err != nil {
						return err
					}
					time.Sleep(50 * time.Millisecond)
				}
				return nil
			}},
			{Name: "single attribute", Writers: 4, Write: func(tx *gorm.DB, writer, n int) error {
				return write(tx, fmt.Sprintf("single-%d", n), writer, n, 1)
			}},
			{Name: "claim head", Writers: 1, Write: func(tx *gorm.DB, writer, n int) error {
				if err := tx.Exec(`INSERT INTO control_claim_heads(tenant_id,generation,required_protocol,updated_at)
 VALUES (?,1,1,clock_timestamp())`, fmt.Sprintf("head-%d", n)).Error; err != nil {
					return err
				}
				return tx.Exec("DELETE FROM control_claims WHERE tenant_id=?", fmt.Sprintf("head-%d", n)).Error
			}},
		})
}

func TestClaimsV20DMWriterHistoricalReplay(t *testing.T) {
	instance := fmt.Sprintf("dcdmhist%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return postgresRdbManagerWithMigrations(t, instance, schema.Migrations).DB(core.WithSystemContext(t.Context()))
	}
	writeradmission.HistoricalReplay(t, open(), schema.Migrations, schema.NewControlIdentityV20Schema().ID,
		schema.NewControlWriterAdmissionSchema().ID, "device_management_migrations", nil, func() { open() },
		func(tx *gorm.DB) error {
			return errors.Join(schema.CheckControlGuardV20(tx), schema.CheckControlRecovery(tx), schema.CheckControlRouteExclusions(tx))
		})
}
