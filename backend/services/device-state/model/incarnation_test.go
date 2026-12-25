// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestNewProjectionRowsCarryEventIncarnation(t *testing.T) {
	for _, path := range []string{"heartbeat", "locked", "per-event"} {
		t.Run(path, func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "new-incarnation")
			ctx := core.WithTenant(context.Background(), "a")
			u := withIncarnation(deletionUpdate("a", "d", time.Now().UTC()), 23)
			if path == "locked" {
				u.Presence = &PresenceTransition{Claim: presence.ClaimConnected, SessionId: 1}
			}
			if path == "per-event" {
				u.Identity.Incarnation = u.Incarnation
				_, err := api.MergeDeviceState(ctx, "d", u.OccurredAt, u.Presence, u.Identity)
				require.NoError(t, err)
			} else {
				require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{u}))
			}
			var row DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
			require.Equal(t, eventIncarnation(23), row.Incarnation)
		})
	}
}

func TestSweepDeletesLateIncarnationRatherThanAdoptingIt(t *testing.T) {
	for _, liveID := range []int64{0, 23} {
		t.Run(fmt.Sprint(liveID), func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "late-orphan")
			ctx := core.WithTenant(context.Background(), "a")
			require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{withIncarnation(withLongText(deletionUpdate("a", "d", time.Now())), 17)}))
			requireSiblings(t, api, ctx, "d", 1)
			var row DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
			deleted, stamped, err := api.ReconcileDeviceState(ctx, row, liveID, row.CreatedAt.Add(-time.Hour))
			require.NoError(t, err)
			require.True(t, deleted)
			require.False(t, stamped)
			requireLiveCounts(t, api, "a", "d", 0)
		})
	}
}

func TestOrphanReconcileSkipsAnIncarnationResetAfterScan(t *testing.T) {
	for _, liveID := range []int64{17, 0} {
		t.Run(fmt.Sprint(liveID), func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "sweep-reset")
			ctx := core.WithTenant(context.Background(), "a")
			at := time.Now().UTC().Add(-time.Hour)
			require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{withIncarnation(withLongText(deletionUpdate("a", "d", at)), 17)}))
			requireSiblings(t, api, ctx, "d", 1)
			var scanned DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&scanned).Error)
			require.Equal(t, eventIncarnation(17), scanned.Incarnation)

			require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{withIncarnation(deletionUpdate("a", "d", at.Add(time.Minute)), 23)}))
			var replacement DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&replacement).Error)
			require.Equal(t, scanned.ID, replacement.ID)
			require.Equal(t, eventIncarnation(23), replacement.Incarnation)

			deleted, stamped, err := api.ReconcileDeviceState(ctx, scanned, liveID, at)
			require.NoError(t, err)
			require.False(t, deleted)
			require.False(t, stamped)
			requireLiveCounts(t, api, "a", "d", 1)
			var after DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&after).Error)
			require.Equal(t, replacement, after)
		})
	}
}

func TestOrphanReconcileDeletesARowTheAuthorityNamesASmallerIdFor(t *testing.T) {
	api := newSQLiteProjectionApi(t, "sweep-smaller-live-id")
	ctx := core.WithTenant(context.Background(), "a")
	at := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{withIncarnation(withLongText(deletionUpdate("a", "d", at)), 23)}))
	requireSiblings(t, api, ctx, "d", 1)
	var scanned DeviceState
	require.NoError(t, api.RDB.DB(ctx).First(&scanned).Error)
	require.Equal(t, eventIncarnation(23), scanned.Incarnation)
	requireLiveCounts(t, api, "a", "d", 1)

	deleted, stamped, err := api.ReconcileDeviceState(ctx, scanned, 17, at)
	require.NoError(t, err)
	require.True(t, deleted)
	require.False(t, stamped)
	requireLiveCounts(t, api, "a", "d", 0)
}

