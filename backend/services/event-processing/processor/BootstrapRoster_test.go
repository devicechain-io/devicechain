// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func wireMembershipStores(t *testing.T, rp *ResolvedEventsProcessor) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	singleConnection(t, db)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceRoster{}, &model.ProfileActive{}))
	mgr := &rdb.RdbManager{Database: db}
	rp.RosterStore = model.NewDeviceRosterStore(mgr)
	rp.ProfileActiveStore = model.NewProfileActiveStore(mgr)
	return db
}

// Seed outside the measurement. TotalAlloc includes discarded slices even
// when the GC reclaims them before the call returns.
func TestStartupRosterAllocations(t *testing.T) {
	const n = 20000
	ctx := context.Background()
	rp, eng := armedProcessor(t, "acme/p1@v1/r1")
	db := wireMembershipStores(t, rp)
	require.NoError(t, db.Exec(`WITH RECURSIVE devices(i) AS (
		SELECT 1 UNION ALL SELECT i+1 FROM devices WHERE i < ?
	) INSERT INTO device_rosters (tenant, device_token, profile_token, expected_since, deleted, last_event_at)
	SELECT 'acme', printf('device-%032d', i), 'profile-without-rules', ?, false, ? FROM devices`, n, testBase, testBase).Error)
	measure := func(name string, limit uint64, load func(context.Context) error) {
		t.Helper()
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		err := load(ctx)
		runtime.ReadMemStats(&after)
		require.NoError(t, err)
		allocated := after.TotalAlloc - before.TotalAlloc
		t.Logf("%s allocated %d bytes for %d rows", name, allocated, n)
		require.Less(t, allocated, limit, name)
	}
	measure("gate", 1024*n, rp.startDeadmanGate)
	measure("empty engine", 2<<20, rp.reconcileDetectionState)
	eng.SetExpected(detectcore.SeriesKey{Rule: "acme/p1@v1/r1", Series: "device-00000000000000000000000000000001"}, testBase)
	measure("one series", 2<<20, rp.reconcileDetectionState)
	measure("final membership", 800*n, rp.reconcileDeadmanArming)
}

func TestMembershipScanFailureDoesNotSweep(t *testing.T) {
	ctx := context.Background()
	const id = "acme/p1@v1/r1"
	rp, eng := armedProcessor(t, id)
	db := wireMembershipStores(t, rp)
	require.NoError(t, rp.ProfileActiveStore.Upsert(ctx, &model.ProfileActive{Tenant: "acme", ProfileToken: "p1", ActiveVersionToken: "p1@v1", PublishedAt: testBase}))
	require.NoError(t, rp.RosterStore.Upsert(ctx, &model.DeviceRoster{Tenant: "acme", DeviceToken: "first", ProfileToken: "p1", ExpectedSince: testBase}))
	require.NoError(t, rp.startDeadmanGate(ctx))
	key := detectcore.SeriesKey{Rule: id, Series: "unread"}
	eng.SetExpected(key, testBase)
	// SQLite allows an invalid timestamp. Scan fails after the first valid row.
	require.NoError(t, db.Exec("INSERT INTO device_rosters (tenant, device_token, profile_token, expected_since, deleted, last_event_at) VALUES ('acme', 'second', 'p1', 'invalid', false, ?)", testBase).Error)
	require.Error(t, rp.reconcileDeadmanArming(ctx))
	require.Nil(t, rp.armer)
	require.Equal(t, []detectcore.SeriesKey{key}, eng.ExpectedKeys())
	require.True(t, deadmanFires(eng, id, "unread", testBase.Add(time.Minute)))
	require.Error(t, rp.startDeadmanGate(ctx))
	require.Nil(t, rp.armer)
}

