// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The sweep takes devices, attributes and facet refs before the rows that these deletes
// already hold. In the same-table case we force two valid scan orders over the same two
// definitions, one historical and one live. PostgreSQL chooses the victim in each schedule.
func TestClaimsV20DMDeletesRetryAgainstPurgePostgres(t *testing.T) {
	type deleteFunc func(*Api, context.Context, string) (bool, error)
	for _, c := range []struct {
		name, table string
		remove      deleteFunc
	}{
		{"type", "device_types", (*Api).DeleteDeviceType},
		{"area", "areas", (*Api).DeleteArea},
		{"customer", "customers", (*Api).DeleteCustomer},
		{"asset", "assets", (*Api).DeleteAsset},
		{"group", "entity_groups", (*Api).DeleteEntityGroup},
		{"command", "command_definitions", (*Api).DeleteCommandDefinition},
		{"metric", "metric_definitions", (*Api).DeleteMetricDefinition},
		{"rule", "detection_rules", (*Api).DeleteDetectionRule},
	} {
		for _, victim := range []string{"delete", "purge"} {
			t.Run(c.name+"/"+victim, func(t *testing.T) {
				f := newPgFixture(t)
				ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
				var workers sync.WaitGroup
				defer func() {
					cancel()
					workers.Wait()
				}()
				system := core.WithSystemContext(ctx)
				sys, db := f.mgr.DB(system), f.mgr.DB(ctx)
				token := "target"
				var id, firstDefinition uint
				switch c.name {
				case "type":
					token = "dt-a"
				case "area":
					_, err := f.api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: "kind"})
					require.NoError(t, err)
					row, err := f.api.CreateArea(ctx, &AreaCreateRequest{Token: token, AreaTypeToken: "kind"})
					require.NoError(t, err)
					id = row.ID
				case "asset":
					_, err := f.api.CreateAssetType(ctx, &AssetTypeCreateRequest{Token: "kind"})
					require.NoError(t, err)
					row, err := f.api.CreateAsset(ctx, &AssetCreateRequest{Token: token, AssetTypeToken: "kind"})
					require.NoError(t, err)
					id = row.ID
				case "customer":
					_, err := f.api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{Token: "kind"})
					require.NoError(t, err)
					row, err := f.api.CreateCustomer(ctx, &CustomerCreateRequest{Token: token, CustomerTypeToken: "kind"})
					require.NoError(t, err)
					id = row.ID
				case "group":
					group := createDynamicGroup(t, f.api, ctx, token, `attr["kind"] == "member"`)
					id = group.ID
					_, err := f.api.PublishEntityGroup(ctx, token, nil, nil, "tester")
					require.NoError(t, err)
					_, err = f.api.SetEntityGroupAccessScope(ctx, token, true)
					require.NoError(t, err)
					require.Positive(t, f.count(&EntityGroupFacetRef{}))
				default:
					_, err := f.api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "profile"})
					require.NoError(t, err)
					for i := range 2 {
						var row any
						switch c.name {
						case "command":
							row, err = f.api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{
								Token: token, DeviceProfileToken: "profile", CommandKey: fmt.Sprintf("drive%d", i)})
						case "metric":
							row, err = f.api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{
								Token: token, DeviceProfileToken: "profile", MetricKey: fmt.Sprintf("speed%d", i), DataType: "DOUBLE"})
						case "rule":
							row, err = f.api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{
								Token: token, DeviceProfileToken: "profile", Definition: `{}`})
						}
						require.NoError(t, err)
						if i == 0 {
							require.NoError(t, db.Delete(row).Error)
							var ids []uint
							require.NoError(t, db.Unscoped().Model(row).Where("token = ?", token).Pluck("id", &ids).Error)
							require.Len(t, ids, 1)
							firstDefinition = ids[0]
						}
					}
				}
				if id != 0 {
					f.device("source")
					kind, err := f.api.CreateEntityRelationshipType(ctx, &EntityRelationshipTypeCreateRequest{Token: "link"})
					require.NoError(t, err)
					require.NoError(t, db.Create(&EntityRelationship{
						TokenReference: rdb.TokenReference{Token: "link"},
						SourceType:     "device", SourceId: pgDeviceID(t, f, "source"),
						TargetType: c.name, TargetId: id, TargetToken: token, RelationshipTypeId: kind.ID,
					}).Error)
					if c.name != "group" {
						require.NoError(t, db.Create(&EntityAttribute{
							EntityType: c.name, EntityId: id, Scope: "SHARED", AttrKey: "kind",
							ValueType: "STRING", LastUpdated: time.Now(),
						}).Error)
					}
				}

				plan, err := tenantpurge.Classify(system, sys)
				require.NoError(t, err)
				attrprotocol.RegisterPurge(plan)
				purgeTimer, deleteTimer := "500ms", "30s"
				if victim == "delete" {
					purgeTimer, deleteTimer = deleteTimer, purgeTimer
				}
				var attempts, sweeps atomic.Int32
				before := plan.BeforeDelete
				plan.BeforeDelete = func(tx *gorm.DB, tenant string) error {
					sweeps.Add(1)
					if err := deadlockAfter(tx, purgeTimer); err != nil {
						return err
					}
					if firstDefinition != 0 {
						// Visit the historical row first, in the heap's insertion order.
						if err := tx.Exec("SET LOCAL enable_indexscan = off; SET LOCAL enable_bitmapscan = off").Error; err != nil {
							return err
						}
					}
					return before(tx, tenant)
				}
				queries := f.mgr.Database.Callback().Query()
				const callback = "test:delete-purge-attempt"
				require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Context.Value(deleteRaceRole{}) != "delete" || tx.Statement.Table != c.table {
						return
					}
					_, locking := tx.Statement.Clauses["FOR"]
					_, readingTenant := tx.Statement.Dest.(*[]string)
					if !locking && !readingTenant {
						return
					}
					// For edge deletes count the tenant lookup, even if the row is gone and
					// the second attempt never gets as far as taking its locks.
					if id != 0 && !readingTenant {
						return
					}
					attempts.Add(1)
					if firstDefinition != 0 {
						tx.Statement.AddClause(clause.OrderBy{Columns: []clause.OrderByColumn{{Column: clause.Column{Name: "id"}, Desc: true}}})
					}
					if err := deadlockAfter(tx, deleteTimer); err != nil {
						_ = tx.AddError(err)
					}
				}))
				t.Cleanup(func() { _ = queries.Remove(callback) })
				deadlocks := watchDeadlocks(t, f.api)
				deleted, purged := make(chan error, 1), make(chan error, 1)
				var removed bool
				startDelete := func() {
					workers.Go(func() {
						var err error
						removed, err = c.remove(f.api, context.WithValue(ctx, deleteRaceRole{}, "delete"), token)
						deleted <- err
					})
				}
				startPurge := func() {
					workers.Go(func() {
						_, err := tenantpurge.Sweep(system, sys, plan, f.tenant, time.Now().Add(-time.Second), nil)
						purged <- err
					})
				}
				if firstDefinition != 0 {
					// A BEFORE DELETE trigger runs with the historical row already locked.
					// Park the sweep there until the API holds the live row and waits for it.
					const gate = 719_162
					table := fmt.Sprintf(`"device-management".%q`, c.table)
					const function = `"device-management".test_delete_purge_gate`
					require.NoError(t, sys.Exec(fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
						BEGIN PERFORM pg_advisory_xact_lock(%d); RETURN OLD; END $$`, function, gate)).Error)
					t.Cleanup(func() {
						require.NoError(t, f.mgr.DB(core.WithSystemContext(f.ctx)).Exec("DROP FUNCTION "+function+"() CASCADE").Error)
					})
					require.NoError(t, sys.Exec(fmt.Sprintf(`CREATE TRIGGER test_delete_purge_gate BEFORE DELETE ON %s
						FOR EACH ROW WHEN (OLD.id = %d) EXECUTE FUNCTION %s()`, table, firstDefinition, function)).Error)
					stopper := sys.Begin()
					require.NoError(t, stopper.Error)
					defer stopper.Rollback()
					require.NoError(t, stopper.Exec("SELECT pg_advisory_xact_lock(?)", gate).Error)
					startPurge()
					stopperPID := unitBackend(t, stopper)
					require.True(t, blockedOrDone(t, f.mgr.Database, stopperPID, purged), "purge must hold the historical row")
					purgePID := deleteRaceWaiter(f.mgr.Database, stopperPID, "%")
					startDelete()
					require.True(t, blockedOrDone(t, f.mgr.Database, purgePID, deleted), "delete must wait for the historical row")
					require.NoError(t, stopper.Commit().Error)
				} else {
					held, release := parkDeleteRace(t, f.api, ctx, "query", "delete", func(tx *gorm.DB) bool {
						if c.name == "type" {
							return tx.Statement.Table == "integration_device_types" && strings.Contains(tx.Statement.SQL.String(), "count(")
						}
						_, locking := tx.Statement.Clauses["FOR"]
						return locking && tx.Statement.Table == "entity_relationships"
					})
					defer release()
					startDelete()
					pid := deleteRacePID(t, ctx, held)
					if c.name == "type" {
						// The counts passed. The type's NO KEY UPDATE still permits the
						// device insert's KEY SHARE, before the purge prelocks devices.
						f.device("late")
					}
					startPurge()
					require.True(t, blockedOrDone(t, f.mgr.Database, pid, purged), "purge must reach the row held by delete")
					release()
				}
				require.NoError(t, awaitResult(t, ctx, purged, "purge"))
				err = awaitResult(t, ctx, deleted, "delete")
				require.EqualValues(t, 1, deadlocks.Load(), "the two transactions must form the cycle once")
				require.False(t, rdb.IsLockContention(err), "delete returned the database error: %v", err)
				if victim == "delete" {
					require.EqualValues(t, 1, sweeps.Load())
					require.Greater(t, attempts.Load(), int32(1), "delete must start a fresh transaction")
					require.True(t, err == nil || errors.Is(err, gorm.ErrRecordNotFound), "the pinned rows are now gone: %v", err)
					require.False(t, removed)
				} else {
					require.EqualValues(t, 2, sweeps.Load(), "purge must start a fresh transaction")
					require.EqualValues(t, 1, attempts.Load())
					if c.name == "type" {
						require.ErrorIs(t, err, ErrEntityInUse, "the rolled-back sweep left the late device's FK")
						require.False(t, removed)
					} else {
						require.NoError(t, err)
						require.True(t, removed)
					}
				}
				var left int64
				require.NoError(t, sys.Table(fmt.Sprintf(`"device-management".%q`, c.table)).Where("tenant_id = ?", f.tenant).Count(&left).Error)
				require.Zero(t, left)
			})
		}
	}
}

// Hold the ownership queue row so the timeout occurs after the delete has written both
// its journal and its deletion outbox. Release it after the first timeout or keep it
// held through exhaustion.
func TestClaimsV20DMAreaDeleteRetriesLateLockTimeoutPostgres(t *testing.T) {
	for _, retryCommits := range []bool{true, false} {
		t.Run(fmt.Sprintf("commit=%t", retryCommits), func(t *testing.T) {
			f := newPgFixture(t)
			ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
			defer cancel()
			db := f.mgr.DB(ctx)
			_, err := f.api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: "kind"})
			require.NoError(t, err)
			area, err := f.api.CreateArea(ctx, &AreaCreateRequest{Token: "target", AreaTypeToken: "kind"})
			require.NoError(t, err)
			f.device("source")
			source := pgDeviceID(t, f, "source")
			kind, err := f.api.CreateEntityRelationshipType(ctx, &EntityRelationshipTypeCreateRequest{Token: "link"})
			require.NoError(t, err)
			require.NoError(t, db.Create(&EntityRelationship{
				TokenReference: rdb.TokenReference{Token: "link"},
				SourceType:     "device", SourceId: source,
				TargetType: "area", TargetId: area.ID, TargetToken: area.Token, RelationshipTypeId: kind.ID,
			}).Error)
			_, err = queueOwnershipOnTx(db, []uint{source})
			require.NoError(t, err)
			stopper := db.Begin()
			require.NoError(t, stopper.Error)
			defer stopper.Rollback()
			var ownership PendingOwnershipFact
			require.NoError(t, stopper.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("device_id = ?", source).Take(&ownership).Error)

			creates := f.mgr.Database.Callback().Create()
			const name = "test:delete-outbox-timeout"
			require.NoError(t, creates.Before("gorm:create").Register(name, func(tx *gorm.DB) {
				if tx.Statement.Table == "pending_ownership_facts" {
					err := tx.Session(&gorm.Session{NewDB: true}).Exec("SET LOCAL lock_timeout = '60ms'").Error
					if err != nil {
						_ = tx.AddError(err)
					}
				}
			}))
			var timeouts int
			require.NoError(t, creates.After("*").Register(name+":observe", func(tx *gorm.DB) {
				if tx.Statement.Table == "pending_ownership_facts" && rdb.IsLockNotAvailable(tx.Error) {
					timeouts++
					if retryCommits && timeouts == 1 {
						require.NoError(t, stopper.Rollback().Error)
					}
				}
			}))
			t.Cleanup(func() {
				_ = creates.Remove(name)
				_ = creates.Remove(name + ":observe")
			})

			deleted, err := f.api.DeleteArea(ctx, area.Token)
			var committed int64
			if retryCommits {
				require.NoError(t, err)
				require.True(t, deleted)
				require.Equal(t, 1, timeouts)
				committed = 1
			} else {
				require.True(t, answersStaleWrite(err), "got %v", err)
				require.False(t, deleted)
				require.Equal(t, withdrawalAttempts, timeouts)
			}
			var journal int64
			require.NoError(t, db.Model(&rdb.AuditEvent{}).
				Where("tenant_id = ? AND table_name = ? AND operation = ?", f.tenant, "areas", "delete").Count(&journal).Error)
			require.Equal(t, int64(1)-committed, f.count(&Area{}))
			require.Equal(t, committed, journal)
			require.Equal(t, committed, f.count(&PendingEntityDeletion{}))
		})
	}
}