func TestProjectionRejectsIncarnationAboveBigint(t *testing.T) {
	for _, path := range []string{"heartbeat", "locked", "per-event"} {
		for _, id := range []uint64{1 << 63, math.MaxUint64} {
			t.Run(fmt.Sprintf("%s/%d", path, id), func(t *testing.T) {
				api := newSQLiteProjectionApi(t, "incarnation-overflow")
				ctx := core.WithTenant(t.Context(), "a")
				at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
				seed := withIncarnation(withLongText(deletionUpdate("a", "d", at)), 23)
				require.NoError(t, api.MergeProjectionEvent(ctx, seed))
				before := stateOf(t, api, ctx, "d")
				merge := func(incarnation uint64) error {
					u := ProjectionUpdate{Tenant: "a", DeviceToken: "d", Incarnation: incarnation, OccurredAt: at.Add(time.Minute)}
					switch path {
					case "per-event":
						_, err := api.MergeDeviceState(ctx, "d", u.OccurredAt, nil, DeviceIdentity{Incarnation: incarnation})
						return err
					case "locked":
						u.Presence = &PresenceTransition{Claim: presence.ClaimConnected, SessionId: 1, OccurredAt: u.OccurredAt}
					}
					return api.MergeProjectionBatch(t.Context(), []ProjectionUpdate{u})
				}

				err := merge(id)
				after := stateOf(t, api, ctx, "d")
				require.Equal(t, before.Incarnation, after.Incarnation)
				require.Error(t, err)
				require.Equal(t, before, after)
				requireLiveCounts(t, api, "a", "d", 1)
				requireLongTextKept(t, api, "a", "d")

				require.NoError(t, merge(23))
				require.Equal(t, at.Add(time.Minute), stateOf(t, api, ctx, "d").LastActivityTime.Time)
				require.NoError(t, merge(math.MaxInt64))
				require.Equal(t, eventIncarnation(math.MaxInt64), stateOf(t, api, ctx, "d").Incarnation)
			})
		}
	}
}

func TestProjectionIncarnationRules(t *testing.T) {
	for _, path := range []string{"heartbeat", "locked", "per-event"} {
		for _, tc := range []struct {
			name  string
			r, e  uint64
			want  uint64
			stale bool
		}{
			{"equal", 23, 23, 23, false},
			{"older", 23, 17, 23, true},
			{"newer", 17, 23, 23, false},
			{"null", 0, 23, 0, false},
			{"old-producer", 23, 0, 23, true},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				api := newSQLiteProjectionApi(t, "incarnation")
				ctx := core.WithTenant(context.Background(), "a")
				at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
				seed := withIncarnation(deletionUpdate("a", "d", at), tc.r)
				seed.Identity.ExternalId = "old"
				seed.Identity.Source = "old-source"
				seed.Presence = &PresenceTransition{Claim: presence.ClaimConnected, SessionId: 99, OccurredAt: at}
				require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{seed}))
				u := withIncarnation(deletionUpdate("a", "d", at.Add(time.Minute)), tc.e)
				u.Identity.ExternalId = "new"
				u.Measurements[0].Value.Float64 = 23
				u.Measurements[0].Name = "new-reading"
				u.Dropped[0].Name = "new-drop"
				u.Locations[0].Latitude.Float64 = 23
				if path == "locked" {
					u.Presence = &PresenceTransition{Claim: presence.ClaimDisconnected, SessionId: 1}
				}
				if path == "per-event" {
					u.Identity.Incarnation = tc.e
					_, err := api.MergeDeviceState(ctx, "d", u.OccurredAt, u.Presence, u.Identity)
					require.NoError(t, err)
				} else {
					require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{u}))
				}
				var row DeviceState
				require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
				require.Equal(t, eventIncarnation(tc.want), row.Incarnation)
				wantID := "new"
				if tc.stale {
					wantID = "old"
				}
				require.Equal(t, wantID, row.ExternalId)
				if tc.stale {
					require.Equal(t, storedTime(at), row.LastActivityTime.Time)
					for _, table := range []any{&LatestMeasurement{}, &LatestLocation{}, &DroppedMeasurement{}} {
						var n int64
						require.NoError(t, api.RDB.DB(ctx).Model(table).Count(&n).Error)
						require.Equal(t, int64(1), n, "%T", table)
					}
					var old LatestMeasurement
					require.NoError(t, api.RDB.DB(ctx).First(&old).Error)
					require.Equal(t, float64(17), old.Value.Float64)
				} else if path != "per-event" {
					var reading LatestMeasurement
					require.NoError(t, api.RDB.DB(ctx).Where("name = ?", "new-reading").First(&reading).Error)
					require.Equal(t, float64(23), reading.Value.Float64)
					var fix LatestLocation
					require.NoError(t, api.RDB.DB(ctx).First(&fix).Error)
					require.Equal(t, float64(23), fix.Latitude.Float64)
				}
				if tc.r == 17 && tc.e == 23 {
					require.Empty(t, row.Source, "reset must discard the old device's transport identity")
					if path == "locked" {
						require.Equal(t, uint64(1), row.SessionId, "old device's higher session must not fence the new device")
					} else {
						require.Zero(t, row.SessionId)
						require.Equal(t, PresenceSourceInferred, row.PresenceSource)
					}
					// A reset discards every old child even when the new event has
					// no replacement for that key (or is a state-only event).
					for _, check := range []struct {
						table any
						key   string
					}{{&LatestMeasurement{}, "temperature"}, {&DroppedMeasurement{}, "text"}} {
						var n int64
						require.NoError(t, api.RDB.DB(ctx).Model(check.table).Where("name = ?", check.key).Count(&n).Error)
						require.Zero(t, n)
					}
				}
			})
		}
	}
}

