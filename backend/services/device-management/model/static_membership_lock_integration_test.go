// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Observe a real wait on the holder's advisory key, then let the holder
// commit. A writer that finishes early or deadlocks cannot pass the barrier.
func TestStaticMembershipDeleteInterleavings(t *testing.T) {
	for _, first := range []string{"add", "delete"} {
		t.Run(first, func(t *testing.T) {
			api, ctx := membershipPostgres(t)
			d := membershipRaceEntity(t, api, ctx, "device", "pump")
			g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
			require.NoError(t, err)
			_, err = api.EnsureMembershipType(ctx)
			require.NoError(t, err)
			db := api.RDB.DB(ctx)
			ready, release := make(chan int, 1), make(chan struct{})
			var once sync.Once
			park := func(tx *gorm.DB) error {
				var pid int
				if err := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
					return err
				}
				ready <- pid
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if first == "delete" {
				// Stop after the empty edge scan and before attribute cleanup.
				// Without the fence an insert here survives the group's deletion.
				const name = "test:static-membership-after-scan"
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
					if tx.Statement.Table == "entity_attributes" && tx.Statement.Context.Value(membershipRaceHolder{}) == true {
						once.Do(func() { tx.AddError(park(tx)) })
					}
				}))
				t.Cleanup(func() { db.Callback().Query().Remove(name) })
			}
			add := func() error {
				return api.runDeviceAttributeTx(ctx, "test", func(tx *gorm.DB) error {
					if err := lockDeviceAttributes(ctx, tx, d); err != nil {
						return err
					}
					_, err := setStaticDeviceMembershipOnTx(tx, g.Token, d, true)
					if err != nil || first == "delete" {
						return err
					}
					return park(tx)
				})
			}
			remove := func() error {
				ok, err := api.DeleteEntityGroup(context.WithValue(ctx, membershipRaceHolder{}, true), g.Token)
				if err == nil && !ok {
					return fmt.Errorf("group was not deleted")
				}
				return err
			}
			holder, waiter := add, remove
			if first == "delete" {
				holder, waiter = remove, add
			}
			var workers sync.WaitGroup
			var resume sync.Once
			unblock := func() { resume.Do(func() { close(release) }) }
			defer func() { unblock(); workers.Wait() }()
			held, waiting := make(chan error, 1), make(chan error, 1)
			workers.Go(func() { held <- holder() })
			pid := membershipHolderPID(t, ctx, ready, held)
			workers.Go(func() { waiting <- waiter() })
			attributePoll(t, func() (bool, error) {
				select {
				case err := <-waiting:
					return false, fmt.Errorf("second writer finished before release (%v)", err)
				default:
				}
				n, err := membershipWaiters(db, pid)
				return n == 1, err
			})
			unblock()
			membershipWriterDone(t, ctx, held)
			var want int64
			if first == "delete" {
				require.ErrorIs(t, attributeAwait(t, waiting), gorm.ErrRecordNotFound)
			} else {
				membershipWriterDone(t, ctx, waiting)
				want = 2
			}
			var n int64
			require.NoError(t, db.Unscoped().Model(&EntityGroup{}).Where("id = ?", g.ID).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, db.Unscoped().Model(&EntityRelationship{}).Where("source_type = ? AND source_id = ?", "group", g.ID).Count(&n).Error)
			require.Zero(t, n, "orphaned membership")
			head, err := staticDeviceMembershipGeneration(db, g.ID, d)
			require.NoError(t, err)
			require.Equal(t, want, head)
		})
	}
}

