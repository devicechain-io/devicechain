// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/writeradmission"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// How long a step may take before a case gives up on it. A migration that waits for a
// writer the case holds open never returns, so this can be long: it has to cover a slow
// disk, and shorter limits failed there without proving more.
const patience = 30 * time.Second

// Each case owns its database so only its own writers can appear in the lock queue.
func lockFixture(t *testing.T, a area, name string) (*gorm.DB, func(context.Context, int) error) {
	t.Helper()
	host := os.Getenv("DC_IT_PGHOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		var err error
		port, err = strconv.Atoi(raw)
		require.NoError(t, err)
	}
	require.NoError(t, ensureDatabase(t.Context(), host, port, "postgres", "postgres", name))
	// Dropped when the case ends, after its handle is closed: a database with TimescaleDB
	// holds one of the server's few job-scheduler slots for as long as it exists, and the
	// ones left behind used up the pool for every later test. FORCE ends the connections
	// the migration runs opened.
	t.Cleanup(func() {
		admin, err := openDatabase(host, port, "postgres", "postgres", "postgres")
		if err != nil {
			t.Errorf("dropping %s: %v", name, err)
			return
		}
		defer closeDatabase(admin)
		if err := admin.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS %q WITH (FORCE)", name)).Error; err != nil {
			t.Errorf("dropping %s: %v", name, err)
		}
	})
	db, err := openDatabase(host, port, "postgres", "postgres", name)
	require.NoError(t, err)
	t.Cleanup(func() { closeDatabase(db) })
	if major := os.Getenv("DC_IT_PGMAJOR"); major != "" {
		var got string
		require.NoError(t, db.Raw("SELECT current_setting('server_version_num')::int / 10000").Row().Scan(&got))
		require.Equal(t, major, got)
	}
	require.NoError(t, dropSchemaWithRetry(func(q string) error { return db.Exec(q).Error }, a.name, time.Sleep, logRetry))
	return db, func(ctx context.Context, end int) error {
		return migrateSome(ctx, a.name, a.migrations[:end], host, port, "postgres", "postgres", name)
	}
}

// Observe the queued lock and its mode while the old transaction is still open.
func startBlockedMigration(t *testing.T, db *gorm.DB, area, table, mode string, run func() error) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run() }()
	name := rdb.QuoteIdentifier(area) + "." + rdb.QuoteIdentifier(table)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(patience)
	for {
		select {
		case err := <-done:
			t.Fatalf("migration returned while writer was open: %v", err)
		case <-timeout:
			t.Fatalf("migration never queued for %s on %s", mode, name)
		case <-tick.C:
			var waiting bool
			require.NoError(t, db.Raw(`SELECT EXISTS (SELECT FROM pg_locks
				WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database())
				AND locktype='relation' AND relation=?::regclass AND mode=? AND NOT granted)`,
				name, mode).Row().Scan(&waiting))
			if waiting {
				return done
			}
		}
	}
}

const (
	commandGuardID = "20270405000107"
	gateID         = "20270405000110"
	deviceGuardID  = "20270405000105"
	policyID       = "20270405000103"
	epochID        = "20270410000011"
)