func TestOwnershipFactBeforeFirstProjectionCannotRestoreFormerOwner(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-first")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	moved := at.Add(time.Minute)
	_, err := api.ApplyDeviceOwnership(ctx, "pump-1", []string{"customer:globex"}, moved, 23)
	require.NoError(t, err)
	states, err := api.DeviceStatesByDeviceToken(ctx, []string{"pump-1"})
	require.NoError(t, err)
	require.Empty(t, states, "an ownership change alone is not a device report")
	page, err := api.DeviceStates(ctx, DeviceStateSearchCriteria{})
	require.NoError(t, err)
	require.Empty(t, page.Results)
	require.Zero(t, page.Pagination.TotalRecords)

	late := withIncarnation(deletionUpdate("a", "pump-1", at), 23)
	late.Identity.Owners.Anchors = []string{"customer:acme"}
	require.NoError(t, api.MergeProjectionEvent(ctx, late))
	requireLiveCounts(t, api, "a", "pump-1", 1)
	states, err = api.DeviceStatesByDeviceToken(ctx, []string{"pump-1"})
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, ownerSet([]string{"customer:globex"}), states[0].ScopeAnchors)
	require.Equal(t, moved.Add(ownershipSettle), states[0].ScopeAnchorsAt.Time)
	require.True(t, states[0].Active)

	// The same token in another tenant has its own first event.
	late.Tenant = "b"
	require.NoError(t, api.MergeProjectionEvent(ctx, late))
	other, err := api.DeviceStatesByDeviceToken(core.WithTenant(ctx, "b"), []string{"pump-1"})
	require.NoError(t, err)
	require.Len(t, other, 1)
	require.Equal(t, ownerSet([]string{"customer:acme"}), other[0].ScopeAnchors)
}

