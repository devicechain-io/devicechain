// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"strings"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// intervalFixture admits one owner-assisted request for the tenant and returns its stored row
// and route. Nothing in this build can release it, so the tests park it themselves.
func intervalFixture(t *testing.T) (*Store, *gorm.DB, journalRequest, int) {
	t.Helper()
	s, db, key := claimsStore(t, false)
	ctx := t.Context()
	table, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	vp := table.VPartition(s.db.Microservice.InstanceId, key.tenant)
	_, err = testCoordinator(s).Request(ctx, requested(key.tenant))
	require.NoError(t, err)
	var row journalRequest
	require.NoError(t, db.Where("tenant_id = ?", key.tenant).Take(&row).Error)
	var interval controlPlacementInterval
	require.NoError(t, db.Where("tenant_id = ?", key.tenant).Take(&interval).Error)
	require.True(t, interval.Protected)
	require.Equal(t, vp, interval.VPartition)
	require.EqualValues(t, row.PlacementEpoch, interval.FromGeneration)
	require.Equal(t, row.Epoch, interval.FirstEpoch)
	return s, db, row, vp
}

// finish parks the request as a completed ENFORCE activation, or as a completed SHADOW return
// after it, and settles the interval the way the coordinator does when a request finishes.
func finish(t *testing.T, db *gorm.DB, row journalRequest, target string) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&journalRequest{}).Where("tenant_id = ? AND epoch = ?", row.TenantId, row.Epoch).
			Updates(map[string]any{"phase": completeActivation, "target": target, "finished_at": time.Now(), "lease_owner": nil}).Error; err != nil {
			return err
		}
		return settleInterval(tx, row.TenantId, row.Incarnation)
	}))
}

func continuousNow(t *testing.T, s *Store, row journalRequest) bool {
	t.Helper()
	var ok bool
	require.NoError(t, s.advanceActivation(t.Context(), row.key(), func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, place activationPlace) error {
		var err error
		ok, err = row.continuous(tx, place)
		return err
	}))
	return ok
}

// legacyMove is a placement change as any release writes it: the row change, then the
// generation bump, in one transaction on whatever connection it is given.
func legacyMove(db *gorm.DB, change string, args ...any) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT 1 FROM iam_partition_config WHERE id = 1 FOR UPDATE").Error; err != nil {
			return err
		}
		if err := tx.Exec(change, args...).Error; err != nil {
			return err
		}
		return tx.Exec("UPDATE iam_partition_config SET generation = generation + 1 WHERE id = 1").Error
	})
}

func TestClaimsV20IntervalFencesEveryPlacementWriter(t *testing.T) {
	s, db, row, vp := intervalFixture(t)
	ctx := t.Context()
	other := (vp + 1) % partition.DefaultP

	// This release's own writers answer with the fence before writing.
	require.ErrorIs(t, s.AssignVPartition(ctx, vp, 1), errActivationFenced)
	require.ErrorIs(t, s.SetTenantOverride(ctx, row.TenantId, other), errActivationFenced)

	// A writer that knows nothing of activations (the previous release during a rolling upgrade)
	// is refused by the database with an ordinary statement error, and its connection carries on.
	for name, change := range map[string]func() error{
		"assignment": func() error {
			return legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", vp)
		},
		"pin": func() error {
			return legacyMove(db, "INSERT INTO iam_tenant_vpartition_overrides (tenant_token, vpartition, created_at, updated_at) VALUES (?, ?, now(), now())", row.TenantId, other)
		},
	} {
		err := change()
		require.Equal(t, "55006", rdb.SQLState(err), name)
		require.ErrorContains(t, err, "held by a control activation", name)
		var one int
		require.NoError(t, db.Raw("SELECT 1").Scan(&one).Error, "the writer's connection survives the refusal")
	}
	// Another tenant's vpartition still moves, and this tenant's interval stays whole.
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", other))
	require.True(t, continuousNow(t, s, row), "an unrelated move is not a break")

	// Under a strict-isolation default, any route change is refused, with a hint, never admitted.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
		err := legacyMove(conn, "UPDATE iam_vpartition_assignments SET shard_group = 0 WHERE vpartition = ?", other)
		require.Equal(t, "55006", rdb.SQLState(err))
		require.ErrorContains(t, err, "READ COMMITTED")
		return nil
	}))
}

