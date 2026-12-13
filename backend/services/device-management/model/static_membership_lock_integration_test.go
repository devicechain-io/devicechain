// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"sync"
	"testing"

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
				return db.Transaction(func(tx *gorm.DB) error {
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
