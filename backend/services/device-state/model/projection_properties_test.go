// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

func projectionReplayCases() []equivalenceCase {
	old := withIdentity(reading("a", "d", at(4*time.Minute), "temp", 99), "old-owner")
	old.Identity.Source = "old-source"
	old.Locations = fix("a", "d", old.OccurredAt, 99).Locations
	old.Dropped = []DroppedMeasurementInput{{Name: "old-key", Reason: resolvedevent.DroppedReasons[0], OccurredTime: old.OccurredAt}}
	replacement := withIncarnation(withIdentity(reading("a", "d", at(time.Minute), "temp", 23), "new-owner"), 23)
	replacement.Locations = fix("a", "d", replacement.OccurredAt, 23).Locations
	seed := withIncarnation(reading("a", "d", at(0), "temp", 17), 17)
	staleClaim := old
	staleClaim.Presence = &PresenceTransition{Claim: presence.ClaimDisconnected, SessionId: 2, OccurredAt: old.OccurredAt}
	return []equivalenceCase{
		{name: "unstamped reading before an incarnation reset", seed: []ProjectionUpdate{seed},
			updates: []ProjectionUpdate{old, replacement}, want: []string{"value=23", "lat=23", "act=2026-09-20T12:01:00Z"}},
		{name: "unstamped claim before an incarnation reset", seed: []ProjectionUpdate{seed},
			updates: []ProjectionUpdate{staleClaim, replacement}, want: []string{"presence=INFERRED", "active=true"}},
		{name: "stamped first sight", updates: []ProjectionUpdate{replacement, old}, want: []string{"value=23", "lat=23"}},
		{name: "unstamped event cannot resurrect a stamped device", seed: []ProjectionUpdate{replacement},
			sweepAt: at(2 * time.Hour), updates: []ProjectionUpdate{old}, want: []string{"value=23", "active=false"}},
		{name: "unstamped equal times and late data", updates: []ProjectionUpdate{
			reading("a", "d", at(time.Minute), "temp", 1),
			reading("a", "d", at(time.Minute), "temp", 2),
			reading("a", "d", at(0), "temp", 0),
			fix("a", "d", at(time.Minute), 21),
			fix("a", "d", at(time.Minute), 22),
		}, want: []string{"value=1 ", "lat=21"}},
		{name: "presence flips with late data", updates: []ProjectionUpdate{
			withIncarnation(claim("a", "d", at(0), presence.ClaimConnected, 1), 23),
			replacement,
			withIncarnation(claim("a", "d", at(2*time.Minute), presence.ClaimDisconnected, 1), 23),
			withIncarnation(claim("a", "d", at(3*time.Minute), presence.ClaimConnected, 2), 23),
			withIncarnation(claim("a", "d", at(4*time.Minute), presence.ClaimDisconnected, 1), 23),
		}, want: []string{"presence=ASSERTED", "active=true", "session=2"}},
	}
}

func projectionBytes(t *testing.T, api *Api) []byte {
	t.Helper()
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	var states []DeviceState
	var measurements []LatestMeasurement
	var texts []LatestMeasurementText
	var locations []LatestLocation
	var drops []DroppedMeasurement
	require.NoError(t, db.Order("tenant_id, device_token").Find(&states).Error)
	require.NoError(t, db.Order("tenant_id, device_token, name").Find(&measurements).Error)
	require.NoError(t, db.Order("tenant_id, device_token, name").Find(&texts).Error)
	require.NoError(t, db.Order("tenant_id, device_token").Find(&locations).Error)
	require.NoError(t, db.Order("tenant_id, device_token, name, reason").Find(&drops).Error)
	snapshot, err := json.Marshal([]any{states, measurements, texts, locations, drops})
	require.NoError(t, err)
	return snapshot
}

func assertProjectionReplay(t *testing.T, api *Api, c equivalenceCase) {
	t.Helper()
	assertProjectionReplayWith(t, api, c, (*Api).MergeProjectionBatch)
}

func assertProjectionReplayWith(t *testing.T, api *Api, c equivalenceCase,
	merge func(*Api, context.Context, []ProjectionUpdate) error) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, api.MergeProjectionBatch(ctx, c.seed))
	if !c.sweepAt.IsZero() {
		n, err := api.SweepInactive(core.WithSystemContext(ctx), c.sweepAt)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	require.NoError(t, merge(api, ctx, c.updates))
	for _, want := range c.want {
		require.Contains(t, fmt.Sprint(projectionRows(t, api)), want)
	}
	before := projectionBytes(t, api)
	logical := projectionRows(t, api)
	require.NoError(t, merge(api, ctx, c.updates))
	require.Equal(t, logical, projectionRows(t, api), "whole batch replay")
	require.True(t, bytes.Equal(before, projectionBytes(t, api)), "whole batch replay changed persisted bytes")
	for i, u := range c.updates {
		require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{u}))
		require.Equal(t, logical, projectionRows(t, api), "replaying event %d on its own", i)
		require.True(t, bytes.Equal(before, projectionBytes(t, api)), "event %d replay changed persisted bytes", i)
	}
}

