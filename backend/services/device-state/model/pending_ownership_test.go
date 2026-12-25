// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func pendingRows(t *testing.T, api *Api, ctx context.Context, token string) []PendingOwnership {
	t.Helper()
	var rows []PendingOwnership
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).Find(&rows).Error)
	return rows
}

// A fact before the first report writes no device_states row at all. Each incarnation keeps a
// fact of its own, whichever number is larger, and only a later fact for the same one replaces
// it. A fact that carries no incarnation is not kept.
func TestOwnershipBeforeFirstReportIsKeptOutsideTheLiveView(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-kept")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		anchors     string
		at          time.Time
		incarnation uint64
		applied     bool
		want        map[int64]string
	}{
		{"customer:one", at, 23, true, map[int64]string{23: "customer:one"}},
		{"customer:older", at.Add(-time.Minute), 23, false, map[int64]string{23: "customer:one"}},
		{"customer:smaller", at.Add(-time.Hour), 17, true, map[int64]string{17: "customer:smaller", 23: "customer:one"}},
		{"customer:two", at.Add(time.Minute), 23, true, map[int64]string{17: "customer:smaller", 23: "customer:two"}},
		{"customer:nobody", at.Add(time.Hour), 0, false, map[int64]string{17: "customer:smaller", 23: "customer:two"}},
	} {
		applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{step.anchors}, step.at, step.incarnation)
		require.NoError(t, err)
		require.Equal(t, step.applied, applied, step.anchors)
		got := map[int64]string{}
		for _, row := range pendingRows(t, api, ctx, "d") {
			require.Len(t, row.ScopeAnchors, 1)
			got[row.Incarnation] = row.ScopeAnchors[0]
		}
		require.Equal(t, step.want, got, step.anchors)
	}
	var parents int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DeviceState{}).Count(&parents).Error)
	require.Zero(t, parents)
}

// The settle rule: the row a first report begins takes a fact of exactly its own incarnation,
// and leaves every other one where it is.
func TestFirstReportSettlesPendingOwnershipByIncarnation(t *testing.T) {
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	report := at.Add(-time.Minute)
	for _, tc := range []struct {
		name        string
		fact, event uint64
		want        string
		pending     int
	}{
		{"same incarnation", 23, 23, "customer:new", 0},
		{"unstamped fact", 0, 23, "customer:old", 0},
		{"smaller incarnation", 17, 23, "customer:old", 1},
		{"larger incarnation", 23, 17, "customer:old", 1},
		{"unstamped report", 23, 0, "customer:old", 1},
	} {
		for _, locked := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/heartbeat", true: "/locked"}[locked], func(t *testing.T) {
				api := newSQLiteProjectionApi(t, "pending-settle")
				ctx := core.WithTenant(t.Context(), "a")
				_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, tc.fact)
				require.NoError(t, err)
				u := withIncarnation(data("a", "d", report), tc.event)
				if locked {
					u = withIncarnation(claim("a", "d", report, presence.ClaimConnected, 1), tc.event)
				}
				u.Identity.Owners = Owners{Anchors: []string{"customer:old"}, At: report}
				require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{u}))
				require.Equal(t, ownerSet([]string{tc.want}), loadRow(t, api, "a", "d").ScopeAnchors)
				require.Len(t, pendingRows(t, api, ctx, "d"), tc.pending)

				// The reset that begins the fact's own incarnation takes a kept fact over.
				if tc.event != 0 && tc.fact > tc.event {
					later := withIncarnation(data("a", "d", report.Add(time.Second)), tc.fact)
					later.Identity.Owners = Owners{Anchors: []string{"customer:old"}, At: report}
					require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{later}))
					require.Equal(t, ownerSet([]string{"customer:new"}), loadRow(t, api, "a", "d").ScopeAnchors)
					require.Empty(t, pendingRows(t, api, ctx, "d"))
				}
			})
		}
	}
}