func TestPreviousReleaseReaderDoesNotExposeOwnershipOnlyParent(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-reader")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
	require.NoError(t, err)
	require.True(t, applied)

	check := func(want int) {
		t.Helper()
		// v1.17 (and v1.16) lookups and unfiltered pagination used only QueryFields
		// and GORM's default scope. Freeze that shape independently.
		legacy := func() *gorm.DB { return api.RDB.DB(ctx).Session(&gorm.Session{QueryFields: true}) }
		var byToken []*DeviceState
		require.NoError(t, rdb.FindByKeys(legacy(), &byToken, "device_token", []string{"d"}))
		require.Len(t, byToken, want)
		criteria := DeviceStateSearchCriteria{}
		db, pag := api.RDB.ListOfDB(legacy(), &DeviceState{}, func(q *gorm.DB) *gorm.DB { return q }, criteria.Pagination)
		var rows []DeviceState
		require.NoError(t, db.Find(&rows).Error)
		require.Len(t, rows, want)
		require.EqualValues(t, want, pag.TotalRecords)

		current, err := api.DeviceStatesByDeviceToken(ctx, []string{"d"})
		require.NoError(t, err)
		require.Len(t, current, want)
		page, err := api.DeviceStates(ctx, criteria)
		require.NoError(t, err)
		require.Len(t, page.Results, want)
		require.Equal(t, pag.TotalRecords, page.Pagination.TotalRecords)
		if want != 0 {
			require.Equal(t, rows, page.Results)
			require.Equal(t, byToken, current)
			require.False(t, current[0].Active)
			require.True(t, current[0].PresenceTime.Valid)
			require.Equal(t, ownerSet([]string{"customer:new"}), current[0].ScopeAnchors)
		}
	}
	check(0)
	report := at.Add(-time.Minute)
	require.NoError(t, api.MergeProjectionEvent(ctx, ProjectionUpdate{
		Tenant: "a", DeviceToken: "d", Incarnation: 23, OccurredAt: report,
		Presence: &PresenceTransition{Claim: presence.ClaimDisconnected, SessionId: 1, OccurredAt: report},
		Identity: DeviceIdentity{Owners: Owners{Anchors: []string{"customer:old"}, At: report}},
	}))
	check(1)
}

func TestOwnershipBeforeFirstReportRejectsInvalidIncarnation(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-overflow")
	ctx := core.WithTenant(t.Context(), "a")
	_, err := api.ApplyDeviceOwnership(ctx, "d", nil, time.Now(), 1<<63)
	require.Error(t, err)
	requireLiveCounts(t, api, "a", "d", 0)
}

// A failed lookup or restamp must reach the consumer so it can retry the fact.
func TestOwnershipPropagatesStoreErrors(t *testing.T) {
	for _, op := range []string{"query", "update"} {
		t.Run(op, func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "ownership-error")
			ctx := core.WithTenant(t.Context(), "a")
			row := blankDeviceState("d")
			row.Incarnation = eventIncarnation(23)
			require.NoError(t, api.RDB.DB(ctx).Create(row).Error)

			callback := api.RDB.Database.Callback().Query()
			if op == "update" {
				callback = api.RDB.Database.Callback().Update()
			}
			require.NoError(t, callback.Before("gorm:"+op).Register("test:ownership_error", func(tx *gorm.DB) {
				tx.AddError(gorm.ErrInvalidDB)
			}))
			applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, time.Now(), 23)
			require.ErrorIs(t, err, gorm.ErrInvalidDB)
			require.False(t, applied)
		})
	}
}

func TestOwnershipSweepConfirmationRejectsIntermediateReplay(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-confirmation")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	seed := withIncarnation(deletionUpdate("a", "d", at), 23)
	require.NoError(t, api.MergeProjectionEvent(ctx, seed))
	scanned := stateOf(t, api, ctx, "d")

	// The device changed hands twice before either fact reached us.
	confirmed := at.Add(2 * time.Minute)
	_, _, err := api.ReconcileDeviceStateAndOwners(ctx, scanned, 23, at,
		Owners{Anchors: []string{"customer:old-owner"}, At: confirmed})
	require.NoError(t, err)
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:intermediate"}, at.Add(time.Minute), 23)
	require.NoError(t, err)
	require.False(t, applied)
	row := stateOf(t, api, ctx, "d")
	require.Equal(t, scanned.ScopeAnchors, row.ScopeAnchors)
	require.Equal(t, confirmed.Add(ownershipSettle), row.ScopeAnchorsAt.Time)
}