// Run a real chain prefix and restart through the same manager, advisory
// lock and ledger as a pod. Never use today's schema as the predecessor.
func beforeGuard(t *testing.T, id string) (*gorm.DB, func(context.Context) error, string) {
	t.Helper()
	for _, a := range areas {
		k := slices.IndexFunc(a.migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
		if k < 0 {
			continue
		}
		db, run := lockFixture(t, a, "dcbusy"+id)
		// Setup only. Some released migrations cancel a statement of theirs after one
		// second, which a slow disk can exceed. A pod then restarts and replays the
		// chain, and so does this.
		var err error
		for range 5 {
			if err = run(t.Context(), k); !rdb.IsStatementCanceled(err) {
				break
			}
			t.Logf("replaying the predecessor chain of %s: %v", id, err)
		}
		require.NoError(t, err)
		return db, func(ctx context.Context) error { return run(ctx, k+1) }, a.name
	}
	t.Fatalf("missing migration %s", id)
	return nil, nil, ""
}

func TestMigrationLockBatchOrder(t *testing.T) {
	for _, id := range []string{commandGuardID, gateID} {
		t.Run(id, func(t *testing.T) {
			db, run, area := beforeGuard(t, id)
			writer := db.Begin()
			defer writer.Rollback()
			require.NoError(t, writer.Exec(`SELECT count(*) FROM "command-delivery".commands WHERE tenant_id='old'`).Error)
			var done <-chan error
			cmd, batch := insertPrevReleaseCommandPaused(t, writer, "old", "principal:alice", false, nil, 0, func() {
				// The gate changes only commands. A batch paused before inserting
				// commands must not hold it up. The enqueue guard needs batches first.
				if id == gateID {
					ctx, cancel := context.WithTimeout(t.Context(), patience)
					defer cancel()
					require.NoError(t, run(ctx))
				} else {
					done = startBlockedMigration(t, db, area, "command_batches", "ShareRowExclusiveLock", func() error { return run(t.Context()) })
				}
				require.NoError(t, writer.Exec("SET LOCAL lock_timeout='100ms'").Error)
			})
			require.NoError(t, writer.Commit().Error)
			if done != nil {
				require.NoError(t, <-done)
			}
			var count int
			require.NoError(t, db.Raw(`SELECT count(*) FROM "command-delivery".commands c
   JOIN "command-delivery".command_batches b ON b.id=c.batch_id AND b.token=c.batch_token
   WHERE c.id=? AND b.id=? AND c.tenant_id='old'`, cmd, batch).Row().Scan(&count))
			require.Equal(t, 1, count)
		})
	}
}

func TestMigrationLockDevicePurge(t *testing.T) {
	db, run, area := beforeGuard(t, deviceGuardID)
	purge := db.Begin()
	defer purge.Rollback()
	// The v1.18 sweep deletes these tables in catalog order. It must
	// still be able to reach attributes while policy DDL is queued.
	require.NoError(t, purge.Exec(`DELETE FROM "device-management".control_activation_stages WHERE tenant_id='old';
 DELETE FROM "device-management".control_admission_policies WHERE tenant_id='old'`).Error)
	done := startBlockedMigration(t, db, area, "control_admission_policies", "AccessExclusiveLock", func() error { return run(t.Context()) })
	require.NoError(t, purge.Exec(`SET LOCAL lock_timeout='50ms';
 DELETE FROM "device-management".entity_attributes WHERE tenant_id='old'`).Error)
	require.NoError(t, purge.Commit().Error)
	require.NoError(t, <-done)
}

// Hold the next table until the chain deadline. Keep every completed
// table busy on the next start, so an idempotent redo that still takes
// the lock cannot pass. Finally lose the ledger row after the last commit.
func TestMigrationLockResumes(t *testing.T) {
	for _, id := range []string{commandGuardID, gateID, deviceGuardID, policyID, epochID} {
		t.Run(id, func(t *testing.T) {
			db, run, area := beforeGuard(t, id)
			prefix := rdb.QuoteIdentifier(area) + "."
			ledger := prefix + rdb.MigrationTableName(area)
			held := db.Begin()
			defer held.Rollback()
			pin := func(table string) {
				t.Helper()
				require.NoError(t, held.Exec("LOCK TABLE "+prefix+table+" IN ROW EXCLUSIVE MODE").Error)
			}
			startWithin := func(limit time.Duration) error {
				ctx, cancel := context.WithTimeout(t.Context(), limit)
				defer cancel()
				return run(ctx)
			}
			start := func() error { return startWithin(patience) }
			cut := func(table, proof string) {
				t.Helper()
				blocker := db.Begin()
				defer blocker.Rollback()
				require.NoError(t, blocker.Exec("LOCK TABLE "+prefix+table+" IN ROW EXCLUSIVE MODE").Error)
				// This run ends only at its deadline, so try a short one first. A deadline
				// that fell before the chain reached the table gets a second, long one.
				err := startWithin(2 * time.Second)
				if err != nil && !strings.Contains(err.Error(), table) {
					err = startWithin(patience)
				}
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, table)
				var ok bool
				require.NoError(t, db.Raw("SELECT ("+proof+") AND NOT EXISTS(SELECT FROM "+ledger+" WHERE id=?)", id).Row().Scan(&ok))
				require.True(t, ok, "missing committed prefix before %s", table)
				writeAtGuardCut(t, db, id, table)
			}
			switch id {
			case commandGuardID:
				cut("command_control_verdicts", `EXISTS (SELECT FROM pg_trigger WHERE tgrelid='"command-delivery".command_batches'::regclass AND tgname='dc_require_control_batch_enqueue' AND tgenabled='A')`)
				pin("command_batches")
				cut("control_admission_policies", `EXISTS (SELECT FROM pg_trigger WHERE tgrelid='"command-delivery".commands'::regclass AND tgname='dc_require_control_enqueue' AND tgenabled='A')`)
				pin("commands")
				pin("command_control_verdicts")
			case deviceGuardID:
				cut("control_admission_policies", `(SELECT prosrc LIKE '%pg_try_advisory_xact_lock_shared%' FROM pg_proc WHERE oid='"device-management".dc_require_control_write()'::regprocedure)`)
				pin("entity_attributes")
			}
			require.NoError(t, start())
			switch id {
			case commandGuardID, deviceGuardID:
				pin("control_admission_policies")
			case gateID:
				pin("commands")
			case epochID:
				pin("iam_control_activation_requests")
				pin("iam_control_admission_policy_revisions")
			}
			lost := db.Exec("DELETE FROM "+ledger+" WHERE id=?", id)
			require.NoError(t, lost.Error)
			require.EqualValues(t, 1, lost.RowsAffected)
			writeAtGuardCut(t, db, id, "complete")
			require.NoError(t, start())
			var recorded bool
			require.NoError(t, db.Raw("SELECT EXISTS (SELECT FROM "+ledger+" WHERE id=?)", id).Row().Scan(&recorded))
			require.True(t, recorded)
		})
	}
}