// One batch settles many devices, each from its own fact, and a fact no later than the stamp
// its report carries is done without replacing it.
func TestABatchSettlesEachDeviceFromItsOwnFact(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-batch")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var updates []ProjectionUpdate
	for _, tok := range []string{"d1", "d2", "d3"} {
		_, err := api.ApplyDeviceOwnership(ctx, tok, []string{"customer:" + tok}, at, 23)
		require.NoError(t, err)
		u := withIncarnation(data("a", tok, at), 23)
		u.Identity.Owners = Owners{Anchors: []string{"customer:old"}, At: at}
		if tok == "d3" {
			u.Identity.Owners = Owners{Anchors: []string{"customer:later"}, At: at.Add(time.Hour)}
		}
		updates = append(updates, u)
	}
	require.NoError(t, api.MergeProjectionBatch(context.Background(), updates))
	for tok, want := range map[string]string{"d1": "customer:d1", "d2": "customer:d2", "d3": "customer:later"} {
		require.Equal(t, ownerSet([]string{want}), loadRow(t, api, "a", tok).ScopeAnchors, tok)
		require.Empty(t, pendingRows(t, api, ctx, tok), tok)
	}
	require.True(t, loadRow(t, api, "a", "d1").ScopeAnchorsAt.Time.Equal(at.Add(ownershipSettle)))
}

// The per-event writer (MergeDeviceState) creates a row too, and settles the same way.
func TestPerEventFirstReportSettlesPendingOwnership(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-per-event")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	id := DeviceIdentity{Incarnation: 23, Owners: Owners{Anchors: []string{"customer:old"}, At: at.Add(-time.Minute)}}
	row, err := api.MergeDeviceState(ctx, "d", at.Add(-time.Minute), nil, id)
	require.NoError(t, err)
	require.Equal(t, ownerSet([]string{"customer:new"}), loadRow(t, api, "a", "d").ScopeAnchors)
	require.NotNil(t, row)
	require.Equal(t, ownerSet([]string{"customer:new"}), row.ScopeAnchors, "the returned row is the settled one")
	require.Empty(t, pendingRows(t, api, ctx, "d"))
}

// A deletion fact takes the deleted incarnation's pending fact with it, and only that one.
func TestDeviceDeletionDropsItsPendingOwnership(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-deleted")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	_, err = api.ApplyDeviceDeleted(ctx, "d", 17, at)
	require.NoError(t, err)
	require.Len(t, pendingRows(t, api, ctx, "d"), 1)
	_, err = api.ApplyDeviceDeleted(ctx, "d", 23, at)
	require.NoError(t, err)
	require.Empty(t, pendingRows(t, api, ctx, "d"))
}

// The sweep's pass settles a fact beside a row some other writer created (here, a row put
// there directly, as a writer of the previous release would), and counts and settles neither a
// fact with no row nor one beside another incarnation's row.
func TestSettlePendingOwnershipSettlesOnlyFactsWithARow(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-sweep")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, tok := range []string{"other", "reported", "quiet"} {
		_, err := api.ApplyDeviceOwnership(ctx, tok, []string{"customer:new"}, at, 23)
		require.NoError(t, err)
	}
	for tok, inc := range map[string]uint64{"reported": 23, "other": 31} {
		legacy := newDeviceState(tok, at.Add(-time.Minute), nil, DeviceIdentity{})
		legacy.Incarnation = eventIncarnation(inc)
		legacy.ScopeAnchors = ownerSet([]string{"customer:old"})
		legacy.ScopeAnchorsAt.Time, legacy.ScopeAnchorsAt.Valid = at.Add(-time.Minute), true
		require.NoError(t, api.RDB.DB(ctx).Create(legacy).Error)
	}

	for _, want := range []int{1, 0} {
		n, err := api.SettlePendingOwnership(ctx)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	require.Equal(t, ownerSet([]string{"customer:old"}), loadRow(t, api, "a", "other").ScopeAnchors)
	require.Len(t, pendingRows(t, api, ctx, "other"), 1)
	require.Equal(t, ownerSet([]string{"customer:new"}), loadRow(t, api, "a", "reported").ScopeAnchors)
	require.Empty(t, pendingRows(t, api, ctx, "reported"))
	require.Len(t, pendingRows(t, api, ctx, "quiet"), 1)
}

// A row begun by a stale report of incarnation 17 does not stop a later transfer of incarnation
// 23 from replacing 23's pending fact: the reset that begins 23 takes the later owners.
func TestALaterFactReplacesAPendingFactBehindAnEarlierIncarnationsRow(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-behind")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:a"}, at, 23)
	require.NoError(t, err)
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(deletionUpdate("a", "d", at.Add(-time.Hour)), 17)))
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:b"}, at.Add(time.Minute), 23)
	require.NoError(t, err)
	require.False(t, applied, "the incarnation-17 row is not restamped")
	require.ElementsMatch(t, []string{"customer:b"}, []string(pendingRows(t, api, ctx, "d")[0].ScopeAnchors))
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(deletionUpdate("a", "d", at.Add(-2*time.Hour)), 23)))
	row := stateOf(t, api, ctx, "d")
	require.Equal(t, int64(23), row.Incarnation.Int64)
	require.Equal(t, ownerSet([]string{"customer:b"}), row.ScopeAnchors)
	require.Empty(t, pendingRows(t, api, ctx, "d"))
}

