// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package trial

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/test"
	"github.com/devicechain-io/dc-microservice/comparison"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

var metric = comparison.Metric{Name: "power", Unit: "kW", LoadMetric: "flow", LoadUnit: "L"}

func frozen() []comparison.Pin {
	return []comparison.Pin{{
		Tenant: comparison.Tenant{ID: "sample", Known: true}, Token: "meter",
		DeviceID: 5, Incarnation: 7, GenerationKnown: true, UnitGeneration: 3,
	}}
}

func TestFrozenWindow(t *testing.T) {
	checkWindow(t, test.MemoryHistory(t))
}

func checkWindow(t *testing.T, manager *rdb.RdbManager) {
	ctx := test.Viewer(t)
	db := manager.Database.WithContext(core.WithSystemContext(ctx))
	now, err := rdb.WallNow(db, time.Now)
	require.NoError(t, err)
	w := comparison.Window{Start: now.UTC().Truncate(comparison.IntervalLength).Add(-12 * time.Hour)}
	devices := frozen()
	read := func() (Evidence, error) {
		return Read(ctx, manager, devices, w, metric, Retention{1, 1})
	}
	start := w.Start
	put := func(tenant string, id byte, at time.Time, name, unit string) {
		t.Helper()
		require.NoError(t, db.Exec(`INSERT INTO measurement_events
			(tenant_id, device_token, event_id, payload_id, occurred_time, event_type, name, unit, data_type, value)
			VALUES (?, 'meter', ?, ?, ?, 1, ?, ?, 'DOUBLE', 5.5)`, tenant, []byte{id}, []byte{id}, at, name, unit).Error)
	}
	put("sample", 1, start.Add(-time.Microsecond), "power", "kW")
	put("sample", 2, start, "power", "kW")
	put("sample", 3, w.End().Add(-time.Microsecond), "flow", "L")
	put("sample", 4, w.End(), "flow", "L")
	put("sample", 5, start, "unrelated", "other")
	put("other", 2, start, "power", "kW")
	got, err := read()
	require.NoError(t, err)
	require.True(t, got.Verified)
	require.False(t, got.SealedAt.Before(w.SealAfter()))
	require.ElementsMatch(t, []comparison.Sample{
		{Pin: devices[0], At: start, PayloadID: string([]byte{2}), Name: "power", Unit: "kW", Value: 5.5},
		{Pin: devices[0], At: w.End().Add(-time.Microsecond), PayloadID: string([]byte{3}), Name: "flow", Unit: "L", Value: 5.5},
	}, got.Samples[5])

	refuse := func() {
		t.Helper()
		got, err := read()
		require.Error(t, err)
		require.Zero(t, got)
	}
	w.Start = now.UTC().Truncate(comparison.IntervalLength).Add(-8 * time.Hour)
	refuse()
	w.Start = start.Add(-24 * time.Hour)
	for _, policy := range []Retention{{1, 0}, {0, 1}, {-1, 2}} {
		got, err := Read(ctx, manager, devices, w, metric, policy)
		require.Error(t, err)
		require.Zero(t, got)
	}
	w.Start = start
	devices[0].Tenant.Epoch = start
	refuse()
	devices = frozen()

	// The other tenant can prove our orphan only if the parent join leaks.
	cut := start.Add(-time.Hour)
	require.NoError(t, manager.DB(ctx).Create(&model.EntityDeletionWatermark{
		EntityType: "device", EntityToken: "meter", DeletedTime: cut,
	}).Error)
	require.NoError(t, model.NewApi(manager).RecordDeviceTokenHeld(ctx, "meter", cut))
	parent := func(tenant string, id byte, incarnation int, receipt time.Time) {
		t.Helper()
		require.NoError(t, db.Exec(`INSERT INTO events
			(tenant_id, device_token, event_id, device_incarnation, occurred_time, event_type, processed_time)
			VALUES (?, 'meter', ?, ?, ?, 1, ?)`, tenant, []byte{id}, incarnation, start, receipt).Error)
	}
	parent("other", 2, 7, start)
	parent("sample", 3, 7, cut)
	parent("sample", 6, 7, cut.Add(-time.Microsecond))
	parent("sample", 7, 6, start)
	put("sample", 6, start, "power", "kW")
	put("sample", 7, start, "power", "kW")
	got, err = read()
	require.NoError(t, err)
	require.Len(t, got.Samples[5], 1)
	require.Equal(t, "flow", got.Samples[5][0].Name)

	parent("sample", 2, 0, start)
	for _, update := range []string{"unit = 'W'", "data_type = 'STRING'", "value = NULL", "text_value = 'sample'"} {
		require.NoError(t, db.Exec("UPDATE measurement_events SET "+update+" WHERE tenant_id = 'sample' AND payload_id = ?", []byte{2}).Error)
		refuse()
		require.NoError(t, db.Exec(`UPDATE measurement_events SET unit = 'kW', data_type = 'DOUBLE',
			value = 5.5, text_value = NULL WHERE tenant_id = 'sample' AND payload_id = ?`, []byte{2}).Error)
	}
}

func TestFrozenRoster(t *testing.T) {
	manager := test.MemoryHistory(t)
	w := comparison.Window{Start: time.Unix(0, 0).UTC()}
	var devices []comparison.Pin
	for i := 1; i <= 121; i++ {
		id := frozen()[0]
		id.Token, id.DeviceID, id.Incarnation = fmt.Sprintf("meter-%d", i), uint64(i), uint64(i)
		devices = append(devices, id)
	}
	got, err := Read(test.Viewer(t), manager, devices[:120], w, metric, Retention{})
	require.NoError(t, err)
	require.Len(t, got.Samples, 120)
	for _, roster := range [][]comparison.Pin{nil, devices, {devices[0], devices[0]}} {
		got, err := Read(test.Viewer(t), manager, roster, w, metric, Retention{})
		require.Error(t, err)
		require.Zero(t, got)
	}
	ctx, cancel := context.WithDeadline(test.Viewer(t), time.Now().Add(-time.Second))
	defer cancel()
	got, err = Read(ctx, manager, frozen(), w, metric, Retention{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, got)
}