// The old SHADOW writer and the new writer must both work after every
// commit, even before the migration has recorded its ID.
func writeAtGuardCut(t *testing.T, db *gorm.DB, id, cut string) {
	t.Helper()
	switch id {
	case commandGuardID, gateID:
		insertPrevReleaseCommand(t, db, "legacy-"+cut, "principal:alice", false, nil, 0)
		require.NoError(t, db.Exec(`INSERT INTO "command-delivery".commands
 (tenant_id,token,device_token,name,status,origin_class,control_kind,control_writer)
 VALUES (?,'direct','pump','start','QUEUED','MANUAL','DIRECT','operator')`, "new-"+cut).Error)
		if id == gateID {
			require.NoError(t, db.Exec(`INSERT INTO "command-delivery".command_dispatch_gates
 VALUES ('new',1,0,0,0,0,1,1,1,'OPEN','',0,0,0,NULL)`).Error)
		}
	case deviceGuardID:
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := attrprotocol.Mark(tx); err != nil {
				return err
			}
			return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (tenant_id,entity_type,entity_id,scope,attr_key,value_type,value,last_updated)
 VALUES (?,'device',1,'SHARED','setpoint','STRING','warm',now())`, "legacy-"+cut).Error
		}))
		require.NoError(t, db.Exec(`INSERT INTO "device-management".control_admission_policies
 (tenant_id,requested,effective,revision,synced_at,activation_epoch) VALUES (?,'SHADOW','SHADOW',1,now(),NULL)`, "new-"+cut).Error)
	case policyID, epochID:
		require.NoError(t, db.Exec(`INSERT INTO "user-management".iam_control_admission_policy_revisions
 VALUES ('legacy',1,'SHADOW','old','old policy',now()), ('new',1,'ENFORCE','new','new policy',now())`).Error)
	}
}

func TestMigrationLockSuccessor(t *testing.T) {
	db, run, area := beforeGuard(t, gateID)
	require.NoError(t, run(t.Context()))
	lose := func() {
		res := db.Exec(`DELETE FROM "command-delivery".`+rdb.MigrationTableName(area)+" WHERE id=?", commandGuardID)
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}
	lose()
	require.NoError(t, run(t.Context()))
	lose()
	require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".command_dispatch_reservations DISABLE TRIGGER dc_protect_attempt`).Error)
	require.ErrorContains(t, run(t.Context()), "unexpected handoff")
}