// A fact the consumer held through an outage can outlast its tenant's whole erasure, fence
// included. It is refused then, as the standing fence would have refused it, and a fact the
// token's next tenant causes is kept.
func TestAFactFromBeforeItsTenantsErasureIsNotKept(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-purged")
	require.NoError(t, api.RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))
	ctx := core.WithTenant(t.Context(), "a")
	erased := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	require.NoError(t, api.RDB.Database.Create(&rdb.PurgedTenant{Token: "a", Epoch: erased.Add(-time.Hour),
		PlantedAt: erased.Add(-time.Hour), CompletedAt: &erased}).Error)
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(data("a", "reported", erased.Add(time.Minute)), 31)))
	for _, tok := range []string{"unreported", "reported"} {
		// Read after the deletion began, and before it completed.
		_, err := api.ApplyDeviceOwnership(ctx, tok, []string{"customer:erased"}, erased.Add(-time.Minute), 23)
		require.ErrorIs(t, err, rdb.ErrTenantPurged, tok)
		require.Empty(t, pendingRows(t, api, ctx, tok))
		_, err = api.ApplyDeviceOwnership(ctx, tok, []string{"customer:next"}, erased.Add(time.Second), 42)
		require.NoError(t, err)
		require.Len(t, pendingRows(t, api, ctx, tok), 1)
	}
	var states int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DeviceState{}).Where("device_token = ?", "unreported").Count(&states).Error)
	require.Zero(t, states, "the refused claim is rolled back")
}

func TestUnownedFactSurvivesDuplicateDeliveryAndFirstReport(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-unowned-replay")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	stamp := at.Add(ownershipSettle)
	applied, err := api.ApplyDeviceOwnership(ctx, "d", nil, at, 23)
	require.NoError(t, err)
	require.True(t, applied, "an empty owner set is a fact")

	for _, owners := range [][]string{nil, {"customer:former"}} {
		applied, err := api.ApplyDeviceOwnership(ctx, "d", owners, at, 23)
		require.NoError(t, err)
		require.False(t, applied, "a duplicate or equal-time fact cannot replace the first")
	}
	pending := pendingRows(t, api, ctx, "d")
	require.Len(t, pending, 1)
	require.Equal(t, rdb.Anchors{}, pending[0].ScopeAnchors)
	require.True(t, pending[0].ScopeAnchorsAt.Equal(stamp))

	report := withOwners(withIncarnation(data("a", "d", at), 23), at, "customer:former")
	for range 2 {
		require.NoError(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{report}))
		applied, err := api.ApplyDeviceOwnership(ctx, "d", nil, at, 23)
		require.NoError(t, err)
		require.False(t, applied, "replaying a promoted fact is a no-op")
		require.Empty(t, pendingRows(t, api, ctx, "d"))
		row := loadRow(t, api, "a", "d")
		require.Equal(t, rdb.Anchors{}, row.ScopeAnchors)
		require.True(t, row.ScopeAnchorsAt.Valid && row.ScopeAnchorsAt.Time.Equal(stamp))
	}
}

func TestFirstReportPromotesOnlyItsOwnTenantsFact(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-tenants")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := core.WithTenant(t.Context(), "a"), core.WithTenant(t.Context(), "b")
	for _, tc := range []struct {
		ctx   context.Context
		owner string
	}{{tenantA, "customer:a"}, {tenantB, "customer:b"}} {
		applied, err := api.ApplyDeviceOwnership(tc.ctx, "shared", []string{tc.owner}, at, 23)
		require.NoError(t, err)
		require.True(t, applied)
	}

	require.NoError(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{
		withIncarnation(data("a", "shared", at), 23),
		withIncarnation(data("b", "other", at), 23),
	}))
	require.Equal(t, rdb.Anchors{"customer:a"}, loadRow(t, api, "a", "shared").ScopeAnchors)
	require.Empty(t, pendingRows(t, api, tenantA, "shared"))
	waiting := pendingRows(t, api, tenantB, "shared")
	require.Len(t, waiting, 1, "tenant a's promotion must leave tenant b's matching key pending")
	require.Equal(t, rdb.Anchors{"customer:b"}, waiting[0].ScopeAnchors)

	require.NoError(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{withIncarnation(data("b", "shared", at), 23)}))
	require.Equal(t, rdb.Anchors{"customer:b"}, loadRow(t, api, "b", "shared").ScopeAnchors)
	require.Equal(t, rdb.Anchors{"customer:a"}, loadRow(t, api, "a", "shared").ScopeAnchors)
	require.Empty(t, pendingRows(t, api, tenantB, "shared"))
}

