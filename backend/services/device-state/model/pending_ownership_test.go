// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/stretchr/testify/require"
)

func pendingRows(t *testing.T, api *Api, ctx context.Context, token string) []PendingOwnership {
	t.Helper()
	var rows []PendingOwnership
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).Find(&rows).Error)
	return rows
}

// A fact before the first report writes no device_states row at all, and a later fact
// replaces it by the same rules a parent's stamp follows, plus a later incarnation winning.
func TestOwnershipBeforeFirstReportIsKeptOutsideTheLiveView(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-kept")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		anchors     string
		at          time.Time
		incarnation uint64
		applied     bool
		want        string
		wantInc     int64
	}{
		{"customer:one", at, 23, true, "customer:one", 23},
		{"customer:older", at.Add(-time.Minute), 23, false, "customer:one", 23},
		{"customer:stale", at.Add(time.Hour), 17, false, "customer:one", 23},
		{"customer:two", at.Add(time.Minute), 23, true, "customer:two", 23},
		{"customer:replaced", at.Add(-time.Hour), 31, true, "customer:replaced", 31},
	} {
		applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{step.anchors}, step.at, step.incarnation)
		require.NoError(t, err)
		require.Equal(t, step.applied, applied, step.anchors)
		rows := pendingRows(t, api, ctx, "d")
		require.Len(t, rows, 1)
		require.Equal(t, ownerSet([]string{step.want}), rows[0].ScopeAnchors)
		require.Equal(t, step.wantInc, rows[0].Incarnation.Int64)
	}
	var parents int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DeviceState{}).Count(&parents).Error)
	require.Zero(t, parents)
}

// The settle rules, by the fact's incarnation against the row the first report begins.
func TestFirstReportSettlesPendingOwnershipByIncarnation(t *testing.T) {
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	report := at.Add(-time.Minute)
	for _, tc := range []struct {
		name         string
		fact, event  uint64
		stamped      bool
		stillPending bool
	}{
		{"same incarnation", 23, 23, true, false},
		{"unstamped fact", 0, 23, true, false},
		{"replaced device", 17, 23, false, false},
		{"stale report", 23, 17, false, true},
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
				row := loadRow(t, api, "a", "d")
				want := "customer:old"
				if tc.stamped {
					want = "customer:new"
				}
				require.Equal(t, ownerSet([]string{want}), row.ScopeAnchors)
				require.Equal(t, tc.stillPending, len(pendingRows(t, api, ctx, "d")) == 1)

				// The reset that begins the fact's own incarnation takes a kept fact over.
				if tc.stillPending {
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
// there directly, as a writer of the previous release would), and leaves a fact with no row.
func TestSettlePendingOwnershipSettlesOnlyFactsWithARow(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-sweep")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, tok := range []string{"reported", "quiet"} {
		_, err := api.ApplyDeviceOwnership(ctx, tok, []string{"customer:new"}, at, 23)
		require.NoError(t, err)
	}
	legacy := newDeviceState("reported", at.Add(-time.Minute), nil, DeviceIdentity{})
	legacy.Incarnation = eventIncarnation(23)
	legacy.ScopeAnchors = ownerSet([]string{"customer:old"})
	legacy.ScopeAnchorsAt.Time, legacy.ScopeAnchorsAt.Valid = at.Add(-time.Minute), true
	require.NoError(t, api.RDB.DB(ctx).Create(legacy).Error)

	for i := 0; i < 2; i++ {
		_, err := api.SettlePendingOwnership(ctx)
		require.NoError(t, err)
	}
	require.Equal(t, ownerSet([]string{"customer:new"}), loadRow(t, api, "a", "reported").ScopeAnchors)
	require.Empty(t, pendingRows(t, api, ctx, "reported"))
	require.Len(t, pendingRows(t, api, ctx, "quiet"), 1)
}

// An unstamped fact names no device, so a stamped one replaces it whatever their times, and
// the stamped device's first report takes the stamped owners.
func TestStampedOwnershipReplacesAnUnstampedPendingFact(t *testing.T) {
	api := newSQLiteProjectionApi(t, "pending-unstamped")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:a"}, at.Add(time.Hour), 0)
	require.NoError(t, err)
	_, err = api.ApplyDeviceOwnership(ctx, "d", []string{"customer:b"}, at, 42)
	require.NoError(t, err)
	rows := pendingRows(t, api, ctx, "d")
	require.Len(t, rows, 1)
	require.Equal(t, int64(42), rows[0].Incarnation.Int64)
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(deletionUpdate("a", "d", at.Add(-time.Hour)), 42)))
	require.Equal(t, ownerSet([]string{"customer:b"}), stateOf(t, api, ctx, "d").ScopeAnchors)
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
