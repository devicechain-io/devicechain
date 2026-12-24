// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// syncRoster records roster facts from more than one goroutine.
type syncRoster struct {
	mu     sync.Mutex
	events []*DeviceRosterEvent
}

func (c *syncRoster) PublishDeviceRoster(_ context.Context, e *DeviceRosterEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, e)
	return nil
}

func (c *syncRoster) forToken(token string) []*DeviceRosterEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*DeviceRosterEvent, 0)
	for _, e := range c.events {
		if e.DeviceToken == token {
			out = append(out, e)
		}
	}
	return out
}

// raceAtTheStamp arms the delete's clock so that the moment it stamps the deletion, before the
// stamp is returned to it, writer runs on another connection. It returns the time the delete
// was stamped with, read once the delete has returned. The writer is given until it either
// finishes or is seen blocked on a lock in a statement matching waitingOn (an ILIKE pattern): a
// writer the delete has locked out waits for its commit, and the delete must not be held
// behind it. The statement is matched, and must be blocked BY someone, so that a waiter from
// another test sharing the database cannot release the delete before the writer got there.
func raceAtTheStamp(t *testing.T, api *Api, waitingOn string, writer func() error) (stamp func() time.Time, writerErr func() error) {
	t.Helper()
	var (
		once     sync.Once
		stamped  time.Time
		done     = make(chan error, 1)
		finished bool
		result   error
	)
	api.ownershipNow = func() time.Time {
		now := time.Now().UTC()
		once.Do(func() {
			stamped = now
			// The writer's own clock must read strictly later than the stamp.
			time.Sleep(2 * time.Millisecond)
			go func() { done <- writer() }()
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case err := <-done:
					finished, result = true, err
					return
				default:
				}
				var waiting int64
				err := api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).
					Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
						AND wait_event_type = 'Lock' AND query ILIKE ? AND cardinality(pg_blocking_pids(pid)) > 0`,
						waitingOn).Scan(&waiting).Error
				if err == nil && waiting > 0 {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			var waiters []string
			_ = api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).
				Raw(`SELECT wait_event_type || ' ' || coalesce(wait_event, '') || ' ' || query FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiters).Error
			t.Errorf("the concurrent writer neither finished nor waited on a lock in %q; lock waiters: %q", waitingOn, waiters)
		})
		return now
	}
	t.Cleanup(func() { api.ownershipNow = nil })
	return func() time.Time { return stamped }, func() error {
		if !finished {
			select {
			case result = <-done:
			case <-time.After(15 * time.Second):
				t.Fatalf("the concurrent writer never returned")
			}
			finished = true
		}
		return result
	}
}

// Start the raise on a second connection after the deletion's alarm cascade,
// while the device is still visible to an unlocked read. The raise must wait
// for the deletion to commit and then find no originator.
func TestAlarmRaiseDuringDeviceDeletion(t *testing.T) {
	api, ctx, ids := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	_, writerErr := raceAtTheStamp(t, api, `SELECT %"devices"%FOR UPDATE%`, func() error {
		return api.ApplyAlarmContributorEdge(ctx, ids[0], "hot", "temp", "rule", AlarmEdgeRaised, "MAJOR", nil, tsec(10), new(bool))
	})
	deleteForOutbox(t, api, ctx, "pump-00000")
	require.ErrorIs(t, writerErr(), gorm.ErrRecordNotFound)
	var alarms []Alarm
	require.NoError(t, api.RDB.DB(ctx).Find(&alarms).Error)
	require.Empty(t, alarms)
	require.Empty(t, alarmOutboxRows(t, api, ctx))
}

// deletedTimeOf is the deletion time the delete committed for token.
func deletedTimeOf(t *testing.T, api *Api, ctx context.Context, etype, token string) time.Time {
	t.Helper()
	var rows []PendingEntityDeletion
	require.NoError(t, api.RDB.DB(ctx).Where("entity_type = ? AND entity_token = ?", etype, token).Find(&rows).Error)
	require.Len(t, rows, 1, "the delete queued no single deletion fact")
	return rows[0].DeletedTime
}

