// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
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

func TestClaimsV20CDWriterCompatibility(t *testing.T) {
	instance := fmt.Sprintf("dccdwarm%d", time.Now().UnixNano())
	id := NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresApiThrough(t, instance, end).RDB.DB(core.WithSystemContext(t.Context()))
	}
	db := open(n)
	writeradmission.Compatibility(t, db, func() { open(n + 1) }, func(conn *gorm.DB, n int) {
		token := fmt.Sprintf("command%d", n)
		require.NoError(t, conn.Exec(`INSERT INTO commands(tenant_id,token,device_token,name,status)
 VALUES ('peer',?,'pump','start','QUEUED')`, token).Error)
		result := conn.Exec("UPDATE commands SET status='SENT',dispatch_nonce='old' WHERE tenant_id='peer' AND token=?", token)
		require.NoError(t, result.Error)
		require.EqualValues(t, 1, result.RowsAffected)
	}, "command-delivery")
}

func TestClaimsV20CDWriterCatalog(t *testing.T) {
	db := newPostgresApiOn(t, "dccdadmit").RDB.DB(core.WithSystemContext(t.Context()))
	writeradmission.Catalog(t, db, CheckControlWriterAdmission)
}

func TestClaimsV20CDWriterRaceAndReplay(t *testing.T) {
	instance := fmt.Sprintf("dccdraise%d", time.Now().UnixNano())
	open := func() *gorm.DB {
		return newPostgresApiOn(t, instance).RDB.DB(core.WithSystemContext(t.Context()))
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
	instance := fmt.Sprintf("dccdsnap%d", time.Now().UnixNano())
	id := NewControlWriterAdmissionSchema().ID
	n := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.Positive(t, n)
	open := func(end int) *gorm.DB {
		return postgresApiThrough(t, instance, end).RDB.DB(core.WithSystemContext(t.Context()))
	}
	writeradmission.SnapshotBeforeInstall(t, open(n), func() { open(n + 1) })
}

// A v1.18 batch enqueue inserts command_batches, then commands, in one
// transaction. An installer that overlaps it must not already hold commands
// while it waits for command_batches. The control installs in the reverse
// order and must deadlock with the batch.
func TestClaimsV20CDWriterInstallFollowsBatchOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reverse bool
	}{{"batch order", false}, {"control: reverse order", true}} {
		t.Run(tc.name, func(t *testing.T) {
			instance := fmt.Sprintf("dccdorder%d", time.Now().UnixNano())
			id := NewControlWriterAdmissionSchema().ID
			n := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
			require.Positive(t, n)
			db := postgresApiThrough(t, instance, n).RDB.DB(core.WithSystemContext(t.Context()))
			relations := strings.Fields(writerRelations)
			if tc.reverse {
				slices.Reverse(relations)
			}
			batch := db.Begin()
			require.NoError(t, batch.Error)
			defer batch.Rollback()
			require.NoError(t, batch.Exec(`INSERT INTO command_batches(tenant_id,token,name,target_kind,allow_partial,resolved,accepted)
 VALUES ('peer','batch','start','DEVICES',false,1,1)`).Error)

			installer := db.Begin()
			require.NoError(t, installer.Error)
			defer installer.Rollback()
			require.NoError(t, installer.Exec("SET LOCAL lock_timeout='10s'").Error)
			var pid int
			require.NoError(t, installer.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))
			installed := make(chan error, 1)
			go func() { installed <- installWriterAdmission(installer, relations) }()
			require.Eventually(t, func() bool {
				var waiting bool
				return db.Raw("SELECT cardinality(pg_blocking_pids(?)) > 0", pid).Scan(&waiting).Error == nil && waiting
			}, 10*time.Second, 5*time.Millisecond, "the installer never reached the open batch")

			require.NoError(t, batch.Exec("SET LOCAL lock_timeout='5s'").Error)
			err := batch.Exec(`INSERT INTO commands(tenant_id,token,device_token,name,status) VALUES ('peer','batch-1','pump','start','QUEUED')`).Error
			if tc.reverse {
				// The two wait on each other; Postgres aborts whichever side runs
				// the deadlock check first, so either one may carry the error.
				batch.Rollback()
				var installErr error
				select {
				case installErr = <-installed:
				case <-time.After(10 * time.Second):
					t.Fatal("installer still blocked")
				}
				require.True(t, rdb.IsLockNotAvailable(err) || rdb.IsDeadlock(err) || rdb.IsDeadlock(installErr),
					"control: reverse install order did not deadlock the batch: batch=%v installer=%v", err, installErr)
				return
			}
			require.NoError(t, err, "the installer held commands while waiting for command_batches")
			require.NoError(t, batch.Commit().Error)
			select {
			case err := <-installed:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("installer still blocked after the batch committed")
			}
			require.NoError(t, CheckControlWriterAdmission(installer))
			require.NoError(t, installer.Commit().Error)
		})
	}
}
