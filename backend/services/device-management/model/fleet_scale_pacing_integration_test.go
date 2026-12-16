// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Observe each committed increment at the shared row, even when the race
// spans a window boundary. Two different operation locks cannot serialize
// this race for us.
func TestFleetPostgresScalePacingReplicas(t *testing.T) {
	openTheEngine(t)
	mgr := driverPGManager(t)
	api := NewApi(mgr)
	a, first := driverPGOperation(t, api, "pace-a", 1)
	b, second := driverPGOperation(t, api, "pace-b", 1)
	db := mgr.DB(a)
	require.NoError(t, db.Exec(`CREATE TABLE pace_log (started timestamptz, delta integer)`).Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION log_pace() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		INSERT INTO pace_log VALUES (NEW.window_start, NEW.issued -
			CASE WHEN OLD.window_start = NEW.window_start THEN OLD.issued ELSE 0 END);
		RETURN NEW;
	END; $$`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER witness AFTER UPDATE ON fleet_scale_pace_windows
		FOR EACH ROW WHEN (NEW.scope = 'instance') EXECUTE FUNCTION log_pace()`).Error)
	before := fleetPGNow(t, db)
	var wg sync.WaitGroup
	var grants [16]int
	var errs [16]error
	start := make(chan struct{})
	for i := range grants {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replica := NewApi(mgr)
			replica.fleetDriver.scale = true
			ctx := []context.Context{a, b}[i%2]
			id := []uint{first.ID, second.ID}[i%2]
			<-start
			grants[i], errs[i] = replica.acquireFleetPermits(ctx, id, fleetTargetKindDeviceList, 3, 50,
				before.Add(time.Duration(i-8)*time.Hour), FleetCaps{50, 11}, replica.fleetScaleMode())
		}()
	}
	close(start)
	wg.Wait()
	after := fleetPGNow(t, db)
	total := 0
	for i, n := range grants {
		require.NoError(t, errs[i])
		total += n
	}
	var windows []struct {
		Started time.Time
		Spent   int
	}
	require.NoError(t, db.Raw("SELECT started, sum(delta) AS spent FROM pace_log GROUP BY started").Scan(&windows).Error)
	require.NotEmpty(t, windows)
	for _, w := range windows {
		require.False(t, w.Started.Before(before) || w.Started.After(after))
		require.Positive(t, w.Spent)
		require.LessOrEqual(t, w.Spent, 11)
		total -= w.Spent
	}
	require.Zero(t, total, "every grant charged once")
}