func TestLifecycleBatchesOnlyOwnedSeries(t *testing.T) {
	ctx := context.Background()
	const id = "acme/p1@v1/r1"
	rp, eng := armedProcessor(t, id)
	db := wireMembershipStores(t, rp)
	const other = "other/p1@v1/r1"
	const second = "acme/p1@v1/r2"
	for _, rule := range []string{other, second} {
		eng.UpsertRule(detectcore.Rule{ID: rule, Kind: detectcore.Absence, Timeout: time.Minute})
	}
	last := fmt.Sprintf("dev-%05d", rdb.KeyBatchSize)
	for i := 0; i <= rdb.KeyBatchSize; i++ {
		eng.SetExpected(detectcore.SeriesKey{Rule: id, Series: fmt.Sprintf("dev-%05d", i)}, testBase)
	}
	eng.SetExpected(detectcore.SeriesKey{Rule: second, Series: last}, testBase)
	foreign := detectcore.SeriesKey{Rule: other, Series: last}
	eng.SetExpected(foreign, testBase)
	require.NoError(t, rp.RosterStore.Delete(ctx, "acme", last, testBase.Add(time.Minute)))
	require.NoError(t, rp.RosterStore.Delete(ctx, "other", "dev-00000", testBase.Add(time.Minute)))
	// Count actual SELECTs and token binds. The shared last token occurs
	// twice for acme but must be looked up only once in the second batch.
	var batches []int
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:count_lifecycle", func(tx *gorm.DB) {
		if tx.Statement.Table == "device_rosters" {
			n := 0
			for _, v := range tx.Statement.Vars {
				if token, ok := v.(string); ok && strings.HasPrefix(token, "dev-") {
					n++
				}
			}
			batches = append(batches, n)
		}
	}))
	require.NoError(t, rp.reconcileDetectionState(ctx))
	require.ElementsMatch(t, []int{rdb.KeyBatchSize, 1, 1}, batches)
	keys := eng.ExpectedKeys()
	require.Len(t, keys, rdb.KeyBatchSize+1)
	require.Contains(t, keys, foreign)
	require.Contains(t, keys, detectcore.SeriesKey{Rule: id, Series: "dev-00000"})
	require.NotContains(t, keys, detectcore.SeriesKey{Rule: id, Series: last})
	require.NotContains(t, keys, detectcore.SeriesKey{Rule: second, Series: last})
}

func TestMembershipRefreshAfterReplay(t *testing.T) {
	ctx := context.Background()
	const id = "acme/p1@v1/r1"
	rp, before := armedProcessor(t, id)
	wireMembershipStores(t, rp)
	active := &model.ProfileActive{Tenant: "acme", ProfileToken: "p1", ActiveVersionToken: "p1@v1", PublishedAt: testBase}
	require.NoError(t, rp.ProfileActiveStore.Upsert(ctx, active))
	old := &model.DeviceRoster{Tenant: "acme", DeviceToken: "old", ProfileToken: "p1", ExpectedSince: testBase}
	require.NoError(t, rp.RosterStore.Upsert(ctx, old))
	require.NoError(t, rp.startDeadmanGate(ctx))
	oldKey := detectcore.SeriesKey{Rule: id, Series: "old"}
	require.True(t, rp.armer.AbsenceLive(oldKey))
	require.Empty(t, before.ExpectedKeys())

	// A peer deletes the only device during replay. Its version must
	// remain usable by the next device, even after an engine replacement.
	require.NoError(t, rp.RosterStore.Delete(ctx, "acme", "old", testBase.Add(time.Minute)))
	final := detectcore.NewEngine(rp.registry.Cores(), 0)
	rp.engine = final
	require.NoError(t, rp.reconcileDeadmanArming(ctx))
	require.False(t, rp.armer.AbsenceLive(oldKey))
	require.Empty(t, final.ExpectedKeys())
	require.NoError(t, rp.RosterStore.Upsert(ctx, &model.DeviceRoster{Tenant: "acme", DeviceToken: "late", ProfileToken: "p1", ExpectedSince: testBase}))
	rp.procCtx = ctx
	rp.applyArmRecheck(armUpdate{tenant: "acme", deviceToken: "late"})
	require.Equal(t, []detectcore.SeriesKey{{Rule: id, Series: "late"}}, final.ExpectedKeys())
	require.Empty(t, before.ExpectedKeys())
}
