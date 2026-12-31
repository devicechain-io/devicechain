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
		require.True(t, row.SampledAt.Equal(now))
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