// A released ENFORCE keeps its route protected. Once a SHADOW return completes the route may
// move, and any move closes the interval for good: moving back to the same group is not
// continuity. The break is judged where it happens, on the move away. The negative control drops
// only the INSERT event from the pin guard, so the away move goes unrecorded, and shows that
// judgement turn red while the move back still closes the interval.
func TestClaimsV20IntervalAwayAndBackIsNotContinuity(t *testing.T) {
	for _, capture := range []bool{true, false} {
		name := "captured"
		if !capture {
			name = "negative control: a pin INSERT goes unrecorded"
		}
		t.Run(name, func(t *testing.T) {
			s, db, row, vp := intervalFixture(t)
			ctx := t.Context()
			finish(t, db, row, "ENFORCE")
			require.ErrorIs(t, s.SetTenantOverride(ctx, row.TenantId, (vp+1)%partition.DefaultP), errActivationFenced, "released ENFORCE stays protected")
			require.True(t, continuousNow(t, s, row))
			// The SHADOW return after it lifts the fence; the ENFORCE row is still what a
			// stale reader would check.
			require.NoError(t, db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", row.TenantId).UpdateColumn("protected", false).Error)
			if !capture {
				require.NoError(t, db.Exec(`DROP TRIGGER guard_control_placement_override ON iam_tenant_vpartition_overrides;
CREATE TRIGGER guard_control_placement_override AFTER UPDATE OR DELETE ON iam_tenant_vpartition_overrides
	FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_placement_override();
ALTER TABLE iam_tenant_vpartition_overrides ENABLE ALWAYS TRIGGER guard_control_placement_override`).Error)
			}
			away := legacyMove(db, "INSERT INTO iam_tenant_vpartition_overrides (tenant_token, vpartition, created_at, updated_at) VALUES (?, ?, now(), now())", row.TenantId, (vp+1)%partition.DefaultP)
			require.NoError(t, away)
			var interval controlPlacementInterval
			require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Take(&interval).Error)
			if !capture {
				require.Nil(t, interval.BrokenGeneration, "without the INSERT event the move away is not recorded")
				return
			}
			require.NotNil(t, interval.BrokenGeneration, "the move away breaks the interval")
			require.EqualValues(t, row.PlacementEpoch+1, *interval.BrokenGeneration, "at the generation the move commits")
			require.False(t, continuousNow(t, s, row))
			require.NoError(t, legacyMove(db, "DELETE FROM iam_tenant_vpartition_overrides WHERE tenant_token = ?", row.TenantId))
			require.False(t, continuousNow(t, s, row), "the route came back, the interval did not")
			require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Take(&interval).Error)
			require.EqualValues(t, row.PlacementEpoch+1, *interval.BrokenGeneration, "the move back leaves the break where it was")
			// A new admission opens a new interval; the broken one never reopens.
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			next := requested(row.TenantId)
			next.RequestID = "again"
			_, err := testCoordinator(s).Request(ctx, next)
			require.NoError(t, err)
			var n int64
			require.NoError(t, db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", row.TenantId).Count(&n).Error)
			require.EqualValues(t, 2, n)
		})
	}
}

// A purge ends the incarnation: deleting the pin after the tenant row is gone closes the interval
// instead of blocking the purge.
func TestClaimsV20IntervalClosesWhenThePurgeRemovesThePin(t *testing.T) {
	_, db, row, vp := intervalFixture(t)
	require.NoError(t, db.Exec("ALTER TABLE iam_tenant_vpartition_overrides DISABLE TRIGGER guard_control_placement_override").Error)
	require.NoError(t, legacyMove(db, "INSERT INTO iam_tenant_vpartition_overrides (tenant_token, vpartition, created_at, updated_at) VALUES (?, ?, now(), now())", row.TenantId, vp))
	require.NoError(t, db.Exec("ALTER TABLE iam_tenant_vpartition_overrides ENABLE ALWAYS TRIGGER guard_control_placement_override").Error)
	require.NoError(t, db.Exec(`UPDATE iam_tenants SET purge_state = 'purging', purge_epoch = clock_timestamp()
		WHERE token = ?`, row.TenantId).Error)
	require.NoError(t, legacyMove(db, "DELETE FROM iam_tenant_vpartition_overrides WHERE tenant_token = ?", row.TenantId))
	var interval controlPlacementInterval
	require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Take(&interval).Error)
	require.NotNil(t, interval.BrokenGeneration)
	require.False(t, interval.Protected)
}