// blockedBy counts the backends pid is blocking, on any lock: the device row's
// as well as the advisory group keys.
func blockedBy(db *gorm.DB, pid int) (int64, error) {
	var n int64
	err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))`, pid).Scan(&n).Error
	return n, err
}

// A membership writer resolves its device before it waits on the group fence,
// and device deletion takes no group lock. Each interleaving must end with the
// device gone and no edge naming it, and none may deadlock: the second writer
// is observed blocked on the first, which then finishes.
func TestStaticMembershipDeviceDeletionInterleavings(t *testing.T) {
	type writer func(ctx context.Context) error
	for _, tc := range []struct {
		name string
		// parkTable names the table whose first read (or insert) parks the holder.
		holder, parkTable string
		insert            bool
		addFails          bool
		// seed gives the device an edge to the group before the race, so a
		// deletion that fenced the groups of the edges it removes would wait.
		seed bool
	}{
		// A group writer holds the fence; the add waits on it while the device, already
		// a member, is deleted.
		{name: "add-waits-group-fence", holder: "group", addFails: true, seed: true},
		// The deleter holds the device row; the add takes the fence and waits on the row.
		{name: "delete-holds-device", holder: "delete", parkTable: "entity_relationships", addFails: true},
		// The add holds the row with its edge written; the deleter waits, then removes the edge.
		{name: "add-holds-device", holder: "add", parkTable: "entity_relationships", insert: true},
		// Group deletion holds the fence mid-cleanup; device deletion must not need it.
		{name: "group-delete-holds-fence", holder: "group-delete", parkTable: "entity_attributes", seed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx := membershipPostgres(t)
			d := membershipRaceEntity(t, api, ctx, "device", "pump")
			g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
			require.NoError(t, err)
			_, err = api.EnsureMembershipType(ctx)
			require.NoError(t, err)
			if tc.seed {
				_, err = api.CreateEntityRelationships(ctx, []*EntityRelationshipCreateRequest{{Token: "seed",
					RelationshipType: "member", SourceType: "group", Source: g.Token, TargetType: "device", Target: "pump"}})
				require.NoError(t, err)
			}
			db := api.RDB.DB(ctx)
			ready, release := make(chan int, 1), make(chan struct{})
			var once sync.Once
			park := func(tx *gorm.DB) error {
				var pid int
				if err := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
					return err
				}
				ready <- pid
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if tc.parkTable != "" {
				name := "test:device-deletion-park-" + tc.name
				hook := func(tx *gorm.DB) {
					if tx.Statement.Table == tc.parkTable && tx.Statement.Context.Value(membershipRaceHolder{}) == true {
						once.Do(func() { tx.AddError(park(tx)) })
					}
				}
				if tc.insert {
					require.NoError(t, db.Callback().Create().After("gorm:create").Register(name, hook))
					t.Cleanup(func() { db.Callback().Create().Remove(name) })
				} else {
					require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, hook))
					t.Cleanup(func() { db.Callback().Query().Remove(name) })
				}
			}
			add := func(ctx context.Context) error {
				_, err := api.CreateEntityRelationships(ctx, []*EntityRelationshipCreateRequest{{Token: "late",
					RelationshipType: "member", SourceType: "group", Source: g.Token, TargetType: "device", Target: "pump"}})
				return err
			}
			deleteDevice := func(ctx context.Context) error {
				ok, err := api.DeleteDevice(ctx, "pump")
				if err == nil && !ok {
					return fmt.Errorf("device was not deleted")
				}
				return err
			}
			holding := context.WithValue(ctx, membershipRaceHolder{}, true)
			var holder writer
			var waiters []writer
			switch tc.holder {
			case "group":
				holder = func(context.Context) error {
					return db.Transaction(func(tx *gorm.DB) error {
						if err := lockRelationshipGroup(tx, g.ID); err != nil {
							return err
						}
						return park(tx)
					})
				}
				waiters = []writer{add, deleteDevice} // the add blocks; the deletion must not
			case "delete":
				holder, waiters = deleteDevice, []writer{add}
			case "add":
				holder, waiters = add, []writer{deleteDevice}
			case "group-delete":
				holder = func(ctx context.Context) error {
					ok, err := api.DeleteEntityGroup(ctx, g.Token)
					if err == nil && !ok {
						return fmt.Errorf("group was not deleted")
					}
					return err
				}
				waiters = []writer{deleteDevice}
			}
			var workers sync.WaitGroup
			var resume sync.Once
			unblock := func() { resume.Do(func() { close(release) }) }
			defer func() { unblock(); workers.Wait() }()
			held := make(chan error, 1)
			workers.Go(func() { held <- holder(holding) })
			pid := membershipHolderPID(t, ctx, ready, held)
			results := make([]chan error, len(waiters))
			for i, w := range waiters {
				results[i] = make(chan error, 1)
				workers.Go(func() { results[i] <- w(ctx) })
				if tc.holder == "group" && i == 0 {
					// The add must be parked on the fence before the device goes.
					attributePoll(t, func() (bool, error) { n, err := membershipWaiters(db, pid); return n == 1, err })
				}
			}
			if tc.holder == "group" {
				// Device deletion completes while the add still waits on the group fence:
				// the deletion took no group lock, and the add has not given up its wait.
				membershipWriterDone(t, ctx, results[1])
				select {
				case err := <-results[0]:
					t.Fatalf("the add finished before the fence was released (%v)", err)
				default:
				}
				n, err := membershipWaiters(db, pid)
				require.NoError(t, err)
				require.EqualValues(t, 1, n, "the add must still wait on the group fence after the deletion commits")
			} else {
				attributePoll(t, func() (bool, error) {
					select {
					case err := <-results[0]:
						return false, fmt.Errorf("second writer finished before release (%v)", err)
					default:
					}
					n, err := blockedBy(db, pid)
					return n == 1, err
				})
				if tc.holder == "group-delete" {
					// Device deletion waits on the edge row the group deletion removed,
					// never on the group's fence.
					n, err := membershipWaiters(db, pid)
					require.NoError(t, err)
					require.Zero(t, n, "device deletion waits on the group fence")
				}
			}
			unblock()
			membershipWriterDone(t, ctx, held)
			addResult := results[0]
			if tc.holder == "add" || tc.holder == "group-delete" {
				membershipWriterDone(t, ctx, results[0]) // the deletion
			} else if tc.addFails {
				require.ErrorIs(t, attributeAwait(t, addResult), gorm.ErrRecordNotFound)
			}
			var n int64
			require.NoError(t, db.Unscoped().Model(&Device{}).Where("id = ?", d).Count(&n).Error)
			require.Zero(t, n, "device survived")
			require.NoError(t, db.Unscoped().Model(&EntityRelationship{}).
				Where("(target_type = 'device' AND target_id = ?) OR (source_type = 'device' AND source_id = ?)", d, d).Count(&n).Error)
			require.Zero(t, n, "orphaned edge names the deleted device")
		})
	}
}

type membershipFenceOrderRole struct{}

// Two batches name the same two groups in opposite orders. The first parks
// between its two group fences and the second is observed waiting; both must
// then commit, which holds only while every caller takes the fences in ID order.
func TestStaticMembershipMultiGroupFenceOrder(t *testing.T) {
	api, ctx := membershipPostgres(t)
	membershipRaceEntity(t, api, ctx, "device", "pump")
	low, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "east", MemberType: "device"})
	require.NoError(t, err)
	high, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "west", MemberType: "device"})
	require.NoError(t, err)
	require.Less(t, low.ID, high.ID)
	_, err = api.EnsureMembershipType(ctx)
	require.NoError(t, err)
	tenant, ok := core.TenantFromContext(ctx)
	require.True(t, ok)
	highKey := relationshipGroupLockKey(tenant, high.ID)
	db := api.RDB.DB(ctx)

	parked, release, secondPID := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	var parkOnce, pidOnce, releaseOnce sync.Once
	resume := func() { releaseOnce.Do(func() { close(release) }) }
	const name = "test:membership-multi-group-fence"
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register(name, func(tx *gorm.DB) {
		if tx.Statement.SQL.String() != "SELECT pg_advisory_xact_lock($1)" || len(tx.Statement.Vars) != 1 {
			return
		}
		switch tx.Statement.Context.Value(membershipFenceOrderRole{}) {
		case "first":
			// Hold the lower fence, not yet the higher one.
			if key, ok := tx.Statement.Vars[0].(int64); !ok || key != highKey {
				return
			}
			parkOnce.Do(func() {
				close(parked)
				select {
				case <-release:
				case <-tx.Statement.Context.Done():
					tx.AddError(tx.Statement.Context.Err())
				}
			})
		case "second":
			pidOnce.Do(func() {
				var pid int
				if err := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
					tx.AddError(err)
					return
				}
				secondPID <- pid
			})
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Raw().Remove(name) })

	member := func(token string, group *EntityGroup) *EntityRelationshipCreateRequest {
		return &EntityRelationshipCreateRequest{Token: token, RelationshipType: MembershipRelationshipType,
			SourceType: "group", Source: group.Token, TargetType: "device", Target: "pump"}
	}
	var workers sync.WaitGroup
	defer func() { resume(); workers.Wait() }()
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	workers.Go(func() {
		_, err := api.CreateEntityRelationships(context.WithValue(ctx, membershipFenceOrderRole{}, "first"),
			[]*EntityRelationshipCreateRequest{member("first-low", low), member("first-high", high)})
		firstDone <- err
	})
	attributeAwait(t, parked)
	workers.Go(func() {
		_, err := api.CreateEntityRelationships(context.WithValue(ctx, membershipFenceOrderRole{}, "second"),
			[]*EntityRelationshipCreateRequest{member("second-high", high), member("second-low", low)})
		secondDone <- err
	})
	attributeWaitPID(t, db, attributeAwait(t, secondPID), "advisory")
	resume()
	require.NoError(t, attributeAwait(t, firstDone), "first batch must succeed without 40P01")
	require.NoError(t, attributeAwait(t, secondDone), "opposite-order batch must succeed without 40P01")
	for _, group := range []*EntityGroup{low, high} {
		var n int64
		require.NoError(t, db.Model(&EntityRelationship{}).Where("source_type = ? AND source_id = ?", "group", group.ID).Count(&n).Error)
		require.EqualValues(t, 2, n)
	}
}
