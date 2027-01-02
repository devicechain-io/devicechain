// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package grouphistory

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func historyManager(t *testing.T) *rdb.RdbManager {
	t.Helper()
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	const instance = "itgrouphistory"
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	host, user := env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGUSER", "postgres")
	pass := env("DC_IT_PGPASSWORD", "devicechain")
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, pass, instance, ""))
	manager := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "event-management"},
		Migrations:   model.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "timescaledb",
			Configuration: map[string]any{
				"hostname": host, "port": port, "username": user, "password": pass,
			},
		},
	}
	require.NoError(t, manager.ExecuteInitialize(t.Context()))
	pool, err := manager.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	return manager
}

// Run the same identity and expiry witnesses against the migrated hypertables.
func TestIntegrationGroupHistory(t *testing.T) {
	manager := historyManager(t)
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	for _, tc := range []struct {
		name  string
		check func(*testing.T, *rdb.RdbManager)
	}{
		{"tenant", checkTenantJoin},
		{"reused token", checkRecreatedDevice},
		{"replaced group", checkReplacedGroup},
		{"candidate limit", checkCandidateLimit},
		{"expiry", checkHistoryGrid}, // Leave the cross-chunk fixture for MeasurementChunks.
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec(`TRUNCATE "event-management".events, "event-management".measurement_events,
				"event-management".entity_deletion_watermarks, "event-management".device_token_holders`).Error)
			tc.check(t, manager)
		})
	}
	chunks, err := model.NewApi(manager).MeasurementChunks(core.WithTenant(t.Context(), "sample"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(chunks), 2)
}

// A group whose devices were all replaced under their old tokens needs the
// parent of every reading. It must still be answered within the budget.
func checkReplacedGroup(t *testing.T, manager *rdb.RdbManager) {
	const devices, minutes = 1000, 120
	grid := historyGrid()
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	each := ` FROM generate_series(1, 1000) d, generate_series(0, 119) m`
	require.NoError(t, db.Exec(`INSERT INTO entity_deletion_watermarks (tenant_id, entity_type, entity_token, deleted_time)
		SELECT 'sample', 'device', 'meter-' || d, ? FROM generate_series(1, 1000) d`, grid.From).Error)
	require.NoError(t, db.Exec(`INSERT INTO events
		(tenant_id, device_token, event_id, device_incarnation, occurred_time, event_type, processed_time)
		SELECT 'sample', 'meter-' || d, int4send(d * 1000 + m), 0, CAST(? AS timestamptz) - m * interval '4 seconds', 2, ?`+each,
		grid.To, grid.To).Error)
	require.NoError(t, db.Exec(`INSERT INTO measurement_events
		(tenant_id, device_token, event_id, payload_id, occurred_time, event_type, name, unit, data_type, value)
		SELECT 'sample', 'meter-' || d, int4send(d * 1000 + m), int4send(d * 1000 + m),
		       CAST(? AS timestamptz) - m * interval '4 seconds', 2, 'power', 'kW', 'DOUBLE', d`+each, grid.To).Error)
	require.NoError(t, db.Exec("ANALYZE events, measurement_events").Error)
	members := make(map[string]uint64, devices)
	for d := 1; d <= devices; d++ {
		members[fmt.Sprintf("meter-%d", d)] = uint64(d)
	}
	got, err := Readings(viewer(t), manager, members, grid)
	require.NoError(t, err)
	require.Len(t, got, devices*minutes)
}

func checkCandidateLimit(t *testing.T, manager *rdb.RdbManager) {
	grid := historyGrid()
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`INSERT INTO measurement_events
		(tenant_id, device_token, event_id, payload_id, occurred_time, event_type, name, unit, data_type, value)
		SELECT 'sample', 'meter', int4send(i), int4send(i), ?, 1, 'power', 'kW', 'DOUBLE', i
		FROM generate_series(1, CAST(? AS integer)) i`, grid.To, fleetseries.MaxReadings+1).Error)
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, grid)
	require.Nil(t, got)
	refusal, ok := limit.As(err)
	require.True(t, ok, "expected a candidate refusal, got %v", err)
	require.Equal(t, fleetseries.MaxReadings+1, refusal.Got)
}

func TestIntegrationGroupHistoryReplicas(t *testing.T) {
	holder, grid := historyReplica(t, historyManager(t))
	peer, _ := historyReplica(t, historyManager(t))
	other := viewer(t)
	claims, _ := auth.ClaimsFromContext(other)
	claims.Tenant = "other"
	other = core.WithTenant(other, claims.Tenant)
	for _, interrupt := range []string{"cancel", "terminate"} {
		t.Run(interrupt, func(t *testing.T) {
			// Stop inside the first tenant query on the actual snapshot backend.
			pause := handoffqual.ArmCheckpoint(handoffqual.AfterBegin)
			var pid int
			query := holder.Database.Database.Callback().Query()
			const hook = "test:history-snapshot"
			require.NoError(t, query.Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Model.(*rdb.PurgedTenant); !ok {
					return
				}
				ctx := tx.Statement.Context
				if err := tx.Statement.ConnPool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
					tx.AddError(err)
					return
				}
				tx.AddError(pause.Hit(ctx, handoffqual.Mark{Point: handoffqual.AfterBegin}))
			}))
			defer query.Remove(hook)
			ctx, cancel := context.WithCancel(viewer(t))
			done := make(chan error, 1)
			go func() {
				defer close(done)
				_, err := holder.Series(ctx, "room", grid)
				done <- err
			}()
			defer func() {
				cancel()
				<-done
			}()
			wait, stop := context.WithTimeout(t.Context(), budget)
			defer stop()
			require.NoError(t, pause.Wait(wait))

			got, err := peer.Series(viewer(t), "room", grid)
			require.Nil(t, got)
			require.ErrorIs(t, err, fleetBusy{})
			_, err = peer.Series(other, "room", grid)
			require.NoError(t, err)

			if interrupt == "cancel" {
				cancel()
			} else {
				var killed bool
				observer := peer.Database.Database.WithContext(core.WithSystemContext(t.Context()))
				require.NoError(t, observer.Raw("SELECT pg_terminate_backend(?, 5000)", pid).Scan(&killed).Error)
				require.True(t, killed)
				// The old request is still paused. The dead session has lost its slot.
				_, err = peer.Series(viewer(t), "room", grid)
				require.NoError(t, err)
				require.NoError(t, pause.Release())
			}
			require.ErrorIs(t, <-done, ErrUnverified)
			_, err = peer.Series(viewer(t), "room", grid)
			require.NoError(t, err)
		})
	}
}