// 🔴 A DELETE TAKES ITS ROW BEFORE IT STAMPS THE DELETION. event-management reads a roster fact
// newer than a token's deletion as proof the token was re-created, and drops the deleted
// device's history from reads by that token. A writer that commits a roster change to the device
// after the deletion was stamped but before the delete reached the row would date that fact past
// the deletion of a device nobody re-created. With the row locked first, the writer either
// committed before the stamp was taken (its time is earlier, on the same clock), or finds no row
// or is refused, and emits nothing.
func TestADeviceDeleteLocksTheDeviceBeforeItStampsTheDeletion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		waiting string
		writer  func(api *Api, ctx context.Context, token string) error
	}{
		{"a disable", `SELECT %"devices"%FOR NO KEY UPDATE%`, func(api *Api, ctx context.Context, token string) error {
			_, err := api.UpdateDevice(ctx, token, &DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
			return err
		}},
		// It never waits for a device, so nothing matches: the hook waits for it to return.
		{"a type re-point", `UPDATE %"devices" SET%`, func(api *Api, ctx context.Context, _ string) error {
			_, err := api.UpdateDeviceType(ctx, "pump", &DeviceTypeUpdateRequest{
				ProfileToken: dcgraphql.OptionalString{Set: true, Value: strp("other-profile")}})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx, _ := ownershipPgRig(t, 1)
			_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "other-profile"})
			require.NoError(t, err)
			roster := &syncRoster{}
			api.DeviceRosterPublisher = roster
			token := "pump-00000"

			stamp, writerErr := raceAtTheStamp(t, api, tc.waiting, func() error { return tc.writer(api, ctx, token) })
			deleted, err := api.DeleteDevice(ctx, token)
			require.NoError(t, err)
			require.True(t, deleted)
			werr := writerErr()
			require.False(t, stamp().IsZero(), "the delete never stamped its deletion")
			deletedTime := deletedTimeOf(t, api, ctx, "device", token)
			require.WithinDuration(t, stamp(), deletedTime, time.Microsecond, "the fact is not dated by the stamp")

			// The invariant itself: no roster fact for the token is newer than its deletion.
			for _, fact := range roster.forToken(token) {
				require.False(t, fact.ExpectedSince.After(deletedTime),
					"a roster fact dated %s outlives a deletion stamped %s: the device was changed after its deletion was stamped",
					fact.ExpectedSince, deletedTime)
			}
			// And how it holds here: the writer started after the stamp, so the delete had the
			// row. The disable waited for the delete and found no device to update. The re-point
			// holds the type by then, so it does not wait for a device: it tries again and is refused, and
			// once the delete has committed the same call moves a type with no devices left.
			// Neither rosters the token.
			if tc.name == "a disable" {
				require.True(t, errors.Is(werr, gorm.ErrRecordNotFound), "the disable was not locked out: %v", werr)
			} else {
				require.ErrorIs(t, werr, errDeviceOfTypeBusy, "the re-point was not refused for the device the delete holds")
				require.NoError(t, tc.writer(api, ctx, token), "the retry after the delete committed")
			}
			require.Empty(t, roster.forToken(token), "a writer locked out by the delete still rostered the device")
		})
	}
}

// The same holds for every entity the edge delete handles: once the deletion is stamped, the
// entity's row is the delete's, so no writer can still change it.
func TestEveryEdgeDeleteHoldsItsRowWhenItStampsTheDeletion(t *testing.T) {
	type edgeCase struct {
		etype  string
		table  string
		create func(api *Api, ctx context.Context) error
		del    func(api *Api, ctx context.Context) (bool, error)
	}
	cases := []edgeCase{
		{"device", "devices", func(*Api, context.Context) error { return nil },
			func(api *Api, ctx context.Context) (bool, error) { return api.DeleteDevice(ctx, "pump-00000") }},
		{"customer", "customers", func(api *Api, ctx context.Context) error {
			if _, err := api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{Token: "ct"}); err != nil {
				return err
			}
			_, err := api.CreateCustomer(ctx, &CustomerCreateRequest{Token: "victim", CustomerTypeToken: "ct"})
			return err
		}, func(api *Api, ctx context.Context) (bool, error) { return api.DeleteCustomer(ctx, "victim") }},
		{"area", "areas", func(api *Api, ctx context.Context) error {
			if _, err := api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: "at"}); err != nil {
				return err
			}
			_, err := api.CreateArea(ctx, &AreaCreateRequest{Token: "victim", AreaTypeToken: "at"})
			return err
		}, func(api *Api, ctx context.Context) (bool, error) { return api.DeleteArea(ctx, "victim") }},
		{"asset", "assets", func(api *Api, ctx context.Context) error {
			if _, err := api.CreateAssetType(ctx, &AssetTypeCreateRequest{Token: "st"}); err != nil {
				return err
			}
			_, err := api.CreateAsset(ctx, &AssetCreateRequest{Token: "victim", AssetTypeToken: "st"})
			return err
		}, func(api *Api, ctx context.Context) (bool, error) { return api.DeleteAsset(ctx, "victim") }},
		{"group", "entity_groups", func(api *Api, ctx context.Context) error {
			_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "victim", MemberType: "device"})
			return err
		}, func(api *Api, ctx context.Context) (bool, error) { return api.DeleteEntityGroup(ctx, "victim") }},
	}
	for _, tc := range cases {
		t.Run(tc.etype, func(t *testing.T) {
			api, ctx, _ := ownershipPgRig(t, 1)
			require.NoError(t, tc.create(api, ctx))
			token := "victim"
			if tc.etype == "device" {
				token = "pump-00000"
			}
			id, err := api.ResolveEntityToken(ctx, tc.etype, token)
			require.NoError(t, err)
			// The writer: takes the entity's row for an update, refusing at once rather than
			// queueing behind the delete.
			// NOWAIT never waits, so nothing matches the pattern: the hook always waits for it.
			_, writerErr := raceAtTheStamp(t, api, "%FOR UPDATE NOWAIT%", func() error {
				var ids []uint
				return api.RDB.DB(ctx).Raw(fmt.Sprintf(`SELECT id FROM %q WHERE id = ? FOR UPDATE NOWAIT`, tc.table), id).
					Scan(&ids).Error
			})
			guardCleanupDelete(t, api, tc.table)
			deleted, err := tc.del(api, ctx)
			require.NoError(t, err)
			require.True(t, deleted)
			werr := writerErr()
			require.True(t, rdb.IsLockNotAvailable(werr),
				"the %s row was writable after its deletion was stamped (writer returned %v)", tc.etype, werr)
		})
	}
}