func TestOwnershipSweepCannotUndoConcurrentTransfer(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-sweep")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(deletionUpdate("a", "d", at.Add(-time.Hour)), 23)))
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:old"}, at, 23)
	require.NoError(t, err)
	var scanned DeviceState
	require.NoError(t, api.RDB.DB(ctx).Unscoped().First(&scanned).Error)
	// The answer outranks both stamps. Only the comparison with the
	// original scan can prevent a write. Change each field independently.
	check := func(want string, stamp time.Time) {
		t.Helper()
		_, _, err := api.ReconcileDeviceStateAndOwners(ctx, scanned, 23, at,
			Owners{Anchors: []string{"customer:middle"}, At: at.Add(time.Minute)})
		require.NoError(t, err)
		var row DeviceState
		require.NoError(t, api.RDB.DB(ctx).Unscoped().First(&row).Error)
		require.Equal(t, ownerSet([]string{want}), row.ScopeAnchors)
		require.True(t, row.ScopeAnchorsAt.Valid)
		require.Equal(t, stamp.Add(ownershipSettle), row.ScopeAnchorsAt.Time)
	}
	next := at.Add(time.Second)
	_, err = api.ApplyDeviceOwnership(ctx, "d", []string{"customer:old"}, next, 23)
	require.NoError(t, err)
	check("customer:old", next)
	_, err = api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, next.Add(time.Second), 23)
	require.NoError(t, err)
	check("customer:new", next.Add(time.Second))
	scanned.ScopeAnchorsAt.Time = next.Add(time.Second).Add(ownershipSettle)
	check("customer:new", next.Add(time.Second))
}

func TestOwnershipReplayAtEqualPrecedenceIsANoOp(t *testing.T) {
	for _, state := range []string{"reported"} {
		t.Run(state, func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "equal-ownership")
			ctx := core.WithTenant(t.Context(), "a")
			at := time.Now().UTC().Truncate(time.Second)
			require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(withLongText(deletionUpdate("a", "d", at)), 23)))
			applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at, 23)
			require.NoError(t, err)
			require.True(t, applied)
			snapshot := func() []any {
				t.Helper()
				rows := []any{&DeviceState{}, &[]LatestMeasurement{}, &[]LatestMeasurementText{}, &[]LatestLocation{}, &[]DroppedMeasurement{}}
				for _, row := range rows {
					require.NoError(t, api.RDB.DB(ctx).Unscoped().Where("device_token = ?", "d").Find(row).Error)
				}
				return rows
			}
			before := snapshot()
			for _, owner := range []string{"customer:new", "customer:conflict"} {
				applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{owner}, at, 23)
				require.NoError(t, err)
				require.False(t, applied, "equal-time replay of %s", owner)
				require.Equal(t, before, snapshot())
			}
		})
	}
}

// SQLite does not enforce row locks. Check the conflict read's requested
// lock here and its effect on a competing reset in the PostgreSQL suite.
func TestOwnershipConflictLocksIncarnation(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-lock")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC()
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(deletionUpdate("a", "d", at), 17)))
	var strength string
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:ownership_lock", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*DeviceState); ok {
			require.False(t, tx.Statement.Unscoped, "ownership must lock only live views")
			lock, _ := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
			strength = lock.Strength
		}
	}))
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at.Add(time.Minute), 17)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, "UPDATE", strength)
}