// A route change waits behind an admission that holds the placement config FOR SHARE, and then
// sees the interval that admission committed. A writer that changes the route before it takes the
// config row is refused at once while the admission holds that row, instead of passing the guard
// before the interval exists. Two planted guards show what each judgement catches: one that takes
// no config lock lets such a writer move a protected route, and one that waits for the lock leaves
// the writer stuck behind the admission instead of refused.
func TestClaimsV20IntervalWritersTakeTheConfigFirst(t *testing.T) {
	const (
		configFirst = "config first"
		routeFirst  = "route first"
		unlocked    = "negative control: guard takes no config lock"
		waiting     = "negative control: guard waits for the config lock"
	)
	for _, mode := range []string{configFirst, routeFirst, unlocked, waiting} {
		t.Run(mode, func(t *testing.T) {
			_, db, row, vp := intervalFixture(t)
			intervals := func() *gorm.DB {
				return db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", row.TenantId)
			}
			// The admission below records the interval afresh, as a first admission does: a row no
			// other transaction can see, or wait on, until it commits.
			var interval controlPlacementInterval
			require.NoError(t, intervals().Take(&interval).Error)
			require.NoError(t, intervals().Delete(&controlPlacementInterval{}).Error)
			if planted := map[string]string{unlocked: "", waiting: "FOR UPDATE"}; mode == unlocked || mode == waiting {
				var def string
				require.NoError(t, db.Raw(`SELECT pg_get_functiondef('"user-management".guard_control_placement_assignment'::regproc)`).Scan(&def).Error)
				changed := strings.Replace(def, "FOR UPDATE NOWAIT", planted[mode], 1)
				require.NotEqual(t, def, changed)
				require.NoError(t, db.Exec(changed).Error)
			}
			admission := db.Begin()
			require.NoError(t, admission.Error)
			defer admission.Rollback()
			var holder int
			require.NoError(t, admission.Raw("SELECT pg_backend_pid()").Scan(&holder).Error)
			require.NoError(t, admission.Exec("SELECT 1 FROM iam_partition_config WHERE id = 1 FOR SHARE").Error)
			require.NoError(t, admission.Create(&interval).Error)

			// The mover runs on a connection of its own, so its backend can be named.
			pids, done := make(chan int, 1), make(chan error, 1)
			go func() {
				done <- db.Connection(func(conn *gorm.DB) error {
					var pid int
					if err := conn.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
						return err
					}
					pids <- pid
					return conn.Transaction(func(tx *gorm.DB) error {
						if mode == configFirst {
							if err := tx.Exec("SELECT 1 FROM iam_partition_config WHERE id = 1 FOR UPDATE").Error; err != nil {
								return err
							}
						}
						if err := tx.Exec("UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", vp).Error; err != nil {
							return err
						}
						return tx.Exec("UPDATE iam_partition_config SET generation = generation + 1 WHERE id = 1").Error
					})
				})
			}()
			var mover int
			select {
			case mover = <-pids:
			case err := <-done:
				t.Fatalf("the mover never started: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("the mover never started")
			}
			finished := func(within time.Duration) (error, bool) {
				select {
				case err := <-done:
					return err, true
				case <-time.After(within):
					return nil, false
				}
			}
			// Judged from a third connection: this mover, blocked by this admission.
			blocked := func() bool {
				var is bool
				return db.Raw("SELECT ?::int = ANY(pg_blocking_pids(?::int))", holder, mover).Scan(&is).Error == nil && is
			}
			if mode == routeFirst {
				err, ok := finished(10 * time.Second)
				require.True(t, ok, "the route-first writer waited on the config row instead of being refused")
				require.Equal(t, "55006", rdb.SQLState(err))
				require.ErrorContains(t, err, "must lock iam_partition_config")
				require.NoError(t, admission.Commit().Error)
				return
			}
			require.Eventually(t, blocked, 10*time.Second, 10*time.Millisecond, "the writer waits behind the admission")
			if mode == waiting {
				// The same route-first writer as above, now stuck instead of refused: the bounded
				// receive in the route-first judgement would fail rather than hang.
				_, ok := finished(time.Second)
				require.False(t, ok, "a guard that waits does not refuse the route-first writer")
			}
			require.NoError(t, admission.Commit().Error)
			err, ok := finished(10 * time.Second)
			require.True(t, ok, "the writer did not finish after the admission committed")
			var moved int64
			require.NoError(t, db.Model(&VPartitionAssignment{}).Where("vpartition = ? AND shard_group = 1", vp).Count(&moved).Error)
			if mode == unlocked {
				require.NoError(t, err, "the unlocked guard let the writer through")
				require.EqualValues(t, 1, moved, "a protected route moved")
				var protected int64
				require.NoError(t, intervals().Where("protected AND broken_generation IS NULL").Count(&protected).Error)
				require.EqualValues(t, 1, protected, "and the interval still claims it")
				return
			}
			require.Equal(t, "55006", rdb.SQLState(err))
			require.ErrorContains(t, err, "held by a control activation")
			require.Zero(t, moved)
		})
	}
}

// Resume proves the route before it calls any owner: the first owner call can durably stage, so a
// request whose interval is gone (admitted before intervals existed, or broken since) must not get
// that far. With the interval in place the same resume does reach the owners.
func TestClaimsV20ResumeProvesTheRouteBeforeAnyOwnerCall(t *testing.T) {
	for _, lost := range []bool{true, false} {
		name := "interval lost"
		if !lost {
			name = "control: interval in place"
		}
		t.Run(name, func(t *testing.T) {
			s, db, row, _ := intervalFixture(t)
			if lost {
				require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Delete(&controlPlacementInterval{}).Error)
			}
			c := policyEpochCoordinator(s, db)
			calls := 0
			owners := c.owners
			c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
				calls++
				return owners(ctx, v, p, w, d)
			}
			_ = c.Resume(t.Context())
			if !lost {
				require.Positive(t, calls, "a continuous request reaches its owners")
				return
			}
			require.Zero(t, calls, "no owner was asked to stage")
			status, err := c.Status(t.Context(), row.TenantId)
			require.NoError(t, err)
			require.Equal(t, prepareActivation, status.Phase)
		})
	}
}
