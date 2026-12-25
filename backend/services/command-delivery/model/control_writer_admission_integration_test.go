// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// batchInsert and batchCommands are the two statements of a v1.18 batch transaction.
const (
	batchInsert = `INSERT INTO command_batches(tenant_id,token,name,target_kind,allow_partial,resolved,accepted)
 VALUES (?,?,'start','DEVICES',false,1,1)`
	batchCommands = `INSERT INTO commands(tenant_id,token,device_token,name,status,batch_token)
 SELECT ?,gen_random_uuid()::text,'pump','start','QUEUED',? FROM generate_series(1,?)`
)

func TestClaimsV20CDWriterCompatibility(t *testing.T) {
	instance := fmt.Sprintf("dccdwarm%d", time.Now().UnixNano())
	id := NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return reopenPostgresApi(t, instance, end).RDB.DB(core.WithSystemContext(t.Context()))
	}
	db := open(n)
	writeradmission.Compatibility(t, db, func() { open(n + 1) }, func(conn *gorm.DB, n int) {
		token := fmt.Sprintf("command%d", n)
		require.NoError(t, conn.Exec(`INSERT INTO commands(tenant_id,token,device_token,name,status)
 VALUES ('peer',?,'pump','start','QUEUED')`, token).Error)
		result := conn.Exec("UPDATE commands SET status='SENT',dispatch_nonce='old' WHERE tenant_id='peer' AND token=?", token)
		require.NoError(t, result.Error)
		require.EqualValues(t, 1, result.RowsAffected)
		batch := fmt.Sprintf("batch%d", n)
		require.NoError(t, conn.Exec(batchInsert, "peer", batch).Error)
		require.NoError(t, conn.Exec(batchCommands, "peer", batch, 3).Error)
	}, "command-delivery", "commands", "command_batches", "control_admission_policies")
}

func TestClaimsV20CDWriterCatalog(t *testing.T) {
	db := newPostgresApiOn(t, "dccdadmit").RDB.DB(core.WithSystemContext(t.Context()))
	writeradmission.Catalog(t, db, CheckControlWriterAdmission, inspectHandoffGuard)
}

func TestClaimsV20CDWriterFloorRaise(t *testing.T) {
	db := newPostgresApiOn(t, fmt.Sprintf("dccdfloor%d", time.Now().UnixNano())).RDB.DB(core.WithSystemContext(t.Context()))
	writeradmission.FloorRaise(t, db, ControlWriterFloor)
}

func TestClaimsV20CDWriterFloorRaisedAtStartup(t *testing.T) {
	id := fmt.Sprintf("dccdstart%d", time.Now().UnixNano())
	conf := unstartedPostgresManager(t, id, len(Migrations)).InstanceConfig.Configuration
	logins := writeradmission.NewStartupLogins(t, conf, id, "command-delivery")
	writeradmission.Startup(t, logins, ControlWriterFloor, func(login string) error {
		pod := unstartedPostgresManager(t, id, len(Migrations))
		pod.InstanceConfig.Configuration["username"], pod.InstanceConfig.Configuration["password"] = login, writeradmission.StartupPassword
		pod.AfterMigrations = ControlWriterFloor.AfterMigrations(id)
		return pod.ExecuteInitialize(context.Background())
	})
}

func TestClaimsV20CDWriterRaceAndReplay(t *testing.T) {
	instance := fmt.Sprintf("dccdraise%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return reopenPostgresApi(t, instance, len(Migrations)).RDB.DB(core.WithSystemContext(t.Context()))
	}
	db := open()
	writeradmission.Race(t, db, func() {
		id := NewControlWriterAdmissionSchema().ID
		lost := db.Exec("DELETE FROM command_delivery_migrations WHERE id=?", id)
		require.NoError(t, lost.Error)
		require.EqualValues(t, 1, lost.RowsAffected)
		restarted := open()
		require.NoError(t, CheckControlWriterAdmission(restarted))
		var marker string
		require.NoError(t, restarted.Raw("SELECT id FROM command_delivery_migrations WHERE id=?", id).Row().Scan(&marker))
		require.Equal(t, id, marker)
	}, []string{"commands", "command_batches", "command_control_verdicts", "command_dispatch_reservations", "command_dispatch_gates", "control_handoff_receipts", "control_route_exclusions"})
}