// The old batch and single-command paths overlap the verdict worker
// and policy refresh. On new tables the only old writer is tenant purge.
func TestMigrationLockContinuousWriters(t *testing.T) {
	for _, id := range []string{commandGuardID, gateID, deviceGuardID, policyID, epochID} {
		t.Run(id, func(t *testing.T) {
			db, run, area := beforeGuard(t, id)
			var traffic []writeradmission.Traffic
			var busy []string
			add := func(name string, tables []string, stmts ...string) {
				busy = append(busy, tables...)
				traffic = append(traffic, writeradmission.Traffic{Name: name, Writers: 3, Write: func(tx *gorm.DB, w, n int) error {
					// Stagger the sessions so even the last 500 ms predecessor
					// attempt meets an incumbent with work still to do.
					if n == 0 {
						time.Sleep(time.Duration(w) * 280 * time.Millisecond) // sleep-ok: stagger the simulated writers
					}
					for _, stmt := range stmts {
						if err := tx.Exec(stmt, fmt.Sprintf("%s-%d-%d", name, w, n)).Error; err != nil {
							return err
						}
					}
					time.Sleep(850 * time.Millisecond) // sleep-ok: simulate work between the write and commit
					return nil
				}})
			}
			if id == commandGuardID || id == deviceGuardID {
				add("refresh", []string{"control_admission_policies"}, `INSERT INTO `+rdb.QuoteIdentifier(area)+`.control_admission_policies
    (tenant_id,requested,effective,revision,synced_at) VALUES (?,'INHERIT','SHADOW',1,clock_timestamp())
    ON CONFLICT (tenant_id) DO UPDATE SET requested=excluded.requested,effective=excluded.effective,revision=excluded.revision,synced_at=excluded.synced_at`)
				add("purge", []string{"control_activation_stages", "control_activation_identities", "control_activation_releases"},
					`DELETE FROM `+rdb.QuoteIdentifier(area)+`.control_activation_identities WHERE tenant_id=?`,
					`DELETE FROM `+rdb.QuoteIdentifier(area)+`.control_activation_releases WHERE tenant_id=?`,
					`DELETE FROM `+rdb.QuoteIdentifier(area)+`.control_activation_stages WHERE tenant_id=?`)
			}
			switch id {
			case commandGuardID, gateID:
				add("batch", []string{"command_batches", "commands"},
					`INSERT INTO "command-delivery".command_batches(tenant_id,token,name,target_kind,allow_partial,resolved,accepted) VALUES (?,'batch','start','DEVICES',false,1,1)`,
					`INSERT INTO "command-delivery".commands(tenant_id,token,device_token,name,status,batch_token) VALUES (?,'cmd','pump','start','QUEUED','batch')`)
				add("direct", nil, `INSERT INTO "command-delivery".commands(tenant_id,token,device_token,name,status) VALUES (?,'cmd','pump','start','QUEUED')`)
				add("verdict", []string{"command_control_verdicts"}, `INSERT INTO "command-delivery".command_control_verdicts
   (tenant_id,placement_epoch,incarnation,command_id,token,created_at,status,device,point,generation,coverage_epoch,source_epoch,read_at,refresh_after,decision)
   VALUES (?,1,0,1,'cmd',now(),'QUEUED','pump','start',1,1,1,now(),now(),'{}')`)
			case deviceGuardID:
				add("attributes", []string{"entity_attributes"}, `INSERT INTO "device-management".entity_attributes(created_at,updated_at,tenant_id,entity_type,entity_id,scope,attr_key,value_type,value,last_updated)
    VALUES(now(),now(),?,'device',1,'SERVER','climate','STRING','v',now())`)
			case policyID, epochID:
				add("purge", []string{"iam_control_activation_requests"}, `DELETE FROM "user-management".iam_control_activation_requests WHERE tenant_id=?`)
				add("policy", []string{"iam_control_admission_policy_revisions"}, `INSERT INTO "user-management".iam_control_admission_policy_revisions
    (tenant_id,revision,requested,actor,reason,created_at) VALUES (?,1,'SHADOW','old-operator','overlap',now()) ON CONFLICT DO NOTHING`)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
			defer cancel()
			writeradmission.InstallUnderTraffic(t, db, func() error { return run(ctx) }, func(db *gorm.DB) error {
				var recorded bool
				if err := db.Raw("SELECT EXISTS(SELECT FROM "+rdb.QuoteIdentifier(area)+"."+rdb.MigrationTableName(area)+" WHERE id=?)", id).Row().Scan(&recorded); err != nil {
					return err
				}
				if !recorded {
					return fmt.Errorf("migration %s not recorded", id)
				}
				return nil
			}, busy, traffic)
		})
	}
}