func TestOwnershipIncarnationRules(t *testing.T) {
	for _, tc := range []struct {
		r, f    uint64
		applies bool
	}{
		{23, 17, false}, {17, 23, false}, {23, 23, true}, {23, 0, false}, {0, 23, false}, {0, 0, true},
	} {
		t.Run(fmt.Sprintf("%d/%d", tc.r, tc.f), func(t *testing.T) {
			api := newSQLiteProjectionApi(t, "ownership-incarnation")
			ctx := core.WithTenant(context.Background(), "a")
			at := time.Now().UTC().Add(-time.Hour)
			require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{withIncarnation(withLongText(deletionUpdate("a", "d", at)), tc.r)}))
			applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at.Add(time.Minute), tc.f)
			require.NoError(t, err)
			require.Equal(t, tc.applies, applied)
			requireLiveCounts(t, api, "a", "d", 1)
			requireLongTextKept(t, api, "a", "d")
			var row DeviceState
			require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
			want := "customer:old-owner"
			if tc.applies {
				want = "customer:new"
			}
			require.Equal(t, ownerSet([]string{want}), row.ScopeAnchors)
			require.Equal(t, eventIncarnation(tc.r), row.Incarnation)
		})
	}
}

func TestReplacementOwnerCannotReadLegacyIncarnationChildren(t *testing.T) {
	assertLegacyOwnershipIsolated(t, newSQLiteProjectionApi(t, "legacy-ownership"), false)
}

func assertLegacyOwnershipIsolated(t *testing.T, api *Api, scoped bool) {
	t.Helper()
	ctx := core.WithTenant(t.Context(), "a")
	seed := withLongText(deletionUpdate("a", "d", time.Now().UTC().Add(-time.Hour)))
	require.NoError(t, api.MergeProjectionEvent(ctx, seed))
	legacy := stateOf(t, api, ctx, "d")
	require.False(t, legacy.Incarnation.Valid)
	created := legacy.CreatedAt.Add(time.Minute)
	owners := []string{"customer:replacement"}
	applied, err := api.ApplyDeviceOwnership(ctx, "d", owners, created.Add(time.Minute), 23)
	require.NoError(t, err)
	requireLiveCounts(t, api, "a", "d", 1)
	requireLongTextKept(t, api, "a", "d")
	if scoped {
		viewer := auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: owners})
		for _, table := range []any{&DeviceState{}, &LatestMeasurement{}, &LatestMeasurementText{}, &LatestLocation{}, &DroppedMeasurement{}} {
			var n int64
			require.NoError(t, api.RDB.DB(viewer).Model(table).Where("device_token = ?", "d").Count(&n).Error)
			require.Zero(t, n, "%T", table)
		}
	}
	require.False(t, applied)
	require.NotContains(t, stateOf(t, api, ctx, "d").ScopeAnchors, owners[0])
	deleted, stamped, err := api.ReconcileDeviceStateAndOwners(ctx, legacy, 23, created, Owners{Anchors: owners, At: created.Add(2 * time.Minute)})
	require.NoError(t, err)
	require.True(t, deleted)
	require.False(t, stamped)
	requireLiveCounts(t, api, "a", "d", 0)
}

func TestLateDeletedEventIsStampedAndReplaced(t *testing.T) {
	api := newSQLiteProjectionApi(t, "late-incarnation")
	assertLateDeletedEventIsStampedAndReplaced(t, api, false)
}

