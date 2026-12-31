// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAverageUsagePurge(t *testing.T) {
	_, db, _ := newFencedRuleStatStore(t)
	m := NewAverageUsage()
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	ctx := context.Background()
	manager := &rdb.RdbManager{Database: db}
	now := time.Unix(100, 0).UTC()
	rows := []averages.TenantUsage{{Tenant: "acme", Usage: averages.Usage{Readings: 3, Windows: 1}}, {Tenant: "other", Usage: averages.Usage{Windows: 1}}}
	for _, key := range []string{"a", "b"} {
		w := AverageWriter{DB: manager, Partition: key}
		require.NoError(t, w.Refresh(ctx, now, rows))
		require.NoError(t, w.Refresh(ctx, now.Add(time.Minute), rows))
	}
	own, err := LoadAverageUsage(core.WithTenant(ctx, "acme"), manager)
	require.NoError(t, err)
	require.Len(t, own, 2)
	for _, row := range own {
		require.Equal(t, "acme", row.TenantId)
	}
	plan := &tenantpurge.Plan{Entries: []tenantpurge.Entry{{
		Table: tenantpurge.Table{Schema: "main", Name: "average_usage"}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
	}}}
	result, err := tenantpurge.Sweep(ctx, db, plan, "acme", now, nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, result.Rows)
	require.NoError(t, fenceSysDB(db).Create(&rdb.PurgedTenant{Token: "acme", Epoch: now, PlantedAt: now}).Error)
	delay := AverageWriter{DB: manager, Partition: "b"}
	require.Error(t, delay.Refresh(ctx, now.Add(time.Minute), rows))
	var left []AverageUsage
	require.NoError(t, fenceSysDB(db).Find(&left).Error)
	require.Len(t, left, 2)
	for _, row := range left {
		require.Equal(t, "other", row.TenantId)
	}
	// An empty first sample after takeover must also clear a predecessor's rows.
	w := AverageWriter{DB: manager, Partition: "a"}
	require.NoError(t, w.Refresh(ctx, now.Add(2*time.Minute), nil))
	require.NoError(t, manager.DB(core.WithTenant(ctx, "other")).Find(&left).Error)
	require.Len(t, left, 1)
	require.Equal(t, "b", left[0].PartitionId)
	rows[1].Late++
	require.NoError(t, delay.Refresh(ctx, now.Add(3*time.Minute), rows[1:]))
	require.NoError(t, manager.DB(core.WithTenant(ctx, "other")).Find(&left).Error)
	require.Len(t, left, 1)
	require.EqualValues(t, 1, left[0].Late)
}

// The write of a former leader that arrives after its successor's neither replaces nor removes the
// newer row, and a writer that finds a newer row stores its own at the next sample.
func TestALateFormerLeaderKeepsTheNewerRow(t *testing.T) {
	_, db, _ := newFencedRuleStatStore(t)
	require.NoError(t, NewAverageUsage().Migrate(db))
	ctx, manager := context.Background(), &rdb.RdbManager{Database: db}
	now := time.Unix(1000, 0).UTC()
	sample := func(readings int) []averages.TenantUsage {
		return []averages.TenantUsage{{Tenant: "acme", Usage: averages.Usage{Readings: readings, Windows: 1}}}
	}
	stored := func() int {
		rows, err := LoadAverageUsage(core.WithTenant(ctx, "acme"), manager)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0].Readings
	}
	former, next := AverageWriter{DB: manager, Partition: "a"}, AverageWriter{DB: manager, Partition: "a"}
	require.NoError(t, former.Refresh(ctx, now, sample(1)))
	require.NoError(t, next.Refresh(ctx, now.Add(time.Minute), sample(2)))
	require.NoError(t, former.Refresh(ctx, now.Add(time.Second), sample(3)))
	require.Equal(t, 2, stored())
	require.NoError(t, former.Refresh(ctx, now.Add(2*time.Second), nil))
	require.Equal(t, 2, stored())

	behind := AverageWriter{DB: manager, Partition: "a"}
	require.NoError(t, behind.Refresh(ctx, now, sample(4)))
	require.Equal(t, 2, stored())
	require.NoError(t, behind.Refresh(ctx, now.Add(2*time.Minute), sample(4)))
	require.Equal(t, 4, stored(), "the same sample is stored once its time is the newest")
}

// Each pass has time for two tenants. Every tenant must get its turn, whatever its name.
func TestAverageUsagePassesTakeTurns(t *testing.T) {
	_, db, _ := newFencedRuleStatStore(t)
	require.NoError(t, NewAverageUsage().Migrate(db))
	manager := &rdb.RdbManager{Database: db}
	w := AverageWriter{DB: manager, Partition: "a"}
	names := []string{"a", "b", "c", "d", "e"}
	stop := func() {}
	left := 0
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:slow", func(*gorm.DB) {
		if left--; left < 0 {
			stop() // the second tenant has used up the time; its own write fails
		}
	}))
	for pass := range 5 {
		var sample []averages.TenantUsage
		for _, name := range names { // each changes every minute
			sample = append(sample, averages.TenantUsage{Tenant: name, Usage: averages.Usage{Readings: pass + 1, Windows: 1}})
		}
		ctx, cancel := context.WithCancel(context.Background())
		stop, left = cancel, 1
		require.Error(t, w.Refresh(ctx, time.Unix(int64(1000+pass), 0).UTC(), sample))
		cancel()
	}
	var rows []AverageUsage
	require.NoError(t, fenceSysDB(db).Find(&rows).Error)
	require.Len(t, rows, len(names))
}

// A full partition can refuse a tenant its very first window. It has none, and must still be told.
func TestAverageUsageKeepsATenantWithNoWindow(t *testing.T) {
	_, db, _ := newFencedRuleStatStore(t)
	require.NoError(t, NewAverageUsage().Migrate(db))
	w := AverageWriter{DB: &rdb.RdbManager{Database: db}, Partition: "a"}
	require.NoError(t, w.Refresh(context.Background(), time.Unix(1000, 0).UTC(), []averages.TenantUsage{
		{Tenant: "idle", Usage: averages.Usage{Counts: averages.Counts{Late: 1}}},
		{Tenant: "refused", Usage: averages.Usage{Counts: averages.Counts{NoRoom: 3}}},
	}))
	var rows []AverageUsage
	require.NoError(t, fenceSysDB(db).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "refused", rows[0].TenantId)
	require.EqualValues(t, 3, rows[0].NoRoom)
}
