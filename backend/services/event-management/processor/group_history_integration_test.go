// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/internal/grouphistory"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

func TestGroupHistoryPersistedMeasurements(t *testing.T) {
	manager, _ := newFenceBenchManager(t, "grouphistoryit", true)
	api := model.NewApi(manager)
	worker := EventPersistenceWorker{Api: api}
	tenant := fmt.Sprintf("history%d", time.Now().UnixNano())
	ctx := core.WithTenant(t.Context(), tenant)
	claims := &auth.Claims{Tenant: tenant, Username: "viewer", TokenType: auth.TokenTypeAccess, SessionID: "sample-session",
		Authorities: []string{string(auth.DeviceRead), string(auth.EventRead)}}
	claims.Subject = claims.Username
	view := auth.WithClaims(ctx, claims)
	// The range starts on a whole interval and ends in the past.
	cut := time.Now().UTC().Truncate(4 * time.Minute).Add(-6 * time.Minute)
	grid := fleetseries.Grid{From: cut.Add(-2 * time.Minute), To: cut.Add(2 * time.Minute),
		Interval: 4 * time.Minute, MaxAge: 5 * time.Minute, Name: "power", Unit: "kW"}
	members := map[string]uint64{"meter": 7}

	store := func(owner, value string, occurred, received time.Time) {
		t.Helper()
		ev := fenceCostMeasurement(value, occurred, 0)
		ev.SourceDeviceToken = "meter"
		ev.ProcessedTime = received
		kind := "DOUBLE"
		ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries = []resolvedevent.ResolvedMeasurementEntry{
			{Name: grid.Name, Unit: &grid.Unit, DataType: &kind, Value: value},
		}
		_, err := worker.PersistEvent(core.WithTenant(t.Context(), owner), ev)
		require.NoError(t, err)
	}
	check := func(want ...float64) {
		t.Helper()
		rows, err := grouphistory.Readings(view, manager, members, grid)
		require.NoError(t, err)
		var values []float64
		for _, r := range rows {
			require.Equal(t, uint64(7), r.DeviceID)
			values = append(values, *r.Value)
		}
		require.ElementsMatch(t, want, values)
		points, err := fleetseries.Calculate([]uint64{7}, rows, grid)
		require.NoError(t, err)
		require.Equal(t, 1, points[0].Count)
		require.Equal(t, want[len(want)-1], points[0].Stats.Sum)
	}

	before, after := cut.Add(-time.Minute), cut.Add(time.Minute)
	store(tenant, "1", before, before)
	store(tenant, "2", after, before) // old device with a fast clock
	store(tenant+"other", "3", grid.To, grid.To)
	check(1, 2)
	_, err := api.DeleteAnchorsForEntity(ctx, "device", "meter", cut)
	require.NoError(t, err)
	require.NoError(t, api.RecordDeviceTokenHeld(core.WithTenant(t.Context(), tenant+"other"), "meter", after))
	store(tenant, "4", before, after) // buffered by the new device
	// The live roster precedes this tenant's holder update.
	check(4)
	require.NoError(t, api.RecordDeviceTokenHeld(ctx, "meter", after))
	check(4)
}