func assertLateDeletedEventIsStampedAndReplaced(t *testing.T, api *Api, scopedRead bool) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), "a")
	at := time.Now().UTC().Add(-time.Hour)
	old := withIncarnation(deletionUpdate("a", "d", at), 17)
	require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{old}))
	_, err := api.ApplyDeviceDeleted(ctx, "d", 17, at.Add(time.Minute))
	require.NoError(t, err)
	requireLiveCounts(t, api, "a", "d", 0)
	// Resolution preceded deletion; processing did not. Its stamp stops the sweep
	// from adopting this orphan as the new device, independent of either clock.
	require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{old}))
	var row DeviceState
	require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
	require.Equal(t, eventIncarnation(17), row.Incarnation)
	newEvent := withIncarnation(deletionUpdate("a", "d", at.Add(-time.Hour)), 23)
	newEvent.Identity = DeviceIdentity{Owners: Owners{Anchors: []string{"customer:new"}, At: at.Add(-time.Hour)}}
	newEvent.Measurements[0].Value = sql.NullFloat64{Float64: 23, Valid: true}
	newEvent.Dropped, newEvent.Locations = nil, nil
	require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{newEvent, old}))
	row = DeviceState{}
	require.NoError(t, api.RDB.DB(ctx).First(&row).Error)
	require.Equal(t, eventIncarnation(23), row.Incarnation)
	require.Equal(t, ownerSet([]string{"customer:new"}), row.ScopeAnchors)
	for _, table := range []any{&LatestLocation{}, &DroppedMeasurement{}} {
		var n int64
		require.NoError(t, api.RDB.DB(ctx).Model(table).Count(&n).Error)
		require.Zero(t, n)
	}
	readCtx := ctx
	if scopedRead {
		// Array overlap is PostgreSQL syntax; exercise the actual scoped read
		// against that database in the integration rig.
		readCtx = auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: []string{"customer:new"}})
	}
	var readings []LatestMeasurement
	require.NoError(t, api.RDB.DB(readCtx).Find(&readings).Error)
	require.Len(t, readings, 1)
	require.Equal(t, float64(23), readings[0].Value.Float64)
	if scopedRead {
		readings = nil
		oldOwner := auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: []string{"customer:old-owner"}})
		require.NoError(t, api.RDB.DB(oldOwner).Find(&readings).Error)
		require.Empty(t, readings)
	}
}

func TestOwnershipSweepKeepsALaterFactStamp(t *testing.T) {
	api := newSQLiteProjectionApi(t, "ownership-sweep-later")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC()
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(deletionUpdate("a", "d", at.Add(-time.Hour)), 23)))
	// A fact read after the sweep's own read (another pod's clock ahead of this one).
	_, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:new"}, at.Add(time.Second), 23)
	require.NoError(t, err)
	var scanned DeviceState
	require.NoError(t, api.RDB.DB(ctx).Unscoped().First(&scanned).Error)
	_, _, err = api.ReconcileDeviceStateAndOwners(ctx, scanned, 23, at, Owners{Anchors: []string{"customer:old"}, At: at})
	require.NoError(t, err)
	var row DeviceState
	require.NoError(t, api.RDB.DB(ctx).Unscoped().First(&row).Error)
	require.Equal(t, ownerSet([]string{"customer:new"}), row.ScopeAnchors)
}

// A live view with an ownership stamp and no activity, presence, source or external ID (a first
// demotion or invalid transition creates one) is a real projection, served as v1.16 serves it:
// nothing ownership-only reaches device_states, so no reader filters such rows out.
func TestAnInertStampedViewStaysVisible(t *testing.T) {
	api := newSQLiteProjectionApi(t, "inert-visible")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	row := blankDeviceState("d")
	row.Incarnation = eventIncarnation(23)
	require.NoError(t, api.RDB.DB(ctx).Create(row).Error)
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:a"}, at, 23)
	require.NoError(t, err)
	require.True(t, applied)
	byToken, err := api.DeviceStatesByDeviceToken(ctx, []string{"d"})
	require.NoError(t, err)
	require.Len(t, byToken, 1)
	require.True(t, byToken[0].ScopeAnchorsAt.Valid)
	byExternalID, err := api.DeviceStatesByExternalId(ctx, []string{""})
	require.NoError(t, err)
	require.Len(t, byExternalID, 1)
	require.Equal(t, row.ID, byExternalID[0].ID)
	page, err := api.DeviceStates(ctx, DeviceStateSearchCriteria{})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.EqualValues(t, 1, page.Pagination.TotalRecords)
}