func TestFirstReportRollsBackPendingPromotionWhenItsReadingFails(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-report-rollback")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	require.True(t, applied)
	before := pendingRows(t, api, ctx, "d")
	require.Len(t, before, 1)

	db := api.RDB.Database
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_first_reading BEFORE INSERT ON latest_measurements
		BEGIN SELECT RAISE(ABORT, 'reject first reading'); END`).Error)
	report := withIncarnation(reading("a", "d", at, "temperature", 21), 23)
	require.ErrorContains(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{report}), "reject first reading")
	var parents int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DeviceState{}).Count(&parents).Error)
	require.Zero(t, parents, "the failed report must leave the device unreported")
	require.Equal(t, before, pendingRows(t, api, ctx, "d"), "the failed report must leave the fact intact")

	require.NoError(t, db.Exec("DROP TRIGGER reject_first_reading").Error)
	require.NoError(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{report}))
	require.Equal(t, rdb.Anchors{"customer:new"}, loadRow(t, api, "a", "d").ScopeAnchors)
	require.Empty(t, pendingRows(t, api, ctx, "d"))
	var latest LatestMeasurement
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ? AND name = ?", "d", "temperature").Take(&latest).Error)
	require.True(t, latest.Value.Valid)
	require.Equal(t, 21.0, latest.Value.Float64)
}

func TestHeartbeatBatchPromotesFreshRowWhenAnotherReportIsSkipped(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-heartbeat-fallback")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	require.NoError(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{withIncarnation(data("a", "existing", at), 31)}))
	applied, err := api.ApplyDeviceOwnership(ctx, "fresh", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	require.True(t, applied)

	require.NoError(t, api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{
		withIncarnation(data("a", "fresh", at), 23),
		withIncarnation(data("a", "existing", at.Add(time.Minute)), 23),
	}))
	require.Equal(t, int64(31), loadRow(t, api, "a", "existing").Incarnation.Int64)
	require.Equal(t, rdb.Anchors{"customer:new"}, loadRow(t, api, "a", "fresh").ScopeAnchors)
	require.Empty(t, pendingRows(t, api, ctx, "fresh"))
}

func TestLegacyHeartbeatAndReplayCoexistWithPendingOwnership(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-legacy-heartbeat")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	stamp := at.Add(ownershipSettle)
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:fact"}, at, 23)
	require.NoError(t, err)
	require.True(t, applied)

	// The previous release used the ordinary heartbeat upsert, without the fresh-key result.
	// Capture its statements so the old writer cannot accidentally exercise the new handoff.
	pendingSQL := rdbtest.NewStatementCounter("pending_ownerships")
	legacyDB := countedApi(api, pendingSQL).RDB.DB(ctx)
	legacy := newDeviceState("d", at, nil, DeviceIdentity{Owners: Owners{
		Anchors: []string{"customer:report"}, At: stamp,
	}})
	legacy.Incarnation = eventIncarnation(23)
	legacyWrite := func() {
		t.Helper()
		require.NoError(t, legacyDB.Transaction(func(tx *gorm.DB) error {
			_, err := upsertDeviceStates(tx, deviceStateHeartbeat, []DeviceState{*legacy})
			return err
		}))
		_, pending := pendingSQL.Counts()
		require.Zero(t, pending, "the legacy write must work using only the old schema")
	}
	legacyWrite()
	row := loadRow(t, api, "a", "d")
	require.Equal(t, rdb.Anchors{"customer:report"}, row.ScopeAnchors)
	require.Len(t, pendingRows(t, api, ctx, "d"), 1)

	n, err := api.SettlePendingOwnership(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the sweep consumes the fact even when the stamp ties")
	legacyWrite()
	require.Empty(t, pendingRows(t, api, ctx, "d"))
	after := loadRow(t, api, "a", "d")
	require.Equal(t, row.ID, after.ID)
	require.Equal(t, row.ScopeAnchors, after.ScopeAnchors, "the fact cannot overwrite the legacy report at equal precedence")
	require.Equal(t, row.ScopeAnchorsAt, after.ScopeAnchorsAt)
}