// 🔴 A GROUP DELETE STILL TAKES THE MEMBERSHIP FAMILY BEFORE THE GROUP ROW. The row lock the
// stamp waits for is taken where the delete always took the row, after the cascade's family
// lock. Taken at the top of the transaction instead, it put the row ahead of the family, while an
// access-scope switch or a pointer move takes the family and then the row: a cycle the engine
// resolves by failing one of the two. Here a writer in that order holds the family while the
// delete starts, and takes the group row once the delete is waiting on the family. Both must go
// through.
func TestAGroupDeleteKeepsTheFamilyLockAheadOfTheGroupRow(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	_, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "north", MemberType: "device"})
	require.NoError(t, err)
	groupId, err := api.ResolveEntityToken(ctx, "group", "north")
	require.NoError(t, err)

	familyHeld := make(chan struct{})
	takeRow := make(chan struct{})
	writerDone := make(chan error, 1)
	go func() {
		writerDone <- api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			if err := api.lockMembershipFamily(ctx, tx, "device"); err != nil {
				return err
			}
			close(familyHeld)
			<-takeRow
			if err := tx.Exec("SET LOCAL lock_timeout = '5s'").Error; err != nil {
				return err
			}
			var ids []uint
			return tx.Raw(`SELECT id FROM "entity_groups" WHERE id = ? FOR UPDATE`, groupId).Scan(&ids).Error
		})
	}()
	<-familyHeld

	deleteDone := make(chan error, 1)
	go func() {
		_, err := api.DeleteEntityGroup(ctx, "north")
		deleteDone <- err
	}()
	// The delete reaches the family lock the writer holds, and waits there.
	require.Eventually(t, func() bool {
		var waiting int64
		err := api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).
			Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
				AND wait_event_type = 'Lock' AND query ILIKE '%pg_advisory_xact_lock%'
				AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting).Error
		return err == nil && waiting > 0
	}, 10*time.Second, 20*time.Millisecond, "the group delete never waited on the family lock")
	close(takeRow)

	require.NoError(t, <-writerDone, "the writer taking the family and then the group row was failed")
	require.NoError(t, <-deleteDone, "the group delete was failed")
}

func TestADeviceDeleteLosingTheGatewayLockRaceAnswersFalse(t *testing.T) {
	api, ctx, ids := ownershipPgRig(t, 1)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	winner := api.RDB.DB(ctx).Begin()
	require.NoError(t, winner.Error)
	defer winner.Rollback()
	// Hold the device on connection one while the API on connection two resolves
	// its token and reaches the gateway check. Delete only after that lock waits.
	require.NoError(t, refuseDeleteOfGateway(winner, ids[0]))
	var blocker int
	require.NoError(t, winner.Raw("SELECT pg_backend_pid()").Scan(&blocker).Error)
	type result struct {
		deleted bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		deleted, err := api.DeleteDevice(ctx, "pump-00000")
		done <- result{deleted, err}
	}()
	require.Eventually(t, func() bool {
		var waiting int64
		err := api.RDB.DB(ctx).Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query ILIKE '%SELECT%devices%FOR UPDATE%'
			AND ? = ANY(pg_blocking_pids(pid))`, blocker).Scan(&waiting).Error
		return err == nil && waiting == 1
	}, 10*time.Second, 10*time.Millisecond, "the second delete must wait in the gateway check")
	require.NoError(t, winner.Unscoped().Delete(&Device{}, ids[0]).Error)
	require.NoError(t, winner.Commit().Error)
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.False(t, got.deleted)
	case <-ctx.Done():
		t.Fatal("the losing delete never returned")
	}
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&PendingEntityDeletion{}).Count(&n).Error)
	require.Zero(t, n, "the losing delete must roll back without queueing a deletion")
	deleted, err := api.DeleteDevice(ctx, "never-existed")
	require.NoError(t, err)
	require.False(t, deleted)
}