func TestClaimsV20CDWriterSnapshotBeforeInstall(t *testing.T) {
	writeradmission.SnapshotBeforeInstall(t, func(t *testing.T) (*gorm.DB, func()) {
		db, instance, n := cdBeforeInterlock(t)
		return db, func() { reopenPostgresApi(t, instance, n+1) }
	})
}

// cdBeforeInterlock returns a new database one migration short of the interlock, and
// that migration's index.
func cdBeforeInterlock(t *testing.T) (db *gorm.DB, instance string, n int) {
	instance = fmt.Sprintf("dccdpre%d", time.Now().UnixNano())
	id := NewControlWriterAdmissionSchema().ID
	n = slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	return reopenPostgresApi(t, instance, n).RDB.DB(core.WithSystemContext(t.Context())), instance, n
}

// A v1.18 batch enqueue inserts command_batches, then commands, in one transaction.
// A purge deletes command_batches long before control_admission_policies. No single
// install order suits both, so the installer must never wait while it holds a lock.
func TestClaimsV20CDWriterInstallOverlaps(t *testing.T) {
	writeradmission.InstallOverlaps(t, func(t *testing.T) (*gorm.DB, func(*gorm.DB) error) {
		db, _, _ := cdBeforeInterlock(t)
		return db, NewControlWriterAdmissionSchema().Migrate
	}, strings.Fields(writerRelations), CheckControlWriterAdmission, func(t *testing.T, db *gorm.DB) []writeradmission.Overlap {
		return []writeradmission.Overlap{
			{
				Name: "batch insert",
				Before: []string{`INSERT INTO command_batches(tenant_id,token,name,target_kind,allow_partial,resolved,accepted)
 VALUES ('peer','batch','start','DEVICES',false,1,1)`},
				After:   []string{`INSERT INTO commands(tenant_id,token,device_token,name,status) VALUES ('peer','batch-1','pump','start','QUEUED')`},
				Waiting: []string{"commands", "command_batches"},
			},
			writeradmission.PurgeOverlap(t, db, "command-delivery", "command_batches",
				[]string{"control_admission_policies", "command_batches"}),
		}
	})
}

// v1.18 batches of 2,000 devices overlap all the time, each holding command_batches and
// then commands, beside direct commands that hold commands alone.
func TestClaimsV20CDWriterInstallUnderTraffic(t *testing.T) {
	db, _, _ := cdBeforeInterlock(t)
	chunks := writeradmission.Chunks()
	ctx := rdb.WithMigrationLockBudget(db.Statement.Context, 75*time.Second)
	writeradmission.InstallUnderTraffic(t, db, func() error { return NewControlWriterAdmissionSchema().Migrate(db.WithContext(ctx)) },
		CheckControlWriterAdmission, []string{"command_batches", "commands"}, []writeradmission.Traffic{
			{Name: "batch", Writers: 4, Write: func(tx *gorm.DB, writer, n int) error {
				batch := fmt.Sprintf("batch-%d-%d", writer, n)
				if err := tx.Exec(batchInsert, "peer", batch).Error; err != nil {
					return err
				}
				for range chunks {
					if err := tx.Exec(batchCommands, "peer", batch, 500).Error; err != nil {
						return err
					}
					time.Sleep(50 * time.Millisecond) // the pod prepares the next chunk
				}
				return nil
			}},
			{Name: "direct command", Writers: 4, Write: func(tx *gorm.DB, writer, n int) error {
				return tx.Exec(`INSERT INTO commands(tenant_id,token,device_token,name,status)
 VALUES ('peer',?,'pump','start','QUEUED')`, fmt.Sprintf("direct-%d-%d", writer, n)).Error
			}},
		})
}

func TestClaimsV20CDWriterHistoricalReplay(t *testing.T) {
	instance := fmt.Sprintf("dccdhist%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return reopenPostgresApi(t, instance, len(Migrations)).RDB.DB(core.WithSystemContext(t.Context()))
	}
	writeradmission.HistoricalReplay(t, open(), Migrations, NewCommandOwnerV20().ID, NewControlWriterAdmissionSchema().ID,
		"command_delivery_migrations", func() { open() }, func(tx *gorm.DB) error {
			return errors.Join(inspectHandoffGuard(tx), CheckControlRecovery(tx), CheckControlRouteExclusions(tx))
		})
}