func TestProjectionReplayIsIdempotent(t *testing.T) {
	for _, c := range projectionReplayCases() {
		t.Run(c.name, func(t *testing.T) {
			assertProjectionReplay(t, newSQLiteProjectionApi(t, "replay"), c)
		})
	}
}

func droppedBatchInputs() ([]ProjectionUpdate, []ProjectionUpdate) {
	drop := func(name string, when time.Time) ProjectionUpdate {
		u := withIncarnation(reading("a", "d", when, "temp", float64(when.Sub(eqT0)/time.Minute)), 23)
		u.Dropped = []DroppedMeasurementInput{{Name: name, Reason: resolvedevent.DroppedReasons[0], Value: name, OccurredTime: when}}
		return u
	}
	var seed []ProjectionUpdate
	for i := range MaxDroppedMeasurementsPerDevice {
		seed = append(seed, drop(fmt.Sprintf("key-%02d", i), at(time.Duration(i)*time.Minute)))
	}
	return seed, []ProjectionUpdate{
		drop("new-key", at(time.Hour)),
		drop("key-00", at(2*time.Hour)),
		drop("new-key", at(30*time.Minute)),
		drop("key-02", at(2*time.Hour)),
	}
}

func assertDroppedBatchComposition(t *testing.T, newAPI func(t *testing.T, name string) *Api) {
	t.Helper()
	assertDroppedBatchCompositionWith(t, newAPI, (*Api).MergeProjectionBatch, false)
}

func assertDroppedBatchCompositionWith(t *testing.T, newAPI func(t *testing.T, name string) *Api,
	merge func(*Api, context.Context, []ProjectionUpdate) error, replay bool) {
	t.Helper()
	ctx := context.Background()
	tenant := core.WithTenant(ctx, "a")
	seed, updates := droppedBatchInputs()
	apply := func(api *Api, batch []ProjectionUpdate) {
		t.Helper()
		require.NoError(t, api.MergeProjectionBatch(ctx, batch))
	}
	snapshot := func(api *Api) []DroppedMeasurement {
		t.Helper()
		rows, err := api.DroppedMeasurementsByDeviceToken(tenant, "d")
		require.NoError(t, err)
		require.Len(t, rows, MaxDroppedMeasurementsPerDevice)
		var result []DroppedMeasurement
		for _, row := range rows {
			row.ID, row.CreatedAt, row.UpdatedAt = 0, time.Time{}, time.Time{}
			// PostgreSQL hands back time.Local; require.Equal compares the Location pointer, not the instant.
			row.FirstTime, row.LastTime = row.FirstTime.UTC(), row.LastTime.UTC()
			result = append(result, *row)
		}
		return result
	}
	serial := newAPI(t, "serial")
	apply(serial, seed)
	for _, u := range updates {
		apply(serial, []ProjectionUpdate{u})
	}
	wantProjection, wantDrops := projectionRows(t, serial), snapshot(serial)
	require.Equal(t, "key-00", wantDrops[0].Name)
	require.EqualValues(t, 1, wantDrops[0].Count, "recreating an evicted key starts a new count")
	require.Equal(t, at(2*time.Hour), wantDrops[0].FirstTime)
	if replay {
		for _, u := range updates {
			apply(serial, []ProjectionUpdate{u})
		}
		wantProjection, wantDrops = projectionRows(t, serial), snapshot(serial)
	}

	for split := 0; split <= len(updates); split++ {
		t.Run(fmt.Sprintf("split-%d", split), func(t *testing.T) {
			api := newAPI(t, "split")
			apply(api, seed)
			require.NoError(t, merge(api, ctx, updates[:split]))
			require.NoError(t, merge(api, ctx, updates[split:]))
			if replay {
				require.NoError(t, merge(api, ctx, updates))
			}
			require.Equal(t, wantProjection, projectionRows(t, api))
			require.Equal(t, wantDrops, snapshot(api))
		})
	}
}

func TestDroppedProjectionIsIndependentOfBatchComposition(t *testing.T) {
	assertDroppedBatchComposition(t, newSQLiteProjectionApi)
}
