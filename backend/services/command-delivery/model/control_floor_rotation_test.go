// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// rotationFixture has n ENFORCE tenants without a floor. Each read takes the given time, and
// then records its tenant. Only the healthy tenants' floors can be stored.
func rotationFixture(t *testing.T, n int, read time.Duration, healthy func(string) bool) (api *Api, db *gorm.DB, tenants []string, had func() map[string]bool) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	scaleJournal(t, api)
	db = api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
	require.NoError(t, db.Exec("DELETE FROM control_admission_policies").Error)
	for i := range n {
		tenants = append(tenants, fmt.Sprintf("tenant-%03d", i))
		require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)", tenants[i]).Error)
	}
	var mu sync.Mutex
	turns := make(map[string]bool)
	api.ControlEvidence = floorScaleReader{nil, func(ctx context.Context) (control.ClaimFloor, error) {
		tenant, _ := core.TenantFromContext(ctx)
		select {
		case <-time.After(read):
		case <-ctx.Done():
			return control.ClaimFloor{}, ctx.Err()
		}
		mu.Lock()
		defer mu.Unlock()
		turns[tenant] = true
		fact := control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 7, ObservedAt: time.Now()}
		if !healthy(tenant) {
			fact.Placement = 1 // Refused, so it stays overdue.
		}
		return fact, nil
	}}
	return api, db, tenants, func() map[string]bool {
		mu.Lock()
		defer mu.Unlock()
		had := turns
		turns = make(map[string]bool)
		return had
	}
}

// 512 tenants that stay overdue stand in front of one healthy tenant for 1,000 ticks. No
// memory of failures is long enough for that. The rotation needs none: with 8 turns a pass,
// nobody waits for longer than 513/8 passes, rounded up.
func TestEnforcingFloorRotationReachesEveryTenant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n, ticks, bound = 513, 1000, 65
		last := fmt.Sprintf("tenant-%03d", n-1)
		api, db, tenants, had := rotationFixture(t, n, 95*time.Millisecond, func(tenant string) bool { return tenant == last })
		var scan controlFloorScan
		waited := make(map[string]int)
		longest, served := 0, 0
		for range ticks {
			began := time.Now()
			_ = api.syncEnforcingFloors(t.Context(), 0, &scan)
			time.Sleep(dispatchFloorInterval)
			turns := had()
			require.NotEmpty(t, turns)
			for _, tenant := range tenants {
				waited[tenant]++
				longest = max(longest, waited[tenant])
				if turns[tenant] {
					waited[tenant] = 0
				}
			}
			if turns[last] {
				served++
				var floor commandControlFloor
				require.NoError(t, db.Where("tenant_id = ?", last).Take(&floor).Error)
				require.False(t, floor.ObservedAt.Before(began), "the healthy tenant's turn stored nothing")
			}
		}
		require.LessOrEqual(t, longest, bound)
		require.GreaterOrEqual(t, served, ticks/bound)
	})
}

// Two reads at a time can use their full 100 ms deadlines in four pairs per
// 450 ms read window. After two passes, four of the 20 stalled tenants and the
// healthy tenant remain.
func TestEnforcingFloorRotationReachesHealthyTenantAfterReadTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api, ctx := commandActivationFixture(t)
		scaleJournal(t, api)
		db := api.RDB.DB(core.WithSystemContext(ctx))
		require.NoError(t, db.Exec("DELETE FROM command_control_floors").Error)
		const stalled, bound = 20, 3
		for i := range stalled {
			require.NoError(t, db.Exec("INSERT INTO control_admission_policies (tenant_id, effective, revision, activation_epoch) VALUES (?, 'ENFORCE', 3, 17)",
				fmt.Sprintf("a-stalled-%02d", i)).Error)
		}
		api.ControlEvidence = floorScaleReader{nil, func(ctx context.Context) (control.ClaimFloor, error) {
			tenant, _ := core.TenantFromContext(ctx)
			if tenant == "acme" {
				return control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 7, ObservedAt: time.Now()}, nil
			}
			<-ctx.Done()
			return control.ClaimFloor{}, ctx.Err()
		}}

		var scan controlFloorScan
		for range bound {
			require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
			time.Sleep(dispatchFloorInterval)
		}
		var stored int64
		require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id = ? AND synced_at IS NOT NULL", "acme").Count(&stored).Error)
		require.EqualValues(t, 1, stored, "the healthy tenant's floor was not stored within %d passes behind %d timed-out reads", bound, stalled)
	})
}

// A page that is rolled back every time must not come first every time.
func TestEnforcingFloorRotationPassesALostPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n = dispatchFloorPage + 1
		last := fmt.Sprintf("tenant-%03d", n-1)
		// The first page alone needs more than one pass for its reads.
		api, db, _, had := rotationFixture(t, n, 15*time.Millisecond, func(string) bool { return true })
		// Without its transaction SQLite would commit the row-by-row retries on their own, so
		// everything that a pass writes after the loss is lost too.
		lost, broken := 0, false
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:lose", func(tx *gorm.DB) {
			if rows, ok := tx.Statement.ReflectValue.Interface().([]commandControlFloor); ok && (broken || rows[0].TenantId == "tenant-000") {
				lost, broken = lost+1, true
				_, _ = tx.Statement.ConnPool.ExecContext(context.Background(), "ROLLBACK")
				_ = tx.AddError(errors.New("connection lost"))
			}
		}))
		var scan controlFloorScan
		require.Error(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
		require.NotContains(t, had(), last, "one pass was enough for everybody")
		var stored int64
		require.NoError(t, db.Model(&commandControlFloor{}).Count(&stored).Error)
		require.Zero(t, stored, "the page was not lost")
		broken = false
		_ = api.syncEnforcingFloors(t.Context(), 0, &scan) // Its end cuts the reads of the next round short.
		require.NotZero(t, lost)
		require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id = ?", last).Count(&stored).Error)
		require.EqualValues(t, 1, stored)
	})
}

// The end of a pass takes nobody's turn, except from the tenant that had the whole pass.
func TestEnforcingFloorRotationKeepsAnInterruptedTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Two at a time, 90 ms each: ten reads begin in a pass, and the last two are cut short.
		api, _, tenants, had := rotationFixture(t, 12, 90*time.Millisecond, func(string) bool { return false })
		var scan controlFloorScan
		_ = api.syncEnforcingFloors(t.Context(), 0, &scan)
		first := had()
		require.Contains(t, first, scan.enforcing)
		require.Less(t, len(first), len(tenants))
		time.Sleep(dispatchFloorInterval)
		_ = api.syncEnforcingFloors(t.Context(), 0, &scan)
		second := had()
		for _, tenant := range tenants[len(first):] {
			require.Contains(t, second, tenant)
		}

		// A pass that is over before any read ends still moves on by one.
		scan.enforcing = tenants[3]
		ctx, stop := context.WithTimeout(t.Context(), 60*time.Millisecond)
		defer stop()
		_ = api.syncEnforcingFloors(ctx, 0, &scan)
		require.Empty(t, had())
		require.Equal(t, tenants[4], scan.enforcing)
	})
}
